// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// OpenPipeline is Open for a store that implements tenant.Pipeline.
type OpenPipeline func(tb testing.TB, tenantID string) tenant.Pipeline

// OpenPipelinePair is OpenPair for stores that implement tenant.Pipeline.
type OpenPipelinePair func(tb testing.TB, tenantID string) (first, second tenant.Pipeline)

// runPipeline runs the contract suite's pipeline groups (tenant.Pipeline)
// against the stores open makes, each test on its own store, in parallel. Run
// runs it.
func runPipeline(t *testing.T, open OpenPipeline) {
	tests := []struct {
		name string
		fn   func(*penv)
	}{
		{"Storages", testStorages},
		{"StorageSetPartial", testStorageSetPartial},
		{"StorageInUse", testStorageInUse},
		{"Receivers", testReceivers},
		{"ReceiverNameHeld", testReceiverNameHeld},
		{"ChangeGuards", testChangeGuards},
		{"IdentifyStorage", testIdentifyStorage},
		{"BindAddressClash", testBindAddressClash},
		{"SharedPort", testSharedPort},
		{"STOWReceivers", testSTOWReceivers},
		{"ReceiverDeidentification", testReceiverDeidentification},
		{"QueryRetrieveConfig", testQueryRetrieveConfig},
		{"CommitmentConfig", testCommitmentConfig},
		{"WorklistConfig", testWorklistConfig},
		{"WorklistSteps", testWorklistSteps},
		{"MPPS", testMPPS},
		{"MPPSStuckDoNotStarve", testMPPSStuckDoNotStarve},
		{"MPPSExpired", testMPPSExpired},
		{"Discards", testDiscards},
		{"DiscardedMPPS", testDiscardedMPPS},
		{"MPPSGrouped", testMPPSGrouped},
		{"Commitments", testCommitments},
		{"CommitmentsEndWithTheirReceiver", testCommitmentsEndWithTheirReceiver},
		{"CommitmentsSupersede", testCommitmentsSupersede},
		{"CommitmentsFailInstances", testCommitmentsFailInstances},
		{"CommitmentBounds", testCommitmentBounds},
		{"QRJobs", testQRJobs},
		{"DeidentifiedRows", testDeidentifiedRows},
		{"MustDeidentifyRows", testMustDeidentifyRows},
		{"ReleasedProfile", testReleasedProfile},
		{"ReleasedUndefaced", testReleasedUndefaced},
		{"EndpointSpelling", testEndpointSpelling},
		{"ConfigPagingWithDeletes", testConfigPagingWithDeletes},
		{"OpenReception", testOpenReception},
		{"OpenReceptionConcurrent", testOpenReceptionConcurrent},
		{"OpenReceptionSameID", testOpenReceptionSameID},
		{"ReceptionSteps", testReceptionSteps},
		{"ReceptionStepRefusals", testReceptionStepRefusals},
		{"StepHook", testStepHook},
		{"ReceptionList", testReceptionList},
		{"ReceptionPagingWithInserts", testReceptionPagingWithInserts},
		{"RetryReception", testRetryReception},
		{"DiscardReception", testDiscardReception},
		{"ReceivedFiles", testReceivedFiles},
		{"ReceivedBatchRepeated", testReceivedBatchRepeated},
		{"ReceivedFilesClosed", testReceivedFilesClosed},
		{"ReceivedBatchOrder", testReceivedBatchOrder},
		{"ReceivedFilesAtEnd", testReceivedFilesAtEnd},
		{"Claims", testClaims},
		{"ClaimsOutliveTheirReception", testClaimsOutliveTheirReception},
		{"CommitSeries", testCommitSeries},
		{"InstanceUIDOncePerTenant", testInstanceUIDOncePerTenant},
		{"ReleaseIntoSameReception", testReleaseIntoSameReception},
		{"DiscardKeepsQuarantined", testDiscardKeepsQuarantined},
		{"DiscardLeavesLivePlaces", testDiscardLeavesLivePlaces},
		{"HoldCountsReceived", testHoldCountsReceived},
		{"CountIdentity", testCountIdentity},
		{"QuarantineHold", testQuarantineHold},
		{"QuarantineDetails", testQuarantineDetails},
		{"QuarantineRelease", testQuarantineRelease},
		{"QuarantineKeepsCallerCertificate", testQuarantineKeepsCallerCertificate},
		{"QuarantineReject", testQuarantineReject},
		{"QuarantineTotals", testQuarantineTotals},
		{"QuarantineReasons", testQuarantineReasons},
		{"QuarantineList", testQuarantineList},
		{"QuarantineDevice", testQuarantineDevice},
		{"WorkClaim", testWorkClaim},
		{"WorkUniqueKey", testWorkUniqueKey},
		{"WorkUniqueKeyFirst", testWorkUniqueKeyFirst},
		{"WorkFencing", testWorkFencing},
		{"WorkRetries", testWorkRetries},
		{"WorkConcurrentClaims", testWorkConcurrentClaims},
		{"WorkChain", testWorkChain},
		{"WorkGivesUpItsReception", testWorkGivesUpItsReception},
		{"ReceptionsWithoutWork", testReceptionsWithoutWork},
		{"CommitSharesPatient", testCommitSharesPatient},
		{"CreatedIsEarliestHeld", testCreatedIsEarliestHeld},
		{"PipelineBounds", testPipelineBounds},
		{"StorageSecret", testStorageSecret},
		{"Secrets", testTenantSecrets},
		{"ReleaseReason", testReleaseReason},
		{"FencedFiles", testFencedFiles},
		{"IncomingNamed", testIncomingNamed},
		{"IncomingTraces", testIncomingTraces},
		{"IncomingTraceOrder", testIncomingTraceOrder},
		{"ReleasedFilesAreOrdered", testReleasedFilesAreOrdered},
		{"ReceivedPlaces", testReceivedPlaces},
		{"ClaimNextWork", testClaimNextWork},
		{"ReclaimWorkOfKinds", testReclaimWorkOfKinds},
		{"SeriesInstances", testSeriesInstances},
		{"NewQuarantineReasons", testNewQuarantineReasons},
		{"PipelineTenantsApart", testPipelineTenantsApart},
		{"CatalogGets", testCatalogGets},
		{"CatalogBatch", testCatalogBatch},
		{"CatalogIDsGiven", testCatalogIDsGiven},
		{"CommitIDs", testCommitIDs},
		{"AcceptGivenLabels", testAcceptGivenLabels},
		{"ReceptionPreparedIDs", testReceptionPreparedIDs},
		{"PreparedStored", testPreparedStored},
		{"PreparedUnique", testPreparedUnique},
		{"PreparedRefusals", testPreparedRefusals},
		{"PreparedLists", testPreparedLists},
		{"PreparedMatched", testPreparedMatched},
		{"PreparedRemoved", testPreparedRemoved},
		{"PreparedBound", testPreparedBound},
		{"PreparedUnderAnothers", testPreparedUnderAnothers},
		{"PreparedBind", testPreparedBind},
		{"PreparedRepeats", testPreparedRepeats},
		{"PreparedGiven", testPreparedGiven},
		{"PreparedGivenToMinted", testPreparedGivenToMinted},
		{"PreparedGivenArchived", testPreparedGivenArchived},
		{"PreparedMintedArriving", testPreparedMintedArriving},
		{"PreparedMintedReleased", testPreparedMintedReleased},
		{"PreparedBoundWhileNamed", testPreparedBoundWhileNamed},
		{"PreparedOfOneMaker", testPreparedOfOneMaker},
		{"PreparedFilled", testPreparedFilled},
		{"PreparedIdentity", testPreparedIdentity},
		{"PreparedIdentityAsReceived", testPreparedIdentityAsReceived},
		{"PreparedArchivedElsewhere", testPreparedArchivedElsewhere},
		{"PreparedExpires", testPreparedExpires},
		{"PreparedLabelsArchived", testPreparedLabelsArchived},
		{"PreparedPatientsCase", testPreparedPatientsCase},
		{"PreparedArriving", testPreparedArriving},
		{"PreparedClock", testPreparedClock},
		{"PreparedRemovalWhileArriving", testPreparedRemovalWhileArriving},
		{"PreparedEndedThenFilled", testPreparedEndedThenFilled},
		{"PreparedChanged", testPreparedChanged},
		{"PreparedChangeRefused", testPreparedChangeRefused},
		{"PreparedChangeMeetsFiles", testPreparedChangeMeetsFiles},
		{"PreparedEvents", testPreparedEvents},
		{"CatalogLists", testCatalogLists},
		{"CatalogListTopics", testCatalogListTopics},
		{"CatalogRefusals", testCatalogRefusals},
		{"CatalogCursors", testCatalogCursors},
		{"CatalogInstances", testCatalogInstances},
		{"CatalogValuesKept", testCatalogValuesKept},
		{"CatalogValuesFilled", testCatalogValuesFilled},
		{"VisitNumbers", testVisitNumbers},
		{"RunNumbers", testRunNumbers},
		{"VisitNumbersAtOnce", testVisitNumbersAtOnce},
		{"RunOfASeriesHeld", testRunOfASeriesHeld},
		{"ReservationsEndWithTheReception", testReservationsEndWithTheReception},
		{"CatalogTotals", testCatalogTotals},
		{"CatalogChangedSince", testCatalogChangedSince},
		{"CatalogLargest", testCatalogLargest},
		{"InstanceCRC32", testInstanceCRC32},
		{"ArchivedUIDs", testArchivedUIDs},
		{"StorageSeriesCount", testStorageSeriesCount},
		{"CatalogOriginals", testCatalogOriginals},
		{"CatalogOriginalsOmitted", testCatalogOriginalsOmitted},
		{"CatalogWithoutDefacing", testCatalogWithoutDefacing},
		{"SearchMatchesRouting", testSearchMatchesRouting},
		{"SearchWritten", testSearchWritten},
		{"SearchFields", testSearchFields},
		{"SearchRefusals", testSearchRefusals},
		{"SearchCountsAndFacets", testSearchCountsAndFacets},
		{"SearchHidesOriginals", testSearchHidesOriginals},
		{"SearchPatientFloor", testSearchPatientFloor},
		{"SearchHidesWhatASubjectTotals", testSearchHidesWhatASubjectTotals},
		{"SearchPagesHoldWhileArchiving", testSearchPagesHoldWhileArchiving},
		{"SearchStudyScope", testSearchStudyScope},
		{"SearchMixedStudies", testSearchMixedStudies},
		{"SearchNewestFirst", testSearchNewestFirst},
		{"SearchTextWithNUL", testSearchTextWithNUL},
		{"SearchValuesInOrder", testSearchValuesInOrder},
		{"SearchFractionsAndPatterns", testSearchFractionsAndPatterns},
		{"SearchFacetNoValue", testSearchFacetNoValue},
		{"SearchSortedWalks", testSearchSortedWalks},
		{"SearchSortedLongValues", testSearchSortedLongValues},
		{"SearchSortedByCreated", testSearchSortedByCreated},
		{"SavedSearches", testSavedSearches},
		{"SavedSearchesAtOnce", testSavedSearchesAtOnce},
		{"SearchSortedWhileArchiving", testSearchSortedWhileArchiving},
		{"SearchSortBound", testSearchSortBound},
		{"SearchSortRefusals", testSearchSortRefusals},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := open(t, SuiteTenant)
			tt.fn(&penv{env: &env{T: t, s: p, ctx: context.Background()}, p: p, open: open})
		})
	}
}

