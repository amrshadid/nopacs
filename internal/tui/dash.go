// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strconv"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file holds the panels a tenant's screen and its status share: what the
// tenant holds, its space, its DICOM nodes and what waits for a person. Each is
// a panelSpec, so a screen chooses which to show and the grid lays them out.

// keyOK says whether the screen offers a place by its registry key, so a
// panel names a place only when choosing it does something.
type keyOK func(key string) bool

// noKeys is keyOK for a screen that offers none of the tenant's keys.
func noKeys(string) bool { return false }

// pressHint is ": choose Name below" when the screen offers the place with
// the registry key, or nothing: the place is named, never its letter, because
// the screen is worked by the arrows.
func pressHint(ok keyOK, key, place string) string {
	if ok(key) {
		return ": choose " + place + " below"
	}
	return ""
}

// dotted puts a dot of a tone before text, colors the dot and wraps the text
// under itself within inner cells. The text says what the dot means, so it
// reads without color.
func dotted(c *ctx, t tone, text string, inner int) []string {
	return hangLines(c.st.paint(t, dotGlyph(t))+" ", text, inner)
}

// labelRow is a bold label padded to labelW, then its value wrapped under
// itself within inner cells.
func labelRow(c *ctx, label string, labelW int, value string, inner int) []string {
	return hangLines(c.st.bold(padRight(label, labelW))+"  ", value, inner)
}

// spaceTotal is what a storage's use is measured against: its capacity when
// one is set, else what it uses and has free, or 0 when neither is known or
// its use is withheld, so no bar is drawn for a use the answer left out.
func spaceTotal(s *v1.StorageStatus) int64 {
	switch {
	case s.GetCountsWithheld():
		return 0
	case s.GetCapacityBytes() > 0:
		return s.GetCapacityBytes()
	case s.FreeBytes != nil:
		return s.GetUsedBytes() + s.GetFreeBytes()
	}
	return 0
}

// spaceWords says a storage's use in numbers: used, of its capacity when it
// has one, and free, and whether it is nearly full; "use withheld" when the
// answer left its use out.
func spaceWords(s *v1.StorageStatus) string {
	v := output.Human(s.GetUsedBytes()) + " used"
	if s.GetCapacityBytes() > 0 {
		v = output.Human(s.GetUsedBytes()) + " of " + output.Human(s.GetCapacityBytes())
	}
	if s.GetCountsWithheld() {
		v = "use withheld"
		if s.GetCapacityBytes() > 0 {
			v += ", " + output.Human(s.GetCapacityBytes()) + " capacity"
		}
	}
	if s.FreeBytes != nil {
		v += ", " + output.Human(s.GetFreeBytes()) + " free"
	}
	if s.GetNearlyFull() {
		v += ", nearly full"
	}
	return v
}

// storageBar is a storage's use as one cell of a table: a bar against its
// capacity, or against what it uses and has free, with the bytes used; only
// the bytes when neither is known; a dash when its use is not known.
func storageBar(s *v1.StorageStatus) string {
	switch {
	case s == nil:
		return "-"
	case s.GetCountsWithheld():
		return "withheld"
	case spaceTotal(s) > 0:
		return percentBar(s.GetUsedBytes(), spaceTotal(s), barCells) + "  " + output.Human(s.GetUsedBytes())
	}
	return output.Human(s.GetUsedBytes()) + " used"
}

// storageUse words a storage's space on one line: its bar when its use can be
// measured, then the numbers, so the bar is never the only signal.
func storageUse(s *v1.StorageStatus) string {
	if total := spaceTotal(s); total > 0 {
		return percentBar(s.GetUsedBytes(), total, barCells) + "  " + spaceWords(s)
	}
	return spaceWords(s)
}

// meterRows draws a named measure as a bar line and the numbers under it, the
// name padded to nameW: "main  ███░░░░░░░ 30%" then the numbers. With no bar
// (nothing to measure against) the numbers stand beside the name.
func meterRows(c *ctx, name string, nameW int, bar, words string, t tone, inner int) []string {
	if bar == "" {
		return labelRow(c, name, nameW, words, inner)
	}
	if t != toneNone {
		bar = c.st.paint(t, bar)
	}
	return append([]string{c.st.bold(padRight(name, nameW)) + "  " + bar}, hangLines(strings.Repeat(" ", nameW+2), words, inner)...)
}

