// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/sr"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// joinStore is the tenant's database as a receiver that joins results
// reads it, with two faults a test turns on: a look-up of archived UIDs that
// fails, and a study that keeps no sealed identity. Every other read is the
// database's own.
type joinStore struct {
	tenant.Pipeline
	ids                      tenant.StudyIdentities
	failLookup, hideIdentity atomic.Bool
}

// ArchivedUIDs fails while failLookup is set.
func (s *joinStore) ArchivedUIDs(ctx context.Context, uids []string) ([]tenant.ArchivedUID, error) {
	if s.failLookup.Load() {
		return nil, errors.New("the database is down")
	}
	return s.Pipeline.ArchivedUIDs(ctx, uids)
}

// StudyIdentity answers none while hideIdentity is set.
func (s *joinStore) StudyIdentity(ctx context.Context, studyUID string, kind tenant.StudyIdentityKind) ([]byte, bool, error) {
	if s.hideIdentity.Load() {
		return nil, false, nil
	}
	return s.ids.StudyIdentity(ctx, studyUID, kind)
}

// KeepStudyIdentity is the database's own.
func (s *joinStore) KeepStudyIdentity(ctx context.Context, studyUID string, kind tenant.StudyIdentityKind, sealed []byte, at time.Time) ([]byte, error) {
	return s.ids.KeepStudyIdentity(ctx, studyUID, kind, sealed, at)
}

// joinEnv returns an env of joinOptions over a joinStore.
func joinEnv(t *testing.T) (*env, *joinStore) {
	t.Helper()
	var js *joinStore
	opts := joinOptions()
	opts.db = func(p tenant.Pipeline) tenant.Pipeline {
		ids, ok := p.(tenant.StudyIdentities)
		if !ok {
			t.Fatal("the tenant store keeps no study identities")
		}
		js = &joinStore{Pipeline: p, ids: ids}
		return js
	}
	return newEnv(t, opts), js
}

// TestJoinLookupThatFailsIsATemporaryFailure guards the answer to a result
// whose archived study could not be looked up at landing: the sender is
// told Refused, a temporary failure it sends again (A700H, a STOW-RS 503),
// never Received of a file whose join was not judged; nothing of it is held
// or kept, and once the database answers again the same file joins.
func TestJoinLookupThatFailsIsATemporaryFailure(t *testing.T) {
	e, js := joinEnv(t)
	src := archiveSource(t, e)
	e.setJoin(true, tenant.JoinUnknownRefuse)
	js.failLookup.Store(true)
	out := e.sendBytes(resultOf(t, src, nil), Refused)
	if out.Reason != ReasonUnavailable {
		t.Errorf("the sender is told %q, want %q", out.Reason, ReasonUnavailable)
	}
	if n := e.incomingFiles(); n != 0 {
		t.Errorf("%d files are kept in the incoming area, want none", n)
	}
	for _, q := range e.held() {
		t.Errorf("a file is held: %s %v", q.Reason, q.Details)
	}
	js.failLookup.Store(false)
	e.sendBytes(resultOf(t, src, nil), Received)
	e.settle(2)
	if got, ok := e.archivedFiles()[remapped(resultInstance)]; !ok || dsUID(got.ds, dsStudyUID) != src.study {
		t.Error("the result sent again did not join its study")
	}
}

// TestJoinRefusesAtLandingAStudyWithNoIdentity guards no_identity decided
// at landing: a result naming an archived study that keeps no sealed
// patient identity is answered Failed now (A900H), held with that cause,
// rather than told Received and held after.
func TestJoinRefusesAtLandingAStudyWithNoIdentity(t *testing.T) {
	e, js := joinEnv(t)
	src := archiveSource(t, e)
	e.setJoin(true, tenant.JoinUnknownRefuse)
	js.hideIdentity.Store(true)
	out := e.sendBytes(resultOf(t, src, nil), Failed)
	if out.Reason != ReasonJoinRefused {
		t.Errorf("the sender is told %q, want %q", out.Reason, ReasonJoinRefused)
	}
	if got := heldJoin(t, e); got != tenant.JoinRefusedNoIdentity {
		t.Errorf("held with cause %q, want %q", got, tenant.JoinRefusedNoIdentity)
	}
}

