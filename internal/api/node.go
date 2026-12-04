// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"maps"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/remote"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// messageNoNode answers a node name the tenant does not have.
const messageNoNode = "the tenant has no node with this name"

// messageNodeMarkNotAdmin answers a change of a node's allow_identified, or
// of the receiver of a node that has it, from a caller who is not the
// installation's admin.
const messageNodeMarkNotAdmin = "node.allow_identified: only an admin on the installation, or the local operator, sets or clears it, " +
	"or changes the receiver of a node that has it, as a sender's allow_identified; what the archive keeps identified is the installation's to decide"

// The audit details of NodeService.
const (
	detailNode     = "node"
	detailAnswered = "answered"
	detailLevel    = "level"
	detailMatches  = "matches"
	detailStudies  = "studies"
	detailVerify   = "verify_instances"
)

// NodeClients reaches a tenant's nodes for NodeService: the server's own
// connections, each through the installation's sender.destinations.
type NodeClients interface {
	// Client returns the client of the tenant's node n; sealed reads its
	// sealed credential, which the client opens only when a request needs
	// it.
	Client(ctx context.Context, tenantName, tenantID string, n tenant.Node, sealed func(context.Context) ([]byte, error)) (*remote.Client, error)
}

// noNodes answers every request to a node unavailable: a server that
// reaches none yet.
type noNodes struct{}

// Client answers unavailable.
func (noNodes) Client(context.Context, string, string, tenant.Node, func(context.Context) ([]byte, error)) (*remote.Client, error) {
	return nil, fault.New(fault.Unavailable, "the server reaches no nodes yet")
}

// nodeService is NodeService: a tenant's nodes, kept in its store, and the
// queries and retrieves asked of them.
type nodeService struct{ c *core }

var _ nopacsv1connect.NodeServiceHandler = nodeService{}

// nodesOf returns the tenant's nodes of st.
func nodesOf(st tenant.Store) (tenant.Nodes, error) {
	db, ok := st.(tenant.Nodes)
	if !ok {
		return nil, fault.New(fault.Internal, "api: the tenant's store keeps no nodes")
	}
	return db, nil
}

// lookupNode reads a node, answering one the tenant does not have as
// NotFound with the contract's message.
func lookupNode(ctx context.Context, db tenant.Nodes, name string) (tenant.Node, error) {
	n, err := db.Node(ctx, name)
	if fault.KindOf(err) == fault.NotFound {
		return n, fault.Wrap(fault.NotFound, err, messageNoNode)
	}
	return n, err
}

// allowNode refuses, as a precondition, a node whose host and port the
// installation's sender.destinations does not list, and a DICOMweb node
// whose URL is plain http while sender.allow-plain-http is false: one list
// of where outbound DICOM may go, for senders and nodes alike. The host is
// not resolved here; every connection resolves it again and checks the
// address.
func (c *core) allowNode(ctx context.Context, n tenant.Node) error {
	hostField, portField := "node.dimse.host", "node.dimse.port"
	host, port := n.DIMSE.Host, n.DIMSE.Port
	if n.Type == tenant.NodeDICOMweb {
		hostField, portField = "node.dicomweb.url", "node.dicomweb.url"
		u, err := url.Parse(n.Web.URL)
		if err != nil {
			return invalid(hostField, "does not parse")
		}
		h, p, err := n.Endpoint()
		if err != nil {
			return fieldOf(hostField, err)
		}
		host, port = h, p
		if u.Scheme == "http" {
			allowed, err := c.values().AllowPlainHTTP(ctx)
			if err != nil {
				return err
			}
			if !allowed {
				return precondition(hostField + ": the installation does not allow plain http (sender.allow-plain-http is false)")
			}
		}
	}
	dests, err := c.values().SenderDestinations(ctx)
	if err != nil {
		return err
	}
	return destinationError(hostField, portField, dests.Allowed(host, netip.Addr{}, port))
}

