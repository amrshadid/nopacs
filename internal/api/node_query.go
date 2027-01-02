// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/remote"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The bounds of a query, the contract's.
const (
	// DefaultQueryLimit is the matches a query streams when its limit is 0.
	DefaultQueryLimit = 1000
	// MaxQueryLimit is the most matches a query streams.
	MaxQueryLimit = 10000
	// queryBatch is the matches one message of the stream carries.
	queryBatch = 50
	// MaxNodeQueries is the most queries of a tenant's nodes the server runs
	// at once, a retrieve's query of its selection included: a DICOMweb
	// search's answer is held whole (up to 64 MiB) while it is read, so
	// queries at once bound the memory one tenant takes.
	MaxNodeQueries = 4
)

// takeNodeQuery takes a place among the tenant's queries of nodes running
// at once, or answers Exhausted when MaxNodeQueries run; release gives it
// back.
func (c *core) takeNodeQuery(tenantName string) (release func(), err error) {
	v, _ := c.nodeQueries.LoadOrStore(tenantName, make(chan struct{}, MaxNodeQueries))
	slots := v.(chan struct{})
	select {
	case slots <- struct{}{}:
		return func() { <-slots }, nil
	default:
		return nil, fault.New(fault.Exhausted, "the tenant runs "+strconv.Itoa(MaxNodeQueries)+" queries of its nodes at once; ask again when one ends")
	}
}

// queryLevel returns the level a request names, STUDY for none.
func queryLevel(l v1.QueryLevel) (remote.Level, error) {
	switch l {
	case v1.QueryLevel_QUERY_LEVEL_UNSPECIFIED, v1.QueryLevel_QUERY_LEVEL_STUDY:
		return remote.LevelStudy, nil
	case v1.QueryLevel_QUERY_LEVEL_SERIES:
		return remote.LevelSeries, nil
	case v1.QueryLevel_QUERY_LEVEL_IMAGE:
		return remote.LevelImage, nil
	}
	return "", invalid("level", "is STUDY, SERIES or IMAGE")
}

// queryDetails returns a query's audit details: the node, the level, the
// tags of the keys asked and the matches' count, never a value.
func queryDetails(node string, r remote.Request, matches int64) map[string]string {
	return map[string]string{detailNode: node, detailLevel: string(r.Level), detailKeys: clip(strings.Join(r.Tags(), ","), master.MaxAuditDetailValueLength),
		detailMatches: strconv.FormatInt(matches, 10)}
}

// Query asks a node and streams its matches, original values, to the
// caller only: nothing of them is stored, logged, put in an event or in
// the audit entry.
func (s nodeService) Query(ctx context.Context, req *v1.QueryRequest, stream nopacsv1connect.NodeServiceQueryServerStream) error {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.NodeServiceQueryProcedure)
	if err != nil {
		return err
	}
	_, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return err
	}
	if err := itemName("node", req.GetNode()); err != nil {
		return c.failIn(d, st, err)
	}
	level, err := queryLevel(req.GetLevel())
	if err != nil {
		return c.failIn(d, st, err)
	}
	limit := int(req.GetLimit())
	switch {
	case limit < 0 || limit > MaxQueryLimit:
		return c.failIn(d, st, invalid("limit", "is 0 to "+strconv.Itoa(MaxQueryLimit)+"; 0 asks for "+strconv.Itoa(DefaultQueryLimit)))
	case limit == 0:
		limit = DefaultQueryLimit
	}
	db, err := nodesOf(st)
	if err != nil {
		return c.failIn(d, st, err)
	}
	n, err := lookupNode(ctx, db, req.GetNode())
	if err != nil {
		return c.failIn(d, st, err)
	}
	r, err := remote.Build(req.GetCondition(), level, req.GetFields(), n.DIMSE.Model)
	if err != nil {
		return c.failIn(d, st, fieldOf("condition", err))
	}
	facts := access.Facts{Object: n.Name, Details: queryDetails(n.Name, r, 0)}
	release, err := c.takeNodeQuery(req.GetTenant())
	if err != nil {
		return c.failWith(d, st, facts, err)
	}
	defer release()
	_, client, err := c.nodeClient(ctx, d, db, req.GetTenant(), req.GetNode())
	if err != nil {
		return c.failWith(d, st, facts, err)
	}
	batch := &v1.QueryResponse{}
	res, err := client.Find(ctx, r, limit, func(m remote.Match) error {
		batch.Matches = append(batch.Matches, queryMatchMessage(m))
		if len(batch.Matches) < queryBatch {
			return nil
		}
		err := stream.Send(batch)
		batch = &v1.QueryResponse{}
		return err
	})
	facts.Details = queryDetails(n.Name, r, res.Total)
	if err != nil {
		return c.failWith(d, st, facts, remote.AsFault(err))
	}
	batch.Last, batch.Total, batch.Truncated, batch.KeysNotSupported = true, res.Total, res.Truncated, res.KeysNotSupported
	if err := stream.Send(batch); err != nil {
		return c.failWith(d, st, facts, fault.Wrap(fault.Unavailable, err, "the answer could not be sent"))
	}
	c.record(d, st, master.OutcomeDone, "", facts)
	return nil
}

