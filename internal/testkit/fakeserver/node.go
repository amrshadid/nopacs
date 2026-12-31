// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"context"
	"sort"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// nodes is what the fake keeps for NodeService: the nodes made, by tenant
// and name, the credential each was given, the matches a query streams and
// the reports of the retrieves made. Only the flows are exercised, not the
// server's rules, which the API's own tests hold.
type nodes struct {
	made    map[string]*v1.Node
	secrets map[string]string
	matches []*v1.QueryMatch
	reports map[string]*v1.RetrieveReport
	// sendReports are the replaced instances a send job's report lists.
	sendReports map[string][]*v1.SentRevision
	// warnings are what CreateNode and UpdateNode answer, and echoes what
	// EchoNode answers for a node, by tenant and name; a node with no echo
	// set answered.
	warnings []string
	echoes   map[string]*v1.EchoNodeResponse
	// tests are the results a validate-only add or change answers for a node,
	// by tenant and name; a node with none set passes every step.
	tests map[string][]*v1.NodeTestResult
	// refusal, when set, makes every add or change of a node or a sender
	// answer a precondition failure with these words, as the server refuses a
	// destination the installation's list does not allow.
	refusal string
	// waitReason and waitUntil are what the job Retrieve answers waits for;
	// empty, it waits for nothing.
	waitReason string
	waitUntil  time.Time
	// batches and gate make Query stream its matches a batch at a time, the
	// stream waiting on gate between batches, so a test sees the first rows
	// while the node is still answering.
	batches [][]*v1.QueryMatch
	gate    <-chan struct{}
}

// nodeHandler is the fake's NodeService.
type nodeHandler struct {
	nopacsv1connect.UnimplementedNodeServiceHandler
	s *Server
}

var _ nopacsv1connect.NodeServiceHandler = nodeHandler{}

// registerNodes adds the fake's NodeService.
func (s *Server) registerNodes(srv *connect.Server) {
	nopacsv1connect.RegisterNodeServiceHandler(srv, nodeHandler{s: s})
}

// ensure makes the node tables.
func (n *nodes) ensure() {
	if n.made == nil {
		n.made, n.secrets, n.reports = map[string]*v1.Node{}, map[string]string{}, map[string]*v1.RetrieveReport{}
		n.sendReports = map[string][]*v1.SentRevision{}
	}
}

// AddNode puts a node in a tenant as it is given, its credential_set kept.
func (s *Server) AddNode(tenant string, n *v1.Node) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nds.ensure()
	s.nds.made[key(tenant, n.GetName())] = proto.Clone(n).(*v1.Node)
}

// SetNodeWarnings makes CreateNode and UpdateNode answer these warnings.
func (s *Server) SetNodeWarnings(warnings []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nds.warnings = warnings
}

// SetNodeEcho makes EchoNode answer res for the node of a tenant.
func (s *Server) SetNodeEcho(tenant, name string, res *v1.EchoNodeResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nds.ensure()
	if s.nds.echoes == nil {
		s.nds.echoes = map[string]*v1.EchoNodeResponse{}
	}
	s.nds.echoes[key(tenant, name)] = res
}

// SetNodeTest makes a validate-only add or change of the node of a tenant
// answer these results, before the node exists as well as after.
func (s *Server) SetNodeTest(tenant, name string, results []*v1.NodeTestResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nds.ensure()
	if s.nds.tests == nil {
		s.nds.tests = map[string][]*v1.NodeTestResult{}
	}
	s.nds.tests[key(tenant, name)] = results
}

// SetDestinationRefusal makes every add or change of a node or a sender be
// refused with these words, as a destination the installation does not allow.
func (s *Server) SetDestinationRefusal(words string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nds.refusal = words
}

// SetQueryBatches makes Query stream each batch as a message of its own, and
// wait for a receive on gate (or the end of the call) between them.
func (s *Server) SetQueryBatches(batches [][]*v1.QueryMatch, gate <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nds.batches, s.nds.gate = batches, gate
}

// nodeTestOf is the try a validate-only call answers: the results set for the
// node, else a pass of the echo and, for a DICOM peer, of the find.
func (s *Server) nodeTestOf(tenantName string, n *v1.Node) *v1.NodeTest {
	results := s.nds.tests[key(tenantName, n.GetName())]
	if results == nil {
		took := durationpb.New(7 * time.Millisecond)
		pass := func(st v1.NodeTestStep) *v1.NodeTestResult {
			return &v1.NodeTestResult{Step: st, Outcome: v1.NodeTestOutcome_NODE_TEST_OUTCOME_PASSED, Elapsed: took}
		}
		results = []*v1.NodeTestResult{pass(v1.NodeTestStep_NODE_TEST_STEP_ECHO)}
		if n.GetDimse() != nil {
			results = append(results, pass(v1.NodeTestStep_NODE_TEST_STEP_FIND))
		}
	}
	passed := true
	for _, r := range results {
		passed = passed && r.GetOutcome() != v1.NodeTestOutcome_NODE_TEST_OUTCOME_FAILED
	}
	return &v1.NodeTest{Passed: passed, Results: results}
}

