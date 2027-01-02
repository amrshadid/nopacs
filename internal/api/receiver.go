// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// messageNoReceiver answers a receiver name the tenant does not have.
const messageNoReceiver = "the tenant has no receiver with this name"

// receiverService is ReceiverService: a tenant's receivers, kept in its
// store, on the ports and addresses the installation allows. Whether a
// receiver listens is the part of the server that runs receivers; a handler
// only stores what it is to do, and answers the health it is told
// (Receivers).
type receiverService struct{ c *core }

var _ nopacsv1connect.ReceiverServiceHandler = receiverService{}

// lookupReceiver reads a receiver, answering one the tenant does not have as
// NotFound with the contract's message.
func lookupReceiver(ctx context.Context, p tenant.Pipeline, name string) (tenant.Receiver, error) {
	r, err := p.Receiver(ctx, name)
	if fault.KindOf(err) == fault.NotFound {
		return r, fault.Wrap(fault.NotFound, err, messageNoReceiver)
	}
	return r, err
}

// message returns r as the contract writes it, with its health now
// (receiverHealth), for the caller of d: an import receiver's map file, a
// path, is answered to an operator or more only (mayReadPaths).
func (s receiverService) message(d access.Decision, tenantName string, r tenant.Receiver) *v1.Receiver {
	m := receiverMessage(r, s.c.receiverHealth(tenantName, r))
	switch r.Type {
	case tenant.ReceiverDIMSE:
		m.RefusedLately = s.c.refusedLately(tenantName, r.Name)
	case tenant.ReceiverImport:
		if mayReadPaths(d) {
			m.GetImporter().MapFile = r.Import.MapFile
		}
	}
	return m
}

// receiverHealth returns the health of the tenant's receiver r now: a
// DIMSE or stow receiver's from the part that runs its listener; an import
// or job receiver's, which holds none, from its row (listenerlessHealth).
func (c *core) receiverHealth(tenantName string, r tenant.Receiver) Health {
	switch r.Type {
	case tenant.ReceiverImport, tenant.ReceiverJob:
		return listenerlessHealth(r)
	}
	return c.receivers.Health(tenantName, r)
}

// CreateReceiver adds a receiver to a tenant, with the contract's defaults
// filled in and stored, on a port the installation allotted to the tenant
// and an address it lists.
func (s receiverService) CreateReceiver(ctx context.Context, req *v1.CreateReceiverRequest) (*v1.CreateReceiverResponse, error) {
	return racing(ctx, req.GetIdempotencyKey(), req, s.serveCreateReceiver)
}