// queryMatchMessage returns a match as the contract writes it.
func queryMatchMessage(m remote.Match) *v1.QueryMatch {
	out := &v1.QueryMatch{Attributes: make([]*v1.QueryAttribute, len(m.Attributes))}
	for i, a := range m.Attributes {
		out.Attributes[i] = &v1.QueryAttribute{Tag: strings.ToUpper(strconv.FormatUint(uint64(a.Tag)|1<<32, 16)[1:]), Keyword: a.Keyword, Value: a.Value}
	}
	return out
}

// retrieveSelection returns the original Study Instance UIDs a retrieve
// asks for and what the node said each holds: those named, each asked of
// the node at STUDY level for its Number of Study Related Instances, or
// those a STUDY-level query of the condition matches.
func retrieveSelection(ctx context.Context, client *remote.Client, req *v1.RetrieveRequest, model tenant.NodeModel) ([]string, []int64, error) {
	named, cond := req.GetStudyInstanceUids(), req.GetCondition()
	switch {
	case len(named) == 0 && cond == "":
		return nil, nil, invalid("study_instance_uids", "or condition is required")
	case len(named) > 0 && cond != "":
		return nil, nil, invalid("study_instance_uids", "and condition are not both given")
	case len(named) > tenant.MaxRetrieveStudies:
		return nil, nil, invalid("study_instance_uids", "names at most "+strconv.Itoa(tenant.MaxRetrieveStudies)+" studies")
	}
	var studyUIDs []string
	counts := map[string]int64{}
	if len(named) > 0 {
		for _, u := range named {
			if err := tenant.ValidateStudyUID(u); err != nil {
				return nil, nil, fieldOf("study_instance_uids", err)
			}
			if slices.Contains(studyUIDs, u) {
				return nil, nil, invalid("study_instance_uids", "names each study once")
			}
			studyUIDs = append(studyUIDs, u)
		}
		// A query of the studies named, by lists of UIDs (PS3.4
		// C.2.2.2.2), for what each holds; a node that refuses it leaves
		// those counts unknown, and the retrieve goes on.
		for start := 0; start < len(studyUIDs); start += query.MaxListValues {
			part := studyUIDs[start:min(start+query.MaxListValues, len(studyUIDs))]
			in := `StudyInstanceUID in ("` + strings.Join(part, `", "`) + `")`
			if r, err := remote.Build(in, remote.LevelStudy, nil, tenant.NodeStudyRoot); err == nil {
				_, _ = client.Find(ctx, r, len(part), func(m remote.Match) error {
					if n, err := strconv.ParseInt(m.Value(0x00201208), 10, 64); err == nil && n >= 0 {
						counts[m.Value(0x0020000D)] = n
					}
					return nil
				})
			}
		}
	} else {
		r, err := remote.Build(cond, remote.LevelStudy, nil, model)
		if err != nil {
			return nil, nil, fieldOf("condition", err)
		}
		res, err := client.Find(ctx, r, tenant.MaxRetrieveStudies, func(m remote.Match) error {
			u := m.Value(0x0020000D)
			if tenant.ValidateStudyUID(u) != nil || slices.Contains(studyUIDs, u) {
				return nil
			}
			studyUIDs = append(studyUIDs, u)
			if n, err := strconv.ParseInt(m.Value(0x00201208), 10, 64); err == nil && n >= 0 {
				counts[u] = n
			}
			return nil
		})
		if err != nil {
			return nil, nil, remote.AsFault(err)
		}
		if res.Truncated {
			return nil, nil, invalid("condition", "matches more than "+strconv.Itoa(tenant.MaxRetrieveStudies)+" studies; narrow it")
		}
		if len(studyUIDs) == 0 {
			return nil, nil, precondition("condition: the node has no study that matches")
		}
	}
	expected := make([]int64, len(studyUIDs))
	for i, u := range studyUIDs {
		expected[i] = tenant.UnknownExpected
		if n, ok := counts[u]; ok {
			expected[i] = n
		}
	}
	return studyUIDs, expected, nil
}

// Retrieve makes a retrieve job of whole studies of a node, the originals
// it asks for sealed with the installation key for the job's row.
func (s nodeService) Retrieve(ctx context.Context, req *v1.RetrieveRequest) (*v1.RetrieveResponse, error) {
	return racing(ctx, req.GetIdempotencyKey(), req, s.serveRetrieve)
}