// holdsPanel is what the tenant holds, as aligned counts, and the receptions
// arriving now as bars by step.
func holdsPanel(c *ctx, st *v1.TenantStatus) panelSpec {
	return panelSpec{title: "Holds", lines: func(inner int) []string {
		n := st.GetCounts()
		switch {
		case st == nil:
			return []string{c.st.faint("reading the tenant's status")}
		case n == nil:
			return dotted(c, toneBad, "not read: the tenant's database does not answer", inner)
		case n.GetCountsWithheld():
			return hangLines("", output.CountsWithheld, inner)
		}
		cells := []barItem{{"Patients", n.GetPatients()}, {"Studies", n.GetStudies()}, {"Series", n.GetSeries()}, {"Instances", n.GetInstances()}}
		numW := func(items ...barItem) int {
			w := 0
			for _, it := range items {
				w = max(w, len(num(it.n)))
			}
			return w
		}
		// Each count starts where its column starts, as every number of the
		// program does; the padding after it keeps the second column aligned.
		cell := func(it barItem, numW int) string {
			return padRight(it.label, 9) + "  " + c.st.bold(num(it.n)) + strings.Repeat(" ", numW-len(num(it.n)))
		}
		// Each column is as wide as its own numbers, so two columns fit where one
		// width for both would not.
		leftW, rightW := numW(cells[0], cells[1]), numW(cells[2], cells[3])
		var lines []string
		if inner >= 9+2+leftW+4+9+2+rightW {
			// Two columns: what was received (patients, studies) on the left,
			// what it is made of (series, instances) on the right.
			lines = []string{cell(cells[0], leftW) + "    " + cell(cells[2], rightW), cell(cells[1], leftW) + "    " + cell(cells[3], rightW)}
		} else {
			all := numW(cells...)
			for _, it := range cells {
				lines = append(lines, cell(it, all))
			}
		}
		var steps []barItem
		for _, sc := range n.GetReceptionsInProgress() {
			steps = append(steps, barItem{output.ReceptionStep(sc.GetStep()), sc.GetReceptions()})
		}
		if len(steps) > 0 {
			lines = append(lines, c.st.bold("Arriving now, receptions by step"))
			lines = append(lines, barRows(steps, barCells)...)
		}
		return lines
	}}
}

// quotaRows draws a tenant's quota: a bar for each bound it has, with the
// numbers and its state; "no quota set" with what is counted when it has none;
// then what its purges give back and the warning it stands under.
func quotaRows(c *ctx, q *v1.TenantQuota, nameW, inner int) []string {
	if q == nil {
		return nil
	}
	state := output.QuotaState(q.GetState())
	t := quotaTone(q)
	if q.GetCountsWithheld() {
		return labelRow(c, "Quota", nameW, output.Quota(q), inner)
	}
	var lines []string
	if q.GetBytesBound() > 0 {
		lines = append(lines, meterRows(c, "Quota", nameW, percentBar(q.GetUsedBytes(), q.GetBytesBound(), barCells),
			output.Human(q.GetUsedBytes())+" of "+output.Human(q.GetBytesBound())+", "+state, t, inner)...)
	}
	if q.GetInstancesBound() > 0 {
		label := "Files"
		if q.GetBytesBound() <= 0 {
			label = "Quota"
		}
		lines = append(lines, meterRows(c, label, nameW, percentBar(q.GetUsedInstances(), q.GetInstancesBound(), barCells),
			num(q.GetUsedInstances())+" of "+num(q.GetInstancesBound())+" instances, "+state, t, inner)...)
	}
	if len(lines) == 0 {
		lines = append(lines, labelRow(c, "Quota", nameW, "no quota set ("+output.Human(q.GetUsedBytes())+", "+num(q.GetUsedInstances())+" instances counted)", inner)...)
	}
	if purge := output.QuotaPurge(q); purge != "" {
		lines = append(lines, hangLines(strings.Repeat(" ", nameW+2), "to purge: "+purge, inner)...)
	}
	return lines
}

// quotaTone is how a quota's state is meant: orange past its warning, red at
// its bound, none under it.
func quotaTone(q *v1.TenantQuota) tone {
	switch q.GetState() {
	case v1.QuotaState_QUOTA_STATE_WARNED:
		return toneWarn
	case v1.QuotaState_QUOTA_STATE_REACHED:
		return toneBad
	}
	return toneNone
}

