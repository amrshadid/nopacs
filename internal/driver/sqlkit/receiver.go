// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/importpath"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A receiver's configuration is kept in two JSON columns, config and
// naming, written and read here so every SQL driver keeps the same text: a
// database moved from one driver to another, or read by an outside tool,
// reads the same. The field names are the columns' contract and never
// change; a field added later is read as its zero value from an older row.

// dimseConfig is a receiver's configuration of its type as its config
// column holds it: a DIMSE receiver's fields, or a stow receiver's, which
// are left out of a DIMSE receiver's text so a row written before the stow
// type existed reads and writes back the same.
type dimseConfig struct {
	AETitle          string             `json:"ae_title"`
	AnyCaller        bool               `json:"any_caller"`
	Callers          []callerRuleConfig `json:"callers"`
	TLS              *tlsConfig         `json:"tls"`
	SOPClasses       []string           `json:"sop_classes"`
	TransferSyntaxes []string           `json:"transfer_syntaxes"`
	STOWKeys         []string           `json:"stow_key_ids,omitempty"`
	MaxRequestBytes  int64              `json:"stow_max_request_bytes,omitempty"`
	ForwardTo        []string           `json:"forward_to,omitempty"`
	// AcceptUnknownClasses and AcceptUnknownSyntaxes are absent when off, so
	// a row written before they existed reads and writes back as before.
	AcceptUnknownClasses  bool `json:"accept_unknown_classes,omitempty"`
	AcceptUnknownSyntaxes bool `json:"accept_unknown_syntaxes,omitempty"`
	// DeidProfile and DeidVersion name the profile version the receiver
	// de-identifies with; absent, as in every row written before
	// receivers de-identified, the receiver archives as received.
	DeidProfile string `json:"deid_profile,omitempty"`
	DeidVersion int32  `json:"deid_version,omitempty"`
	// RuleSet is the rule set version the receiver runs, a copy of the
	// version's stored body (route_rule_sets) made when it was pointed at,
	// so the reception pipeline reads a receiver's rules with the receiver;
	// absent when it runs none.
	RuleSet *ruleSetConfig `json:"rule_set,omitempty"`
	// Import is an import receiver's configuration; absent for every
	// other type, so their rows read and write back as before.
	Import *importConfig `json:"import,omitempty"`
	// Namespace is the namespace of the patient identity of a file that
	// names no issuer; absent for the tenant's default.
	Namespace string `json:"namespace,omitempty"`
	// QueryRetrieve is a DIMSE receiver's Query/Retrieve block; absent
	// for none, so every row written before the block existed reads and
	// writes back as before.
	QueryRetrieve *qrConfig `json:"query_retrieve,omitempty"`
	// Commitment is a DIMSE receiver's storage commitment block; absent
	// for none, so every row written before the block existed reads and
	// writes back as before.
	Commitment *commitmentConfig `json:"commitment,omitempty"`
	// Worklist is a DIMSE receiver's worklist block; absent for none, so
	// every row written before the block existed reads and writes back as
	// before.
	Worklist *worklistConfig `json:"worklist,omitempty"`
	// Rejections is a DIMSE or stow receiver's rejection policy; absent
	// for none, so every row written before the block existed reads and
	// writes back as before.
	Rejections *rejectionConfig `json:"rejections,omitempty"`
	// Deface is the receiver's defacing choice; absent follows the
	// tenant's, so every row written before defacing reads as before.
	Deface string `json:"deface,omitempty"`
	// DefaceByInstallation says an admin of the installation set Deface;
	// absent for anyone else, and for every row written before the mark.
	DefaceByInstallation bool `json:"deface_by_installation,omitempty"`
	// JoinArchived and JoinUnknown say whether a result joins the archived
	// study it names, and what is done with one that cannot; absent when
	// off and for refuse, so every row written before them reads as before.
	JoinArchived bool   `json:"join_archived,omitempty"`
	JoinUnknown  string `json:"join_unknown,omitempty"`
	// AcceptGivenLabels is absent when off, so every row written before it
	// reads as off.
	AcceptGivenLabels bool `json:"accept_given_labels,omitempty"`
}

