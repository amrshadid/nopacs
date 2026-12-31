// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file draws the screens of a tenant's DICOM nodes as panels: a receiver
// (where it listens, its health, who may send, where data goes, its limits)
// and a sender (where it sends, its health, its limits, what it may send).

// serverDefault is what a setting left empty on a node means: the value the
// server is configured with.
const serverDefault = "the server's default"

// receiverPanels are the panels of a receiver; a DICOM receiver's end with
// its Query/Retrieve, worklist and storage commitment blocks, the refusals
// and the commitment events seen of it (seen and recent may be nil). beside
// names the receivers that share its port, "" for none.
func receiverPanels(c *ctx, tenant string, rc *v1.Receiver, seen *qrRefusals, recent *recentEvents, beside string) []panelSpec {
	// A block's key is named in its panel only to who may press it: an
	// admin on the tenant whose key is not masked.
	adds := func(words string) string {
		if c.acc.onTenantPlain(tenant, v1.Role_ROLE_ADMIN) {
			// The block's action has no letter on the screen: it is reached
			// by the arrows, from the list of actions below.
			return "; choose " + words + " under Answers below to add the service"
		}
		return ""
	}
	ps := []panelSpec{
		rowsPanel(c, "Listening", append(listeningPairs(rc), pair{"Shares its port with", beside})),
		rowsPanel(c, "Health", append([]pair{
			{"Health", output.ReceiverHealth(rc.GetHealth())},
			{"Since", whenText(c, rc.GetHealth().GetSince())},
			{"Enabled", yesNoWord(rc.GetEnabled())},
			{"To fix", receiverFix(rc.GetHealth())},
		}, madePairs(c, rc.GetCreateTime(), rc.GetUpdateTime())...)),
		rowsPanel(c, "Who may send", nil, whoMaySend(c, rc)),
		rowsPanel(c, "Into", intoPairs(rc), listRows(c, "Forwards to", rc.GetForwardTo(), "")),
		rowsPanel(c, "Limits", receiverLimits(rc)),
	}
	if dm := rc.GetDimse(); dm != nil {
		ps = append(ps, qrPanel(c, dm, adds("Query/Retrieve")))
		if dm.GetQueryRetrieve() != nil || (seen != nil && seen.total > 0) {
			ps = append(ps, qrRefusalPanel(c, seen))
		}
		ps = append(ps, wlPanel(c, dm, adds("worklist")), commitPanel(c, dm, adds("commitment")))
		if dm.GetCommitment() != nil || (recent != nil && len(recent.lines) > 0) {
			ps = append(ps, recentPanel(c, recent))
		}
	}
	return ps
}

// listeningPairs say how a receiver takes data: a DICOM listener's port, AE
// title, address and TLS; a DICOMweb endpoint; an import's root and layout.
func listeningPairs(rc *v1.Receiver) []pair {
	switch {
	case rc.GetImporter() != nil:
		im := rc.GetImporter()
		ps := []pair{{"Type", "import from a folder"}, {"Root", im.GetRoot()},
			{"Layout", strings.ToLower(strings.TrimPrefix(im.GetLayout().String(), "IMPORT_LAYOUT_"))}, {"Pattern", im.GetPathPattern()}}
		if d := im.GetUnitDepth(); d > 0 {
			ps = append(ps, pair{"Unit depth", itoa(int64(d)) + " folder(s) down"})
		}
		return ps
	case rc.GetStow() != nil:
		size := serverDefault
		if n := rc.GetStow().GetMaxRequestBytes(); n > 0 {
			size = output.Human(n)
		}
		return []pair{{"Type", "DICOMweb (STOW-RS) on the server's API"}, {"Max request", size}}
	case rc.GetJob() != nil:
		return []pair{{"Type", "jobs: it takes what the server's jobs hand it"}}
	}
	dm := rc.GetDimse()
	tls := "off (plain TCP)"
	if t := dm.GetTls(); t != nil {
		tls = "on, certificate " + t.GetCertificateFile()
		if ca := t.GetClientCaFile(); ca != "" {
			tls += "; client certificates verified against " + ca
		}
	}
	return []pair{{"Type", "DICOM (DIMSE)"}, {"AE title", dm.GetAeTitle()}, {"Port", itoa(int64(dm.GetPort()))},
		{"Address", orWords(dm.GetBindAddress(), "every address of the server")}, {"TLS", tls}}
}

