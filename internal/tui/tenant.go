package tui

import (
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// itoa writes n in decimal.
func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// tenantActions are the keys of a tenant's screen that open what it holds:
// its status, storages, receivers, senders, jobs, receptions and quarantined
// files. The key for jobs is not j: on a detail screen j scrolls.
func tenantActions(c *ctx, name string) []action {
	open := func(make func(c *ctx, tenant string) (screen, tea.Cmd)) func(c *ctx, _ screen, _ any) tea.Cmd {
		return func(c *ctx, _ screen, _ any) tea.Cmd {
			s, cmd := make(c, name)
			return push(s, cmd)
		}
	}
	return []action{
		{key: "t", help: "status", need: v1.Role_ROLE_READER, do: open(newStatus)},
		{key: "o", help: "storages", need: v1.Role_ROLE_READER, do: open(newStorageList)},
		{key: "N", help: "nodes", need: v1.Role_ROLE_READER, do: open(newNodeList)},
		{key: "r", help: "receivers", need: v1.Role_ROLE_READER, do: open(newReceiverList)},
		{key: "n", help: "senders", need: v1.Role_ROLE_READER, do: open(newSenderList)},
		{key: "w", help: "jobs", need: v1.Role_ROLE_READER, do: open(newJobList)},
		{key: "e", help: "receptions", need: v1.Role_ROLE_READER, do: open(newReceptionList)},
		{key: "h", help: "quarantine", need: v1.Role_ROLE_READER, do: open(newQuarantineList)},
		{key: "c", help: "catalog", need: v1.Role_ROLE_READER, do: open(newSubjectList)},
		{key: "b", help: "replicas", need: v1.Role_ROLE_READER, do: open(newReplicaList)},
		{key: "y", help: "transfers", need: v1.Role_ROLE_OPERATOR, do: open(newTransferList)},
		{key: "i", help: "retention", need: v1.Role_ROLE_READER, do: open(newRuleList)},
		{key: "l", help: "holds", need: v1.Role_ROLE_OPERATOR, do: open(newHoldList)},
		{key: "x", help: "corrections", need: v1.Role_ROLE_OPERATOR, do: open(newCorrectionList)},
		{key: "f", help: "findings", need: v1.Role_ROLE_OPERATOR, do: open(newFindingList)},
		{key: "p", help: "profiles", need: v1.Role_ROLE_OPERATOR, do: open(newProfileList)},
		{key: "m", help: "search", need: v1.Role_ROLE_READER, do: open(newSearchAttributes)},
		{key: "u", help: "coverage", need: v1.Role_ROLE_OPERATOR, do: open(newCoverage)},
		{key: "z", help: "pixel templates", need: v1.Role_ROLE_OPERATOR, do: open(newTemplateList)},
		{key: "v", help: "audit seal", need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, _ any) tea.Cmd {
			s, cmd := newSealVerify(c, tenantScope(name))
			return push(s, cmd)
		}},
	}
}

// allowed keeps the keys of a tenant's screen that the caller's grants allow:
// a key that asks a role on the tenant, or on the installation, the caller does
// not hold is left out, so a reader is not offered what only an admin may do.
func allowed(c *ctx, tenant string, actions []action) []action {
	var out []action
	for _, a := range actions {
		switch {
		case a.plain && c.acc.maskedKey():
		case a.installation && !c.acc.onInstallation(v1.Role_ROLE_ADMIN):
		case a.need != 0 && !c.acc.onTenant(tenant, a.need):
		default:
			out = append(out, a)
		}
	}
	return out
}

// ---- status ----

// statusScreen is a tenant's status, refreshed from its event stream: each
// event the tenant commits makes the screen ask for the status again, so
// what it shows follows the archive without a key being pressed. The stream
// is a call the screen does not wait for; leaving the screen stops it.
type statusScreen struct {
	detailScreen
	tenant string
	// cursor is where the stream follows from: the status's event cursor,
	// then the last event's.
	cursor string
	// following says a stream is open.
	following bool
	// gate holds back the reads events cause, so none is lost or doubled.
	gate eventGate
}

// newStatus makes a tenant's status screen and asks for the status.
func newStatus(c *ctx, tenant string) (screen, tea.Cmd) {
	d := detailScreen{base: base{c.newID()}, heading: "Status of " + clean(tenant), ref: &v1.TenantStatus{Tenant: tenant}, loading: true}
	d.body = statusBody
	d.topic = topicStatus
	d.autoRefresh = c.refresh > 0
	d.crumbText = "status"
	d.cmd = "nopacs tenant status " + clean(tenant)
	d.refetch = func(c *ctx, id int, _ any) tea.Cmd { return getStatus(c, id, tenant) }
	s := statusScreen{detailScreen: d, tenant: tenant}
	return s, getStatus(c, s.id, tenant)
}