// qrConfig is a DIMSE receiver's Query/Retrieve block
// (tenant.QueryRetrieve).
type qrConfig struct {
	Find            bool             `json:"find,omitempty"`
	Move            bool             `json:"move,omitempty"`
	Get             bool             `json:"get,omitempty"`
	PatientRoot     bool             `json:"patient_root,omitempty"`
	StudyRoot       bool             `json:"study_root,omitempty"`
	Callers         []qrCallerConfig `json:"callers,omitempty"`
	Destinations    []string         `json:"destinations,omitempty"`
	RequireTLS      bool             `json:"require_tls,omitempty"`
	AllowIdentified bool             `json:"allow_identified,omitempty"`
	TranscodeNever  bool             `json:"transcode_never,omitempty"`
	MoveAsCalled    bool             `json:"move_as_called,omitempty"`
}

// qrCallerConfig is one caller rule of a Query/Retrieve block
// (tenant.QRCaller): the rule's own members, as they were before a rule had
// settings of its own, and those settings, each absent when not given, so a
// row written before them reads and writes back the same.
type qrCallerConfig struct {
	callerRuleConfig
	// MoveDestinations is an object and not a list, so a rule whose list is
	// empty, which moves nowhere, is never read as one that has none.
	MoveDestinations *qrCallerDestinationsConfig `json:"move_destinations,omitempty"`
	MaxAssociations  int                         `json:"max_associations,omitempty"`
}

// qrCallerDestinationsConfig is a caller rule's own list of C-MOVE
// destinations.
type qrCallerDestinationsConfig struct {
	Senders []string `json:"senders"`
}

// qrConfigOf returns q as the config column keeps it; nil for none.
func qrConfigOf(q *tenant.QueryRetrieve) *qrConfig {
	if q == nil {
		return nil
	}
	c := &qrConfig{Find: q.Find, Move: q.Move, Get: q.Get, PatientRoot: q.PatientRoot, StudyRoot: q.StudyRoot,
		Destinations: slices.Clone(q.Destinations), RequireTLS: q.RequireTLS, AllowIdentified: q.AllowIdentified, TranscodeNever: q.TranscodeNever, MoveAsCalled: q.MoveAsCalled}
	for _, cr := range q.Callers {
		cc := qrCallerConfig{callerRuleConfig: callerRuleConfig(cr.CallerRule), MaxAssociations: cr.MaxAssociations}
		if cr.Destinations != nil {
			cc.MoveDestinations = &qrCallerDestinationsConfig{Senders: append([]string{}, cr.Destinations.Senders...)}
		}
		c.Callers = append(c.Callers, cc)
	}
	return c
}

// queryRetrieveOf returns the block c keeps; nil for none.
func queryRetrieveOf(c *qrConfig) *tenant.QueryRetrieve {
	if c == nil {
		return nil
	}
	q := &tenant.QueryRetrieve{Find: c.Find, Move: c.Move, Get: c.Get, PatientRoot: c.PatientRoot, StudyRoot: c.StudyRoot,
		Destinations: slices.Clone(c.Destinations), RequireTLS: c.RequireTLS, AllowIdentified: c.AllowIdentified, TranscodeNever: c.TranscodeNever, MoveAsCalled: c.MoveAsCalled}
	for _, cr := range c.Callers {
		caller := tenant.QRCaller{CallerRule: tenant.CallerRule(cr.callerRuleConfig), MaxAssociations: cr.MaxAssociations}
		if cr.MoveDestinations != nil {
			caller.Destinations = &tenant.QRCallerDestinations{Senders: cr.MoveDestinations.Senders}
		}
		q.Callers = append(q.Callers, caller)
	}
	return q
}

