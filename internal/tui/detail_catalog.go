package tui

import (
	"strconv"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file draws the screens of what the archive holds and who reaches it as
// panels: a series, a key, a pixel template, a transfer and the values of a
// search's facet.

// seriesPanels are the panels of a series: the series it is, its size, where it
// is kept and when, and its identifiers, which take the whole width.
func seriesPanels(c *ctx, s *v1.Series) []panelSpec {
	w := s.GetValuesWithheld()
	// The stable id first: what a platform keeps, since a label may change;
	// a masked key is shown it too, as it is never a value of the data.
	ids := rowsPanel(c, "Identifiers", []pair{{"ID", s.GetId()}, {"Series UID", output.Value(w, s.GetSeriesInstanceUid())},
		{"Manifest", s.GetManifestSha256()}})
	ids.wide = true
	return []panelSpec{
		rowsPanel(c, "Series", []pair{{"Description", output.Value(w, s.GetSeriesDescription())}, {"Modality", output.Value(w, s.GetModality())},
			{"Number", seriesText(s)}}),
		rowsPanel(c, "Size", []pair{{"Instances", num(s.GetInstanceCount())}, {"Size", output.Human(s.GetSizeBytes())}}),
		rowsPanel(c, "Kept", []pair{{"Storage", s.GetStorage()}, {"Receiver", s.GetReceiver()}}),
		rowsPanel(c, "Dates", madePairsAs(c, "Archived", s.GetArchiveTime(), s.GetUpdateTime())),
		ids,
	}
}

// keyPanels are the panels of a key: who holds it and what it may do, its
// lifetime as a bar against its expiry, and the limits on where it is used.
// roles is the words of its grants, or that they are being read.
func keyPanels(c *ctx, k *v1.Key, roles string) []panelSpec {
	now := c.now()
	last := "never"
	if k.GetLastUseTime() != nil {
		last = whenText(c, k.GetLastUseTime())
		if addr := k.GetLastUseAddress(); addr != "" {
			last += " from " + addr
		}
	}
	expires := "never: it works until it is revoked"
	var meters []meter
	if k.GetExpireTime() != nil {
		expires = k.GetExpireTime().AsTime().In(c.loc).Format("2006-01-02 15:04") + " (" + expiryWords(k, now) + ")"
		if k.GetCreateTime() != nil && k.GetRevokeTime() == nil {
			made, end := k.GetCreateTime().AsTime(), k.GetExpireTime().AsTime()
			t := toneNone
			if _, soon := keyExpiresSoon(k, now); soon {
				t = toneWarn
			}
			meters = append(meters, meter{"Lifetime", percentBar(int64(now.Sub(made)), int64(end.Sub(made)), barCells),
				"used of its " + spanWords(end.Sub(made)), t})
		}
	}
	warning := ""
	if left, soon := keyExpiresSoon(k, now); soon {
		warning = "expires in " + left + "; press w to renew it before then: a successor takes over and this key stops after an overlap"
	}
	cert := k.GetClientCertSha256()
	if cert != "" {
		cert = "sha256 " + cert
	}
	networks := strings.Join(k.GetNetworks(), ", ")
	dates := []pair{{"Created", whenText(c, k.GetCreateTime())}, {"Expires", expires}, {"Last used", last}, {"Revoked", whenText(c, k.GetRevokeTime())},
		{"Warning", warning}}
	limits := rowsPanel(c, "Where it works", []pair{{"Networks", orWords(networks, "any address")}, {"Client cert", orWords(cert, "none asked")},
		{"Successor", k.GetSuccessorId()}})
	limits.wide = cert != ""
	return []panelSpec{
		rowsPanel(c, "Key", []pair{{"Holder", k.GetHolder()}, {"Status", output.KeyStatus(k, now)}, {"Roles", roles}}),
		rowsPanel(c, "Lifetime", nil, func(inner int) []string { return measureRows(c, meters, dates, inner) }),
		limits,
	}
}

// templatePanels are the panels of a pixel template: the device and image it
// matches and the rectangles it blanks, one a row.
func templatePanels(c *ctx, t *v1.PixelTemplate) []panelSpec {
	var rects []string
	for _, r := range t.GetRectangles() {
		rects = append(rects, rectsText([]*v1.PixelRectangle{r}))
	}
	return []panelSpec{
		rowsPanel(c, "Device", []pair{{"Manufacturer", t.GetManufacturer()}, {"Model", t.GetModel()}, {"SOP class", orWords(t.GetSopClass(), "any")}}),
		rowsPanel(c, "Image", []pair{{"Size", itoa(int64(t.GetColumns())) + " columns by " + itoa(int64(t.GetRows())) + " rows"}}),
		rowsPanel(c, "Blanks", nil, listRows(c, strconv.Itoa(len(rects))+" rectangle(s): x, y, width, height", rects, "none")),
	}
}

// transferPanels are the panels of a transfer: its instances confirmed in the
// target as a bar, where it goes and the step it has reached, and its timing.
func transferPanels(c *ctx, t *v1.Transfer) []panelSpec {
	j, n, it := t.GetJob(), t.GetJob().GetCounts(), t.GetItems()
	total := it.GetConfirmed() + it.GetCopied() + it.GetListed() + it.GetFailed()
	progress := func(inner int) []string {
		return measureRows(c, []meter{{"Confirmed", percentBar(it.GetConfirmed(), total, barCells),
			num(it.GetConfirmed()) + " of " + num(total) + " instances found in the target", toneNone}},
			[]pair{{"Copied", num(it.GetCopied()) + " not yet found"}, {"Waiting", num(it.GetListed()) + " not yet copied"}, {"Failed", num(it.GetFailed())},
				{"Size", output.Human(n.GetBytes())}}, inner)
	}
	source := ""
	if t.GetMove() {
		source = orWords(t.GetDeleteCorrectionId(), "deleted once every instance is confirmed")
	}
	return []panelSpec{
		{title: "Progress", lines: progress},
		rowsPanel(c, "Transfer", []pair{{"What", transferWhat(t)}, {"As a", transferMode(t.GetMove())}, {"To tenant", t.GetTargetTenant()},
			{"Through", t.GetReceiver()}, {"Source", source}}),
		rowsPanel(c, "State", []pair{{"State", output.JobState(j.GetState())}, {"Step", transferWord(t.GetStep())}, {"Reason", t.GetReason()},
			{"Ended because", j.GetReason()}}),
		rowsPanel(c, "Timing", append(jobTimingPairs(c, j), pair{"Made by", keyWords(j.GetCreatedByKeyId())})),
	}
}

// facetPanels are the values of a search's facet whole, each a bar of how
// many rows hold it, with the count beside it.
func facetPanels(c *ctx, st searchState) []panelSpec {
	return []panelSpec{{title: "Values", lines: func(inner int) []string {
		if len(st.facet) == 0 {
			return dotted(c, toneNone, "none: no row held the attribute", inner)
		}
		items := make([]barItem, 0, len(st.facet))
		for _, v := range st.facet {
			items = append(items, barItem{orWords(clean(v.GetValue()), "(empty)"), v.GetCount()})
		}
		return barRows(items, barCells)
	}}}
}
