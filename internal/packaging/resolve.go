// SPDX-License-Identifier: Apache-2.0

package packaging

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Reads is what resolving a set reads of the catalog: the narrowest
// interfaces of the tenant port that list and get studies, series and the
// instances a series holds.
type Reads interface {
	tenant.StudyReads
	tenant.SeriesReads
	tenant.InstanceReads
}

// MaskedReason is why a masked key's package leaves an instance out: a masked
// key reads only instances de-identified by a profile, never the sender's
// originals.
const MaskedReason = "a masked key reads only de-identified instances; these were archived as received"

// MaskedMediaReason is why a masked key's file-set leaves out a series whose
// values the catalog withholds from such a key: its DICOMDIR's series and
// study records copy the Series and Study Instance UIDs, the modality and the
// series number from the instances' headers (PS3.3 F.5), which may be the
// sender's originals when the series, or its study, holds an instance
// archived as received.
const MaskedMediaReason = "a masked key's DICOMDIR would copy identifiers withheld from it: this series, or its study, holds instances archived as received; the plain and bagit layouts carry its de-identified instances"

// Spec is a set to resolve: what the request named, already parsed.
type Spec struct {
	// References are patient[/study[/series[/instance]]], by labels, each of
	// one to four parts.
	References [][]string
	// Exclude takes out of the set what each names, in the same form.
	Exclude [][]string
	// Series are series a search found, taken whole.
	Series []label.Path
	// Frozen are instances named with the bytes they must have, those of a
	// dataset snapshot. One the catalog no longer holds with those bytes is
	// left out and named, never another revision of it taken.
	Frozen []FrozenMember
	// Masked says a masked key asks: instances archived as received are left
	// out and named, and the values of a series the catalog withholds from
	// such a key (CatalogSeries.AsReceived) are none in its items.
	Masked bool
	// Media says the package is a DICOM file-set, whose DICOMDIR copies
	// identifiers from the instances' headers: with Masked, a series whose
	// values are withheld, or whose study's are, is left out whole and named
	// (MaskedMediaReason).
	Media bool
	// MaxMembers bounds the instances the set may hold; one more is refused.
	MaxMembers int
	// MaxBytes bounds the bytes of the set; more is a failed precondition.
	MaxBytes int64
	// Numbers, when not nil, returns the Instance Numbers of a series by SOP
	// Instance UID (only those the series' rows hold). It is asked for the
	// series of the set only when a template names {instance_number}.
	Numbers func(ctx context.Context, series label.Path) (map[string]int64, error)
}

// FrozenMember is an instance named with the bytes it must have.
type FrozenMember struct {
	// Path holds the labels of its series as the catalog has them.
	Path label.Path
	// UID is its SOP Instance UID and SHA256 the checksum of its bytes as
	// archived.
	UID    string
	SHA256 tenant.SHA256
}

// FrozenReason is why an instance named with its bytes is left out when the
// catalog stops holding them between the read that named it and this one.
const FrozenReason = "changed while the package was made: the bytes asked for are no longer served"

// Item is one instance of the set with what its path and its place in the
// archive are made from.
type Item struct {
	// Path holds the labels of its series.
	Path label.Path
	// Modality, SeriesNumber and SeriesDescription are its series' values.
	Modality, SeriesDescription string
	SeriesNumber                int32
	HasSeriesNumber             bool
	// InstanceNumber is its Instance Number, when HasInstanceNumber.
	InstanceNumber    int64
	HasInstanceNumber bool
	// Instance is the catalog's row of the instance.
	Instance tenant.SeriesInstance
}

// Values returns what a template's names stand for at the item.
func (i Item) Values() Values {
	v := Values{Patient: i.Path.Patient, Study: i.Path.Study, Series: i.Path.Series, Modality: i.Modality,
		SeriesDescription: i.SeriesDescription, Instance: i.Instance.SOPInstanceUID}
	if i.HasSeriesNumber {
		v.SeriesNumber = strconv.FormatInt(int64(i.SeriesNumber), 10)
	}
	if i.HasInstanceNumber {
		v.InstanceNumber = strconv.FormatInt(i.InstanceNumber, 10)
	}
	return v
}