// whoMaySend lists who a receiver takes data from: each caller rule on its
// own line, any caller, the keys of a DICOMweb endpoint, or the jobs that
// hand files to an import.
func whoMaySend(c *ctx, rc *v1.Receiver) func(inner int) []string {
	return func(inner int) []string {
		switch {
		case rc.GetImporter() != nil || rc.GetJob() != nil:
			return dotted(c, toneNone, "the files its jobs hand it; nobody sends to it", inner)
		case rc.GetStow() != nil:
			keys := rc.GetStow().GetKeyIds()
			if len(keys) == 0 {
				return dotted(c, toneBad, "nobody: no key is listed", inner)
			}
			return listRows(c, num(int64(len(keys)))+" key(s) may send", keys, "")(inner)
		}
		dm := rc.GetDimse()
		if dm.GetAnyCaller() {
			return dotted(c, toneWarn, "any caller: open to everyone who reaches the port", inner)
		}
		var rules []string
		for _, r := range dm.GetAllowedCallers().GetRules() {
			title, from := r.GetCallingAeTitle(), r.GetAddressRange()
			switch {
			case title != "" && from != "":
				rules = append(rules, "AE "+title+" from "+from)
			case title != "":
				rules = append(rules, "AE "+title+" from any address")
			default:
				rules = append(rules, "any AE title from "+from)
			}
		}
		if len(rules) == 0 {
			return dotted(c, toneBad, "nobody: no caller is listed (add one with --allow-aet or --allow-from)", inner)
		}
		return listRows(c, num(int64(len(rules)))+" caller rule(s)", rules, "")(inner)
	}
}

// intoPairs say where a receiver puts what it takes: its storage, how it names
// patients, studies and series, its de-identification and its rule set.
func intoPairs(rc *v1.Receiver) []pair {
	naming := "the server's default naming"
	if n := rc.GetNaming(); n != nil {
		naming = "patient " + n.GetPatient() + ", study " + n.GetStudy() + ", series " + n.GetSeries()
		for _, e := range n.GetExtractors() {
			naming += "; extract " + e.GetPattern() + " from " + e.GetAttribute()
		}
	}
	deid := ""
	switch {
	case rc.GetProfile() != nil:
		deid = "profile " + rc.GetProfile().GetName() + "@" + itoa(int64(rc.GetProfile().GetVersion()))
	case rc.GetAsReceived() != nil:
		deid = "none: archived as received"
	}
	rules := ""
	if v := rc.GetRuleSetVersion(); v > 0 {
		rules = "version " + itoa(int64(v)) + " (choose versions to list them)"
	}
	return []pair{{"Storage", rc.GetStorage()}, {"Naming", naming}, {"Naming warning", output.IdentifyingWords(rc)}, {"Namespace", rc.GetNamespace()},
		{"De-identify", deid}, {"Given labels", output.GivenLabels(rc.GetAcceptGivenLabels())}, {"Deface", defaceWords(rc.GetDeface())}, {"Rule set", rules}}
}

// receiverLimits are a receiver's bounds: how long a study stays open, the
// largest file and the kinds of image it takes.
func receiverLimits(rc *v1.Receiver) []pair {
	size := serverDefault
	if n := rc.GetMaxFileBytes(); n > 0 {
		size = output.Human(n)
	}
	ps := []pair{
		{"Quiet period", orWords(durationWords(rc.GetQuietPeriod()), serverDefault)},
		{"Max open time", orWords(durationWords(rc.GetMaxOpenTime()), serverDefault)},
		{"Max file size", size},
	}
	if dm := rc.GetDimse(); dm != nil {
		ps = append(ps, pair{"SOP classes", uidListWords(dm.GetSopClasses())}, pair{"Syntaxes", uidListWords(dm.GetTransferSyntaxes())})
		ps = append(ps, unknownPairs(dm)...)
	}
	return ps
}

// maxListedUIDs is how many UIDs a limit names before it says how many more.
const maxListedUIDs = 4

// uidListWords words a list of UIDs a receiver takes: the server's default set
// when it lists none, else the first few and how many more.
func uidListWords(uids []string) string {
	if len(uids) == 0 {
		return "the server's default set"
	}
	shown := uids[:min(len(uids), maxListedUIDs)]
	v := strings.Join(shown, ", ")
	if more := len(uids) - len(shown); more > 0 {
		v += " and " + itoa(int64(more)) + " more"
	}
	return v
}