// answerNode is a node as an answer carries it: its credential out, whether
// one is held said apart, and the etag of its last change.
func answerNode(n *v1.Node) *v1.Node {
	out := storedNode(n)
	out.Etag = etagOf(out.GetUpdateTime())
	return out
}

// SetQueryMatches makes every Query stream these matches.
func (s *Server) SetQueryMatches(matches []*v1.QueryMatch) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nds.matches = matches
}

// SetRetrieveWait makes Retrieve answer a job its node holds: why, and until
// when.
func (s *Server) SetRetrieveWait(reason string, until time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nds.waitReason, s.nds.waitUntil = reason, until
}

// SetRetrieveReport makes GetJobReport answer report for the retrieve job of
// that id.
func (s *Server) SetRetrieveReport(tenant, job string, report *v1.RetrieveReport) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nds.ensure()
	s.nds.reports[key(tenant, job)] = report
}

// SetSendReport makes GetJobReport answer these replaced instances for the
// send job of that id.
func (s *Server) SetSendReport(tenant, job string, revisions []*v1.SentRevision) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nds.ensure()
	s.nds.sendReports[key(tenant, job)] = revisions
}

// NodeCredential returns the credential a node was made or changed with,
// so a test can show it reached the server and nowhere else.
func (s *Server) NodeCredential(tenant, name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nds.ensure()
	return s.nds.secrets[key(tenant, name)]
}

// stored returns a node as the server answers it: its credential out, and
// whether one is held.
func storedNode(n *v1.Node) *v1.Node {
	out := proto.Clone(n).(*v1.Node)
	if w := out.GetDicomweb(); w != nil {
		w.CredentialSet = w.GetCredentialSet() || w.GetCredential() != ""
		w.Credential = ""
	}
	return out
}

// CreateNode adds a node, refusing a name taken.
func (h nodeHandler) CreateNode(_ context.Context, req *v1.CreateNodeRequest) (*v1.CreateNodeResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if err := s.refuseMasked(messageMaskedDestination); err != nil {
		return nil, err
	}
	n := req.GetNode()
	if err := itemOK("node.name", n.GetName()); err != nil {
		return nil, err
	}
	s.nds.ensure()
	if s.nds.refusal != "" {
		return nil, fault.New(fault.Precondition, s.nds.refusal)
	}
	k := key(req.GetTenant(), n.GetName())
	if _, taken := s.nds.made[k]; taken {
		return nil, fault.New(fault.Conflict, "the tenant has a node named "+n.GetName())
	}
	if req.GetValidateOnly() {
		// Tried and not saved: the node as it would be stored, without times.
		return &v1.CreateNodeResponse{Node: storedNode(n), Warnings: s.nds.warnings, Test: s.nodeTestOf(req.GetTenant(), n)}, nil
	}
	if w := n.GetDicomweb(); w != nil {
		s.nds.secrets[k] = w.GetCredential()
	}
	stored := storedNode(n)
	stored.CreateTime, stored.UpdateTime = timestamppb.New(s.now()), timestamppb.New(s.now())
	s.nds.made[k] = stored
	return &v1.CreateNodeResponse{Node: answerNode(stored), Warnings: s.nds.warnings}, nil
}

// GetNode answers one node.
func (h nodeHandler) GetNode(_ context.Context, req *v1.GetNodeRequest) (*v1.GetNodeResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	s.nds.ensure()
	n, ok := s.nds.made[key(req.GetTenant(), req.GetName())]
	if !ok {
		return nil, fault.New(fault.NotFound, "the tenant has no node with this name")
	}
	return &v1.GetNodeResponse{Node: answerNode(n)}, nil
}

// ListNodes answers the tenant's nodes in order of name.
func (h nodeHandler) ListNodes(_ context.Context, req *v1.ListNodesRequest) (*v1.ListNodesResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	s.nds.ensure()
	keys := forTenant(s.nds.made, req.GetTenant())
	sort.Strings(keys)
	page, next, err := pageOfKeys(keys, req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, err
	}
	out := &v1.ListNodesResponse{NextPageToken: next}
	for _, k := range page {
		out.Nodes = append(out.Nodes, answerNode(s.nds.made[k]))
	}
	return out, nil
}