// TestJoinAnswersAnInstanceAsReceivedAsUnknown guards what a result tells
// its sender of the archive: one whose own SOP Instance UID is an instance
// the tenant holds as received is answered and filed exactly as one whose
// UID the tenant does not hold, its instance remapped, so no sender can
// learn from the answer which UIDs the archive holds as sent.
func TestJoinAnswersAnInstanceAsReceivedAsUnknown(t *testing.T) {
	e := newEnv(t, joinOptions())
	src := archiveSource(t, e)
	e.addRawReceiver()
	raw := corpus(t, rawStudyFile)
	if out := e.p.Accept(e.ctx, Arrival{Receiver: "raw", Body: bytesReader(raw)}); out.Status != Received {
		t.Fatalf("the file as received: %v", out.Status)
	}
	e.settle(2)
	_, _, rawInstance := fileUIDs(t, raw)
	e.setJoin(true, tenant.JoinUnknownRefuse)
	e.sendBytes(resultOf(t, src, func(ds *dataset.Dataset) { _ = ds.SetTextValue(tagSOPInstanceUID, dataelem.UI, rawInstance) }), Received)
	e.settle(3)
	got, ok := e.archivedFiles()[remapped(rawInstance)]
	if !ok || dsUID(got.ds, dsStudyUID) != src.study {
		t.Error("the result naming an instance archived as received did not join, under its remapped SOP Instance UID")
	}
	for _, q := range e.held() {
		t.Errorf("a file is held: %s %v", q.Reason, q.Details)
	}
}

// TestJoinRemapsTheUIDsOfAnotherStudy guards that a joined result keeps only
// its own study's UIDs: a reference to a series, an instance and the study
// of another de-identified study the archive holds, and that study's Frame
// of Reference UID, are remapped as any UID, so a result never links two
// patients' records by the archive's UIDs.
func TestJoinRemapsTheUIDsOfAnotherStudy(t *testing.T) {
	e := newEnv(t, joinOptions())
	src := archiveSource(t, e)
	e.send("CT_small.dcm")
	e.settle(2)
	_, _, otherIn := fileUIDs(t, corpus(t, "CT_small.dcm"))
	other, ok := e.archivedFiles()[remapped(otherIn)]
	if !ok {
		t.Fatal("the other study is not archived")
	}
	otherStudy, otherSeries, otherFrame := dsUID(other.ds, dsStudyUID), dsUID(other.ds, dsSeriesUID), dsUID(other.ds, tagFrameOfReference)
	if otherFrame == "" {
		t.Fatal("the other study keeps no Frame of Reference UID")
	}
	e.setJoin(true, tenant.JoinUnknownRefuse)
	e.sendBytes(resultOf(t, src, func(ds *dataset.Dataset) {
		_ = ds.SetTextValue(tagFrameOfReference, dataelem.UI, otherFrame)
		series := dataset.NewDataset()
		_ = series.SetTextValue(tagSeriesUID, dataelem.UI, otherSeries)
		if err := ds.SetSequence(tagRefSeriesSeq, series); err != nil {
			t.Fatal(err)
		}
		items := []*dataset.Dataset{}
		for _, u := range []string{remapped(otherIn), otherStudy} {
			item := dataset.NewDataset()
			_ = item.SetTextValue(tagUIDValue, dataelem.UI, u)
			items = append(items, item)
		}
		if err := ds.SetSequence(tagOtherUIDsSeq, items...); err != nil {
			t.Fatal(err)
		}
	}), Received)
	e.settle(3)
	got, ok := e.archivedFiles()[remapped(resultInstance)]
	if !ok {
		t.Fatal("the result is not archived")
	}
	if v := dsUID(got.ds, dsStudyUID); v != src.study {
		t.Fatalf("the result's study is %s, want the one it joined", v)
	}
	checks := []struct{ what, got, want string }{
		{"Frame of Reference UID", dsUID(got.ds, tagFrameOfReference), remapped(otherFrame)},
		{"Referenced Series Sequence", firstItemUID(got.ds, tagRefSeriesSeq, tagSeriesUID), remapped(otherSeries)},
	}
	elem, _ := got.ds.Get(tagOtherUIDsSeq)
	s, _ := elem.GetValue().(*sequence.Sequence)
	if s == nil || len(s.Items()) != 2 {
		t.Fatal("the result's sequence of UIDs is gone")
	}
	for i, u := range []string{remapped(otherIn), otherStudy} {
		item, _ := s.Items()[i].(*dataset.Dataset)
		checks = append(checks, struct{ what, got, want string }{"UID value " + u, dsUID(item, tagUIDValue), remapped(u)})
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s of the other study is %s, want its remapping %s", c.what, c.got, c.want)
		}
	}
}