// update applies a message: a status starts the stream once, an event
// asks for the status again and follows on, a stream that ended follows
// again after a wait; the rest is the detail screen's.
func (s statusScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case detailMsg:
		st, _ := msg.ref.(*v1.TenantStatus)
		s.ref, s.loading = st, false
		s.updated = c.now()
		if !s.following && st.GetEventCursor() != "" {
			s.cursor, s.following = st.GetEventCursor(), true
			return s, followEvents(c, s.id, s.tenant, s.cursor)
		}
		return s, nil
	case eventSeenMsg:
		s.cursor = msg.cursor
		follow := followEvents(c, s.id, s.tenant, s.cursor)
		if c.paused {
			return s, follow
		}
		var now bool
		var wait tea.Cmd
		s.gate, now, wait = s.gate.arrive(c, s.id, s.loading)
		if !now {
			return s, tea.Batch(follow, wait)
		}
		s.loading = true
		return s, tea.Batch(getStatus(c, s.id, s.tenant), follow)
	case flushMsg:
		var now bool
		var wait tea.Cmd
		s.gate, now, wait = s.gate.flush(c, s.id, !c.paused, s.loading)
		if !now {
			return s, wait
		}
		s.loading = true
		return s, getStatus(c, s.id, s.tenant)
	case streamEndedMsg:
		s.following = false
		if c.refresh <= 0 {
			// Screens do not refresh themselves (Options.NoRefresh).
			return s, nil
		}
		id := s.id
		return s, tea.Tick(followAgainAfter, func(time.Time) tea.Msg { return tickMsg{to: id} })
	case tickMsg:
		if s.following || s.cursor == "" {
			return s, nil
		}
		s.following = true
		return s, followEvents(c, s.id, s.tenant, s.cursor)
	}
	next, cmd := s.detailScreen.update(c, msg)
	if d, ok := next.(detailScreen); ok {
		s.detailScreen = d
		return s, cmd
	}
	return next, cmd
}

// statusBody draws a status as a dashboard: the database's state on one line,
// then panels of what the tenant holds and how fast files move, its space in
// full, its receivers and senders, its replicas and retention, and what waits.
func statusBody(c *ctx, ref any) []string {
	st, _ := ref.(*v1.TenantStatus)
	lines := []string{c.st.bold("Database") + "  " + c.st.state(withDot(output.State(st.GetDatabaseState())))}
	panels := []panelSpec{holdsPanel(c, st), flowPanel(c, st), spacePanel(c, st, st.GetQuota(), true), nodesPanel(c, st, nil, false, noKeys)}
	if len(st.GetReplicas()) > 0 || st.GetRetention() != nil {
		panels = append(panels, carePanel(c, st))
	}
	panels = append(panels, waitingPanel(c, st, st.GetQuota(), noKeys))
	return append(lines, panelGrid(c, panels, c.w)...)
}

// flowPanel is how fast files move through the tenant now, and how much waits
// in the incoming area against its limit.
func flowPanel(c *ctx, st *v1.TenantStatus) panelSpec {
	return panelSpec{title: "Flow", lines: func(inner int) []string {
		rate := func(files, bytes float64) string {
			return strconv.FormatFloat(files, 'f', 1, 64) + " files/s, " + output.Human(int64(bytes)) + "/s"
		}
		tp := st.GetThroughput()
		lines := labelRow(c, "Received", 8, rate(tp.GetFilesReceivedPerSecond(), tp.GetBytesReceivedPerSecond()), inner)
		lines = append(lines, labelRow(c, "Archived", 8, rate(tp.GetFilesArchivedPerSecond(), tp.GetBytesArchivedPerSecond()), inner)...)
		in := st.GetCounts().GetIncomingBytes()
		if limit := st.GetIncomingLimitBytes(); limit > 0 {
			return append(lines, meterRows(c, "Incoming", 8, percentBar(in, limit, barCells), output.Human(in)+" of the "+output.Human(limit)+" limit", toneNone, inner)...)
		}
		return append(lines, labelRow(c, "Incoming", 8, output.Human(in)+" not yet archived, no limit set", inner)...)
	}}
}

