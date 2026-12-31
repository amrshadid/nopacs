// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
)

// choicePages bounds how many pages of one list a form reads for its choices,
// so a tenant with very many storages or profiles never makes a form wait on
// unbounded calls; a value past them is still typed on the command line.
const choicePages = 5

// choiceWant names the lists a form offers as choices, read from the server
// before the form is shown, so a person picks a storage, a profile version or
// a sender the tenant has instead of typing a name that may be wrong.
type choiceWant struct {
	storages, senders, dimseSenders, profiles, receivers, asReceived, importRoots, dirRoots bool
	// importReceivers asks for the tenant's import receivers with their roots,
	// the ones an import job reads through.
	importReceivers bool
	// tenantStatus asks for the tenant's status, from which a form reads how
	// much each storage holds; a status that cannot be read leaves none.
	tenantStatus bool
	// tenantKeys asks for the keys that hold a grant on the tenant, the ones a
	// DICOMweb receiver may list.
	tenantKeys bool
	// nodes asks for the tenant's nodes, with their types, the ones a query or
	// a retrieve names; receiverKinds asks for its DIMSE receivers (with their
	// AE titles) and its receivers of type job, the two a node lands files
	// through.
	nodes, receiverKinds bool
	// tenantsFor, when not zero, asks for the tenants on which the caller
	// holds at least this role: every tenant for a caller with the role on
	// the installation, else the tenants its own grants name, so a picker
	// never offers a tenant the server would refuse the caller.
	tenantsFor v1.Role
	// allKeys asks for every key of the installation that is not revoked,
	// with its holder and expiry; only an admin on the installation may list
	// them, and any other caller is offered none and types an id.
	allKeys bool
	// settingDefs asks for the definitions of every setting, read for the
	// tenant (or the installation when the tenant is empty).
	settingDefs bool
	// ruleSets, retentionRules, holds and webhooks ask for the tenant's
	// rule sets, retention rules, active holds and webhooks.
	ruleSets, retentionRules, holds, webhooks bool
	// s3Endpoints asks for the endpoints the installation's
	// storage.s3-endpoints lists, which an S3 storage may name; a caller who
	// may not read the setting is offered none and types the endpoint.
	s3Endpoints bool
	// namingPresets asks for the ready-made naming rules the server knows by
	// name, which a receiver's naming starts from.
	namingPresets bool
	// ports asks for the ports the installation allotted to the tenant
	// (receiver.ports) and which of them no receiver of the tenant holds;
	// the receivers are read with it.
	ports bool
	// heldFiles, when set, asks for the tenant's held files that match it.
	heldFiles *heldFilter
	// preparedPatients asks for the tenant's prepared patients that still
	// wait; preparedStudy and preparedPatient, when set, ask for the record
	// of that id.
	preparedPatients               bool
	preparedStudy, preparedPatient string
	// resolveMarks asks that a selection that leaves parts out be written as
	// the references that remain (expandSelection) and put in place of the
	// selection before the form is built, for a flow that cannot say "except".
	resolveMarks bool
	// expand is the selection's entries to expand; withChoices fills it from
	// resolveMarks when the selection leaves parts out.
	expand []selEntry
	// acc and loc are the caller's access, which tenantsFor follows, and the
	// zone dates are shown in; withChoices fills them.
	acc *access
	loc *time.Location
}

// heldFilter narrows the held files a picker offers: by cause, or by the
// device that made them.
type heldFilter struct{ cause, manufacturer, model, station string }

// pickKind names a kind of thing a picker offers.
type pickKind int

// The kinds of things a picker offers, each read by choiceWant.
const (
	pickTenant pickKind = iota
	pickKey
	pickStorage
	pickReceiver
	pickSender
	pickNode
	pickProfile
	pickRuleSet
	pickRetentionRule
	pickHold
	pickHeldFile
	pickWebhook
	pickSetting
)