// Resolved is a set resolved.
type Resolved struct {
	// Items are the instances in archive order: by folded patient, study and
	// series label, then Instance Number (when it was read, those without one
	// last), then SOP Instance UID.
	Items []Item
	// LeftOut names what was asked for and is not in the set.
	LeftOut []tenant.PackageLeftOut
	// Bytes is the sum of the items' archived lengths.
	Bytes int64
}

// job is a series to expand: all of it, or only the instances named.
type job struct {
	path   label.Path
	values tenant.CatalogSeries
	have   bool
	whole  bool
	only   []string
	// frozen are the bytes the instances named must have, by SOP Instance UID;
	// nil for a job that names none so.
	frozen map[string]tenant.SHA256
}

// jobKey is what one series' jobs are gathered under.
func jobKey(p label.Path) string {
	return label.Fold(p.Patient) + "/" + label.Fold(p.Study) + "/" + label.Fold(p.Series)
}

// Resolve reads the set s names from the catalog: a series' values, its held
// instances, and what a masked key may not read. The same instance named
// twice is once. A reference to a patient, study, series or instance the
// catalog does not hold is NotFound, naming the reference; a set that holds
// nothing is Invalid.
func Resolve(ctx context.Context, r Reads, s Spec, wantNumbers bool) (Resolved, error) {
	jobs := map[string]*job{}
	var order []string
	add := func(p label.Path, whole bool, uid string, cs *tenant.CatalogSeries) {
		k := jobKey(p)
		j := jobs[k]
		if j == nil {
			j = &job{path: p}
			jobs[k] = j
			order = append(order, k)
		}
		if cs != nil && !j.have {
			j.values, j.have = *cs, true
		}
		if whole {
			j.whole = true
		}
		if uid != "" {
			j.only = append(j.only, uid)
		}
	}
	excluded := func(p []string) bool { return coveredBy(s.Exclude, p) }

	for _, ref := range s.References {
		if err := expandRef(ctx, r, ref, excluded, add); err != nil {
			return Resolved{}, err
		}
	}
	for _, p := range s.Series {
		if excluded([]string{p.Patient, p.Study, p.Series}) {
			continue
		}
		add(p, true, "", nil)
	}

	for _, m := range s.Frozen {
		add(m.Path, false, "", nil)
		j := jobs[jobKey(m.Path)]
		if j.frozen == nil {
			j.frozen = map[string]tenant.SHA256{}
		}
		j.frozen[m.UID] = m.SHA256
	}

	var out Resolved
	seen := map[string]bool{}
	studies := map[string]bool{}
	for _, k := range order {
		j := jobs[k]
		if !j.have {
			cs, err := r.CatalogSeries(ctx, j.path)
			if err != nil {
				return Resolved{}, notFoundAs(err, j.path.Patient+"/"+j.path.Study+"/"+j.path.Series)
			}
			j.values, j.have = cs, true
		}
		p := label.Path{Patient: j.values.PatientLabel, Study: j.values.StudyLabel, Series: j.values.Label}
		held, err := expand(ctx, r, j, p)
		if err != nil {
			return Resolved{}, err
		}
		if j.frozen != nil {
			var changed []string
			if held, changed = keepFrozen(held, j.frozen); len(out.LeftOut)+len(changed) > tenant.MaxPackageLeftOut {
				return Resolved{}, tenant.Precondition("the set changed while the package was made; make it again")
			}
			for _, uid := range changed {
				out.LeftOut = append(out.LeftOut, tenant.PackageLeftOut{Ref: uid, Reason: FrozenReason})
			}
		}
		// The catalog withholds from a masked key the values of a series with
		// an instance archived as received (a mixed one too): its items carry
		// none, so no path or table gives them.
		withheld := s.Masked && j.values.AsReceived
		if s.Masked && s.Media {
			hidden, err := withheldStudy(ctx, r, studies, p)
			if err != nil {
				return Resolved{}, err
			}
			if withheld || hidden {
				n := 0
				for _, in := range held {
					if !excluded([]string{p.Patient, p.Study, p.Series, in.SOPInstanceUID}) {
						n++
					}
				}
				if n > 0 && len(out.LeftOut) < tenant.MaxPackageLeftOut {
					out.LeftOut = append(out.LeftOut, tenant.PackageLeftOut{Ref: p.Patient + "/" + p.Study + "/" + p.Series,
						Reason: strconv.Itoa(n) + " instance(s): " + MaskedMediaReason})
				}
				continue
			}
		}
		var numbers map[string]int64
		if wantNumbers && s.Numbers != nil && len(held) > 0 {
			if numbers, err = s.Numbers(ctx, p); err != nil {
				return Resolved{}, err
			}
		}
		omitted := 0
		for _, in := range held {
			if excluded([]string{p.Patient, p.Study, p.Series, in.SOPInstanceUID}) {
				continue
			}
			if s.Masked && in.Profile.IsZero() {
				omitted++
				continue
			}
			key := k + "/" + in.SOPInstanceUID
			if seen[key] {
				continue
			}
			seen[key] = true
			it := Item{Path: p, Instance: in}
			if !withheld {
				it.Modality, it.SeriesDescription = j.values.Values.Modality, j.values.Values.SeriesDescription
				it.SeriesNumber, it.HasSeriesNumber = j.values.Values.SeriesNumber, j.values.Values.HasSeriesNumber
			}
			if n, ok := numbers[in.SOPInstanceUID]; ok {
				it.InstanceNumber, it.HasInstanceNumber = n, true
			}
			out.Items = append(out.Items, it)
			out.Bytes += in.Length
			if s.MaxMembers > 0 && len(out.Items) > s.MaxMembers {
				return Resolved{}, fault.New(fault.Invalid, "the set holds more than "+strconv.Itoa(s.MaxMembers)+" instances, the most one package holds: narrow it or make several packages")
			}
			if s.MaxBytes > 0 && out.Bytes > s.MaxBytes {
				return Resolved{}, tenant.Precondition("the set holds more bytes than the tenant's download.package-bytes allows: narrow it or make several packages")
			}
		}
		if omitted > 0 && len(out.LeftOut) < tenant.MaxPackageLeftOut {
			out.LeftOut = append(out.LeftOut, tenant.PackageLeftOut{Ref: p.Patient + "/" + p.Study + "/" + p.Series,
				Reason: strconv.Itoa(omitted) + " instance(s): " + MaskedReason})
		}
	}
	if len(out.Items) == 0 {
		return Resolved{}, fault.New(fault.Invalid, "the set holds no instance the tenant holds and the caller may read: a package holds at least one")
	}
	sortItems(out.Items)
	return out, nil
}

