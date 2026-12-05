// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file is the filter of the quarantine list: by reason, by the cause
// the server fixed on the record, by the receiver and by the device that made
// the file. The list, and the decision on every file it shows, send the same
// filter, so "decide all shown" decides the filtered set and nothing else.

// heldFilters are the filters the quarantine list is under; empty values
// filter nothing.
type heldFilters struct {
	reason                       v1.QuarantineReason
	cause, receiver              string
	manufacturer, model, station string
}

// The word a filter's picker takes for "no filter".
const filterAny = "any"

// The labels of the filter form.
const (
	lblFilterReason   = "Reason"
	lblFilterCause    = "Cause"
	lblFilterReceiver = "Receiver"
	lblFilterMaker    = "Device manufacturer"
	lblFilterModel    = "Device model"
	lblFilterStation  = "Device station"
)

// any says a filter is set.
func (h heldFilters) any() bool { return h != heldFilters{} }

// request is the list request the filters make for a tenant: the files held
// now, narrowed.
func (h heldFilters) request(tenant string) *v1.ListQuarantinedFilesRequest {
	r := quarantineFilter(tenant)
	r.Reason, r.Cause, r.Receiver = h.reason, h.cause, h.receiver
	r.DeviceManufacturer, r.DeviceModel, r.DeviceStation = h.manufacturer, h.model, h.station
	return r
}

// reasonWord is a reason as the commands take it: the enum's name without its
// prefix, in lower case.
func reasonWord(r v1.QuarantineReason) string {
	return strings.ToLower(strings.TrimPrefix(r.String(), "QUARANTINE_REASON_"))
}

// flags are the filters as the command line takes them.
func (h heldFilters) flags() string {
	var out []string
	add := func(flag, v string) {
		if v != "" {
			out = append(out, "--"+flag+" "+argText(v))
		}
	}
	if h.reason != v1.QuarantineReason_QUARANTINE_REASON_UNSPECIFIED {
		add("quarantine-reason", reasonWord(h.reason))
	}
	add("cause", h.cause)
	add("from-receiver", h.receiver)
	add("manufacturer", h.manufacturer)
	add("model", h.model)
	add("station", h.station)
	return strings.Join(out, " ")
}

// words say the filters in a sentence for the line under the heading.
func (h heldFilters) words() string {
	var out []string
	if h.reason != v1.QuarantineReason_QUARANTINE_REASON_UNSPECIFIED {
		out = append(out, "reason "+output.QuarantineReason(h.reason))
	}
	if h.cause != "" {
		out = append(out, "cause "+h.cause)
	}
	if h.receiver != "" {
		out = append(out, "receiver "+h.receiver)
	}
	if d := strings.TrimSpace(h.manufacturer + " " + h.model + " " + h.station); d != "" {
		out = append(out, "device "+d)
	}
	return strings.Join(out, ", ")
}

// reasonItems are every reason a file may be held for, as picker choices.
func reasonItems() []pickItem {
	items := []pickItem{{word: filterAny, desc: "every reason"}}
	nums := make([]int, 0, len(v1.QuarantineReason_name))
	for n := range v1.QuarantineReason_name {
		if n != 0 {
			nums = append(nums, int(n))
		}
	}
	sort.Ints(nums)
	for _, n := range nums {
		r := v1.QuarantineReason(n) //nolint:gosec // G115: a value of the enum's own table.
		items = append(items, pickItem{word: reasonWord(r), desc: quarantineWhy(r)})
	}
	return items
}