// importConfig is an import receiver's configuration: its root, layout and
// map. The layout is kept by its name ("plain", "pattern").
type importConfig struct {
	Root           string   `json:"root"`
	Layout         string   `json:"layout"`
	Pattern        string   `json:"pattern,omitempty"`
	UnitDepth      int      `json:"unit_depth,omitempty"`
	MapFile        string   `json:"map_file,omitempty"`
	MapKeyColumns  []string `json:"map_key_columns,omitempty"`
	MapValueColumn string   `json:"map_value_column,omitempty"`
	MapKeyParts    []string `json:"map_key_parts,omitempty"`
	MapGives       string   `json:"map_gives,omitempty"`
}

// importConfigOf returns i as its config column keeps it.
func importConfigOf(i tenant.ImportReceiver) *importConfig {
	return &importConfig{Root: i.Root, Layout: i.Layout.String(), Pattern: i.Pattern, UnitDepth: i.UnitDepth, MapFile: i.MapFile,
		MapKeyColumns: i.Map.KeyColumns, MapValueColumn: i.Map.ValueColumn, MapKeyParts: i.Map.KeyParts, MapGives: i.Map.Gives}
}

// importReceiverOf returns the configuration c keeps.
func importReceiverOf(c *importConfig) tenant.ImportReceiver {
	var kind importpath.Kind
	switch c.Layout {
	case importpath.Plain.String():
		kind = importpath.Plain
	case importpath.Pattern.String():
		kind = importpath.Pattern
	case importpath.DICOMDIR.String():
		kind = importpath.DICOMDIR
	}
	return tenant.ImportReceiver{Root: c.Root, Layout: kind, Pattern: c.Pattern, UnitDepth: c.UnitDepth, MapFile: c.MapFile,
		Map: tenant.ImportMap{KeyColumns: c.MapKeyColumns, ValueColumn: c.MapValueColumn, KeyParts: c.MapKeyParts, Gives: c.MapGives}}
}

// ruleSetConfig is a rule set version's body: as a route_rule_sets row
// keeps it, and as a receiver's config column copies the version it runs.
type ruleSetConfig struct {
	Version             int32               `json:"version"`
	Discard             []discardRuleConfig `json:"discard,omitempty"`
	Archive             []archiveRuleConfig `json:"archive,omitempty"`
	QuarantineUnmatched bool                `json:"quarantine_unmatched,omitempty"`
	Forward             []forwardRuleConfig `json:"forward,omitempty"`
	Comment             string              `json:"comment,omitempty"`
}

// discardRuleConfig is one discard rule of a rule set.
type discardRuleConfig struct {
	Name   string `json:"name"`
	When   string `json:"when"`
	Reason string `json:"reason"`
}

// archiveRuleConfig is one archive rule of a rule set.
type archiveRuleConfig struct {
	Name    string        `json:"name"`
	When    string        `json:"when,omitempty"`
	Storage string        `json:"storage"`
	Profile string        `json:"profile,omitempty"`
	Naming  *namingConfig `json:"naming,omitempty"`
	Deface  string        `json:"deface,omitempty"`
	// DefaceByInstallation says an admin of the installation set Deface.
	DefaceByInstallation bool `json:"deface_by_installation,omitempty"`
}

// forwardRuleConfig is one forward rule of a rule set.
type forwardRuleConfig struct {
	Name    string   `json:"name"`
	When    string   `json:"when,omitempty"`
	Series  string   `json:"series,omitempty"`
	Senders []string `json:"senders"`
	Profile string   `json:"profile,omitempty"`
}