// keepFrozen returns those of a series' instances held that frozen names and
// that have the bytes it gives, and the UIDs it names of which none has.
func keepFrozen(held []tenant.SeriesInstance, frozen map[string]tenant.SHA256) ([]tenant.SeriesInstance, []string) {
	kept := make([]tenant.SeriesInstance, 0, len(frozen))
	found := make(map[string]bool, len(frozen))
	for _, in := range held {
		if sum, ok := frozen[in.SOPInstanceUID]; ok && sum == in.ArchivedSHA256 {
			kept = append(kept, in)
			found[in.SOPInstanceUID] = true
		}
	}
	var changed []string
	for uid := range frozen {
		if !found[uid] {
			changed = append(changed, uid)
		}
	}
	sort.Strings(changed)
	return kept, changed
}

// withheldStudy reports whether the catalog withholds the values of the
// study of series p from a masked key (CatalogStudy.AsReceived), reading
// each study once into seen.
func withheldStudy(ctx context.Context, r Reads, seen map[string]bool, p label.Path) (bool, error) {
	k := label.Fold(p.Patient) + "/" + label.Fold(p.Study)
	if v, ok := seen[k]; ok {
		return v, nil
	}
	st, err := r.CatalogStudy(ctx, p.Patient, p.Study)
	if err != nil {
		return false, notFoundAs(err, p.Patient+"/"+p.Study)
	}
	seen[k] = st.AsReceived
	return st.AsReceived, nil
}

// coveredBy reports whether some reference in refs names p or a part above
// it: every part the reference has equals p's, compared as labels compare
// (folded) and instance ids exactly.
func coveredBy(refs [][]string, p []string) bool {
	for _, ref := range refs {
		if len(ref) > len(p) {
			continue
		}
		match := true
		for i, part := range ref {
			if i < 3 {
				match = match && label.Fold(part) == label.Fold(p[i])
			} else {
				match = match && part == p[i]
			}
		}
		if match {
			return true
		}
	}
	return false
}

// notFoundAs says which reference named nothing, without echoing more than
// the reference.
func notFoundAs(err error, ref string) error {
	if fault.KindOf(err) == fault.NotFound {
		return fault.Wrap(fault.NotFound, err, "the tenant holds nothing at the reference "+ref)
	}
	return err
}