// nodeWarnings returns what may keep n from working with the receiver it
// names, read now; a receiver that cannot be read says nothing here, the
// store refusing one the tenant does not have.
func nodeWarnings(ctx context.Context, p tenant.Pipeline, n tenant.Node) []string {
	rcv, err := p.Receiver(ctx, n.Receiver)
	if err != nil {
		return nil
	}
	return tenant.NodeWarnings(n, rcv)
}

// CreateNode adds a node to a tenant toward a destination the installation
// lists, its credential sealed for the node's row before it reaches the
// store.
func (s nodeService) CreateNode(ctx context.Context, req *v1.CreateNodeRequest) (*v1.CreateNodeResponse, error) {
	return racing(ctx, req.GetIdempotencyKey(), req, s.serveCreateNode)
}

// serveCreateNode serves CreateNode once; racing serves it again after a
// race lost to another request with its idempotency key.
func (s nodeService) serveCreateNode(ctx context.Context, req *v1.CreateNodeRequest) (*v1.CreateNodeResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.NodeServiceCreateNodeProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	db, err := nodesOf(st)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	guard := c.adminGuard(d)
	// The mark lets a node keep originals in the archive, as a sender's
	// lets data leave identified: the installation's admin's alone, judged
	// before the request is read.
	if req.GetNode().GetAllowIdentified() {
		if err := mayMark(d, messageNodeMarkNotAdmin); err != nil {
			return nil, c.markRefused(d, req.GetTenant(), err)
		}
		guard = c.markGuard(d)
	}
	// A request sent again with its idempotency key is answered the node
	// the first made.
	var first string
	if d, first, err = c.keyedCreate(ctx, d, st, req, req.GetIdempotencyKey(), req.GetValidateOnly()); err != nil {
		return nil, c.failIn(d, st, err)
	} else if first != "" {
		out, err := lookupNode(ctx, db, first)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		c.record(d, st, master.OutcomeDone, "", repeatFacts(first))
		return &v1.CreateNodeResponse{Node: nodeFor(d, out)}, nil
	}
	in, credential, err := nodeFromRequest("node", req.GetNode())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	ref, _ := d.Tenant()
	// The write lock, so the installation's destinations are read and the
	// node checked and stored in one step, as a sender is.
	c.places.Lock()
	release := unlockOnce(&c.places)
	defer release()
	if err := c.allowNode(ctx, in); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if credential != "" {
		if in.Web.SealedCredential, err = place.SealNodeCredential(c.keys, ref.ID, in.Name, credential); err != nil {
			return nil, c.failIn(d, st, err)
		}
	}
	facts := urlDigestFacts(c.auditURLDigest(in.Web.URL))
	facts.Object = in.Name
	validate := req.GetValidateOnly()
	out, err := db.AddNode(ctx, in, c.now(), changeEntry(d, facts), guardFor(guard, validate))
	if validate {
		if err = checked(err); err != nil {
			return nil, c.failIn(d, st, fieldOf("node", err))
		}
		// The node may take the call's deadline to answer: the lock of
		// where data may go is not held through it.
		release()
		test, err := c.tryNode(ctx, d, req.GetTenant(), in, in.Web.SealedCredential)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		c.recordValidated(d, st, withObject(validatedFacts(c.nodeDestination(in), test.GetPassed()), in.Name))
		return &v1.CreateNodeResponse{Node: nodeFor(d, in), Warnings: nodeWarnings(ctx, p, in), Test: test}, nil
	}
	if err != nil {
		return nil, c.failIn(d, st, fieldOf("node", err))
	}
	return &v1.CreateNodeResponse{Node: nodeFor(d, out), Warnings: nodeWarnings(ctx, p, out)}, nil
}