// runPipelineShared runs the pipeline's tests that need two instances of
// the store on one database.
func runPipelineShared(t *testing.T, open OpenPipelinePair) {
	tests := []struct {
		name string
		fn   func(e *penv, other tenant.Pipeline)
	}{
		{"ClaimsAcrossInstances", testClaimsShared},
		{"OpenAcrossInstances", testOpenShared},
		{"BatchRepeatedAcrossInstances", testBatchShared},
		{"InstanceClaimsAcrossInstances", testInstanceClaimsShared},
		{"PreparedAtOnce", testPreparedAtOnce},
		{"PreparedGivenAtOnce", testPreparedGivenAtOnce},
		{"PreparedMeetsCommit", testPreparedMeetsCommit},
		{"PreparedChangeAtOnce", testPreparedChangeAtOnce},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			first, second := open(t, SuiteTenant)
			tt.fn(&penv{env: &env{T: t, s: first, ctx: context.Background()}, p: first}, second)
		})
	}
}

// penv is a pipeline test's store and its helpers; it has env's too.
type penv struct {
	*env
	p    tenant.Pipeline
	open OpenPipeline
	// row is the search row the next commits of the catalog fixtures give
	// their series; the zero row gives none.
	row search.Row
	// judged is the record of defacing the next commits of the catalog
	// fixtures give their series; nil gives none.
	judged *tenant.SeriesDefacing
}