// UpdateNode replaces the node's fields the request sets whole: the fake
// keeps the request's node, its name and times kept.
func (h nodeHandler) UpdateNode(_ context.Context, req *v1.UpdateNodeRequest) (*v1.UpdateNodeResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if err := s.refuseMasked(messageMaskedDestination); err != nil {
		return nil, err
	}
	s.nds.ensure()
	k := key(req.GetTenant(), req.GetNode().GetName())
	old, ok := s.nds.made[k]
	if !ok {
		return nil, fault.New(fault.NotFound, "the tenant has no node with this name")
	}
	if len(req.GetUpdateMask().GetPaths()) == 0 {
		return nil, fault.New(fault.Invalid, "update_mask: names at least one field")
	}
	if s.nds.refusal != "" {
		return nil, fault.New(fault.Precondition, s.nds.refusal)
	}
	if e := req.GetEtag(); e != "" && e != etagOf(old.GetUpdateTime()) {
		return nil, tenant.StaleETag("node")
	}
	n := proto.Clone(old).(*v1.Node)
	for _, p := range req.GetUpdateMask().GetPaths() {
		switch p {
		case "receiver":
			n.Receiver = req.GetNode().GetReceiver()
		case "allow_identified":
			n.AllowIdentified = req.GetNode().GetAllowIdentified()
		case "max_associations":
			n.MaxAssociations = req.GetNode().GetMaxAssociations()
		case "connect_timeout":
			n.ConnectTimeout = req.GetNode().GetConnectTimeout()
		case "response_timeout":
			n.ResponseTimeout = req.GetNode().GetResponseTimeout()
		case "pull_windows":
			n.PullWindows = req.GetNode().GetPullWindows()
		case "pull_time_zone":
			n.PullTimeZone = req.GetNode().GetPullTimeZone()
		case "max_bytes_per_second":
			n.MaxBytesPerSecond = req.GetNode().GetMaxBytesPerSecond()
		case "max_studies_per_hour":
			n.MaxStudiesPerHour = req.GetNode().GetMaxStudiesPerHour()
		case "dimse.host":
			n.GetDimse().Host = req.GetNode().GetDimse().GetHost()
		case "dimse.port":
			n.GetDimse().Port = req.GetNode().GetDimse().GetPort()
		case "dimse.called_ae_title":
			n.GetDimse().CalledAeTitle = req.GetNode().GetDimse().GetCalledAeTitle()
		case "dimse.calling_ae_title":
			n.GetDimse().CallingAeTitle = req.GetNode().GetDimse().GetCallingAeTitle()
		case "dimse.model":
			n.GetDimse().Model = req.GetNode().GetDimse().GetModel()
		case "dimse.method":
			n.GetDimse().Method = req.GetNode().GetDimse().GetMethod()
		case "dimse.store_ae_title":
			n.GetDimse().StoreAeTitle = req.GetNode().GetDimse().GetStoreAeTitle()
		case "dimse.tls":
			n.GetDimse().Tls = req.GetNode().GetDimse().GetTls()
		case "dicomweb.url":
			n.GetDicomweb().Url = req.GetNode().GetDicomweb().GetUrl()
		case "dicomweb.authentication":
			n.GetDicomweb().Authentication = req.GetNode().GetDicomweb().GetAuthentication()
		case "dicomweb.username":
			n.GetDicomweb().Username = req.GetNode().GetDicomweb().GetUsername()
		case "dicomweb.header_name":
			n.GetDicomweb().HeaderName = req.GetNode().GetDicomweb().GetHeaderName()
		case "dicomweb.tls":
			n.GetDicomweb().Tls = req.GetNode().GetDicomweb().GetTls()
		case "dicomweb.credential":
			s.nds.secrets[k] = req.GetNode().GetDicomweb().GetCredential()
			n.GetDicomweb().CredentialSet = req.GetNode().GetDicomweb().GetCredential() != ""
		}
	}
	if req.GetValidateOnly() {
		// Tried as the change would leave it, and not saved.
		out := answerNode(n)
		out.Etag = ""
		return &v1.UpdateNodeResponse{Node: out, Warnings: s.nds.warnings, Test: s.nodeTestOf(req.GetTenant(), n)}, nil
	}
	n.UpdateTime = timestamppb.New(s.now())
	s.nds.made[k] = n
	return &v1.UpdateNodeResponse{Node: answerNode(n), Warnings: s.nds.warnings}, nil
}

// DeleteNode removes a node.
func (h nodeHandler) DeleteNode(_ context.Context, req *v1.DeleteNodeRequest) (*v1.DeleteNodeResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if err := s.refuseMasked(messageMaskedDestination); err != nil {
		return nil, err
	}
	s.nds.ensure()
	k := key(req.GetTenant(), req.GetName())
	n, ok := s.nds.made[k]
	if !ok {
		return nil, fault.New(fault.NotFound, "the tenant has no node with this name")
	}
	delete(s.nds.made, k)
	delete(s.nds.secrets, k)
	return &v1.DeleteNodeResponse{Node: n}, nil
}