// TestJoinedResultIsANewSeries guards that a result never lands in a source
// series: one whose own Series Instance UID is an archived series of the
// study it joins is filed in a new series of that study (its Series
// Instance UID remapped, IHE RAD AI Results), the archived series' UID kept
// only where the result names it as a reference.
func TestJoinedResultIsANewSeries(t *testing.T) {
	e := newEnv(t, joinOptions())
	src := archiveSource(t, e)
	e.setJoin(true, tenant.JoinUnknownRefuse)
	e.sendBytes(resultOf(t, src, func(ds *dataset.Dataset) { _ = ds.SetTextValue(tagSeriesUID, dataelem.UI, src.series) }), Received)
	e.settle(2)
	got, ok := e.archivedFiles()[remapped(resultInstance)]
	if !ok {
		t.Fatal("the result is not archived")
	}
	if v := dsUID(got.ds, dsSeriesUID); v != remapped(src.series) {
		t.Errorf("the result's series is %s, want a new one, %s", v, remapped(src.series))
	}
	if v := firstItemUID(got.ds, tagRefSeriesSeq, tagSeriesUID); v != src.series {
		t.Errorf("the source series named as a reference is %s, want the archive's %s", v, src.series)
	}
	if v := dsUID(got.ds, dsStudyUID); v != src.study {
		t.Errorf("the result's study is %s, want the one it joined", v)
	}
	for _, q := range e.held() {
		t.Errorf("a file is held: %s %v", q.Reason, q.Details)
	}
}

// The attributes of a Key Object Selection the rejection test writes (PS3.3
// C.17.3, C.17.6).
var (
	tagConceptNameSeq   = tag.New(0x0040, 0xA043)
	tagRefSOPSeq        = tag.New(0x0008, 0x1199)
	tagRelationshipType = tag.New(0x0040, 0xA010)
	tagValueType        = tag.New(0x0040, 0xA040)
)

// The elements a note's title may hold its value in (PS3.3 8.8, Table
// 8.8-1a): Code Value, Long Code Value, URN Code Value; titleNone writes a
// title item with no value at all.
var (
	titleCode = tag.New(0x0008, 0x0100)
	titleLong = tag.New(0x0008, 0x0119)
	titleURN  = tag.New(0x0008, 0x0120)
	titleNone = tag.Tag(0)
)

// rejectionNoteOf returns a rejection note (a Key Object Selection titled
// Rejected for Quality Reasons, PS3.16 CID 7010 113001, its value in the
// element at) of src's study, naming src's instance by the archive's UIDs in
// its content and its evidence, as a viewer of the archive would write one.
func rejectionNoteOf(t *testing.T, src archivedSource, sop string, at tag.Tag) []byte {
	t.Helper()
	return kosOf(t, src, sop, at, sr.KOSTitleRejectedForQualityReasons, "Rejected for Quality Reasons")
}