// choiceSet is what the server answered for a choiceWant.
type choiceSet struct {
	// picks are the choices of each kind with what each is, for a picker;
	// cut says a kind's list stopped at choiceMost and the server has more.
	picks map[pickKind][]pickItem
	cut   map[pickKind]bool
	// defs are the settings' definitions, by name.
	defs []*v1.SettingDefinition
	// rowTopics are the topics a row holds now, and topicNames the names in
	// use at its level, with how many rows hold each (a topic flow reads
	// them itself, not through choiceWant); topicsCut says the names stopped
	// at one page.
	rowTopics  []string
	topicNames []*v1.TopicName
	topicsCut  bool
	// status is the tenant's status when the flow asked for it and it could
	// be read; nil otherwise.
	status *v1.TenantStatus
	// preparedPatients are the patients that wait; preparedStudy and
	// preparedPatient the records asked for by id.
	preparedPatients []*v1.PreparedPatient
	preparedStudy    *v1.PreparedStudy
	preparedPatient  *v1.PreparedPatient
	// storageList and receiverList are the tenant's storages and receivers
	// as read, for a picker that offers only some of them.
	storageList  []*v1.Storage
	receiverList []*v1.Receiver
	// storages are the tenant's primary storages of the online tier: the
	// only ones a receiver or a release may name, since nothing is archived
	// to a replica or to the archive tier first.
	storages []string
	// senders are every sender of the tenant; dimseSenders only its DIMSE
	// ones.
	senders, dimseSenders []string
	// senderAETs are the called AE titles of the DIMSE senders, by name: a
	// storage commitment's report goes to the sender whose called AE title
	// is the requestor's.
	senderAETs map[string]string
	// profiles are each profile at its latest version, as name@version.
	profiles []string
	// receivers are the receivers of the tenant that take files from the
	// network or an import, by name.
	receivers []string
	// asReceived says the tenant's receiver.allow-as-received is "true", so
	// a receiver may archive what it receives as received.
	asReceived bool
	// importRoots are the names of the installation's import roots allotted
	// to the tenant (import.allowed-roots).
	importRoots []string
	// dirRoots are the names of the installation's directory roots
	// (storage.directory-roots), under which a directory storage lives.
	dirRoots []string
	// endpoints are the S3 endpoints the installation lists
	// (storage.s3-endpoints), each with whether it allows private addresses.
	endpoints []pickItem
	// importReceivers are the tenant's import receivers, each with the name
	// of the root its jobs read.
	importReceivers []importChoice
	// namingPresets are the ready-made naming rules, in the server's order.
	namingPresets []*v1.NamingPreset
	// ports are the tenant's allotted ports and the free ones among them.
	ports portChoice
	// expanded is the selection written as the references that remain, when
	// the flow asked for it (choiceWant.resolveMarks); nil otherwise.
	expanded []selEntry
	// tenantKeys are the ids of the keys that hold a grant on the tenant, with
	// each holder's name, for a field that lists keys. Empty when the caller
	// may not list them: the form then takes ids typed.
	tenantKeys []keyChoice
	// nodes are the tenant's nodes, by name; nodeList and senderList are the
	// nodes and senders as read, which a change opens on as they are now.
	nodes      []nodeChoice
	nodeList   []*v1.Node
	senderList []*v1.Sender
	// webhookList are the webhooks as read, which a change opens on as they
	// are now, with their etags.
	webhookList []*v1.Webhook
	// dimseReceivers are the tenant's DIMSE receivers, by name, each with its
	// AE title, which a C-MOVE names as its destination; jobReceivers are its
	// receivers of type job.
	dimseReceivers []receiverChoice
	jobReceivers   []string
}

// nodeChoice is a node as a query or retrieve form offers it.
type nodeChoice struct {
	name string
	web  bool
}

// receiverChoice is a DIMSE receiver as a node's form offers it.
type receiverChoice struct{ name, aet string }

// keyChoice is a key as a form offers it: its id and who holds it.
type keyChoice struct{ id, holder string }

// importChoice is an import receiver and the root its jobs read, as the form
// offers it.
type importChoice struct{ name, root string }

// choicesMsg is the answer of the reads a loader makes.
type choicesMsg struct{ set choiceSet }