// serveCreateReceiver serves CreateReceiver once; racing serves it again after a
// race lost to another request with its idempotency key.
func (s receiverService) serveCreateReceiver(ctx context.Context, req *v1.CreateReceiverRequest) (*v1.CreateReceiverResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.ReceiverServiceCreateReceiverProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), requestReceiverDetails(req.GetReceiver()))
	if err != nil {
		return nil, err
	}
	// A request sent again with its idempotency key is answered the
	// receiver the first made, with its health now.
	var first string
	if d, first, err = c.keyedCreate(ctx, d, st, req, req.GetIdempotencyKey(), req.GetValidateOnly()); err != nil {
		return nil, c.failIn(d, st, err)
	} else if first != "" {
		out, err := lookupReceiver(ctx, p, first)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		c.record(d, st, master.OutcomeDone, "", repeatFacts(first))
		return &v1.CreateReceiverResponse{Receiver: s.message(d, req.GetTenant(), out)}, nil
	}
	c.places.RLock()
	defer c.places.RUnlock()
	m := req.GetReceiver()
	chosen := m.GetDimse() != nil && m.GetDimse().GetPort() == 0
	asked := m
	if chosen {
		// No port given: the request is checked first with a stand-in port,
		// so the probe below binds only an address that is valid for a
		// receiver (an IP literal, never a name to resolve), and so a
		// refusal of policy or a name already taken is answered as itself,
		// never as a port the allotment could not give.
		asked = proto.CloneOf(m)
		asked.GetDimse().Port = 1
	}
	in, err := receiverFromRequest("receiver", asked)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	if err := c.checkImportReceiver(ctx, st, in); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if err := c.checkDeidentification(ctx, p, st, in); err != nil {
		return nil, c.layerFail(d, st, access.Facts{}, err)
	}
	if err := c.checkJoinProfile(ctx, p, in); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if err := c.checkMaskedKeysListed(ctx, in); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if err := maskedPlainNaming(d, in); err != nil {
		return nil, c.failWith(d, nil, access.Facts{TenantName: req.GetTenant()}, err)
	}
	identifying, err := checkIdentifyingLabels(in, req.GetAllowIdentifyingLabels())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	if err := maskedRejections(d, nil, in); err != nil {
		return nil, c.failWith(d, nil, access.Facts{TenantName: req.GetTenant()}, err)
	}
	defaceMarks, err := c.checkDeface(ctx, d, p, nil, &in)
	if fault.KindOf(err) == fault.Denied {
		return nil, c.markRefused(d, req.GetTenant(), err)
	} else if err != nil {
		return nil, c.failIn(d, st, err)
	}
	// The refusals of who the caller is come before the name is looked up,
	// so a masked key or an admin who may not mark identified data is
	// refused, and recorded, the same whether or not the name is taken.
	if d.Masked() && in.Deidentifies() {
		if err := c.maskedNewProfile(ctx, p, in.Profile); err != nil {
			// A refusal goes to the installation's log, as the check's own
			// do: a refused caller causes no write in a tenant's database.
			return nil, c.failWith(d, refusalSink(err, st), access.Facts{TenantName: req.GetTenant()}, err)
		}
	}
	if q := in.DIMSE.QueryRetrieve; q != nil && blockMarks(nil, q) {
		// A block with allow_identified lets its callers read, and its
		// destinations receive, what was archived as received: the choice a
		// sender's allow_identified is.
		if err := mayMark(d, messageBlockMarkNotAdmin); err != nil {
			return nil, c.markRefused(d, req.GetTenant(), err)
		}
	}
	if chosen {
		// The name is checked before a port is chosen: a create made again
		// without a port is told the name is taken (a conflict a caller can
		// read back), not that no port is free, which a receiver already
		// holding one makes likely on a small allotment.
		if _, err := p.Receiver(ctx, in.Name); err == nil {
			return nil, c.failIn(d, st, fault.New(fault.Conflict, "the tenant has a receiver named "+in.Name))
		} else if fault.KindOf(err) != fault.NotFound {
			return nil, c.failIn(d, st, err)
		}
		// The server's lowest allotted port that no receiver of the tenant
		// holds and that it can bind now, chosen under the lock a change of
		// the allotment takes.
		port, err := c.choosePort(ctx, p, st, m.GetDimse().GetBindAddress())
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		m = proto.CloneOf(m)
		m.GetDimse().Port = int32(port) //nolint:gosec // G115: a port of the allotment, 1 to 65535.
		if in, err = receiverFromRequest("receiver", m); err != nil {
			return nil, c.failIn(d, st, err)
		}
	}
	if err := c.checkReceiverPlace(ctx, st, in); err != nil {
		return nil, c.failIn(d, st, err)
	}
	guard := c.adminGuard(d)
	if defaceMarks {
		// Defacing set below the tenant's required was allowed above; it is
		// written under the guard that checks the installation's admin
		// again.
		guard = c.markGuard(d)
	}
	details := withIdentifyingLabels(receiverDetails(in, true), identifying)
	var lists []access.DetailList
	if q := in.DIMSE.QueryRetrieve; q != nil {
		// A block that marks was allowed above; its change is written under
		// the guard that checks the marking right again.
		if blockMarks(nil, q) {
			guard = c.markGuard(d)
		}
		details[detailQRBlock+"_after"] = qrBlockText(q)
		lists = qrLists(nil, q)
	}
	if w := in.DIMSE.Worklist; w != nil {
		details[detailWorklistBlock+"_after"] = worklistBlockText(w)
		lists = append(lists, worklistLists(nil, w)...)
	}
	// Together, so that the callers of one block never take the room of the
	// other's count and digest.
	details = access.WithLists(details, lists...)
	validate := req.GetValidateOnly()
	out, err := p.CreateReceiver(ctx, in, c.now(), changeEntry(d, access.Facts{Details: details}), guardFor(guard, validate))
	if validate {
		if err = checked(err); err != nil {
			return nil, c.failIn(d, st, fieldOf("receiver", err))
		}
		probe, why, err := portProbe(ctx, p, in, !chosen, phrasePortChosen)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		checks := c.receiverChecks(req.GetTenant(), in, probe, why)
		c.recordValidated(d, st, validatedFacts(details, checks.GetPassed()))
		return &v1.CreateReceiverResponse{Receiver: candidateReceiver(d, in), Checks: checks}, nil
	}
	if err != nil {
		return nil, c.failIn(d, st, fieldOf("receiver", err))
	}
	c.receiversChanged(req.GetTenant())
	return &v1.CreateReceiverResponse{Receiver: s.message(d, req.GetTenant(), out)}, nil
}