// at returns T0 plus seconds.
func at(seconds int) time.Time { return T0.Add(time.Duration(seconds) * time.Second) }

// uidOf returns a valid UID unique to n and kind (1 for studies, 2 for
// series, 3 for instances), under the 2.25 root of UUID-derived UIDs
// (PS3.5 B.2), so no real UID can match it.
func uidOf(kind, n int) string { return fmt.Sprintf("2.25.%d.%d", kind, n+1) }

// sum returns a checksum made from n, never zero.
func sum(n int) tenant.SHA256 {
	var s tenant.SHA256
	for i := range s {
		s[i] = byte((n + i + 1) & 0xff)
	}
	s[0] = byte((n>>8)&0x7f) | 0x80
	return s
}

// wantIs fails unless err holds target in its chain and has the kind.
func (e *penv) wantIs(what string, err error, target error, kind fault.Kind) {
	e.Helper()
	if !errors.Is(err, target) || fault.KindOf(err) != kind {
		e.Errorf("%s: %v (kind %v), want %v of kind %v", what, err, fault.KindOf(err), target, kind)
	}
}

// wantPrecondition fails unless err is a precondition failure: its kind is
// fault.Precondition, which is what a caller answers by, whatever sentinel
// names the case.
func (e *penv) wantPrecondition(what string, err error) {
	e.Helper()
	e.wantKind(what, err, fault.Precondition)
}

