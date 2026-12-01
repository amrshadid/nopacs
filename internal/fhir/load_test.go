package fhir

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// catalog is a session of three scans, read a page of one row at a time,
// so every list is read past its first page.
type catalog struct {
	session   tenant.CatalogSession
	scans     []tenant.CatalogScan
	instances map[string][]string
}

// CatalogSession implements Catalog.
func (c catalog) CatalogSession(_ context.Context, subject, session string) (tenant.CatalogSession, error) {
	if subject != c.session.SubjectLabel || session != c.session.Label {
		return tenant.CatalogSession{}, fault.New(fault.NotFound, "no such session")
	}
	return c.session, nil
}

// ListScans implements Catalog.
func (c catalog) ListScans(_ context.Context, _ tenant.ScanFilter, page master.Page) (tenant.CatalogPage[tenant.CatalogScan], error) {
	i := 0
	if page.Cursor != "" {
		i = int(page.Cursor[0] - '0')
	}
	out := tenant.CatalogPage[tenant.CatalogScan]{Items: c.scans[i : i+1]}
	if i+1 < len(c.scans) {
		out.Next = string(rune('0' + i + 1))
	}
	return out, nil
}

// ListHeldInstances implements Catalog.
func (c catalog) ListHeldInstances(_ context.Context, path label.Path, page master.Page) ([]tenant.ScanInstance, string, error) {
	uids := c.instances[path.Scan]
	i := 0
	if page.Cursor != "" {
		i = int(page.Cursor[0] - '0')
	}
	if len(uids) == 0 {
		return nil, "", nil
	}
	next := ""
	if i+1 < len(uids) {
		next = string(rune('0' + i + 1))
	}
	return []tenant.ScanInstance{{SOPInstanceUID: uids[i]}}, next, nil
}

// testCatalog returns a catalog of one session: scan "a" without a series
// number, "b" number 2, "c" number 1 whose metadata file cannot be read.
func testCatalog() catalog {
	return catalog{
		session: tenant.CatalogSession{SubjectLabel: "s", Label: "e", StudyUID: "2.25.9", StudyDate: "20200101", Instances: 4},
		scans: []tenant.CatalogScan{
			{SubjectLabel: "s", SessionLabel: "e", Label: "a", SeriesUID: "2.25.9.3", Instances: 1, Values: tenant.ScanValues{Modality: "SR"}},
			{SubjectLabel: "s", SessionLabel: "e", Label: "b", SeriesUID: "2.25.9.2", Instances: 2,
				Values: tenant.ScanValues{Modality: "CT", SeriesNumber: 2, HasSeriesNumber: true}},
			{SubjectLabel: "s", SessionLabel: "e", Label: "c", SeriesUID: "2.25.9.1", Instances: 1,
				Values: tenant.ScanValues{Modality: "CT", SeriesNumber: 1, HasSeriesNumber: true}},
		},
		instances: map[string][]string{"a": {"2.25.9.3.1"}, "b": {"2.25.9.2.1", "2.25.9.2.2"}, "c": {"2.25.9.1.1"}},
	}
}

// testFacts reads scan "a" with a class, "b" with classes and numbers, and
// "c" as a metadata file that cannot be read.
func testFacts(_ context.Context, sc tenant.CatalogScan) (map[string]InstanceFacts, error) {
	switch sc.Label {
	case "a":
		return map[string]InstanceFacts{"2.25.9.3.1": {SOPClass: "1.2.840.10008.5.1.4.1.1.88.11"}}, nil
	case "b":
		return map[string]InstanceFacts{"2.25.9.2.1": {SOPClass: "1.2.840.10008.5.1.4.1.1.2", Number: "7"},
			"2.25.9.2.2": {SOPClass: "1.2.840.10008.5.1.4.1.1.2", Number: "x"}}, nil
	}
	return nil, ErrNoFacts
}

// TestLoadReadsTheSession guards Load against the catalog: the session's
// UID, date and labels; its scans in order of series number, one without
// a number last; every page of each list read; each instance with its
// class and a number only when it is one; and a scan whose metadata cannot
// be read written with its count and no instance.
func TestLoadReadsTheSession(t *testing.T) {
	s, err := Load(context.Background(), testCatalog(), testFacts, "lab", "s", "e", false)
	if err != nil {
		t.Fatal(err)
	}
	if s.UID != "2.25.9" || s.StudyDate != "20200101" || s.Tenant != "lab" || len(s.Series) != 3 {
		t.Fatalf("study %+v", s)
	}
	order := []string{s.Series[0].UID, s.Series[1].UID, s.Series[2].UID}
	if order[0] != "2.25.9.1" || order[1] != "2.25.9.2" || order[2] != "2.25.9.3" {
		t.Errorf("series in order %v", order)
	}
	if len(s.Series[0].Listed) != 0 || s.Series[0].Instances != 1 {
		t.Errorf("a scan without facts: %+v", s.Series[0])
	}
	b := s.Series[1].Listed
	if len(b) != 2 || b[0].UID != "2.25.9.2.1" || !b[0].HasNumber || b[0].Number != 7 || b[1].HasNumber || b[1].SOPClass != "1.2.840.10008.5.1.4.1.1.2" {
		t.Errorf("scan b's instances %+v", b)
	}
	if len(s.Series[2].Listed) != 1 || s.Series[2].Listed[0].SOPClass != "1.2.840.10008.5.1.4.1.1.88.11" {
		t.Errorf("scan a's instances %+v", s.Series[2].Listed)
	}
}