// readChoices reads the lists want names, following each list's pages up to
// choicePages.
func readChoices(ctx context.Context, cl *client.Client, tenant string, want choiceWant) (choiceSet, error) {
	set := choiceSet{picks: map[pickKind][]pickItem{}, cut: map[pickKind]bool{}}
	if want.storages {
		token := ""
		for range choicePages {
			res, err := client.Call(ctx, cl, "storage list", func(ctx context.Context) (*v1.ListStoragesResponse, error) {
				return cl.Storages.ListStorages(ctx, &v1.ListStoragesRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
			})
			if err != nil {
				return set, err
			}
			for _, st := range res.GetStorages() {
				set.storageList = append(set.storageList, st)
				set.picks[pickStorage] = append(set.picks[pickStorage], storagePick(st))
				if st.GetReplicaOf() == "" && st.GetTier() != v1.StorageTier_STORAGE_TIER_ARCHIVE {
					set.storages = append(set.storages, st.GetName())
				}
			}
			if token = res.GetNextPageToken(); token == "" {
				break
			}
		}
	}
	if err := readPrepared(ctx, cl, tenant, want, &set); err != nil {
		return set, err
	}
	if want.tenantStatus {
		if st, err := client.Call(ctx, cl, "status", func(ctx context.Context) (*v1.GetStatusResponse, error) {
			return cl.Monitor.GetStatus(ctx, &v1.GetStatusRequest{Scope: tenantScope(tenant)})
		}); err == nil && len(st.GetTenants()) > 0 {
			set.status = st.GetTenants()[0]
		}
	}
	if want.senders || want.dimseSenders {
		token := ""
		for range choicePages {
			res, err := client.Call(ctx, cl, "sender list", func(ctx context.Context) (*v1.ListSendersResponse, error) {
				return cl.Senders.ListSenders(ctx, &v1.ListSendersRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
			})
			if err != nil {
				return set, err
			}
			for _, s := range res.GetSenders() {
				set.senderList = append(set.senderList, s)
				set.senders = append(set.senders, s.GetName())
				set.picks[pickSender] = append(set.picks[pickSender], senderPick(s))
				if s.GetDimse() != nil {
					set.dimseSenders = append(set.dimseSenders, s.GetName())
					if set.senderAETs == nil {
						set.senderAETs = map[string]string{}
					}
					set.senderAETs[s.GetName()] = s.GetDimse().GetCalledAeTitle()
				}
			}
			if token = res.GetNextPageToken(); token == "" {
				break
			}
		}
	}
	if want.profiles {
		token := ""
		for range choicePages {
			res, err := client.Call(ctx, cl, "profile list", func(ctx context.Context) (*v1.ListProfilesResponse, error) {
				return cl.Profiles.ListProfiles(ctx, &v1.ListProfilesRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
			})
			if err != nil {
				return set, err
			}
			for _, p := range res.GetProfiles() {
				set.profiles = append(set.profiles, p.GetName()+"@"+strconv.Itoa(int(p.GetLatestVersion())))
				set.picks[pickProfile] = append(set.picks[pickProfile], pickItem{word: p.GetName(), desc: "latest version " + strconv.Itoa(int(p.GetLatestVersion()))})
			}
			if token = res.GetNextPageToken(); token == "" {
				break
			}
		}
	}
	if want.namingPresets {
		res, err := client.Call(ctx, cl, "receiver naming presets", func(ctx context.Context) (*v1.ListNamingPresetsResponse, error) {
			return cl.Receivers.ListNamingPresets(ctx, &v1.ListNamingPresetsRequest{Tenant: tenant})
		})
		if err != nil {
			return set, err
		}
		set.namingPresets = res.GetPresets()
	}
	if want.nodes {
		token := ""
		for range choicePages {
			res, err := client.Call(ctx, cl, "node list", func(ctx context.Context) (*v1.ListNodesResponse, error) {
				return cl.Nodes.ListNodes(ctx, &v1.ListNodesRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
			})
			if err != nil {
				return set, err
			}
			for _, n := range res.GetNodes() {
				set.nodeList = append(set.nodeList, n)
				set.nodes = append(set.nodes, nodeChoice{name: n.GetName(), web: n.GetDicomweb() != nil})
				set.picks[pickNode] = append(set.picks[pickNode], nodePick(n))
			}
			if token = res.GetNextPageToken(); token == "" {
				break
			}
		}
	}
	if want.receivers || want.importReceivers || want.receiverKinds || want.ports {
		token := ""
		for range choicePages {
			res, err := client.Call(ctx, cl, "receiver list", func(ctx context.Context) (*v1.ListReceiversResponse, error) {
				return cl.Receivers.ListReceivers(ctx, &v1.ListReceiversRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
			})
			if err != nil {
				return set, err
			}
			for _, r := range res.GetReceivers() {
				set.receiverList = append(set.receiverList, r)
				set.picks[pickReceiver] = append(set.picks[pickReceiver], receiverPick(r))
				// A job receiver takes only what the archive's own transfers
				// hand it; nobody chooses it for a file.
				if r.GetJob() == nil {
					set.receivers = append(set.receivers, r.GetName())
				}
				switch {
				case r.GetDimse() != nil:
					set.dimseReceivers = append(set.dimseReceivers, receiverChoice{name: r.GetName(), aet: r.GetDimse().GetAeTitle()})
				case r.GetJob() != nil:
					set.jobReceivers = append(set.jobReceivers, r.GetName())
				}
				if r.GetImporter() != nil {
					set.importReceivers = append(set.importReceivers, importChoice{name: r.GetName(), root: r.GetImporter().GetRoot()})
				}
			}
			if token = res.GetNextPageToken(); token == "" {
				break
			}
		}
	}
	if want.tenantKeys {
		// Only an admin of the tenant or of the installation may list them; any
		// other caller types ids, and the server decides either way.
		token := ""
		for range choicePages {
			res, err := client.Call(ctx, cl, "key list", func(ctx context.Context) (*v1.ListKeysResponse, error) {
				return cl.Access.ListKeys(ctx, &v1.ListKeysRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
			})
			if err != nil {
				set.tenantKeys = nil
				break
			}
			for _, k := range res.GetKeys() {
				if k.GetRevokeTime() == nil {
					set.tenantKeys = append(set.tenantKeys, keyChoice{id: k.GetId(), holder: k.GetHolder()})
					set.picks[pickKey] = append(set.picks[pickKey], keyPick(k, want.loc))
				}
			}
			if token = res.GetNextPageToken(); token == "" {
				break
			}
		}
	}
	if want.asReceived {
		// A caller who may not read the setting is offered de-identification
		// only, which every tenant allows; the server decides either way.
		res, err := client.Call(ctx, cl, "setting get", func(ctx context.Context) (*v1.GetSettingResponse, error) {
			return cl.Settings.GetSetting(ctx, &v1.GetSettingRequest{Name: "receiver.allow-as-received", Scope: tenantScope(tenant)})
		})
		set.asReceived = err == nil && res.GetSetting().GetValue() == "true"
	}
	if want.importRoots {
		res, err := client.Call(ctx, cl, "setting get", func(ctx context.Context) (*v1.GetSettingResponse, error) {
			return cl.Settings.GetSetting(ctx, &v1.GetSettingRequest{Name: "import.allowed-roots", Scope: tenantScope(tenant)})
		})
		if err == nil {
			for r := range strings.SplitSeq(res.GetSetting().GetValue(), ",") {
				if r = strings.TrimSpace(r); r != "" {
					set.importRoots = append(set.importRoots, r)
				}
			}
		}
	}
	if want.dirRoots {
		// An admin of the installation is answered "name=path" lines, any
		// other caller the names alone; the name is what a storage gives.
		res, err := client.Call(ctx, cl, "setting get", func(ctx context.Context) (*v1.GetSettingResponse, error) {
			return cl.Settings.GetSetting(ctx, &v1.GetSettingRequest{Name: "storage.directory-roots", Scope: installationScope()})
		})
		if err == nil {
			for line := range strings.SplitSeq(res.GetSetting().GetValue(), "\n") {
				if name, _, _ := strings.Cut(strings.TrimSpace(line), "="); name != "" {
					set.dirRoots = append(set.dirRoots, name)
				}
			}
		}
	}
	if err := readMoreChoices(ctx, cl, tenant, want, &set); err != nil {
		return set, err
	}
	if want.expand != nil {
		expanded, err := expandSelection(ctx, cl, tenant, want.expand)
		if err != nil {
			return set, err
		}
		set.expanded = expanded
	}
	return set, nil
}

// loadScreen is shown while a form reads its choices from the server, and is
// replaced by the form when they come: the form is then built with every
// choice filled. A refusal stays on this screen with the server's words, and
// esc goes back.
type loadScreen struct {
	base
	heading string
	cmd     string
	failed  string
	build   func(c *ctx, set choiceSet) screen
	// buildThen, when set, is used in place of build for a form that must
	// start a read of its own once it is on screen (a dependent picker).
	buildThen func(c *ctx, set choiceSet) (screen, tea.Cmd)
}

// withChoices opens a loader that reads want for a tenant, then replaces itself
// with the form build makes from what was read.
func withChoices(c *ctx, tenant, heading, command string, want choiceWant, build func(c *ctx, set choiceSet) screen) tea.Cmd {
	return withChoicesThen(c, tenant, heading, command, want, build, nil)
}

// withChoicesThen is withChoices for a build that also returns a command to
// run when its screen opens; with then set, build is not used.
func withChoicesThen(c *ctx, tenant, heading, command string, want choiceWant, build func(c *ctx, set choiceSet) screen, then func(c *ctx, set choiceSet) (screen, tea.Cmd)) tea.Cmd {
	if want.resolveMarks && c.marked.tenant == tenant && len(c.marked.excludedRefs(tenant)) > 0 {
		want.expand = slices.Clone(c.marked.entries)
	}
	inner, innerThen := build, then
	build = func(c *ctx, set choiceSet) screen {
		settleMarks(c, tenant, set)
		return inner(c, set)
	}
	if innerThen != nil {
		then = func(c *ctx, set choiceSet) (screen, tea.Cmd) {
			settleMarks(c, tenant, set)
			return innerThen(c, set)
		}
	}
	l := loadScreen{base: base{c.newID()}, heading: heading, cmd: command, build: build, buildThen: then}
	cl := c.client
	want.acc, want.loc = c.acc, c.loc
	call := c.call(l.id, func(ctx context.Context) tea.Msg {
		set, err := readChoices(ctx, cl, tenant, want)
		if err != nil {
			return failMsg{err}
		}
		return choicesMsg{set: set}
	})
	return push(l, call)
}

// update replaces the loader with its form when the choices come.
func (l loadScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case choicesMsg:
		if l.buildThen != nil {
			next, cmd := l.buildThen(c, msg.set)
			return l, func() tea.Msg { return replaceMsg{s: next, cmd: cmd} }
		}
		next := l.build(c, msg.set)
		return l, func() tea.Msg { return replaceMsg{s: next} }
	case failMsg:
		l.failed = refusalLine(msg.err)
	case canceledMsg:
		l.failed = "canceled"
	case tea.KeyPressMsg:
		if msg.String() == "esc" {
			return l, back(false, "")
		}
	}
	return l, nil
}

// view says what is being read, or why it could not be.
func (l loadScreen) view(c *ctx) []string {
	if l.failed != "" {
		return append(wrap("The choices for this form could not be read: "+clean(l.failed), c.w), "", "esc goes back.")
	}
	return []string{c.st.faint("reading the choices from the server")}
}

// title is the heading of the form to come.
func (l loadScreen) title(*ctx) string { return l.heading }

// command is the command of the form to come.
func (l loadScreen) command(*ctx) string { return l.cmd }

// keys lists the loader's one key.
func (loadScreen) keys() []keyHelp { return []keyHelp{{"esc", "back"}} }

// editing is false: the loader takes no text.
func (loadScreen) editing() bool { return false }

// helpTopic is empty: the loader explains the screen it was opened from.
func (loadScreen) helpTopic() topic { return "" }
