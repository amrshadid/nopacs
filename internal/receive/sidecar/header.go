// SPDX-License-Identifier: Apache-2.0

package sidecar

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/amrshadid/nopacs/internal/core/uid"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The two forms a line says how its file arrived (Instance.ReceivedForm).
const (
	// FormDIMSE is a data set nopacs wrapped in its own Part 10 header, as a
	// C-STORE brings it (PS3.7 9.1.1).
	FormDIMSE = "dimse"
	// FormPart10 is a Part 10 file taken as sent, by STOW-RS (PS3.18 10.5)
	// or an import.
	FormPart10 = "part10"
)

// MaxVersionText is the longest Instance.NopacsVersion.
const MaxVersionText = 64

// SeriesHeader is what a version 3 sidecar says of its series and its study
// that the instances' lines and the series' keys do not: with it a catalog
// is made again from the storage alone.
type SeriesHeader struct {
	// StudyUID and SeriesUID are the study's Study Instance UID and the
	// series' Series Instance UID as the catalog holds them (the archive's
	// own after de-identification), kept here because every line's data set
	// may have been omitted.
	StudyUID  string `json:"study_uid"`
	SeriesUID string `json:"series_uid"`
	// IDs are the stable ids the catalog gives the series, its study and
	// its patient (tenant.CatalogIDs), so a catalog made again from the
	// storage gives each row its id again; nil in a header written before
	// they were kept, whose rows a rebuild gives new ones.
	IDs *IDs `json:"ids,omitempty"`
	// StudyReceiver names the receiver whose reception first archived
	// into the series' study, and Receiver the one whose reception first
	// archived into the series itself. Each is empty when the catalog holds
	// none, as for a series archived before the catalog kept its receiver:
	// the header says what the catalog says, and no more.
	StudyReceiver string `json:"study_receiver"`
	Receiver      string `json:"receiver"`
	// Route is what the routing chose for the study, nil when it chose
	// nothing of its own.
	Route *Route `json:"route,omitempty"`
	// Values are what the catalog keeps of the series and its study from
	// the files' headers, as the catalog holds them after the commit that
	// wrote this header: a line's data set may be omitted, so a catalog
	// made again from the storage cannot always read them from the lines.
	Values Values `json:"values"`
	// Visit is the study's visit number (tenant.CatalogStudy.VisitNumber),
	// and Run the series' run (tenant.CatalogSeries.Run), nil for none:
	// numbers the archive gave, which no file holds, kept here so a catalog
	// made again from the storage gives them again, and a later study or
	// series is never given one of them. Zero and nil in a header written
	// before they were kept.
	Visit int64 `json:"visit,omitempty"`
	Run   *Run  `json:"run,omitempty"`
	// Defacing is what removing the face did to the series
	// (tenant.SeriesDefacing), as the catalog holds it after the commit that
	// wrote this header; nil when the catalog holds none. A catalog made
	// again from the storage alone keeps it, so a series archived defaced
	// is never read as one that was not.
	Defacing *Defacing `json:"defacing,omitempty"`
	// Created is when the series' first file was archived; Updated when a
	// file was last archived into it. They are the times of the commits
	// that archived them.
	Created time.Time `json:"created"`
	Updated time.Time `json:"updated"`
}

// Run is a series' run as a header holds it (tenant.SeriesRun).
type Run struct {
	Base   string `json:"base"`
	Number int64  `json:"number"`
}

// RunOf returns the run as a header holds it, nil for none.
func RunOf(r tenant.SeriesRun) *Run {
	if r.IsZero() {
		return nil
	}
	return &Run{Base: r.Base, Number: r.Number}
}

// Tenant returns the run as the catalog keeps it, the zero run for nil.
func (r *Run) Tenant() tenant.SeriesRun {
	if r == nil {
		return tenant.SeriesRun{}
	}
	return tenant.SeriesRun{Base: r.Base, Number: r.Number}
}

// Defacing is a series' defacing as a header holds it
// (tenant.SeriesDefacing).
type Defacing struct {
	Defaced       bool    `json:"defaced"`
	Reason        string  `json:"reason,omitempty"`
	Method        string  `json:"method"`
	HeadOverlap   float64 `json:"head_overlap"`
	MaskInView    float64 `json:"mask_in_view"`
	VoxelsChanged int64   `json:"voxels_changed"`
}

// DefacingOf returns the defacing as a header holds it, nil for none.
func DefacingOf(d *tenant.SeriesDefacing) *Defacing {
	if d == nil {
		return nil
	}
	return &Defacing{Defaced: d.Defaced, Reason: d.Reason, Method: d.Method, HeadOverlap: d.HeadOverlap, MaskInView: d.MaskInView,
		VoxelsChanged: d.VoxelsChanged}
}