// TestLoadBounds guards what Load leaves out or refuses: no instance listed
// in a session past MaxListedInstances or past MaxListedScans scans, none
// in a scan with one instance of unknown class, ErrNoSession for a session
// not held, and a storage that does not answer for a scan's metadata file
// a series without its instances, never a failed read.
func TestLoadBounds(t *testing.T) {
	ctx := context.Background()
	noneListed := func(what string, s Study) {
		t.Helper()
		for _, se := range s.Series {
			if len(se.Listed) != 0 {
				t.Errorf("%s lists %s's instances", what, se.UID)
			}
		}
	}
	big := testCatalog()
	big.session.Instances = MaxListedInstances + 1
	s, err := Load(ctx, big, testFacts, "lab", "s", "e", false)
	if err != nil {
		t.Fatal(err)
	}
	noneListed("a session past the instances' bound", s)
	many := testCatalog()
	for i := len(many.scans); i <= MaxListedScans; i++ {
		many.scans = append(many.scans, tenant.CatalogScan{SubjectLabel: "s", SessionLabel: "e", Label: "x", SeriesUID: "2.25.9.9", Values: tenant.ScanValues{Modality: "CT"}})
	}
	pages := catalogPaged{catalog: many}
	if s, err = Load(ctx, pages, testFacts, "lab", "s", "e", false); err != nil || len(s.Series) != MaxListedScans+1 {
		t.Fatalf("a session of many scans: %d series, %v", len(s.Series), err)
	}
	noneListed("a session past the scans' bound", s)
	partial := func(ctx context.Context, sc tenant.CatalogScan) (map[string]InstanceFacts, error) {
		m, err := testFacts(ctx, sc)
		delete(m, "2.25.9.2.2")
		return m, err
	}
	if s, err = Load(ctx, testCatalog(), partial, "lab", "s", "e", false); err != nil || len(s.Series[1].Listed) != 0 {
		t.Errorf("a scan with an instance of unknown class lists %d, %v", len(s.Series[1].Listed), err)
	}
	if _, err := Load(ctx, testCatalog(), testFacts, "lab", "s", "other", false); !errors.Is(err, ErrNoSession) {
		t.Errorf("a session not held: %v", err)
	}
	failing := func(context.Context, tenant.CatalogScan) (map[string]InstanceFacts, error) {
		return nil, errors.New("the storage is away")
	}
	s, err = Load(ctx, testCatalog(), failing, "lab", "s", "e", false)
	if err != nil || len(s.Series) != 3 {
		t.Fatalf("a storage away: %v", err)
	}
	noneListed("a scan whose storage is away", s)
}

// catalogPaged is a catalog whose scans come in one page, for a session
// longer than the one-row pages of catalog can list.
type catalogPaged struct{ catalog }

// ListScans implements Catalog.
func (c catalogPaged) ListScans(context.Context, tenant.ScanFilter, master.Page) (tenant.CatalogPage[tenant.CatalogScan], error) {
	return tenant.CatalogPage[tenant.CatalogScan]{Items: c.scans}, nil
}

// TestLoadLeavesOutWhatWasArchivedAsReceived guards the values a sender
// gave: in a session one scan of which was archived as received, a webhook
// not marked gets no Study Instance UID or date, and that scan only as a
// count (its series UID, description and instances never); a session all
// of whose scans were archived as received is ErrAsReceived; and a webhook
// marked allow_identified gets every value.
func TestLoadLeavesOutWhatWasArchivedAsReceived(t *testing.T) {
	ctx := context.Background()
	mixed := testCatalog()
	mixed.session.AsReceived = true
	mixed.scans[1].AsReceived = true
	s, err := Load(ctx, mixed, testFacts, "lab", "s", "e", false)
	if err != nil {
		t.Fatal(err)
	}
	if s.UID != "" || s.StudyDate != "" || len(s.Series) != 2 || s.SeriesLeftOut != 1 || s.InstancesLeftOut != 2 {
		t.Fatalf("a mixed session: %+v", s)
	}
	b, err := ImagingStudy(s, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"2.25.9\"", "2.25.9.2", "20200101", "2020-01-01"} {
		if strings.Contains(string(b), v) {
			t.Errorf("the resource holds %s, a value archived as received: %s", v, b)
		}
	}
	if !strings.Contains(string(b), `"numberOfSeries":3,"numberOfInstances":4`) {
		t.Errorf("the totals do not count the scan left out: %s", b)
	}
	all := testCatalog()
	all.session.AsReceived = true
	for i := range all.scans {
		all.scans[i].AsReceived = true
	}
	if _, err := Load(ctx, all, testFacts, "lab", "s", "e", false); !errors.Is(err, ErrAsReceived) {
		t.Errorf("a session archived as received, unmarked: %v", err)
	}
	s, err = Load(ctx, all, testFacts, "lab", "s", "e", true)
	if err != nil || s.UID != "2.25.9" || s.StudyDate != "20200101" || len(s.Series) != 3 || s.SeriesLeftOut != 0 || len(s.Series[1].Listed) != 2 {
		t.Errorf("a session archived as received, marked: %+v, %v", s, err)
	}
}