// kosOf returns a Key Object Selection of src's study titled code (scheme
// DCM, its meaning given), the value in the element at, naming src's
// instance by the archive's UIDs in its content and its evidence.
func kosOf(t *testing.T, src archivedSource, sop string, at tag.Tag, code, meaning string) []byte {
	t.Helper()
	ds := dataset.NewDataset()
	for _, v := range []struct {
		t  tag.Tag
		vr dataelem.VR
		v  string
	}{
		{tag.New(0x0008, 0x0016), dataelem.UI, sr.KeyObjectSelectionSOPClassUID},
		{tagSOPInstanceUID, dataelem.UI, sop},
		{tag.New(0x0008, 0x0060), dataelem.CS, "KO"},
		{tagStudyUID, dataelem.UI, src.study},
		{tagSeriesUID, dataelem.UI, "1.2.826.0.1.3680043.10.999.60"},
		{tagPatientName, dataelem.PN, "Viewer^Wrote"},
		{tagPatientID, dataelem.LO, "VIEW-0001"},
		{tagValueType, dataelem.CS, "CONTAINER"},
		{tag.New(0x0040, 0xA050), dataelem.CS, "SEPARATE"},
	} {
		if err := ds.Add(dataelem.NewDataElement(v.t, v.vr, []byte(v.v))); err != nil {
			t.Fatal(err)
		}
	}
	title := dataset.NewDataset()
	switch at {
	case titleCode:
		_ = title.SetTextValue(at, dataelem.SH, code)
	case titleLong:
		_ = title.SetTextValue(at, dataelem.UC, code)
	case titleURN:
		_ = title.SetTextValue(at, dataelem.UR, code)
	}
	_ = title.SetTextValue(tag.New(0x0008, 0x0102), dataelem.SH, "DCM")
	_ = title.SetTextValue(tag.New(0x0008, 0x0104), dataelem.LO, meaning)
	if err := ds.SetSequence(tagConceptNameSeq, title); err != nil {
		t.Fatal(err)
	}
	ref := func() *dataset.Dataset {
		r := dataset.NewDataset()
		_ = r.SetTextValue(tagRefSOPClass, dataelem.UI, "1.2.840.10008.5.1.4.1.1.2")
		_ = r.SetTextValue(tagRefSOPInstance, dataelem.UI, src.instance)
		return r
	}
	item := dataset.NewDataset()
	_ = item.SetTextValue(tagRelationshipType, dataelem.CS, "CONTAINS")
	_ = item.SetTextValue(tagValueType, dataelem.CS, "IMAGE")
	if err := item.SetSequence(tagRefSOPSeq, ref()); err != nil {
		t.Fatal(err)
	}
	if err := ds.SetSequence(tagOtherUIDsSeq, item); err != nil {
		t.Fatal(err)
	}
	series := dataset.NewDataset()
	_ = series.SetTextValue(tagSeriesUID, dataelem.UI, src.series)
	if err := series.SetSequence(tagRefSOPSeq, ref()); err != nil {
		t.Fatal(err)
	}
	study := dataset.NewDataset()
	_ = study.SetTextValue(tagStudyUID, dataelem.UI, src.study)
	if err := study.SetSequence(tagRefSeriesSeq, series); err != nil {
		t.Fatal(err)
	}
	if err := ds.SetSequence(tagEvidenceSeq, study); err != nil {
		t.Fatal(err)
	}
	return rewriteDataset(t, ds)
}

// The Current Requested Procedure Evidence Sequence (PS3.3 C.17.6.2.1).
var tagEvidenceSeq = tag.New(0x0040, 0xA375)