// tryNode tries a node not saved, n as an add or a change would leave it,
// with sealed its sealed credential (nil for none): EchoNode's try, then,
// for a DIMSE node, a C-FIND that matches nothing and asks for nothing that
// names a patient (remote.Client.FindOneStudy). A node that fails a step
// is a result; a server that reaches no nodes is the error.
func (c *core) tryNode(ctx context.Context, d access.Decision, tenantName string, n tenant.Node, sealed []byte) (*v1.NodeTest, error) {
	ref, _ := d.Tenant()
	client, err := c.nodes.Client(ctx, tenantName, ref.ID, n, func(context.Context) ([]byte, error) { return sealed, nil })
	if err != nil {
		return nil, err
	}
	out := &v1.NodeTest{Passed: true}
	step := func(s v1.NodeTestStep, try func(context.Context) error) {
		if !out.Passed {
			out.Results = append(out.Results, &v1.NodeTestResult{Step: s, Outcome: v1.NodeTestOutcome_NODE_TEST_OUTCOME_SKIPPED})
			return
		}
		start := time.Now()
		r := &v1.NodeTestResult{Step: s, Outcome: v1.NodeTestOutcome_NODE_TEST_OUTCOME_PASSED}
		if err := try(ctx); err != nil {
			r.Outcome, r.Phrase = v1.NodeTestOutcome_NODE_TEST_OUTCOME_FAILED, echoPhrase(err)
			out.Unreachable = echoUnreachable(err)
			out.DestinationRefused = echoRefused(err)
			if ctx.Err() != nil {
				r.Phrase = phraseNodeDeadline
				out.Unreachable = true
			}
			out.Passed = false
		}
		r.Elapsed = durationpb.New(time.Since(start).Round(time.Millisecond))
		out.Results = append(out.Results, r)
	}
	step(v1.NodeTestStep_NODE_TEST_STEP_ECHO, client.Echo)
	if n.Type == tenant.NodeDICOMweb {
		out.Results = append(out.Results, &v1.NodeTestResult{Step: v1.NodeTestStep_NODE_TEST_STEP_FIND, Outcome: v1.NodeTestOutcome_NODE_TEST_OUTCOME_SKIPPED})
		return out, nil
	}
	step(v1.NodeTestStep_NODE_TEST_STEP_FIND, client.FindOneStudy)
	return out, nil
}

// nodeDestination returns the audit details of a node's try not saved:
// where it was reached, a DIMSE node's host and port or a DICOMweb URL's
// origin and keyed digest (auditURL), never a credential.
func (c *core) nodeDestination(n tenant.Node) map[string]string {
	if n.Type == tenant.NodeDICOMweb {
		return map[string]string{"url": c.auditURL(n.Web.URL)}
	}
	return map[string]string{"destination": clip(net.JoinHostPort(n.DIMSE.Host, strconv.Itoa(n.DIMSE.Port)), 256)}
}

// phraseNodeDeadline is the phrase of a step of a node's try that the
// call's deadline cut short.
const phraseNodeDeadline = "the request ended before the node answered"

// withObject returns facts with object as the entry's object.
func withObject(facts access.Facts, object string) access.Facts {
	facts.Object = object
	return facts
}

// GetNode answers one node of a tenant, never its credential.
func (s nodeService) GetNode(ctx context.Context, req *v1.GetNodeRequest) (*v1.GetNodeResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.NodeServiceGetNodeProcedure)
	if err != nil {
		return nil, err
	}
	_, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if err := itemName("name", req.GetName()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	db, err := nodesOf(st)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	out, err := lookupNode(ctx, db, req.GetName())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.done(d, st)
	return &v1.GetNodeResponse{Node: nodeFor(d, out)}, nil
}

// ListNodes answers a page of a tenant's nodes, ordered by name.
func (s nodeService) ListNodes(ctx context.Context, req *v1.ListNodesRequest) (*v1.ListNodesResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.NodeServiceListNodesProcedure)
	if err != nil {
		return nil, err
	}
	_, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	page, err := pageOf(req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	db, err := nodesOf(st)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	items, next, err := db.ListNodes(ctx, page)
	if err != nil {
		return nil, c.failIn(d, st, listError(err, page.Cursor))
	}
	c.done(d, st)
	out := &v1.ListNodesResponse{Nodes: make([]*v1.Node, 0, len(items)), NextPageToken: next}
	for _, n := range items {
		out.Nodes = append(out.Nodes, nodeFor(d, n))
	}
	return out, nil
}