// senderPanels are the panels of a sender.
func senderPanels(c *ctx, s *v1.Sender) []panelSpec {
	h := s.GetHealth()
	last := whenText(c, h.GetLastSuccessTime())
	if last == "" {
		last = "never"
	}
	failed := ""
	if n := h.GetFailedConnections(); n > 0 {
		failed = num(int64(n)) + " in a row"
	}
	return []panelSpec{
		rowsPanel(c, "Destination", destinationPairs(s)),
		rowsPanel(c, "Health", []pair{
			{"Health", output.SenderHealth(h)},
			{"Since", whenText(c, h.GetSince())},
			{"Enabled", yesNoWord(s.GetEnabled())},
			{"Failed tries", failed},
			{"Next try", whenText(c, h.GetNextTryTime())},
			{"Last success", last},
		}),
		rowsPanel(c, "Limits", senderLimits(s)),
		rowsPanel(c, "Sends", append([]pair{{"Allow identified", allowIdentifiedText(s.GetAllowIdentified())}},
			madePairs(c, s.GetCreateTime(), s.GetUpdateTime())...)),
	}
}

// destinationPairs say where a sender sends: a DICOM peer's host, port and AE
// titles, or a DICOMweb endpoint and how it signs in, and the TLS of either.
func destinationPairs(s *v1.Sender) []pair {
	tlsWords := func(t *v1.SenderTls) string {
		if t == nil {
			return "off (plain TCP)"
		}
		v := "on"
		if t.GetCaFile() != "" {
			v += ", CA file " + t.GetCaFile()
		}
		if t.GetServerName() != "" {
			v += ", server name " + t.GetServerName()
		}
		return v
	}
	if st := s.GetStow(); st != nil {
		held := "none held"
		if st.GetCredentialSet() {
			held = "held (never shown)"
		}
		size := serverDefault
		if n := st.GetMaxRequestBytes(); n > 0 {
			size = output.Human(n)
		}
		per := serverDefault
		if n := st.GetMaxInstancesPerRequest(); n > 0 {
			per = num(int64(n)) + " instances"
		}
		return []pair{{"Type", "DICOMweb (STOW-RS)"}, {"URL", output.PeerURL(st.GetUrl(), st.GetUrlWithheld())},
			{"Sign-in", strings.ToLower(strings.TrimPrefix(st.GetAuthentication().String(), "STOW_AUTHENTICATION_"))},
			{"User", st.GetUsername()}, {"Header", st.GetHeaderName()}, {"Credential", held}, {"TLS", tlsWords(st.GetTls())},
			{"Per request", per}, {"Max request", size}, {"Transcoding", transcodeWords(st.GetTranscode())},
			{"Takes", orWords(strings.Join(st.GetAcceptedSyntaxes(), ", "), "every syntax, as stored")}}
	}
	d := s.GetDimse()
	return []pair{{"Type", "DICOM (DIMSE)"}, {"Host", d.GetHost()}, {"Port", itoa(int64(d.GetPort()))},
		{"Called AE", d.GetCalledAeTitle()}, {"Calling AE", orWords(d.GetCallingAeTitle(), serverDefault)}, {"TLS", tlsWords(d.GetTls())},
		{"Transcoding", transcodeWords(d.GetTranscode())}}
}

// transcodeWords is a sender's transcoding mode in words.
func transcodeWords(t v1.Transcode) string {
	if t == v1.Transcode_TRANSCODE_NEVER {
		return "never: stored bytes only"
	}
	return "lossless, when the peer needs another syntax"
}

// senderLimits are how hard a sender may push its peer: associations at once,
// bytes a second and how long it waits.
func senderLimits(s *v1.Sender) []pair {
	assoc := serverDefault
	if n := s.GetMaxAssociations(); n > 0 {
		assoc = "at most " + num(int64(n)) + " at once"
	}
	rate := "no limit"
	if n := s.GetMaxBytesPerSecond(); n > 0 {
		rate = output.Human(n) + " a second at most"
	}
	return []pair{
		{"Associations", assoc},
		{"Rate", rate},
		{"Connect wait", orWords(durationWords(s.GetConnectTimeout()), serverDefault)},
		{"Answer wait", orWords(durationWords(s.GetResponseTimeout()), serverDefault)},
	}
}