// dirStorage returns a directory storage named name under root "fast", of
// the online tier, as a store answers it.
func dirStorage(name, path string) tenant.Storage {
	return tenant.Storage{Name: name, Type: tenant.StorageDirectory, Directory: tenant.DirectoryStorage{Root: "fast", Path: path},
		Tier: tenant.TierOnline}
}

// s3Storage returns an S3 storage with a sealed secret, of the online tier.
func s3Storage(name, prefix string) tenant.Storage {
	return tenant.Storage{Name: name, Type: tenant.StorageS3, Tier: tenant.TierOnline, S3: tenant.S3Storage{
		Endpoint: "https://s3.example.org", Region: "us-east-1", Bucket: "lab-archive", Prefix: prefix,
		PathStyle: true, AccessKeyID: "AKIDEXAMPLE", SealedSecret: []byte("sealed-secret-bytes"),
	}}
}

// receiverOf returns a DIMSE receiver with the contract's defaults.
func receiverOf(name, storage string, port int) tenant.Receiver {
	return tenant.Receiver{
		Name: name, Type: tenant.ReceiverDIMSE, Storage: storage,
		DIMSE:       tenant.DIMSEReceiver{Port: port, AETitle: "ARCHIVE"},
		QuietPeriod: tenant.DefaultQuietPeriod, MaxOpenTime: tenant.DefaultMaxOpenTime, MaxFileBytes: tenant.DefaultMaxFileBytes,
	}
}