// Tenant returns the defacing as the catalog keeps it, nil for nil.
func (d *Defacing) Tenant() *tenant.SeriesDefacing {
	if d == nil {
		return nil
	}
	return &tenant.SeriesDefacing{Defaced: d.Defaced, Reason: d.Reason, Method: d.Method, HeadOverlap: d.HeadOverlap, MaskInView: d.MaskInView,
		VoxelsChanged: d.VoxelsChanged}
}

// IDs are a series' stable ids and its study's and patient's, as the
// catalog gives them: random, never a value of the data.
type IDs struct {
	Patient string `json:"patient"`
	Study   string `json:"study"`
	Series  string `json:"series"`
}

// IDsOf returns the ids as a header holds them; nil unless every level has
// its id.
func IDsOf(ids tenant.CatalogIDs) *IDs {
	if ids.Patient == "" || ids.Study == "" || ids.Series == "" {
		return nil
	}
	return &IDs{Patient: ids.Patient, Study: ids.Study, Series: ids.Series}
}

// Tenant returns the ids as the catalog keeps them; zero for nil.
func (x *IDs) Tenant() tenant.CatalogIDs {
	if x == nil {
		return tenant.CatalogIDs{}
	}
	return tenant.CatalogIDs{Patient: x.Patient, Study: x.Study, Series: x.Series}
}

// Route is a study's routing as the catalog keeps it
// (tenant.ReceptionRoute), with each profile version written
// "name@version".
type Route struct {
	// ReleasedStorage and ReleasedProfile are what a person's release into
	// the reception named.
	ReleasedStorage string `json:"released_storage,omitempty"`
	ReleasedProfile string `json:"released_profile,omitempty"`
	// RuleSet is the version of the receiver's rule set that chose, Name
	// the archive rule that chose, and Profile the version it chose.
	RuleSet int32  `json:"rule_set,omitempty"`
	Name    string `json:"name,omitempty"`
	Profile string `json:"profile,omitempty"`
	// CallingAE and CalledAE are the AE titles the study's first file
	// came with (PS3.8 9.3.2).
	CallingAE string `json:"calling_ae,omitempty"`
	CalledAE  string `json:"called_ae,omitempty"`
}

// Values are a series' values as the catalog keeps them (tenant.SeriesValues):
// the study's Study Date, and the series' Modality, Series Description and
// Series Number. Each is left out when the catalog holds none.
type Values struct {
	// StudyDate is the study's Study Date (0008,0020), YYYYMMDD.
	StudyDate string `json:"study_date,omitempty"`
	// Modality is the series' Modality (0008,0060).
	Modality string `json:"modality,omitempty"`
	// SeriesDescription is the series' Series Description (0008,103E).
	SeriesDescription string `json:"series_description,omitempty"`
	// SeriesNumber is the series' Series Number (0020,0011), nil when the
	// catalog holds none.
	SeriesNumber *int32 `json:"series_number,omitempty"`
}

// ValuesOf returns the values as the sidecar holds them.
func ValuesOf(v tenant.SeriesValues) Values {
	out := Values{StudyDate: v.StudyDate, Modality: v.Modality, SeriesDescription: v.SeriesDescription}
	if v.HasSeriesNumber {
		n := v.SeriesNumber
		out.SeriesNumber = &n
	}
	return out
}

// Tenant returns the values as the catalog keeps them.
func (v Values) Tenant() tenant.SeriesValues {
	out := tenant.SeriesValues{StudyDate: v.StudyDate, Modality: v.Modality, SeriesDescription: v.SeriesDescription}
	if v.SeriesNumber != nil {
		out.SeriesNumber, out.HasSeriesNumber = *v.SeriesNumber, true
	}
	return out
}

// RouteOf returns the route of the study as the sidecar holds it, or nil
// for a routing that chose nothing of its own.
func RouteOf(r tenant.ReceptionRoute) *Route {
	// A study's forwards were its first reception's own, never the
	// study's: the sidecar keeps its archive choice. So were the files
	// released to be archived with their face, which the series' defacing
	// record says for the series.
	r.Forwards, r.ForwardRuleSet, r.ReleasedUndefaced = nil, 0, nil
	if r.IsZero() {
		return nil
	}
	out := &Route{ReleasedStorage: r.ReleasedStorage, RuleSet: r.RuleSet, Name: r.Route, CallingAE: r.CallingAE, CalledAE: r.CalledAE}
	if !r.ReleasedProfile.IsZero() {
		out.ReleasedProfile = r.ReleasedProfile.String()
	}
	if !r.Profile.IsZero() {
		out.Profile = r.Profile.String()
	}
	return out
}