// ruleSetConfigOf returns rs as its body keeps it; nil for the zero rule
// set of a receiver that runs none.
func ruleSetConfigOf(rs tenant.RuleSet) *ruleSetConfig {
	if rs.Version == 0 && rs.IsZero() {
		return nil
	}
	c := &ruleSetConfig{Version: rs.Version, QuarantineUnmatched: rs.QuarantineUnmatched, Comment: rs.Comment}
	for _, d := range rs.Discard {
		c.Discard = append(c.Discard, discardRuleConfig(d))
	}
	for _, a := range rs.Archive {
		ac := archiveRuleConfig{Name: a.Name, When: a.When, Storage: a.Storage, Profile: ProfileRefText(a.Profile), Deface: string(a.Deface),
			DefaceByInstallation: a.DefaceByInstallation}
		if a.Naming != nil {
			n := namingConfigOf(*a.Naming)
			ac.Naming = &n
		}
		c.Archive = append(c.Archive, ac)
	}
	for _, f := range rs.Forward {
		c.Forward = append(c.Forward, forwardRuleConfig{Name: f.Name, When: f.When, Series: f.Series, Senders: f.Senders,
			Profile: ProfileRefText(f.Profile)})
	}
	return c
}

// ruleSetOf returns the rule set of receiver that c keeps; the zero rule
// set for nil.
func ruleSetOf(receiver string, c *ruleSetConfig) (tenant.RuleSet, error) {
	if c == nil {
		return tenant.RuleSet{}, nil
	}
	out := tenant.RuleSet{Receiver: receiver, Version: c.Version, QuarantineUnmatched: c.QuarantineUnmatched, Comment: c.Comment}
	for _, d := range c.Discard {
		out.Discard = append(out.Discard, tenant.DiscardRule(d))
	}
	for _, a := range c.Archive {
		p, err := ReadProfileRef(a.Profile)
		if err != nil {
			return out, err
		}
		rule := tenant.ArchiveRule{Name: a.Name, When: a.When, Storage: a.Storage, Profile: p, Deface: tenant.DefaceMode(a.Deface),
			DefaceByInstallation: a.DefaceByInstallation}
		if a.Naming != nil {
			spec := a.Naming.spec()
			rule.Naming = &spec
		}
		out.Archive = append(out.Archive, rule)
	}
	for _, f := range c.Forward {
		p, err := ReadProfileRef(f.Profile)
		if err != nil {
			return out, err
		}
		out.Forward = append(out.Forward, tenant.ForwardRule{Name: f.Name, When: f.When, Series: f.Series, Senders: f.Senders, Profile: p})
	}
	return out, nil
}

// RuleSetText returns the text of a rule set version's body.
func RuleSetText(rs tenant.RuleSet) (string, error) {
	c := ruleSetConfigOf(rs)
	if c == nil {
		c = &ruleSetConfig{}
	}
	return JSONText(c)
}

// ReadRuleSet returns the rule set of receiver a body's text holds, as
// RuleSetText wrote it.
func ReadRuleSet(receiver, text string) (tenant.RuleSet, error) {
	var c ruleSetConfig
	if err := FromJSON(text, &c); err != nil {
		return tenant.RuleSet{}, err
	}
	return ruleSetOf(receiver, &c)
}

// receptionRouteConfig is what a reception's routing chose, as its route
// column holds it; the empty text for nothing of its own.
type receptionRouteConfig struct {
	ReleasedStorage string                `json:"released_storage,omitempty"`
	ReleasedProfile string                `json:"released_profile,omitempty"`
	ReleasedVersion int32                 `json:"released_version,omitempty"`
	Undefaced       []string              `json:"released_undefaced,omitempty"`
	RuleSet         int32                 `json:"rule_set,omitempty"`
	Route           string                `json:"route,omitempty"`
	Profile         string                `json:"profile,omitempty"`
	Version         int32                 `json:"version,omitempty"`
	Deface          string                `json:"deface,omitempty"`
	DefaceByInst    bool                  `json:"deface_by_installation,omitempty"`
	ForwardRuleSet  int32                 `json:"forward_rule_set,omitempty"`
	Forwards        []forwardChoiceConfig `json:"forwards,omitempty"`
	CallingAE       string                `json:"calling_ae,omitempty"`
	CalledAE        string                `json:"called_ae,omitempty"`
}