// carePanel is each replica as a bar of the scans it holds in step, and where
// retention stands.
func carePanel(c *ctx, st *v1.TenantStatus) panelSpec {
	return panelSpec{title: "Replicas and retention", lines: func(inner int) []string {
		nameW := 9
		for _, r := range st.GetReplicas() {
			nameW = max(nameW, width(clean(r.GetReplica())))
		}
		nameW = min(nameW, max(inner/3, 6))
		var lines []string
		for _, r := range st.GetReplicas() {
			lines = append(lines, replicaMeter(c, r, nameW, inner)...)
		}
		if rs := st.GetRetention(); rs != nil {
			v := num(rs.GetRules()) + " rule(s), " + num(rs.GetSessionsDue()) + " session(s) due, " + num(rs.GetActiveHolds()) + " hold(s)"
			if rs.GetPaused() {
				v += ", " + c.st.bad("paused") + ": " + rs.GetPauseReason()
			}
			lines = append(lines, labelRow(c, "Retention", nameW, v, inner)...)
		}
		return lines
	}}
}

// replicaMeter draws a replica as a bar of its scans in step out of all it
// should hold, with the numbers under it.
func replicaMeter(c *ctx, r *v1.ReplicaStatus, nameW, inner int) []string {
	total := r.GetScansInStep() + r.GetScansPending() + r.GetScansCopying()
	t := toneGood
	if r.GetScansPending()+r.GetScansCopying() > 0 {
		t = toneWarn
	}
	if r.GetScansDamaged() > 0 {
		t = toneBad
	}
	words := num(r.GetScansInStep()) + " of " + num(total) + " scans in step, copy of " + clean(r.GetPrimary())
	if r.GetScansDamaged() > 0 {
		words += ", " + num(r.GetScansDamaged()) + " damaged"
	}
	bar := ""
	if total > 0 {
		bar = percentBar(r.GetScansInStep(), total, barCells)
	}
	return meterRows(c, trunc(clean(r.GetReplica()), nameW), nameW, bar, words, t, inner)
}

// ---- storages, receivers, receptions ----