// Tenant returns the route as the catalog keeps it; the zero route for nil.
func (r *Route) Tenant() tenant.ReceptionRoute {
	if r == nil {
		return tenant.ReceptionRoute{}
	}
	out := tenant.ReceptionRoute{ReleasedStorage: r.ReleasedStorage, RuleSet: r.RuleSet, Route: r.Name, CallingAE: r.CallingAE, CalledAE: r.CalledAE}
	out.ReleasedProfile = profileRef(r.ReleasedProfile)
	out.Profile = profileRef(r.Profile)
	return out
}

// profileRef parses "name@version" as validProfile accepts it; the zero ref
// for "".
func profileRef(s string) tenant.ProfileRef {
	if s == "" {
		return tenant.ProfileRef{}
	}
	name, version, _ := strings.Cut(s, "@")
	n, _ := strconv.ParseInt(version, 10, 32)
	return tenant.ProfileRef{Name: name, Version: int32(n)}
}

// utcTime reports whether t is set and in UTC.
func utcTime(t time.Time) bool {
	_, off := t.Zone()
	return !t.IsZero() && off == 0
}

// validName reports whether s is a name under a tenant's rule.
func validName(s string) bool { return tenant.ValidateName("name", s) == nil }

// Validate returns an error wrapping ErrFormat unless h may be written.
func (h SeriesHeader) Validate() error {
	if err := uid.Check(h.StudyUID); err != nil {
		return fmt.Errorf("%w: series.study_uid: %w", ErrFormat, err)
	}
	if err := uid.Check(h.SeriesUID); err != nil {
		return fmt.Errorf("%w: series.series_uid: %w", ErrFormat, err)
	}
	if h.IDs != nil {
		if ids := h.IDs.Tenant(); ids.IsZero() || ids.Validate() != nil {
			return fmt.Errorf("%w: series.ids holds an id of each level, or is left out", ErrFormat)
		}
	}
	if (h.Receiver != "" && !validName(h.Receiver)) || (h.StudyReceiver != "" && !validName(h.StudyReceiver)) {
		return fmt.Errorf("%w: series.receiver and series.study_receiver are names, or empty", ErrFormat)
	}
	if err := h.Values.Tenant().Validate(); err != nil {
		return fmt.Errorf("%w: series.values: %w", ErrFormat, err)
	}
	if !utcTime(h.Created) || !utcTime(h.Updated) || h.Updated.Before(h.Created) {
		return fmt.Errorf("%w: series.created and series.updated are times in UTC, in order", ErrFormat)
	}
	if h.Visit < 0 {
		return fmt.Errorf("%w: series.visit is a number from 1, or left out", ErrFormat)
	}
	if h.Run != nil && (h.Run.Tenant().IsZero() || h.Run.Tenant().Validate() != nil) {
		return fmt.Errorf("%w: series.run is a base and a number from 1, or left out", ErrFormat)
	}
	if d := h.Defacing.Tenant(); d != nil && d.Validate() != nil {
		return fmt.Errorf("%w: series.defacing is a defacing the catalog keeps, or left out", ErrFormat)
	}
	if r := h.Route; r != nil {
		if r.IsZero() {
			return fmt.Errorf("%w: series.route is left out when it chose nothing", ErrFormat)
		}
		for _, s := range []string{r.ReleasedProfile, r.Profile} {
			if !validProfile(s) {
				return fmt.Errorf("%w: series.route holds a profile that is not name@version", ErrFormat)
			}
		}
		if r.Tenant().Validate() != nil {
			return fmt.Errorf("%w: series.route is not a route the catalog keeps", ErrFormat)
		}
	}
	return nil
}

// IsZero reports whether the route chose nothing.
func (r Route) IsZero() bool {
	return r.ReleasedStorage == "" && r.ReleasedProfile == "" && r.RuleSet == 0 && r.Name == "" && r.Profile == "" && r.CallingAE == "" && r.CalledAE == ""
}

// validReception reports whether s is a reception id.
func validReception(s string) bool { return master.ValidateID("reception", s) == nil }

// validVersionText reports whether s is a build's version as it is written
// in a line: 1 to MaxVersionText bytes of letters, digits and ". _ + - ~".
func validVersionText(s string) bool {
	if s == "" || len(s) > MaxVersionText || !utf8.ValidString(s) {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && !strings.ContainsRune("._+-~", rune(c)) {
			return false
		}
	}
	return true
}

// SafeVersion returns s when it is a build's version a line may hold, and ""
// otherwise, so a version string that is not one is left out of a line
// rather than keeping its series from being archived.
func SafeVersion(s string) string {
	if validVersionText(s) {
		return s
	}
	return ""
}