// spacePanel is each storage's use as a bar with its numbers, then the
// tenant's quota. With detail set each storage also says its tier, whether it
// is a replica, its encryption and how much of it the scrub has proven.
func spacePanel(c *ctx, st *v1.TenantStatus, q *v1.TenantQuota, detail bool) panelSpec {
	return panelSpec{title: "Space", lines: func(inner int) []string {
		if st == nil {
			return []string{c.st.faint("reading the tenant's status")}
		}
		nameW := 5
		for _, s := range st.GetStorages() {
			nameW = max(nameW, width(clean(s.GetStorage())))
		}
		nameW = min(nameW, max(inner/3, 5))
		var lines []string
		for _, s := range st.GetStorages() {
			t := toneNone
			if s.GetNearlyFull() {
				t = toneWarn
			}
			bar := ""
			if total := spaceTotal(s); total > 0 {
				bar = percentBar(s.GetUsedBytes(), total, barCells)
			}
			lines = append(lines, meterRows(c, trunc(clean(s.GetStorage()), nameW), nameW, bar, spaceWords(s), t, inner)...)
			if detail {
				lines = append(lines, storageFacts(c, s, nameW, inner)...)
			}
		}
		if len(st.GetStorages()) == 0 && st.GetCounts() != nil {
			lines = append(lines, "no storage yet")
		}
		return append(lines, quotaRows(c, q, nameW, inner)...)
	}}
}

// storageFacts are the lines of a storage the status adds under its bar: its
// tier and what it copies, its encryption, the scrub's reach, and a switch in
// progress, which stops its receivers.
func storageFacts(c *ctx, s *v1.StorageStatus, nameW, inner int) []string {
	pad := strings.Repeat(" ", nameW+2)
	v := output.StorageTier(s.GetTier()) + " tier"
	if s.GetReplicaOf() != "" {
		v += ", replica of " + clean(s.GetReplicaOf())
	}
	lines := hangLines(pad, v, inner)
	lines = append(lines, hangLines(pad, "encrypted at rest: "+output.Encryption(s.GetEncryptionAtRest(), s.GetEncryptionAlgorithm()), inner)...)
	if cv := s.GetCoverage(); cv != nil {
		lines = append(lines, hangLines(pad, "scrubbed: "+output.Coverage(cv), inner)...)
	}
	if s.GetSwitching() {
		lines = append(lines, hangLines(pad, c.st.warn("switching:")+" its receivers refuse new data", inner)...)
	}
	return lines
}

// nodeLine is one DICOM node in a panel: its direction, name and state, then
// where it is, on the same line when it fits and under it when it does not.
func nodeLine(c *ctx, way, name string, nameW int, health, where string, inner int) []string {
	head := padRight(way, 3) + " " + c.st.bold(padRight(trunc(clean(name), nameW), nameW)) + "  "
	state := c.st.state(withDot(health))
	if where != "" && width(head)+width(state)+2+width(where) <= inner {
		return []string{head + state + "  " + c.st.faint(where)}
	}
	lines := hangLines(head, state, inner)
	if where != "" {
		lines = append(lines, hangLines("    ", c.st.faint(where), inner)...)
	}
	return lines
}

// nodeWhere says where a node is in a few words: a DICOM receiver's AE title
// and port, a sender's AE title and peer, or the kind of a receiver that has no
// port.
func nodeWhere(n nodeRef) string {
	switch {
	case n.node != nil:
		return nodeAddress(n.node)
	case n.receiver.GetDimse() != nil:
		d := n.receiver.GetDimse()
		v := "AE " + d.GetAeTitle() + ", port " + itoa(int64(d.GetPort()))
		if b := d.GetBindAddress(); b != "" {
			v += " on " + b
		}
		return v
	case n.receiver.GetStow() != nil:
		return "DICOMweb (STOW-RS)"
	case n.receiver.GetImporter() != nil:
		return "import from " + n.receiver.GetImporter().GetRoot()
	case n.sender.GetDimse() != nil:
		d := n.sender.GetDimse()
		return "AE " + d.GetCalledAeTitle() + " at " + d.GetHost() + ":" + itoa(int64(d.GetPort()))
	case n.sender.GetStow() != nil:
		return output.PeerURL(n.sender.GetStow().GetUrl(), n.sender.GetStow().GetUrlWithheld())
	}
	return ""
}

// maxPanelNodes is how many nodes the nodes panel lists before it says how
// many more there are.
const maxPanelNodes = 6

// shortPanelNodes is how many nodes the tenant screen lists on a terminal too
// short for more: each takes two lines, and the places of the tenant below the
// panels must stay on the screen, so the rest are counted ("+N more") and the
// nodes screen lists them.
const shortPanelNodes = 2

// tallTenantHeight is the terminal height from which the tenant screen has the
// room to give each node two lines.
const tallTenantHeight = 34

// tenantNodesShown is how many nodes the tenant screen's panel lists at the
// terminal's height.
func tenantNodesShown(c *ctx) int {
	if c.h < tallTenantHeight {
		return shortPanelNodes
	}
	return maxPanelNodes
}