// causeItems are the causes a filter offers: the ones the server fixes on a
// record for a missing template and a lookup, and any a loaded record holds.
func causeItems(seen []row) []pickItem {
	words := map[string]string{causeNoTemplate: "an image that may carry burned-in text and no pixel template fits", "lookup_table": "a value that has no code in a lookup table"}
	for _, r := range seen {
		if f, ok := r.ref.(*v1.QuarantinedFile); ok {
			if c := f.GetDetails()["cause"]; c != "" && words[c] == "" {
				words[c] = "a cause seen on a held file"
			}
		}
	}
	keys := make([]string, 0, len(words))
	for k := range words {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	items := []pickItem{{word: filterAny, desc: "every cause"}}
	for _, k := range keys {
		items = append(items, pickItem{word: k, desc: words[k]})
	}
	return items
}

// newHeldFilterFlow reads the tenant's receivers, then opens the filter form.
func newHeldFilterFlow(c *ctx, tenant string, st *heldFilters, seen []row) tea.Cmd {
	return withChoices(c, tenant, "Filter the quarantine of "+clean(tenant), "nopacs quarantine list "+clean(tenant)+" "+st.flags(),
		choiceWant{receivers: true}, func(c *ctx, set choiceSet) screen { return newHeldFilterForm(c, tenant, st, set, seen) })
}

// newHeldFilterForm asks which files the list shows. A device filter is left
// out for a masked key, which the server refuses it; a file held for a value
// of the patient found in it keeps no device, so the device fields never find
// one, and the form says so.
func newHeldFilterForm(c *ctx, tenant string, st *heldFilters, set choiceSet, seen []row) formScreen {
	receivers := []pickItem{{word: filterAny, desc: "every receiver"}}
	for _, r := range set.receivers {
		receivers = append(receivers, pickItem{word: r})
	}
	preset := func(v string) string { return orWords(v, filterAny) }
	reason := filterAny
	if st.reason != v1.QuarantineReason_QUARANTINE_REASON_UNSPECIFIED {
		reason = reasonWord(st.reason)
	}
	fields := []formField{
		pickerField(lblFilterReason, "why the file was held", "reason", reasonItems(), reason),
		pickerField(lblFilterCause, "the cause the server fixed on the record", "cause", causeItems(seen), preset(st.cause)),
		pickerField(lblFilterReceiver, "the receiver the file arrived at", "receiver", receivers, preset(st.receiver)),
	}
	intro := []string{"The list shows the held files that match every filter given, and \"decide all shown\" decides exactly those."}
	if !c.acc.maskedKey() {
		fields = append(fields,
			filled(lblFilterMaker, "the device's Manufacturer, any case; empty: any", st.manufacturer),
			filled(lblFilterModel, "the device's Model Name; empty: any", st.model),
			filled(lblFilterStation, "the Station Name; empty: any", st.station))
		intro = append(intro, "A file held for a value of the patient found in it keeps no device on its record, so a device filter never finds it.")
	}
	f := formScreen{
		base: base{c.newID()}, heading: "Filter the quarantine of " + clean(tenant), intro: intro, fields: fields,
		verb: "filter", topic: topicQuarantine, refusal: true,
	}
	read := func(f formScreen) heldFilters {
		h := heldFilters{cause: f.valueOf(lblFilterCause), receiver: f.valueOf(lblFilterReceiver), manufacturer: f.valueOf(lblFilterMaker),
			model: f.valueOf(lblFilterModel), station: f.valueOf(lblFilterStation)}
		if h.cause == filterAny {
			h.cause = ""
		}
		if h.receiver == filterAny {
			h.receiver = ""
		}
		if w := f.valueOf(lblFilterReason); w != "" && w != filterAny {
			for n, name := range v1.QuarantineReason_name {
				if reasonWord(v1.QuarantineReason(n)) == w { //nolint:gosec // G115: a value of the enum's own table.
					h.reason = v1.QuarantineReason(n) //nolint:gosec // G115: a value of the enum's own table.
					_ = name
				}
			}
		}
		return h
	}
	f.cmdOf = func(f formScreen) string {
		return strings.TrimSpace("nopacs quarantine list " + clean(tenant) + " " + read(f).flags())
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		*st = read(f)
		note := "showing every held file"
		if st.any() {
			note = "filtered: " + st.words()
		}
		return backThen(1, note, nil), nil
	}
	return f
}

// deviceWords is the device a held file's record names, for a column: empty
// for a record that keeps none (a masked key's, or a file held for a value of
// the patient found in it).
func deviceWords(f *v1.QuarantinedFile) string {
	return strings.TrimSpace(f.GetDeviceManufacturer() + " " + f.GetDeviceModel())
}

// heldFiltersOf reads the filters back out of a list request, for the
// command that does the same.
func heldFiltersOf(r *v1.ListQuarantinedFilesRequest) heldFilters {
	return heldFilters{reason: r.GetReason(), cause: r.GetCause(), receiver: r.GetReceiver(), manufacturer: r.GetDeviceManufacturer(),
		model: r.GetDeviceModel(), station: r.GetDeviceStation()}
}