// forwardChoiceConfig is one forward rule that held for a reception.
type forwardChoiceConfig struct {
	Rule     string   `json:"rule"`
	Senders  []string `json:"senders"`
	Filtered bool     `json:"filtered,omitempty"`
	Series   []string `json:"series,omitempty"`
	Profile  string   `json:"profile,omitempty"`
}

// ReceptionRouteText returns the text of a reception's route column: empty
// for a route that chose nothing of its own.
func ReceptionRouteText(r tenant.ReceptionRoute) (string, error) {
	if r.IsZero() {
		return "", nil
	}
	c := receptionRouteConfig{ReleasedStorage: r.ReleasedStorage, ReleasedProfile: r.ReleasedProfile.Name,
		ReleasedVersion: r.ReleasedProfile.Version, Undefaced: r.ReleasedUndefaced, RuleSet: r.RuleSet, Route: r.Route, Profile: r.Profile.Name,
		Version: r.Profile.Version, Deface: string(r.Deface), DefaceByInst: r.DefaceByInstallation, ForwardRuleSet: r.ForwardRuleSet,
		CallingAE: r.CallingAE, CalledAE: r.CalledAE}
	for _, f := range r.Forwards {
		c.Forwards = append(c.Forwards, forwardChoiceConfig{Rule: f.Rule, Senders: f.Senders, Filtered: f.Filtered, Series: f.Series,
			Profile: ProfileRefText(f.Profile)})
	}
	return JSONText(c)
}

// ReadReceptionRoute returns the route a reception's route column holds,
// as ReceptionRouteText wrote it.
func ReadReceptionRoute(text string) (tenant.ReceptionRoute, error) {
	if text == "" {
		return tenant.ReceptionRoute{}, nil
	}
	var c receptionRouteConfig
	if err := FromJSON(text, &c); err != nil {
		return tenant.ReceptionRoute{}, err
	}
	out := tenant.ReceptionRoute{ReleasedStorage: c.ReleasedStorage,
		ReleasedProfile: tenant.ProfileRef{Name: c.ReleasedProfile, Version: c.ReleasedVersion}, ReleasedUndefaced: c.Undefaced, RuleSet: c.RuleSet, Route: c.Route,
		Profile: tenant.ProfileRef{Name: c.Profile, Version: c.Version}, Deface: tenant.DefaceMode(c.Deface), DefaceByInstallation: c.DefaceByInst,
		ForwardRuleSet: c.ForwardRuleSet, CallingAE: c.CallingAE, CalledAE: c.CalledAE}
	for _, f := range c.Forwards {
		p, err := ReadProfileRef(f.Profile)
		if err != nil {
			return out, err
		}
		out.Forwards = append(out.Forwards, tenant.ForwardChoice{Rule: f.Rule, Senders: f.Senders, Filtered: f.Filtered, Series: f.Series, Profile: p})
	}
	return out, nil
}

// StudyRouting is what a new study keeps of the routing of the
// reception that makes it: its route column's text and its AE titles.
type StudyRouting struct {
	Text, CallingAE, CalledAE string
}

// StudyRoute returns what a new study keeps of the route column's text
// of the reception that makes it: the archive choice a later arrival takes
// (tenant.ReceptionRoute.Archived), never that reception's forwards, and
// the AE titles of its first file.
func StudyRoute(receptionRoute string) (StudyRouting, error) {
	r, err := ReadReceptionRoute(receptionRoute)
	if err != nil {
		return StudyRouting{}, err
	}
	text, err := ReceptionRouteText(r.Archived())
	return StudyRouting{Text: text, CallingAE: r.CallingAE, CalledAE: r.CalledAE}, err
}

// UndefacedUID returns the key of the held file q a release asks archived
// undefaced (tenant.Release.Undefaced), its SOP Instance UID and checksum
// as the reception it joins keeps them (tenant.UndefacedKey); "" for a
// release that does not ask it.
func UndefacedUID(rel tenant.Release, q tenant.QuarantinedFile) string {
	if !rel.Undefaced {
		return ""
	}
	return tenant.UndefacedKey(q.SOPInstanceUID, q.SHA256)
}