// expandRef adds the series a reference names to the jobs.
func expandRef(ctx context.Context, r Reads, ref []string, excluded func([]string) bool, add func(label.Path, bool, string, *tenant.CatalogSeries)) error {
	text := strings.Join(ref, "/")
	if excluded(ref) {
		return nil
	}
	switch len(ref) {
	case 1:
		page := master.Page{Limit: master.MaxPageLimit}
		for {
			got, err := r.ListStudies(ctx, tenant.StudyFilter{PatientLabel: ref[0], Order: tenant.OrderLabel}, page)
			if err != nil {
				return notFoundAs(err, text)
			}
			for _, st := range got.Items {
				if excluded([]string{st.PatientLabel, st.Label}) {
					continue
				}
				if err := expandStudy(ctx, r, st.PatientLabel, st.Label, excluded, add); err != nil {
					return err
				}
			}
			if got.Next == "" {
				return nil
			}
			page.Cursor = got.Next
		}
	case 2:
		return expandStudy(ctx, r, ref[0], ref[1], excluded, add)
	case 3, 4:
		p := label.Path{Patient: ref[0], Study: ref[1], Series: ref[2]}
		cs, err := r.CatalogSeries(ctx, p)
		if err != nil {
			return notFoundAs(err, text)
		}
		if len(ref) == 3 {
			add(p, true, "", &cs)
			return nil
		}
		if _, err := r.HeldInstance(ctx, p, ref[3]); err != nil {
			return notFoundAs(err, text)
		}
		add(p, false, ref[3], &cs)
		return nil
	}
	return fault.New(fault.Invalid, fmt.Sprintf("the reference %q is not patient[/study[/series[/instance]]]", text))
}

// expandStudy adds every series of a study.
func expandStudy(ctx context.Context, r Reads, patient, study string, excluded func([]string) bool, add func(label.Path, bool, string, *tenant.CatalogSeries)) error {
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		got, err := r.ListSeries(ctx, tenant.SeriesFilter{PatientLabel: patient, StudyLabel: study, Order: tenant.OrderLabel}, page)
		if err != nil {
			return notFoundAs(err, patient+"/"+study)
		}
		for _, se := range got.Items {
			if excluded([]string{se.PatientLabel, se.StudyLabel, se.Label}) {
				continue
			}
			se := se
			add(label.Path{Patient: se.PatientLabel, Study: se.StudyLabel, Series: se.Label}, true, "", &se)
		}
		if got.Next == "" {
			return nil
		}
		page.Cursor = got.Next
	}
}

// expand returns the held instances a job names.
func expand(ctx context.Context, r Reads, j *job, p label.Path) ([]tenant.SeriesInstance, error) {
	if !j.whole && j.frozen == nil {
		var out []tenant.SeriesInstance
		for _, uid := range j.only {
			in, err := r.HeldInstance(ctx, p, uid)
			if err != nil {
				return nil, notFoundAs(err, p.Patient+"/"+p.Study+"/"+p.Series+"/"+uid)
			}
			out = append(out, in)
		}
		return out, nil
	}
	var out []tenant.SeriesInstance
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		ins, next, err := r.ListHeldInstances(ctx, p, page)
		if err != nil {
			return nil, notFoundAs(err, p.Patient+"/"+p.Study+"/"+p.Series)
		}
		out = append(out, ins...)
		if next == "" {
			return out, nil
		}
		page.Cursor = next
	}
}

// sortItems puts the items in archive order.
func sortItems(items []Item) {
	sort.SliceStable(items, func(a, b int) bool {
		x, y := items[a], items[b]
		for _, c := range [][2]string{{x.Path.Patient, y.Path.Patient}, {x.Path.Study, y.Path.Study}, {x.Path.Series, y.Path.Series}} {
			if fx, fy := label.Fold(c[0]), label.Fold(c[1]); fx != fy {
				return fx < fy
			}
		}
		if x.HasInstanceNumber != y.HasInstanceNumber {
			return x.HasInstanceNumber
		}
		if x.HasInstanceNumber && x.InstanceNumber != y.InstanceNumber {
			return x.InstanceNumber < y.InstanceNumber
		}
		return x.Instance.SOPInstanceUID < y.Instance.SOPInstanceUID
	})
}