// EchoNode answers that every node answered.
func (h nodeHandler) EchoNode(_ context.Context, req *v1.EchoNodeRequest) (*v1.EchoNodeResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	s.nds.ensure()
	if _, ok := s.nds.made[key(req.GetTenant(), req.GetName())]; !ok {
		return nil, fault.New(fault.NotFound, "the tenant has no node with this name")
	}
	if res, ok := s.nds.echoes[key(req.GetTenant(), req.GetName())]; ok {
		return res, nil
	}
	return &v1.EchoNodeResponse{Answered: true, Elapsed: durationpb.New(12 * time.Millisecond)}, nil
}

// Query streams the matches SetQueryMatches set, refusing a masked key as
// the server does.
func (h nodeHandler) Query(ctx context.Context, req *v1.QueryRequest, stream nopacsv1connect.NodeServiceQueryServerStream) error {
	s := h.s
	err := s.begin(req.GetTenant())
	if err == nil {
		err = s.refuseMasked(messageMaskedOriginals)
	}
	s.nds.ensure()
	_, ok := s.nds.made[key(req.GetTenant(), req.GetNode())]
	matches, batches, gate := s.nds.matches, s.nds.batches, s.nds.gate
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if !ok {
		return fault.New(fault.NotFound, "the tenant has no node with this name")
	}
	if len(batches) > 0 {
		var total int64
		for _, b := range batches {
			total += int64(len(b))
		}
		for i, b := range batches {
			last := i == len(batches)-1
			if err := stream.Send(&v1.QueryResponse{Matches: b, Last: last, Total: total}); err != nil {
				return err
			}
			if !last && gate != nil {
				select {
				case <-gate:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		}
		return nil
	}
	return stream.Send(&v1.QueryResponse{Matches: matches, Last: true, Total: int64(len(matches))})
}

// Retrieve makes a queued job of kind retrieve over the studies named.
func (h nodeHandler) Retrieve(_ context.Context, req *v1.RetrieveRequest) (*v1.RetrieveResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if err := s.refuseMasked(messageMaskedOriginals); err != nil {
		return nil, err
	}
	s.nds.ensure()
	n, ok := s.nds.made[key(req.GetTenant(), req.GetNode())]
	if !ok {
		return nil, fault.New(fault.NotFound, "the tenant has no node with this name")
	}
	studyUIDs := int64(len(req.GetStudyInstanceUids()))
	if studyUIDs == 0 {
		studyUIDs = int64(len(s.nds.matches))
	}
	j := &v1.Job{Id: s.newJobID(req.GetTenant()), State: v1.JobState_JOB_STATE_QUEUED, Counts: &v1.JobCounts{Series: studyUIDs},
		CreateTime: timestamppb.New(s.now()), StateTime: timestamppb.New(s.now()),
		Kind: &v1.Job_Retrieve{Retrieve: &v1.RetrieveJob{Node: n.GetName(), Receiver: n.GetReceiver(), Studies: studyUIDs,
			VerifyInstances: req.GetVerifyInstances(), Reason: req.GetReason()}}}
	if s.nds.waitReason != "" {
		j.Reason, j.GetRetrieve().WaitsUntil = s.nds.waitReason, timestamppb.New(s.nds.waitUntil)
	}
	s.arch.jobs[key(req.GetTenant(), j.GetId())] = j
	return &v1.RetrieveResponse{Job: j, Studies: studyUIDs, Labeled: int64(len(req.GetLabels()))}, nil
}

// GetJobReport answers the report SetRetrieveReport set for a retrieve job,
// and a precondition failure for a job of another kind.
func (h jobHandler) GetJobReport(_ context.Context, req *v1.GetJobReportRequest) (*v1.GetJobReportResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	j, ok := s.arch.jobs[key(req.GetTenant(), req.GetId())]
	if !ok {
		return nil, fault.New(fault.NotFound, "the tenant has no job with this id")
	}
	if j.GetSend() != nil {
		return &v1.GetJobReportResponse{Job: j, Report: &v1.GetJobReportResponse_Send{Send: &v1.SendReport{Revisions: s.nds.sendReports[key(req.GetTenant(), req.GetId())]}}}, nil
	}
	if j.GetRetrieve() == nil {
		return nil, fault.New(fault.Precondition, "the job keeps no report")
	}
	s.nds.ensure()
	rep := s.nds.reports[key(req.GetTenant(), req.GetId())]
	if rep == nil {
		rep = &v1.RetrieveReport{}
	}
	return &v1.GetJobReportResponse{Job: j, Report: &v1.GetJobReportResponse_Retrieve{Retrieve: rep}}, nil
}