// createStorage adds a directory storage, failing the test on an error.
func (e *penv) createStorage(name string) tenant.Storage {
	e.Helper()
	s, err := e.p.CreateStorage(e.ctx, dirStorage(name, name), T0, e.audit(), nil)
	e.ok("CreateStorage", err)
	return s
}

// createReceiver adds a receiver on a storage it adds first when missing.
func (e *penv) createReceiver(name, storage string, port int) tenant.Receiver {
	e.Helper()
	if _, err := e.p.Storage(e.ctx, storage); fault.KindOf(err) == fault.NotFound {
		e.createStorage(storage)
	}
	r, err := e.p.CreateReceiver(e.ctx, receiverOf(name, storage, port), T0, e.audit(), nil)
	e.ok("CreateReceiver", err)
	return r
}

// openReception opens a reception of study n at the receiver.
func (e *penv) openReception(receiver string, studyUID int, when time.Time) tenant.Reception {
	e.Helper()
	r, _, err := e.p.OpenReception(e.ctx, receiver, uidOf(1, studyUID), e.id("rc"), when)
	e.ok("OpenReception", err)
	return r
}

// file returns received file n of study for the reception.
func file(r tenant.Reception, studyUID, n int) tenant.ReceivedFile {
	return tenant.ReceivedFile{
		ReceptionID: r.ID, SOPInstanceUID: uidOf(3, n), SeriesUID: uidOf(2, studyUID), StudyUID: r.StudyUID,
		SOPClassUID: "1.2.840.10008.5.1.4.1.1.4", TransferSyntaxUID: "1.2.840.10008.1.2.1",
		Size: int64(1000 + n), SHA256: sum(n), Incoming: fmt.Sprintf("%s/f%06d.dcm", r.ID, n),
		Caller:      tenant.Caller{CallingAETitle: "SCANNER1", CalledAETitle: "ARCHIVE", Address: "192.0.2.7:51234"},
		Association: "assoc1",
	}
}

// path is the main line of a reception's steps after receiving: each event
// and the state it leads to.
var path = []struct {
	event reception.Event
	to    reception.State
}{
	{reception.Quiet, reception.Complete}, {reception.Identify, reception.Identified},
	{reception.Archive, reception.Archived}, {reception.Verify, reception.Verified}, {reception.Finish, reception.Done},
}

// stepTo moves a reception along the main line until it is in state to,
// identifying it with storage.
func (e *penv) stepTo(r tenant.Reception, to reception.State, storage string) tenant.Reception {
	e.Helper()
	from := reception.Receiving
	for _, s := range path {
		if r.State == to {
			return r
		}
		if r.State != from {
			from = s.to
			continue
		}
		from = s.to
		step := tenant.ReceptionStep{ID: r.ID, From: r.State, Event: s.event, At: r.LastFile.Add(time.Minute)}
		if s.event == reception.Identify {
			step.PatientLabel, step.StudyLabel, step.Storage = "pat-01", "stu-"+r.ID, storage
		}
		var err error
		r, err = e.p.StepReception(e.ctx, step, nil)
		e.ok("StepReception "+string(s.event), err)
	}
	if r.State != to {
		e.Fatalf("the reception is %s, want %s", r.State, to)
	}
	return r
}

// failReception moves a reception from its state to failed.
func (e *penv) failReception(r tenant.Reception) tenant.Reception {
	e.Helper()
	r, err := e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Fail,
		At: r.LastFile.Add(time.Hour), Failure: "storage unreachable"}, nil)
	e.ok("StepReception fail", err)
	return r
}