// newStorageList makes the list of a tenant's storages.
func newStorageList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicStorages, "Storages of "+clean(tenant), []column{{"NAME", 8, 40}, {"TYPE", 9, 9}, {"LOCATION", 12, 60}, {"CAPACITY", 8, 12}, {"SPACE USED", 10, 28}},
		"no storage yet; \"nopacs storage add\" makes one")
	l.cmd = "nopacs storage list " + clean(tenant) + "   (and: nopacs storage status " + clean(tenant) + ")"
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return storagesPage(c, l.id, l.gen, token, tenant) }
	l.paneRows, l.pane = 8, func(c *ctx, l listScreen, sel *row) []string {
		if sel == nil {
			return nil
		}
		sr, _ := sel.ref.(storageRef)
		return paneCard(c, l.paneRoom(c), sr.storage.GetName(), storagePairs(c, sr, false))
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		sr, _ := r.ref.(storageRef)
		d := detailScreen{base: base{c.newID()}, heading: "Storage " + clean(sr.storage.GetName()), ref: sr, pairs: func(c *ctx, ref any) []pair {
			sr, _ := ref.(storageRef)
			return storagePairs(c, sr, true)
		}}
		return push(d, nil)
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// storageRef is what a row of the storages list stands for: the storage, and
// its use from the tenant's status, nil when the status could not be read.
type storageRef struct {
	storage *v1.Storage
	use     *v1.StorageStatus
}

// storagePairs are the lines of a storage: where it is, its space as a bar
// with the numbers, and with whole set its tier, what it copies, its
// encryption and when it was made.
func storagePairs(c *ctx, sr storageRef, whole bool) []pair {
	st := sr.storage
	capacity := "no limit"
	if st.GetCapacityBytes() > 0 {
		capacity = output.Bytes(st.GetCapacityBytes())
	}
	space := "not known: the tenant's status could not be read"
	if sr.use != nil {
		space = storageUse(sr.use)
	}
	ps := []pair{{"Type", output.StorageType(st)}, {"Location", output.StorageWhere(st)}, {"Space", space}, {"Capacity", capacity},
		{"Tier", output.StorageTier(st.GetTier())}, {"Replica of", output.Dash(st.GetReplicaOf())}}
	if !whole {
		return ps
	}
	ps = append([]pair{{"Name", st.GetName()}}, ps...)
	if sr.use != nil {
		ps = append(ps, pair{"Encrypted", output.Encryption(sr.use.GetEncryptionAtRest(), sr.use.GetEncryptionAlgorithm())})
		if cv := sr.use.GetCoverage(); cv != nil {
			ps = append(ps, pair{"Scrubbed", output.Coverage(cv)})
		}
	}
	return append(ps, pair{"Created", output.Time(st.GetCreateTime(), c.loc)})
}

// newReceiverList makes the list of a tenant's receivers, with their
// health.
func newReceiverList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicReceivers, "Receivers of "+clean(tenant), []column{{"NAME", 8, 40}, {"PORT", 5, 5}, {"AE TITLE", 8, 16}, {"STORAGE", 8, 40}, {"HEALTH", 6, 60}},
		"no receiver yet; \"nopacs receiver add\" makes one")
	l.live = true
	l.crumbText = "receivers"
	l.cmd = "nopacs receiver list " + clean(tenant)
	l.paneRows, l.pane = 8, receiverPane
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return receiversPage(c, l.id, l.gen, token, tenant) }
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		rc, _ := r.ref.(*v1.Receiver)
		return push(newReceiverDetail(c, tenant, rc), nil)
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// newReceiverDetail makes the screen of one receiver: its settings, who may
// send to it and its health, with keys to its routes and the versions of its
// rule set.
func newReceiverDetail(c *ctx, tenant string, rc *v1.Receiver) screen {
	d := detailScreen{base: base{c.newID()}, heading: "Receiver " + clean(rc.GetName()), ref: rc, pairs: func(c *ctx, ref any) []pair {
		rc, _ := ref.(*v1.Receiver)
		if im := rc.GetImporter(); im != nil {
			// An import receiver holds no listener: its root and layout.
			return []pair{{"Name", rc.GetName()}, {"Type", "import"}, {"Enabled", yesNoWord(rc.GetEnabled())},
				{"Health", output.ReceiverHealth(rc.GetHealth())}, {"Root", im.GetRoot()},
				{"Layout", strings.ToLower(strings.TrimPrefix(im.GetLayout().String(), "IMPORT_LAYOUT_"))}, {"Storage", rc.GetStorage()}}
		}
		if st := rc.GetStow(); st != nil {
			keys := "no key: none is listed"
			if n := len(st.GetKeyIds()); n > 0 {
				keys = itoa(int64(n)) + " key(s)"
			}
			return []pair{{"Name", rc.GetName()}, {"Type", "stow"}, {"Enabled", yesNoWord(rc.GetEnabled())},
				{"Health", output.ReceiverHealth(rc.GetHealth())}, {"Takes", keys}, {"Storage", rc.GetStorage()}}
		}
		dm := rc.GetDimse()
		callers := "nobody: no caller is listed"
		if dm.GetAnyCaller() {
			callers = "any caller"
		} else if n := len(dm.GetAllowedCallers().GetRules()); n > 0 {
			callers = itoa(int64(n)) + " rule(s)"
		}
		return []pair{{"Name", rc.GetName()}, {"Enabled", yesNoWord(rc.GetEnabled())}, {"Health", output.ReceiverHealth(rc.GetHealth())},
			{"Port", itoa(int64(dm.GetPort()))}, {"AE title", dm.GetAeTitle()}, {"Admits", callers}, {"Storage", rc.GetStorage()}}
	}}
	d.topic = topicReceivers
	d.cmd = "nopacs receiver show " + clean(tenant) + " " + clean(rc.GetName())
	d.actions = []action{{key: "u", help: "routes", do: func(c *ctx, _ screen, ref any) tea.Cmd {
		rc, _ := ref.(*v1.Receiver)
		s, cmd := newRouteList(c, tenant, rc.GetName())
		return push(s, cmd)
	}}, {key: "v", help: "versions", do: func(c *ctx, _ screen, ref any) tea.Cmd {
		rc, _ := ref.(*v1.Receiver)
		s, cmd := newRuleSetList(c, tenant, rc.GetName())
		return push(s, cmd)
	}}}
	return d
}

// newReceptionList makes the list of a tenant's receptions, newest first.
func newReceptionList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicReceptions, "Receptions of "+clean(tenant), []column{{"ID", 8, 26}, {"RECEIVER", 8, 40}, {"STEP", 8, 12},
		{"RECEIVED", 8, 8}, {"ARCHIVED", 8, 8}, {"QUARANTINED", 11, 11}, {"STARTED", 8, 19}},
		"no reception yet")
	l.live = true
	l.watch = tenant
	l.crumbText = "receptions"
	l.cmd = "nopacs reception list " + clean(tenant)
	l.paneRows, l.pane = 7, receptionPane
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return receptionsPage(c, l.id, l.gen, token, tenant) }
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		rc, _ := r.ref.(*v1.Reception)
		d := detailScreen{base: base{c.newID()}, heading: "Reception " + clean(rc.GetId()), ref: rc, pairs: func(c *ctx, ref any) []pair {
			rc, _ := ref.(*v1.Reception)
			n := rc.GetCounts()
			ps := []pair{{"Id", rc.GetId()}, {"Receiver", rc.GetReceiver()}, {"Step", output.ReceptionStep(rc.GetStep())},
				{"Files", receptionFiles(n)},
				{"Subject", output.Dash(rc.GetSubjectLabel())}, {"Session", output.Dash(rc.GetSessionLabel())},
				{"Started", output.Time(rc.GetStartTime(), c.loc)}}
			if rc.GetFailure() != "" {
				ps = append(ps, pair{"Failure", rc.GetFailure()})
			}
			return ps
		}}
		return push(d, nil)
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// ---- quarantine ----