// candidateReceiver returns a receiver not saved as the contract writes it:
// as it would be stored, without a health, since nothing runs it; an
// import receiver's map file only to a caller who may read paths, as for a
// stored one.
func candidateReceiver(d access.Decision, r tenant.Receiver) *v1.Receiver {
	m := receiverMessage(r, Health{})
	m.Health = nil
	if r.Type == tenant.ReceiverImport && !mayReadPaths(d) {
		m.GetImporter().MapFile = ""
	}
	return m
}

// GetReceiver answers one receiver of a tenant, with its health now.
func (s receiverService) GetReceiver(ctx context.Context, req *v1.GetReceiverRequest) (*v1.GetReceiverResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.ReceiverServiceGetReceiverProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if err := itemName("name", req.GetName()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	out, err := lookupReceiver(ctx, p, req.GetName())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	if d.Uploader() {
		line, err := c.uploaderLine(ctx, d)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		if !listsLine(out, line) {
			// As a name the tenant does not have: an uploader learns nothing
			// of a receiver that does not list its key.
			return nil, c.failIn(d, st, fault.New(fault.NotFound, messageNoReceiver))
		}
		c.done(d, st)
		return &v1.GetReceiverResponse{Receiver: uploaderReceiver(s.message(d, req.GetTenant(), out), line)}, nil
	}
	c.done(d, st)
	return &v1.GetReceiverResponse{Receiver: s.message(d, req.GetTenant(), out)}, nil
}

// ListReceivers answers a page of a tenant's receivers, ordered by name,
// each with its health now.
func (s receiverService) ListReceivers(ctx context.Context, req *v1.ListReceiversRequest) (*v1.ListReceiversResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.ReceiverServiceListReceiversProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	page, err := pageOf(req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	if d.Uploader() {
		// The few receivers that list the uploader's key, in one page.
		line, err := c.uploaderLine(ctx, d)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		items, err := uploaderReceivers(ctx, p, line)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		c.done(d, st)
		out := &v1.ListReceiversResponse{Receivers: make([]*v1.Receiver, 0, len(items))}
		for _, it := range items {
			out.Receivers = append(out.Receivers, uploaderReceiver(s.message(d, req.GetTenant(), it), line))
		}
		return out, nil
	}
	items, next, err := p.ListReceivers(ctx, page)
	if err != nil {
		return nil, c.failIn(d, st, listError(err, page.Cursor))
	}
	c.done(d, st)
	out := &v1.ListReceiversResponse{Receivers: make([]*v1.Receiver, 0, len(items)), NextPageToken: next}
	for _, it := range items {
		out.Receivers = append(out.Receivers, s.message(d, req.GetTenant(), it))
	}
	return out, nil
}

// UpdateReceiver changes the fields of a receiver its update_mask names, under
// every rule CreateReceiver applies.
func (s receiverService) UpdateReceiver(ctx context.Context, req *v1.UpdateReceiverRequest) (*v1.UpdateReceiverResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.ReceiverServiceUpdateReceiverProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), maskDetails(req.GetUpdateMask().GetPaths()))
	if err != nil {
		return nil, err
	}
	in := req.GetReceiver()
	if in == nil {
		return nil, c.failIn(d, st, invalid("receiver", "is required: its name names the receiver to change"))
	}
	if err := itemName("receiver.name", in.GetName()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	paths, err := receiverMask.paths(req.GetUpdateMask())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	paths, importPaths := splitImportPaths(paths)
	fields := make([]tenant.ReceiverField, 0, len(paths)+1)
	for _, p := range paths {
		fields = append(fields, tenant.ReceiverField(p))
	}
	if len(importPaths) > 0 {
		// The store replaces an import receiver's configuration whole; the
		// fields named are set on the stored one below.
		fields = append(fields, tenant.FieldImporter)
	}
	change, err := receiverChange(in, fields)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	// A change with IfUpdated set is made only while the stored receiver
	// has it (tenant.ApplyReceiver), in the store's transaction.
	if change.IfUpdated, err = etagTime(req.GetEtag()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	// A change of the naming rule or the de-identification is checked
	// against the other, and against the rule set the receiver runs, as
	// stored: taken alone, so two changes at once cannot each pass and
	// together give a receiver that de-identifies a rule that puts values
	// into labels, or archive rules that name a profile on a receiver that
	// archives as received (the store refuses both too).
	// A change of an import receiver's fields is composed from the stored
	// ones and checked against its jobs in progress, which an import job's
	// creation checks under the same lock, so neither passes the other.
	if slices.Contains(fields, tenant.FieldNaming) || slices.Contains(fields, tenant.FieldDeidentification) || len(importPaths) > 0 {
		c.places.Lock()
		defer c.places.Unlock()
	} else {
		c.places.RLock()
		defer c.places.RUnlock()
	}
	c.before.Lock()
	defer c.before.Unlock()
	stored, err := lookupReceiver(ctx, p, in.GetName())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	if len(importPaths) > 0 {
		if stored.Type == tenant.ReceiverImport {
			running, err := importJobInProgress(ctx, p, stored.Name)
			if err != nil {
				return nil, c.failIn(d, st, err)
			}
			if running {
				return nil, c.failIn(d, st, errImportJobRunning("change its import fields"))
			}
		}
		change.Import = mergeImport(stored.Import, change.Import, importPaths)
	}
	result, err := tenant.ApplyReceiver(stored, change, fields)
	if err != nil {
		return nil, c.failIn(d, st, fieldOf("receiver", err))
	}
	// A receiver that archives as received lets in identified data; a
	// masked key may narrow it, never widen who or what it lets in. A
	// refusal goes to the installation's log, as the check's own do.
	var identifying []string
	if slices.Contains(fields, tenant.FieldNaming) {
		if err := maskedPlainNaming(d, result); err != nil {
			return nil, c.failWith(d, nil, access.Facts{TenantName: req.GetTenant(), Details: map[string]string{"widened": string(tenant.FieldNaming)}}, err)
		}
		if identifying, err = checkIdentifyingLabels(result, req.GetAllowIdentifyingLabels()); err != nil {
			return nil, c.failIn(d, st, err)
		}
	}
	if d.Masked() && !result.Deidentifies() {
		if widened := asReceivedWidening(stored, result, fields); len(widened) > 0 {
			err := fault.New(fault.Denied, access.MessageMaskedIdentified)
			return nil, c.failWith(d, nil, access.Facts{TenantName: req.GetTenant(), Details: map[string]string{"widened": strings.Join(widened, ",")}}, err)
		}
	}
	if err := maskedRejections(d, &stored, result); err != nil {
		return nil, c.failWith(d, nil, access.Facts{TenantName: req.GetTenant()}, err)
	}
	defaceMarks, err := c.checkDeface(ctx, d, p, &stored, &result)
	if fault.KindOf(err) == fault.Denied {
		return nil, c.markRefused(d, req.GetTenant(), err)
	} else if err != nil {
		return nil, c.failIn(d, st, err)
	}
	// The store applies the change again in its transaction: it carries the
	// mark of who set the mode.
	change.DefaceByInstallation = result.DefaceByInstallation
	if err := c.checkReceiverPlace(ctx, st, result); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if slices.Contains(fields, tenant.FieldSTOWKeys) || slices.Contains(fields, tenant.FieldDeidentification) {
		if err := c.checkMaskedKeysListed(ctx, result); err != nil {
			return nil, c.failIn(d, st, err)
		}
	}
	if len(importPaths) > 0 {
		if err := c.checkImportReceiver(ctx, st, result); err != nil {
			return nil, c.failIn(d, st, err)
		}
	}
	// Only a change of the choice, or of the naming rule of a receiver that
	// de-identifies, is checked: a receiver that archives as received keeps
	// doing so, and can be changed otherwise, after the setting is turned
	// off.
	if slices.Contains(fields, tenant.FieldDeidentification) || (result.Deidentifies() && slices.Contains(fields, tenant.FieldNaming)) {
		if err := c.checkDeidentification(ctx, p, st, result); err != nil {
			return nil, c.layerFail(d, st, access.Facts{}, err)
		}
	}
	if slices.Contains(fields, tenant.FieldDeidentification) || slices.Contains(fields, tenant.FieldJoinArchived) {
		if err := c.checkJoinProfile(ctx, p, result); err != nil {
			return nil, c.failIn(d, st, err)
		}
	}
	// A new profile is a new layer under the rule set the receiver runs, whose
	// archive and destination profiles may only tighten it (layering is
	// judged at create and activate, which this change would otherwise
	// bypass). A receiver that runs no rule set has nothing to loosen.
	if slices.Contains(fields, tenant.FieldDeidentification) && result.Deidentifies() && result.Profile != stored.Profile {
		rs, err := p.RuleSet(ctx, result.Name, 0)
		if err != nil && fault.KindOf(err) != fault.NotFound {
			return nil, c.failIn(d, st, err)
		}
		if err == nil {
			if err := c.checkRuleSetProfiles(ctx, p, result, rs); err != nil {
				return nil, c.layerFail(d, st, access.Facts{}, err)
			}
		}
	}
	facts, err := c.checkChangeControl(ctx, p, stored, result, slices.Contains(fields, tenant.FieldDeidentification), req)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	guard := c.adminGuard(d)
	if defaceMarks {
		guard = c.markGuard(d)
	}
	var qr []access.DetailList
	if slices.Contains(fields, tenant.FieldDIMSEQueryRetrieve) {
		before, after := stored.DIMSE.QueryRetrieve, result.DIMSE.QueryRetrieve
		if blockMarks(before, after) {
			if err := mayMark(d, messageBlockMarkNotAdmin); err != nil {
				return nil, c.markRefused(d, req.GetTenant(), err)
			}
			guard = c.markGuard(d)
		}
		qr = qrLists(before, after)
	}
	// A worklist block's callers are recorded before and after, as a
	// Query/Retrieve block's are: each names who may read patients' names
	// and identifiers as ordered.
	if slices.Contains(fields, tenant.FieldDIMSEWorklist) {
		qr = append(qr, worklistLists(stored.DIMSE.Worklist, result.DIMSE.Worklist)...)
	}
	// Every other field named is recorded before and after, beside the
	// Query/Retrieve block's own lists, with room kept for their count and
	// digest should they be long.
	named := slices.DeleteFunc(slices.Clone(req.GetUpdateMask().GetPaths()), func(p string) bool {
		return p == string(tenant.FieldDIMSEQueryRetrieve) || p == string(tenant.FieldDIMSEWorklist)
	})
	if stored.AcceptGivenLabels != result.AcceptGivenLabels && !slices.Contains(named, string(tenant.FieldAcceptGivenLabels)) {
		// Turned off by a change that makes the receiver de-identify: the entry
		// says so though the request did not name it.
		named = append(named, string(tenant.FieldAcceptGivenLabels))
	}
	changes := changesOf(receiverMessage(stored, Health{}), receiverMessage(result, Health{}), in, named)
	// What the blocks turn on is never in the one list of changes, which is cut
	// to an entry's values: a new allow_identified would be what is lost.
	base := withBlocks(maskWith(req.GetUpdateMask().GetPaths(), facts.Details), stored.DIMSE, result.DIMSE, fields)
	details, changed := changeLists(withIdentifyingLabels(base, identifying), changes, 2*len(qr))
	facts.Details = access.WithLists(details, append(changed, qr...)...)
	validate := req.GetValidateOnly()
	out, err := p.UpdateReceiver(ctx, change, fields, c.now(), changeEntry(d, facts), guardFor(guard, validate))
	if validate {
		if err = checked(err); err != nil {
			return nil, c.failIn(d, st, fieldOf("receiver", err))
		}
		// The receiver itself may hold the port it has, on whichever of
		// its addresses: only a port number the change moves to, read from
		// the values and not the mask, is bound for the check. A new bind
		// address on the same port would find the receiver's own listener.
		moves := result.Type == tenant.ReceiverDIMSE && result.DIMSE.Port != stored.DIMSE.Port
		probe, why, err := portProbe(ctx, p, result, moves, phrasePortKept)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		checks := c.receiverChecks(req.GetTenant(), result, probe, why)
		c.recordValidated(d, st, validatedFacts(maskDetails(req.GetUpdateMask().GetPaths()), checks.GetPassed()))
		return &v1.UpdateReceiverResponse{Receiver: candidateReceiver(d, result), Checks: checks}, nil
	}
	if err != nil {
		return nil, c.failIn(d, st, fieldOf("receiver", err))
	}
	c.receiversChanged(req.GetTenant())
	return &v1.UpdateReceiverResponse{Receiver: s.message(d, req.GetTenant(), out)}, nil
}

// DeleteReceiver removes a receiver's configuration. Its receptions and
// quarantined files stay, naming it.
func (s receiverService) DeleteReceiver(ctx context.Context, req *v1.DeleteReceiverRequest) (*v1.DeleteReceiverResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.ReceiverServiceDeleteReceiverProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if err := itemName("name", req.GetName()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	// Read first for the type, port and AE title the entry records.
	stored, err := lookupReceiver(ctx, p, req.GetName())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	facts := access.Facts{Details: receiverDetails(stored, false)}
	if stored.Type == tenant.ReceiverImport {
		// Under the lock an import job's creation takes, so no job is made
		// for the receiver between this check and its removal.
		c.places.Lock()
		defer c.places.Unlock()
		running, err := importJobInProgress(ctx, p, stored.Name)
		if err != nil {
			return nil, c.failWith(d, st, facts, err)
		}
		if running {
			return nil, c.failWith(d, st, facts, errImportJobRunning("remove it"))
		}
	}
	out, err := p.DeleteReceiver(ctx, req.GetName(), changeEntry(d, facts), c.adminGuard(d))
	if fault.KindOf(err) == fault.NotFound {
		err = fault.Wrap(fault.NotFound, err, messageNoReceiver)
	}
	if err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	c.receiversChanged(req.GetTenant())
	// The receiver as it was, stopped: its configuration as stored, and a
	// health that says it no longer runs, whatever ran it.
	gone := Health{State: HealthDown, Reason: DownOther, Detail: detailRemoved, Since: c.now()}
	return &v1.DeleteReceiverResponse{Receiver: receiverMessage(out, gone)}, nil
}

// ReceiverChanges is told, after a change of a tenant's receivers is
// committed (added, changed or removed), so what runs them acts on it at
// once instead of at its next periodic read. Config.Receivers may implement
// it; one that does not is left to its own reading.
type ReceiverChanges interface {
	// ReceiversChanged says the receivers of the tenant named tenantName
	// changed. It must not block: it is called on the request's path.
	ReceiversChanged(tenantName string)
}

// receiversChanged tells the part of the server that runs receivers, when
// it listens, that a tenant's receivers changed.
func (c *core) receiversChanged(tenantName string) {
	if rc, ok := c.receivers.(ReceiverChanges); ok {
		rc.ReceiversChanged(tenantName)
	}
}

// RefusedCaller is the caller a receiver turned away most recently because
// none of its rules lists it (the contract's RefusedCaller): its titles and
// host only, since no association was made.
type RefusedCaller struct {
	// CallingAETitle is the title the caller gave, empty when it was not a
	// valid AE title; Address its host, without its port.
	CallingAETitle, Address string
	// Count is how many times that caller was turned away since it was
	// first; Total how many callers the receiver turned away for not
	// being listed since the server started.
	Count, Total int64
	// Last is when it was last turned away.
	Last time.Time
	// Service is the service it was turned away from, whose list would
	// admit it.
	Service tenant.RefusedService
}

// ReceiverRefusals tells of the callers each receiver turned away for not
// being listed. Config.Receivers may implement it; one that does not
// answers no receiver's refused_lately.
type ReceiverRefusals interface {
	// RefusedLately returns the caller the receiver named of the tenant
	// named turned away most recently for not being listed, and whether
	// it turned any away. It reads memory only: it is called on the
	// request's path.
	RefusedLately(tenantName, receiver string) (RefusedCaller, bool)
}

// refusedLately returns the receiver's refused_lately, nil when it turned
// no caller away or nothing runs receivers that tells.
func (c *core) refusedLately(tenantName, receiver string) *v1.RefusedCaller {
	rr, ok := c.receivers.(ReceiverRefusals)
	if !ok {
		return nil
	}
	r, ok := rr.RefusedLately(tenantName, receiver)
	if !ok {
		return nil
	}
	return &v1.RefusedCaller{CallingAeTitle: r.CallingAETitle, Address: r.Address, Count: r.Count, Total: r.Total, LastTime: timestamp(r.Last),
		Service: string(r.Service)}
}

// detailRemoved is the phrase of a removed receiver's health.
const detailRemoved = "removed"

// choosePort returns the port a receiver added without one is given
// (place.FreePort): the lowest allotted to the tenant that none of its
// receivers holds, allotments never overlapping between tenants, and that
// the server can bind on host now.
func (c *core) choosePort(ctx context.Context, p tenant.Pipeline, st tenant.Store, host string) (int, error) {
	allotted, err := c.values().OnTenant(st).Ports(ctx)
	if err != nil {
		return 0, err
	}
	receivers, err := allReceivers(ctx, p)
	if err != nil {
		return 0, err
	}
	used := make(map[int]bool, len(receivers))
	for _, r := range receivers {
		if r.Type == tenant.ReceiverDIMSE {
			used[r.DIMSE.Port] = true
		}
	}
	probe := place.Probe(place.SystemProbe)
	if c.seams.probe != nil {
		probe = c.seams.probe
	}
	return place.FreePort(allotted, used, host, probe)
}