// nodesPanel is the tenant's DICOM nodes, receivers (in) and senders (out),
// each with its state and, when the node list has been read, its AE title and
// address; before that, the receivers and senders of the status.
func nodesPanel(c *ctx, st *v1.TenantStatus, nodes []row, loaded bool, ok keyOK, limit int, oneLine bool) panelSpec {
	return panelSpec{title: "Nodes", lines: func(inner int) []string {
		type entry struct{ way, name, health, where string }
		var es []entry
		if loaded {
			for _, r := range nodes {
				n, _ := r.ref.(nodeRef)
				way := "in"
				if n.sender != nil {
					way = "out"
				}
				es = append(es, entry{way, n.name(), nodeHealth(n), clean(nodeWhere(n))})
			}
		} else {
			for _, r := range st.GetReceivers() {
				h := output.ReceiverHealth(r.GetHealth())
				if r.GetAnyCaller() {
					h += ", admits any caller"
				}
				es = append(es, entry{"in", r.GetReceiver(), h, ""})
			}
			for _, s := range st.GetSenders() {
				es = append(es, entry{"out", s.GetSender(), output.SenderHealth(s.GetHealth()), ""})
			}
		}
		if len(es) == 0 {
			if st == nil && !loaded {
				return []string{c.st.faint("reading the tenant's nodes")}
			}
			return hangLines("", "no receiver or sender yet"+pressHint(ok, "N", "nodes"), inner)
		}
		nameW := 4
		for _, e := range es {
			nameW = max(nameW, width(clean(e.name)))
		}
		nameW = min(nameW, max(inner/3, 6))
		var lines []string
		for i, e := range es {
			if i == limit {
				lines = append(lines, c.st.faint("+"+strconv.Itoa(len(es)-i)+" more"+pressHint(ok, "N", "nodes")))
				break
			}
			where := e.where
			if oneLine {
				// On a short terminal a node takes one line: where it is stays
				// on the nodes screen.
				where = ""
			}
			lines = append(lines, nodeLine(c, e.way, e.name, nameW, clean(e.health), where, inner)...)
		}
		return lines
	}}
}

// waitingPanel is what waits for a person: files held in quarantine, a quota
// past its warning, scrub findings, corrections to resolve, retention that is
// due or paused, and deletes waiting for their purge, each with its dot and
// the key that opens it. A thing that waits has an orange or red dot; when
// nothing does, the panel says so with a green one.
func waitingPanel(c *ctx, st *v1.TenantStatus, q *v1.TenantQuota, ok keyOK) panelSpec {
	return panelSpec{title: "Waiting", lines: func(inner int) []string {
		if st == nil {
			return []string{c.st.faint("reading the tenant's status")}
		}
		n := st.GetCounts()
		if n == nil {
			return dotted(c, toneBad, "not known: the tenant's database does not answer", inner)
		}
		var lines []string
		add := func(t tone, text string) { lines = append(lines, dotted(c, t, text, inner)...) }
		waits := false
		if held := n.GetQuarantinedFiles(); held > 0 {
			decide := ", wait for a decision"
			if ok("h") {
				decide = ": choose quarantine below to decide"
			}
			add(toneWarn, num(held)+" file(s) in quarantine, "+output.Human(n.GetQuarantinedBytes())+decide)
			waits = true
		} else {
			add(toneGood, "no file held in quarantine")
		}
		if warn := output.QuarantineWarning(st.GetQuarantine()); warn != "" {
			add(toneWarn, warn)
		}
		if warn := output.QuotaWarning(q); warn != "" {
			add(quotaTone(q), strings.TrimPrefix(warn, "WARNING: "))
			waits = true
		}
		var findings int64
		for _, f := range st.GetOpenFindings() {
			findings += f.GetFindings()
		}
		if findings > 0 {
			add(toneBad, num(findings)+" scrub finding(s) hold"+pressHint(ok, "f", "findings"))
			waits = true
		}
		if u := st.GetUnresolvedCorrections(); u > 0 {
			add(toneWarn, num(u)+" correction(s) wait for an admin"+pressHint(ok, "x", "corrections"))
			waits = true
		}
		if rs := st.GetRetention(); rs != nil {
			switch {
			case rs.GetPaused():
				add(toneBad, "retention paused: "+rs.GetPauseReason()+pressHint(ok, "i", "retention"))
				waits = true
			case rs.GetStudiesDue() > 0:
				add(toneWarn, num(rs.GetStudiesDue())+" studies due for disposal"+pressHint(ok, "i", "retention"))
				waits = true
			}
		}
		if d := st.GetPendingDeletions(); d > 0 {
			add(toneOff, num(d)+" delete(s) wait for their purge, "+output.Human(st.GetPendingDeletionBytes()))
		}
		if st.GetCountsWithheld() {
			add(toneOff, "scrub findings, corrections, studies due and deletes waiting are "+output.CountsWithheld)
		}
		if !waits {
			add(toneGood, "nothing else waits for a decision")
		}
		return lines
	}}
}