// MarkedUndefaced reports whether the route text a reception keeps names
// the released file q among the files released undefaced into it
// (tenant.UndefacedKey): a release undefaced repeated on q then repeats one
// that was made (tenant.RepeatAllowed).
func MarkedUndefaced(routeText string, q tenant.QuarantinedFile) (bool, error) {
	r, err := ReadReceptionRoute(routeText)
	if err != nil {
		return false, err
	}
	return slices.Contains(r.ReleasedUndefaced, tenant.UndefacedKey(q.SOPInstanceUID, q.SHA256)), nil
}

// ReleasedRoute returns the route a reception still receiving keeps once a
// release into it names storage and profile (tenant.Release), each "" or
// zero for none, and asks the file whose key is undefaced
// (tenant.UndefacedKey) archived undefaced ("" for a release that does
// not), and whether it changed. A
// reception that keeps another storage or profile version a release named
// is a precondition failure: two people's decisions differ, and the later
// is not taken silently. So is a file past tenant.MaxReleasedUndefaced.
func ReleasedRoute(r tenant.ReceptionRoute, storage string, profile tenant.ProfileRef, undefaced string) (tenant.ReceptionRoute, bool, error) {
	changed := false
	if undefaced != "" && !slices.Contains(r.ReleasedUndefaced, undefaced) {
		if len(r.ReleasedUndefaced) >= tenant.MaxReleasedUndefaced {
			return r, false, tenant.Precondition("the reception this file joins holds as many files released undefaced as one may; " +
				"release it again once that reception is archived")
		}
		r.ReleasedUndefaced, changed = append(slices.Clone(r.ReleasedUndefaced), undefaced), true
	}
	if storage != "" {
		switch r.ReleasedStorage {
		case storage:
		case "":
			r.ReleasedStorage, changed = storage, true
		default:
			return r, false, tenant.Precondition("a release into the reception this file joins named the storage " + r.ReleasedStorage +
				"; release it naming the same storage, or none")
		}
	}
	if !profile.IsZero() {
		switch r.ReleasedProfile {
		case profile:
		case tenant.ProfileRef{}:
			r.ReleasedProfile, changed = profile, true
		default:
			return r, false, tenant.Precondition("a release into the reception this file joins named the profile version " + r.ReleasedProfile.String() +
				"; release it naming the same version, or none")
		}
	}
	return r, changed, nil
}

// ProfileRefText returns the text a column holding one profile version
// keeps: name@version, empty for the zero version.
func ProfileRefText(r tenant.ProfileRef) string {
	if r.IsZero() {
		return ""
	}
	return r.String()
}

// ReadProfileRef returns the profile version a column's text holds, as
// ProfileRefText wrote it.
func ReadProfileRef(text string) (tenant.ProfileRef, error) {
	if text == "" {
		return tenant.ProfileRef{}, nil
	}
	name, num, ok := strings.Cut(text, "@")
	n, err := strconv.ParseInt(num, 10, 32)
	if !ok || err != nil {
		return tenant.ProfileRef{}, fault.New(fault.Internal, "a stored profile version is not name@version")
	}
	r := tenant.ProfileRef{Name: name, Version: int32(n)}
	if err := r.Validate(); err != nil {
		return tenant.ProfileRef{}, fault.Wrap(fault.Internal, err, "a stored profile version is not valid")
	}
	return r, nil
}

// callerRuleConfig is one caller a DIMSE receiver accepts.
type callerRuleConfig struct {
	CallingAETitle    string `json:"calling_ae_title"`
	AddressRange      string `json:"address_range"`
	CertificateSHA256 string `json:"certificate_sha256,omitempty"`
}

// tlsConfig is where a DIMSE receiver's certificate and key are.
type tlsConfig struct {
	CertificateFile string `json:"certificate_file"`
	PrivateKeyFile  string `json:"private_key_file"`
	ClientCAFile    string `json:"client_ca_file,omitempty"`
}