// labelsOf returns the labels the suite gives a reception's study and a
// series: the catalog's when it has them, and otherwise ones made from the
// UIDs, as a naming rule of UIDs would.
func (e *penv) labelsOf(studyUID, seriesUID string) label.Path {
	e.Helper()
	l, err := e.p.CatalogLabels(e.ctx, studyUID, []string{seriesUID})
	e.ok("CatalogLabels", err)
	p := label.Path{Patient: "pat-01", Study: "stu-" + studyUID, Series: "ser-" + seriesUID}
	if l.Study != nil {
		p.Patient, p.Study = l.Study.PatientLabel, l.Study.StudyLabel
	}
	if v, ok := l.Series[seriesUID]; ok {
		p.Series = v
	}
	return p
}

// commit claims files of an identified reception (all of one series) and
// commits those it claimed into their series, as the archive step does once
// they are on the storage; it returns the claim's answers.
func (e *penv) commit(r tenant.Reception, files ...tenant.ReceivedFile) []tenant.Duplicate {
	e.Helper()
	claims := make([]tenant.InstanceClaim, len(files))
	for i, f := range files {
		claims[i] = tenant.InstanceClaim{SOPInstanceUID: f.SOPInstanceUID, StudyUID: f.StudyUID, SeriesUID: f.SeriesUID, SHA256: f.SHA256}
	}
	answers, err := e.p.ClaimInstances(e.ctx, r.ID, claims, r.StepTime, nil)
	e.ok("ClaimInstances", err)
	e.confirm(r, files, answers)
	return answers
}

// confirm commits into their series the files whose claim answered claimed
// now or before, grouped by series, in one commit per series.
func (e *penv) confirm(r tenant.Reception, files []tenant.ReceivedFile, answers []tenant.Duplicate) {
	e.Helper()
	bySeries := map[string][]tenant.ReceivedFile{}
	var order []string
	for i, f := range files {
		if k := answers[i].Kind; k != tenant.ClaimedNow && k != tenant.ClaimedBefore {
			continue
		}
		if _, ok := bySeries[f.SeriesUID]; !ok {
			order = append(order, f.SeriesUID)
		}
		bySeries[f.SeriesUID] = append(bySeries[f.SeriesUID], f)
	}
	for _, seriesUID := range order {
		p := e.labelsOf(r.StudyUID, seriesUID)
		storage := r.Storage
		if l, err := e.p.CatalogLabels(e.ctx, r.StudyUID, nil); err == nil && l.Study != nil {
			storage = l.Study.Storage
		}
		c := tenant.SeriesCommit{ReceptionID: r.ID, StudyUID: r.StudyUID, SeriesUID: seriesUID, PatientLabel: p.Patient,
			StudyLabel: p.Study, SeriesLabel: p.Series, Storage: storage, ManifestSHA256: sum(len(seriesUID)), At: r.StepTime}
		for _, f := range bySeries[seriesUID] {
			key, err := layout.InstanceKey(p, f.SOPInstanceUID)
			e.ok("InstanceKey", err)
			c.Instances = append(c.Instances, tenant.ConfirmedInstance{SOPInstanceUID: f.SOPInstanceUID, Key: key,
				Length: f.Size, Size: f.Size, ArchivedSHA256: f.SHA256})
		}
		_, err := e.p.CommitSeries(e.ctx, c)
		e.ok("CommitSeries", err)
	}
}

// allPages calls list until it returns no cursor, and returns every item.
func allPages[T any](e *penv, limit int, list func(master.Page) ([]T, string, error)) []T {
	e.Helper()
	var out []T
	page := master.Page{Limit: limit}
	for range 100000 {
		items, next, err := list(page)
		e.ok("list", err)
		out = append(out, items...)
		if next == "" {
			return out
		}
		page.Cursor = next
	}
	e.Fatal("a list did not end")
	return nil
}