// newQuarantineList makes the list of a tenant's quarantined files held
// now, newest first; a file opens on its detail, where it is released or
// rejected.
func newQuarantineList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicQuarantine, "Quarantine of "+clean(tenant), []column{{"ID", 8, 26}, {"REASON", 8, 40}, {"RECEIVER", 8, 40}, {"BYTES", 5, 10}, {"QUARANTINED", 11, 19}},
		"no file is held in quarantine")
	l.live = true
	l.watch = tenant
	l.crumbText = "quarantine"
	l.cmd = "nopacs quarantine list " + clean(tenant)
	l.openWhat = "decide"
	l.paneRows, l.pane = 9, quarantinePane
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return quarantinePage(c, l.id, l.gen, token, tenant) }
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		f, _ := r.ref.(*v1.QuarantinedFile)
		return push(newQuarantineDetail(c, tenant, f), nil)
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// newQuarantineDetail makes the screen of one quarantined file, with the
// keys that release it or reject it, each of which asks first.
func newQuarantineDetail(c *ctx, tenant string, f *v1.QuarantinedFile) screen {
	d := detailScreen{base: base{c.newID()}, heading: "Quarantined file " + clean(f.GetId()), ref: f}
	d.crumbText = f.GetId()
	d.cmd = "nopacs quarantine show " + clean(tenant) + " " + clean(f.GetId())
	d.pairs = func(c *ctx, ref any) []pair {
		f, _ := ref.(*v1.QuarantinedFile)
		release, reject := decisionLines(f)
		return []pair{{"Id", f.GetId()}, {"Reason", output.QuarantineReason(f.GetReason())}, {"Why", quarantineWhy(f.GetReason())},
			{"State", output.QuarantineState(f.GetState())},
			{"Receiver", f.GetReceiver()}, {"Reception", output.Dash(f.GetReception())}, {"Size", output.Bytes(f.GetSizeBytes())},
			{"Bytes kept", strconv.FormatBool(f.GetContentKept())}, {"Quarantined", output.Time(f.GetQuarantineTime(), c.loc)},
			{"Release", strings.TrimPrefix(release, "r: ")}, {"Reject", strings.TrimPrefix(reject, "d: ")}}
	}
	d.actions = []action{
		{key: "r", help: "release", do: func(c *ctx, _ screen, ref any) tea.Cmd {
			f, _ := ref.(*v1.QuarantinedFile)
			return push(newReleaseFile(c, tenant, f.GetId()), nil)
		}},
		{key: "d", help: "reject", do: func(c *ctx, _ screen, ref any) tea.Cmd {
			f, _ := ref.(*v1.QuarantinedFile)
			return push(newRejectFile(c, tenant, f.GetId()), nil)
		}},
	}
	return d
}

// newReleaseFile asks why a file is released, and releases it as it is: it
// is received again into its receiver and checked as it first was.
func newReleaseFile(c *ctx, tenant, id string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Release " + clean(id),
		intro: []string{
			"The file is received again by its receiver and checked as it was the first time.",
			"The reason is kept with its record.",
		},
		fields: []formField{{label: "Reason", hint: "why it is released"}},
		verb:   "release",
		pop:    2,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		reason := f.value(0)
		if reason == "" {
			return nil, fault.New(fault.Invalid, "say why the file is released")
		}
		return releaseFile(c, f.id, tenant, id, reason), nil
	}
	return f
}

// newRejectFile asks for the reason and for the file's id typed again, then
// rejects it: its bytes are removed for good and its record stays.
func newRejectFile(c *ctx, tenant, id string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Reject " + clean(id),
		intro: []string{
			"This removes the file's bytes for good; its record stays, with the reason.",
		},
		fields:   []formField{{label: "Type the id", hint: id}, {label: "Reason", hint: "why it is rejected"}},
		want:     id,
		confirms: true,
		verb:     "reject",
		pop:      2,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		reason := f.value(1)
		if reason == "" {
			return nil, fault.New(fault.Invalid, "say why the file is rejected")
		}
		return rejectFile(c, f.id, tenant, id, reason), nil
	}
	return f
}