// namingConfig is a naming rule as a receiver's naming column, and an
// archive rule of a rule set, hold it.
type namingConfig struct {
	Patient    string            `json:"patient"`
	Study      string            `json:"study"`
	Series     string            `json:"series"`
	Extractors []extractorConfig `json:"extractors,omitempty"`
}

// extractorConfig is one extractor of a naming rule as it is stored.
type extractorConfig struct {
	Attribute string `json:"attribute"`
	Pattern   string `json:"pattern"`
	Optional  bool   `json:"optional,omitempty"`
}

// namingConfigOf returns a naming rule as it is stored.
func namingConfigOf(s naming.Spec) namingConfig {
	out := namingConfig{Patient: s.Patient, Study: s.Study, Series: s.Series}
	for _, e := range s.Extractors {
		out.Extractors = append(out.Extractors, extractorConfig(e))
	}
	return out
}

// spec returns the stored naming rule.
func (n namingConfig) spec() naming.Spec {
	out := naming.Spec{Patient: n.Patient, Study: n.Study, Series: n.Series}
	for _, e := range n.Extractors {
		out.Extractors = append(out.Extractors, naming.Extractor(e))
	}
	return out
}

// ReceiverConfigText returns the text of a receiver's config column and of
// its naming column, empty when it has no naming rule of its own.
func ReceiverConfigText(r tenant.Receiver) (config, namingText string, err error) {
	c := dimseConfig{AETitle: r.DIMSE.AETitle, AnyCaller: r.DIMSE.AnyCaller,
		SOPClasses: r.DIMSE.SOPClasses, TransferSyntaxes: r.DIMSE.TransferSyntaxes,
		AcceptUnknownClasses: r.DIMSE.AcceptUnknownClasses, AcceptUnknownSyntaxes: r.DIMSE.AcceptUnknownSyntaxes,
		STOWKeys: r.STOW.Keys, MaxRequestBytes: r.STOW.MaxRequestBytes, ForwardTo: r.ForwardTo,
		DeidProfile: r.Profile.Name, DeidVersion: r.Profile.Version,
		RuleSet: ruleSetConfigOf(r.Routing), Namespace: r.Namespace, QueryRetrieve: qrConfigOf(r.DIMSE.QueryRetrieve),
		Commitment: commitmentConfigOf(r.DIMSE.Commitment), Worklist: worklistConfigOf(r.DIMSE.Worklist),
		Rejections: rejectionConfigOf(r), Deface: string(r.Deface), DefaceByInstallation: r.DefaceByInstallation,
		JoinArchived: r.JoinArchived, JoinUnknown: string(r.JoinUnknown), AcceptGivenLabels: r.AcceptGivenLabels}
	for _, cr := range r.DIMSE.Callers {
		c.Callers = append(c.Callers, callerRuleConfig(cr))
	}
	if r.DIMSE.TLS != nil {
		tc := tlsConfig(*r.DIMSE.TLS)
		c.TLS = &tc
	}
	if r.Type == tenant.ReceiverImport {
		c.Import = importConfigOf(r.Import)
	}
	if config, err = JSONText(c); err != nil {
		return "", "", err
	}
	if r.Naming != nil {
		if namingText, err = JSONText(namingConfigOf(*r.Naming)); err != nil {
			return "", "", err
		}
	}
	return config, namingText, nil
}