// TestRejectionNoteIsNeverJoined guards that a receiver that joins results
// never joins a rejection note, whichever element of its title holds the
// value (Code Value, Long Code Value, URN Code Value) and when its title
// holds none: one naming an archived instance by the archive's UIDs takes
// the path it would with the join off, filed as a new study with every UID
// remapped, so no note stored by this receiver names archived instances
// under a rejection title by the archive's own UIDs.
func TestRejectionNoteIsNeverJoined(t *testing.T) {
	for _, c := range []struct {
		name string
		at   tag.Tag
	}{{"Code Value", titleCode}, {"Long Code Value", titleLong}, {"URN Code Value", titleURN}, {"no value", titleNone}} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, joinOptions())
			src := archiveSource(t, e)
			e.setJoin(true, tenant.JoinUnknownRefuse)
			const sop = "1.2.826.0.1.3680043.10.999.61"
			e.sendBytes(rejectionNoteOf(t, src, sop, c.at), Received)
			e.settle(2)
			got, ok := e.archivedFiles()[remapped(sop)]
			if !ok {
				for _, q := range e.held() {
					t.Logf("held: %s %v", q.Reason, q.Details)
				}
				t.Fatal("the note is not archived under its remapped SOP Instance UID")
			}
			if v := dsUID(got.ds, dsStudyUID); v != remapped(src.study) {
				t.Errorf("the note's study is %s, want the remapping of the UID it named, %s", v, remapped(src.study))
			}
			elem, ok := got.ds.Get(tagOtherUIDsSeq)
			if !ok {
				t.Fatal("the note's content is gone")
			}
			s, _ := elem.GetValue().(*sequence.Sequence)
			if s == nil || len(s.Items()) != 1 {
				t.Fatal("the note's content item is gone")
			}
			item, _ := s.Items()[0].(*dataset.Dataset)
			if v := firstItemUID(item, tagRefSOPSeq, tagRefSOPInstance); v == src.instance || v != remapped(src.instance) {
				t.Errorf("the note names the archived instance as %s, want the remapping %s", v, remapped(src.instance))
			}
			for _, r := range e.receptions() {
				if r.Joined.Files > 0 {
					t.Errorf("a reception records %d files joined", r.Joined.Files)
				}
			}
		})
	}
}

// TestKeyObjectSelectionThatRejectsNothingJoins guards that only a
// rejection is kept out of the join: a Key Object Selection titled Of
// Interest (PS3.16 CID 7010 113000), its code in the Long Code Value or the
// URN Code Value, is read as the title it is and joins its study like any
// result, keeping the archive's UIDs of the instance it names.
func TestKeyObjectSelectionThatRejectsNothingJoins(t *testing.T) {
	for _, c := range []struct {
		name string
		at   tag.Tag
	}{{"Long Code Value", titleLong}, {"URN Code Value", titleURN}} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, joinOptions())
			src := archiveSource(t, e)
			e.setJoin(true, tenant.JoinUnknownRefuse)
			const sop = "1.2.826.0.1.3680043.10.999.63"
			e.sendBytes(kosOf(t, src, sop, c.at, sr.KOSTitleOfInterest, "Of Interest"), Received)
			e.settle(2)
			got, ok := e.archivedFiles()[remapped(sop)]
			if !ok {
				t.Fatal("the selection is not archived under its remapped SOP Instance UID")
			}
			if v := dsUID(got.ds, dsStudyUID); v != src.study {
				t.Errorf("the selection's study is %s, want the one it joined, %s", v, src.study)
			}
			if r := joinedReception(t, e); r.Joined.Files != 1 {
				t.Errorf("the reception records %d files joined, want 1", r.Joined.Files)
			}
		})
	}
}

// TestJoinedRejectionNoteIsHeld guards the hold after the profile, which
// stands whatever the header showed: a rejection note whose rows were placed
// joined (landing made to read no note, as a header that hides its title
// would) is held as join_refused, cause rejection_note, never archived in
// the study it names.
func TestJoinedRejectionNoteIsHeld(t *testing.T) {
	opts := joinOptions()
	opts.notesUnseen = true
	e := newEnv(t, opts)
	src := archiveSource(t, e)
	e.setJoin(true, tenant.JoinUnknownRefuse)
	const sop = "1.2.826.0.1.3680043.10.999.62"
	e.sendBytes(rejectionNoteOf(t, src, sop, titleLong), Received)
	e.settle(2)
	cause := ""
	for _, q := range e.held() {
		if q.Reason == tenant.QuarantineJoinRefused {
			cause = q.Details["cause"]
		}
	}
	if cause != tenant.JoinRefusedRejectionNote {
		t.Errorf("held as join_refused with cause %q, want %q", cause, tenant.JoinRefusedRejectionNote)
	}
	for _, f := range e.archivedFiles() {
		if dsUID(f.ds, tagSOPInstanceUID) == sop || dsUID(f.ds, tagSOPInstanceUID) == remapped(sop) {
			t.Error("the note was archived")
		}
	}
}