// serveRetrieve serves Retrieve once; racing serves it again after a
// race lost to another request with its idempotency key.
func (s nodeService) serveRetrieve(ctx context.Context, req *v1.RetrieveRequest) (*v1.RetrieveResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.NodeServiceRetrieveProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if err := itemName("node", req.GetNode()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if err := tenant.ValidateUndoReason(req.GetReason()); err != nil {
		return nil, c.failIn(d, st, fieldOf("reason", err))
	}
	// A request sent again with its id is answered the job the first made,
	// without asking the node again.
	if d, err = c.withIdempotencyKey(d, req, req.GetIdempotencyKey()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if first, err := c.repeatOf(ctx, d, st, req); err != nil {
		return nil, c.failIn(d, st, err)
	} else if first != "" {
		out, err := lookupJob(ctx, p, first)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		c.record(d, st, master.OutcomeDone, "", repeatFacts(first))
		m := c.newJobViews(d, p, req.GetTenant()).message(ctx, out)
		return &v1.RetrieveResponse{Job: m, Studies: m.GetRetrieve().GetStudies(), Labeled: int64(len(req.GetLabels()))}, nil
	}
	db, err := nodesOf(st)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	rdb, ok := st.(tenant.Retrieves)
	if !ok {
		return nil, c.failIn(d, st, fault.New(fault.Internal, "api: the tenant's store keeps no retrieves"))
	}
	n, client, err := c.nodeClient(ctx, d, db, req.GetTenant(), req.GetNode())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	rcv, err := p.Receiver(ctx, n.Receiver)
	if fault.KindOf(err) == fault.NotFound || err == nil && (!rcv.Enabled || rcv.Type != n.ReceiverType()) {
		return nil, c.failIn(d, st, precondition("the node's receiver "+n.Receiver+" is gone, disabled or not of type "+string(n.ReceiverType())))
	}
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	// Checked again now: a receiver changed to archive as received since
	// the node was made would keep the originals the node sends.
	if why := tenant.NodeReceiverRefusal(n, rcv); why != "" {
		return nil, c.failIn(d, st, precondition(why))
	}
	if err := checkRetrieveLabels(d, rcv, req.GetLabels()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	release, err := c.takeNodeQuery(req.GetTenant())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	studyUIDs, expected, err := retrieveSelection(ctx, client, req, n.DIMSE.Model)
	release()
	if err != nil {
		var ne *remote.NodeError
		if errors.As(err, &ne) {
			err = remote.AsFault(err)
		}
		return nil, c.failIn(d, st, err)
	}
	var uidKey []byte
	if len(req.GetLabels()) > 0 {
		if uidKey, err = c.reg.UIDKey(ctx, req.GetTenant()); err != nil {
			return nil, c.failIn(d, st, err)
		}
		defer clear(uidKey)
	}
	labels, err := c.retrieveLabels(ctx, d, p, uidKey, req.GetLabels(), studyUIDs)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	id := c.newID()
	if master.ValidateID("job id", id) != nil {
		return nil, c.failIn(d, st, fault.New(fault.Internal, "api: the id source made a job id that is not valid"))
	}
	ref, _ := d.Tenant()
	sealed, err := place.SealRetrieveSelection(c.keys, ref.ID, id, studyUIDs)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	keys, err := c.retrieveStudyKeys(ref.ID, studyUIDs)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	facts := access.Facts{Object: id, Details: map[string]string{detailNode: n.Name, detailStudies: strconv.Itoa(len(studyUIDs)),
		detailVerify: strconv.FormatBool(req.GetVerifyInstances()), detailReason: req.GetReason()}}
	if len(labels) > 0 {
		facts.Details[detailLabeled] = strconv.Itoa(len(labels))
	}
	job, err := rdb.QueueRetrieve(ctx, tenant.RetrieveQueue{ID: id, Node: n.Name, Receiver: n.Receiver, Method: n.Method(),
		Verify: req.GetVerifyInstances(), Reason: req.GetReason(), KeyID: callerKeyID(d), Selection: sealed, Expected: expected,
		StudyKeys: keys, AsReceived: !rcv.Deidentifies(), Labels: labels,
		Minted: c.mintedUID(req.GetTenant(), uidKey), Now: c.now()}, changeEntry(d, facts), c.roleGuard(d, master.RoleOperator))
	if err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	c.sendersChanged(req.GetTenant()) // a quiet tenant's job loops start the retrieve now
	m := jobMessage(job, "")
	m.Kind = &v1.Job_Retrieve{Retrieve: &v1.RetrieveJob{Node: n.Name, Receiver: n.Receiver, Method: methodMessage(n.Method()),
		Studies: int64(len(studyUIDs)), VerifyInstances: req.GetVerifyInstances(), Reason: req.GetReason(), AsReceived: !rcv.Deidentifies()}}
	retrieveHeld(ctx, rdb, job, m, c.now())
	return &v1.RetrieveResponse{Job: m, Studies: int64(len(studyUIDs)), Labeled: int64(len(labels))}, nil
}

// retrieveStudyKeys returns, for each original Study Instance UID, its key:
// the HMAC-SHA-256 under the key derived for retrieve study keys of a message
// that names the use, the tenant and the UID, in hexadecimal. A key tells
// two retrieves of one study apart without keeping the original, and opens
// to nothing without the installation key; the use's name keeps it apart
// from any other MAC the installation makes.
func (c *core) retrieveStudyKeys(tenantID string, studyUIDs []string) ([]string, error) {
	key, err := c.keys.Derive(secret.RetrieveStudy)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(studyUIDs))
	for i, u := range studyUIDs {
		mac, err := key.StudyMAC([]byte("nopacs/retrieve-study/v1\x00" + tenantID + "\x00" + u))
		if err != nil {
			return nil, err
		}
		out[i] = hex.EncodeToString(mac)
	}
	return out, nil
}