// ReadReceiverConfig sets r's DIMSE or stow configuration and naming rule from the
// text of its config and naming columns, as ReceiverConfigText wrote them.
func ReadReceiverConfig(r *tenant.Receiver, config, namingText string) error {
	var c dimseConfig
	if err := FromJSON(config, &c); err != nil {
		return err
	}
	r.DIMSE.AETitle, r.DIMSE.AnyCaller = c.AETitle, c.AnyCaller
	r.DIMSE.SOPClasses, r.DIMSE.TransferSyntaxes = c.SOPClasses, c.TransferSyntaxes
	r.DIMSE.AcceptUnknownClasses, r.DIMSE.AcceptUnknownSyntaxes = c.AcceptUnknownClasses, c.AcceptUnknownSyntaxes
	r.STOW = tenant.STOWReceiver{Keys: c.STOWKeys, MaxRequestBytes: c.MaxRequestBytes}
	r.ForwardTo = c.ForwardTo
	r.Namespace = c.Namespace
	r.Profile = tenant.ProfileRef{Name: c.DeidProfile, Version: c.DeidVersion}
	routing, err := ruleSetOf(r.Name, c.RuleSet)
	if err != nil {
		return err
	}
	r.Routing = routing
	r.DIMSE.Callers = nil
	for _, cr := range c.Callers {
		r.DIMSE.Callers = append(r.DIMSE.Callers, tenant.CallerRule(cr))
	}
	r.DIMSE.TLS = nil
	if c.TLS != nil {
		t := tenant.ReceiverTLS(*c.TLS)
		r.DIMSE.TLS = &t
	}
	r.DIMSE.QueryRetrieve = queryRetrieveOf(c.QueryRetrieve)
	r.DIMSE.Commitment = commitmentOf(c.Commitment)
	r.DIMSE.Worklist = worklistOf(c.Worklist)
	setRejections(r, c.Rejections)
	r.Deface, r.DefaceByInstallation = tenant.DefaceMode(c.Deface), c.DefaceByInstallation
	r.JoinArchived, r.JoinUnknown = c.JoinArchived, tenant.JoinUnknownMode(c.JoinUnknown)
	r.AcceptGivenLabels = c.AcceptGivenLabels
	r.Import = tenant.ImportReceiver{}
	if c.Import != nil {
		r.Import = importReceiverOf(c.Import)
	}
	r.Naming = nil
	if namingText != "" {
		var n namingConfig
		if err := FromJSON(namingText, &n); err != nil {
			return err
		}
		spec := n.spec()
		r.Naming = &spec
	}
	return nil
}

// ReceiverDeidentifies reports whether the receiver whose config column
// holds config names a profile version, and so de-identifies what it
// receives (tenant.Receiver.Deidentifies).
func ReceiverDeidentifies(config string) (bool, error) {
	var c dimseConfig
	if err := FromJSON(config, &c); err != nil {
		return false, err
	}
	return c.DeidProfile != "", nil
}

// routingOf returns the rule set a receiver's config column holds, the
// zero rule set for one whose body cannot be read (a check that reads it
// for what it names errs toward the receiver's own fields then).
func routingOf(c dimseConfig) tenant.RuleSet {
	rs, err := ruleSetOf("", c.RuleSet)
	if err != nil {
		return tenant.RuleSet{}
	}
	return rs
}

// ReceiverRoutingTo returns the name of a receiver one of whose archive rules
// archives to the storage, or "": the receivers are read whole, since a
// receiver's routes are in its configuration's text and a tenant's
// receivers are few. A driver calls it in the transaction that removes a
// storage, beside its check of the receivers' own storage.
func ReceiverRoutingTo(ctx context.Context, tx SendingTx, storage string) (string, error) {
	return receiverWhose(ctx, tx, func(c dimseConfig) bool {
		return slices.Contains(routingOf(c).Storages(), storage)
	})
}

// receiverWhose returns the name of the first receiver, by name, whose
// configuration ok holds for, or "".
func receiverWhose(ctx context.Context, tx SendingTx, ok func(dimseConfig) bool) (string, error) {
	found := ""
	err := tx.Query(ctx, `SELECT name, config FROM receivers ORDER BY name`, nil, func(r Row) error {
		var name, config string
		if err := r.Scan(&name, &config); err != nil {
			return err
		}
		var c dimseConfig
		if err := FromJSON(config, &c); err != nil {
			return err
		}
		if found == "" && ok(c) {
			found = name
		}
		return nil
	})
	return found, err
}