// UpdateNode changes the fields of a node its update_mask names, under
// every rule CreateNode applies; a credential the mask does not name is
// kept as it is.
func (s nodeService) UpdateNode(ctx context.Context, req *v1.UpdateNodeRequest) (*v1.UpdateNodeResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.NodeServiceUpdateNodeProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), maskDetails(req.GetUpdateMask().GetPaths()))
	if err != nil {
		return nil, err
	}
	in := req.GetNode()
	if in == nil {
		return nil, c.failIn(d, st, invalid("node", "is required: its name names the node to change"))
	}
	if err := itemName("node.name", in.GetName()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	db, err := nodesOf(st)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	paths, err := nodeMask.paths(req.GetUpdateMask())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	fields := make([]tenant.NodeField, len(paths))
	newCredential := false
	guard := c.adminGuard(d)
	for i, p := range paths {
		fields[i] = tenant.NodeField(p)
		newCredential = newCredential || fields[i] == tenant.FieldNodeCredential
		if fields[i] == tenant.FieldNodeAllowIdentified {
			if err := mayMark(d, messageNodeMarkNotAdmin); err != nil {
				return nil, c.markRefused(d, req.GetTenant(), err)
			}
			guard = c.markGuard(d)
		}
	}
	change, credential, err := nodeChange(in, fields)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	// A change with IfUpdated set is made only while the stored node has it
	// (tenant.ApplyNode), in the store's transaction.
	if change.IfUpdated, err = etagTime(req.GetEtag()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if newCredential && credential != "" {
		if err := senderCredential("node.dicomweb.credential", credential); err != nil {
			return nil, c.failIn(d, st, err)
		}
	}
	ref, _ := d.Tenant()
	c.places.Lock()
	release := unlockOnce(&c.places)
	defer release()
	stored, err := lookupNode(ctx, db, in.GetName())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	// A marked node pointed at another receiver would keep originals where
	// the installation's admin did not choose: such a change is theirs too.
	if stored.AllowIdentified && slices.Contains(fields, tenant.FieldNodeReceiver) {
		if err := mayMark(d, messageNodeMarkNotAdmin); err != nil {
			return nil, c.markRefused(d, req.GetTenant(), err)
		}
		guard = c.markGuard(d)
	}
	if newCredential && credential != "" {
		if change.Web.SealedCredential, err = place.SealNodeCredential(c.keys, ref.ID, in.GetName(), credential); err != nil {
			return nil, c.failIn(d, st, err)
		}
	}
	result, _, err := tenant.ApplyNode(stored, change, fields)
	if err != nil {
		return nil, c.failIn(d, st, fieldOf("node", err))
	}
	if err := c.allowNode(ctx, result); err != nil {
		return nil, c.failIn(d, st, err)
	}
	// Each field named, before and after; the credential only as replaced.
	facts := access.Facts{Object: in.GetName(), Details: changeDetails(req.GetUpdateMask().GetPaths(), nil,
		changesOf(c.nodeForAudit(stored), c.nodeForAudit(result), in, req.GetUpdateMask().GetPaths()))}
	validate := req.GetValidateOnly()
	out, err := db.SetNode(ctx, change, fields, c.now(), changeEntry(d, facts), guardFor(guard, validate))
	if validate {
		if err = checked(err); err != nil {
			return nil, c.failIn(d, st, fieldOf("node", err))
		}
		// The credential the node would be asked with: the one given, or
		// the one it holds, read while the lock keeps the row as read.
		sealed := change.Web.SealedCredential
		if !newCredential && result.Type == tenant.NodeDICOMweb {
			if sealed, err = db.NodeCredential(ctx, result.Name); err != nil && fault.KindOf(err) != fault.NotFound {
				return nil, c.failIn(d, st, err)
			}
		}
		release()
		test, err := c.tryNode(ctx, d, req.GetTenant(), result, sealed)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		details := c.nodeDestination(result)
		maps.Copy(details, maskDetails(req.GetUpdateMask().GetPaths()))
		c.recordValidated(d, st, withObject(validatedFacts(details, test.GetPassed()), in.GetName()))
		return &v1.UpdateNodeResponse{Node: nodeFor(d, result), Warnings: nodeWarnings(ctx, p, result), Test: test}, nil
	}
	if err != nil {
		return nil, c.failIn(d, st, fieldOf("node", err))
	}
	return &v1.UpdateNodeResponse{Node: nodeFor(d, out), Warnings: nodeWarnings(ctx, p, out)}, nil
}

// DeleteNode removes a node and its sealed credential.
func (s nodeService) DeleteNode(ctx context.Context, req *v1.DeleteNodeRequest) (*v1.DeleteNodeResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.NodeServiceDeleteNodeProcedure)
	if err != nil {
		return nil, err
	}
	_, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if err := itemName("name", req.GetName()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	db, err := nodesOf(st)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	out, err := db.RemoveNode(ctx, req.GetName(), changeEntry(d, access.Facts{Object: req.GetName()}), c.adminGuard(d))
	if fault.KindOf(err) == fault.NotFound {
		err = fault.Wrap(fault.NotFound, err, messageNoNode)
	}
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	return &v1.DeleteNodeResponse{Node: nodeFor(d, out)}, nil
}

// nodeClient returns the client of the tenant's node named name, read from
// the store now.
func (c *core) nodeClient(ctx context.Context, d access.Decision, db tenant.Nodes, tenantName, name string) (tenant.Node, *remote.Client, error) {
	n, err := lookupNode(ctx, db, name)
	if err != nil {
		return n, nil, err
	}
	ref, _ := d.Tenant()
	client, err := c.nodes.Client(ctx, tenantName, ref.ID, n, func(ctx context.Context) ([]byte, error) { return db.NodeCredential(ctx, name) })
	return n, client, err
}

// EchoNode tries a node: an answer that is not success is a result, not an
// error.
func (s nodeService) EchoNode(ctx context.Context, req *v1.EchoNodeRequest) (*v1.EchoNodeResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.NodeServiceEchoNodeProcedure)
	if err != nil {
		return nil, err
	}
	_, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if err := itemName("name", req.GetName()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	db, err := nodesOf(st)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	_, client, err := c.nodeClient(ctx, d, db, req.GetTenant(), req.GetName())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	start := time.Now()
	out := &v1.EchoNodeResponse{Answered: true}
	if err := client.Echo(ctx); err != nil {
		if ctx.Err() != nil {
			return nil, c.failIn(d, st, fault.Wrap(fault.Unavailable, ctx.Err(), "the request ended before the node answered"))
		}
		var ne *remote.NodeError
		if errors.As(err, &ne) && ne.Refused {
			// The installation's rules do not allow the node's address: a
			// state that forbids the try, not a node that did not answer.
			return nil, c.failIn(d, st, fault.Wrap(fault.Precondition, err, echoPhrase(err)))
		}
		out.Answered, out.Phrase, out.Unreachable = false, echoPhrase(err), echoUnreachable(err)
	}
	out.Elapsed = durationpb.New(time.Since(start).Round(time.Millisecond))
	c.record(d, st, master.OutcomeDone, "", access.Facts{Object: req.GetName(), Details: map[string]string{detailAnswered: strconv.FormatBool(out.Answered)}})
	return out, nil
}

// echoPhrase returns the fixed words of a try that failed.
func echoPhrase(err error) string {
	var ne *remote.NodeError
	if errors.As(err, &ne) {
		if ne.Status != 0 {
			return ne.Phrase + " (status " + strconv.FormatInt(int64(ne.Status), 16) + ")"
		}
		return ne.Phrase
	}
	return remote.PhraseUnreachable
}

// echoRefused reports whether a try failed because the installation's rules
// do not allow the node's address: nothing was sent.
func echoRefused(err error) bool {
	var ne *remote.NodeError
	return errors.As(err, &ne) && ne.Refused
}

// echoUnreachable reports whether a try that failed never reached the node:
// its connection was not made or was lost, as against a node that answered
// with a refusal or a status that is not success.
func echoUnreachable(err error) bool {
	var ne *remote.NodeError
	return !errors.As(err, &ne) || ne.Unreachable
}
