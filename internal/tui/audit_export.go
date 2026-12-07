// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/auditexport"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/newfile"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file holds the export of an audit log to a file, and the public keys
// that check its signatures outside the server. The file is written by
// auditexport, as the command line writes it: to a temporary beside the name,
// given the name only when the stream ended whole, so a cut export is never
// taken for a whole one, and never over a file that is there. The export is
// the evidence a person keeps outside the server; a wrong path must not
// destroy an earlier one.

// The labels of the export form's fields.
const (
	lblExportFrom = "From seq"
	lblExportTo   = "To seq"
	lblExportFile = "File"
	// lblExportFormat is the choice between the JSON lines and DICOM audit
	// messages.
	lblExportFormat = "Format"
)

// The words of the export's format choice.
const (
	exportJSONLines = "JSON lines (the evidence)"
	exportDICOM     = "DICOM audit messages (XML, one a line)"
)

// auditExportedMsg is the answer of an export written whole.
type auditExportedMsg struct{ sum auditexport.Summary }

// auditExportCommand is the command that writes the same export.
func auditExportCommand(scope *v1.Scope) string {
	return "nopacs audit export" + auditScopeFlag(scope) + " [--from-seq SEQ] [--to-seq SEQ] --out FILE"
}

// scopeAdmin says whether the caller is an admin of the log a scope names: of
// the tenant, or of the installation. The server checks every call.
func scopeAdmin(c *ctx, scope *v1.Scope) bool {
	if t := scope.GetTenant(); t != "" {
		return c.acc.onTenant(t, v1.Role_ROLE_ADMIN)
	}
	return c.acc.onInstallation(v1.Role_ROLE_ADMIN)
}

// newAuditExportForm asks where to write an audit log's sealed entries, and
// which of them. A file that exists is never replaced.
func newAuditExportForm(c *ctx, scope *v1.Scope) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Export the audit log of " + scopeName(scope),
		intro: []string{
			"The sealed entries and the checkpoints that cover them are written to the file as JSON lines, with the public keys and what else checks them outside the server. Entries not sealed yet are not exported. The file is readable by you alone.",
			"Export before setting audit.retention: what retention prunes is gone. Keep the last digest outside the installation to check a later verification against it.",
		},
		fields: []formField{
			{label: lblExportFile, hint: "a new file to write, such as audit.jsonl; a file already there is never replaced"},
			{label: lblExportFrom, hint: "optional: the first seq, moved back to the start of the checkpoint that covers it"},
			{label: lblExportTo, hint: "optional: the last seq; the export ends with the checkpoint that covers it"},
			{label: lblExportFormat, choices: []string{exportJSONLines, exportDICOM}},
		},
		verb:    "export",
		refusal: true,
		cmd:     auditExportCommand(scope),
		topic:   topicAudit,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		out := f.valueOf(lblExportFile)
		if out == "" {
			return nil, fault.New(fault.Invalid, "name the file to write")
		}
		req := &v1.ExportAuditRequest{Scope: scope}
		var err error
		if v := f.valueOf(lblExportFrom); v != "" {
			if req.FromSeq, err = seqField(v, "the first seq"); err != nil {
				return nil, err
			}
		}
		if v := f.valueOf(lblExportTo); v != "" {
			to, err := seqField(v, "the last seq")
			if err != nil {
				return nil, err
			}
			if to < req.FromSeq {
				return nil, fault.New(fault.Invalid, "the last seq is below the first")
			}
			req.ToSeq = &to
		}
		// Said on the form at once; the writer checks again when it gives
		// the file its name.
		if err := newfile.Absent(out, "export"); err != nil {
			return nil, err
		}
		return exportAudit(c, f.id, req, out, f.valueOf(lblExportFormat) == exportDICOM), nil
	}
	f.result = func(c *ctx, _ formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(auditExportedMsg)
		if !ok {
			return nil, nil, false
		}
		d := detailScreen{base: base{c.newID()}, heading: "Exported the audit log of " + scopeName(scope), ref: m.sum, panels: auditExportPanels,
			cmd: auditExportCommand(scope), topic: topicAudit}
		return d, nil, true
	}
	return f
}

// seqField reads a sequence number typed in a form: a whole number of 0 or
// more.
func seqField(text, name string) (int64, error) {
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil || n < 0 {
		return 0, fault.New(fault.Invalid, name+" is a whole number of 0 or more")
	}
	return n, nil
}

// exportAudit writes the export through auditexport, the writer the command
// line's --out uses. No deadline is applied: a long log takes as long as it
// takes, and esc cancels.
func exportAudit(c *ctx, owner int, req *v1.ExportAuditRequest, out string, dicom bool) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		write := auditexport.ToFile
		if dicom {
			write = auditexport.DICOMFile
		}
		sum, err := write(ctx, cl, req, out)
		if err != nil {
			return failMsg{err}
		}
		return auditExportedMsg{sum: sum}
	})
}

// auditExportPanels say what was written and where, and what to keep outside
// the installation.
func auditExportPanels(c *ctx, ref any) []panelSpec {
	s, _ := ref.(auditexport.Summary)
	last := "none: nothing was sealed in the range"
	if s.LastDigest != "" {
		last = s.LastDigest
	}
	holds := []pair{
		{"Log", s.Log + ", installation " + s.InstallationID},
		{"Seq", fmt.Sprintf("%d to %d", s.FromSeq, s.ToSeq)},
		{"Entries", num(s.Entries)},
		{"Checkpoints", num(s.Checkpoints) + " (" + num(s.Pruned) + " pruned)"},
	}
	if s.Format == string(auditexport.FormatDICOM) {
		mapped := 0
		for _, n := range s.Mapped {
			mapped += n
		}
		holds = append(holds, pair{"DICOM messages", num(s.Messages) + " written, for " + num(int64(mapped)) + " entries"})
		if len(s.Unmapped) > 0 {
			n := 0
			for _, v := range s.Unmapped {
				n += v
			}
			holds = append(holds, pair{"No DICOM message", num(int64(n)) + " entries of " + num(int64(len(s.Unmapped))) + " methods; they are only in the JSON lines (the command line lists them)"})
		}
	}
	return []panelSpec{
		rowsPanel(c, "File", []pair{{"Path", s.File}, {"Written", "a new file; none is ever replaced"}, {"Mode", "readable by you alone"}}),
		rowsPanel(c, "What it holds", holds),
		rowsPanel(c, "Keep outside the installation", []pair{
			{"Last digest", last},
			{"Check it with", "nopacs audit verify --expect-digest, and the public keys (tab on the audit log, then public keys)"},
		}),
	}
}

// auditKeysMsg is the answer of the audit public keys.
type auditKeysMsg struct{ res *v1.GetAuditPublicKeyResponse }

// newAuditKeys makes the screen of the public keys that check the audit
// logs' checkpoints. They are public: they check a signature and cannot make
// one, so any caller may read them, and each is shown as the PEM an auditor
// copies.
func newAuditKeys(c *ctx) (screen, tea.Cmd) {
	d := detailScreen{base: base{c.newID()}, heading: "Audit public keys", ref: auditKeysMsg{res: &v1.GetAuditPublicKeyResponse{}}, loading: true,
		topic: topicAudit, crumbText: "public keys", cmd: "nopacs audit public-key [--version N] [--json]"}
	d.panels = func(c *ctx, ref any) []panelSpec {
		m, _ := ref.(auditKeysMsg)
		return auditKeyPanels(c, m.res)
	}
	cl := c.client
	d.refetch = func(c *ctx, owner int, _ any) tea.Cmd {
		return c.call(owner, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "audit public-key", func(ctx context.Context) (*v1.GetAuditPublicKeyResponse, error) {
				return cl.AuditSeal.GetAuditPublicKey(ctx, &v1.GetAuditPublicKeyRequest{})
			})
			return answer(res, err, func(r *v1.GetAuditPublicKeyResponse) tea.Msg { return detailMsg{ref: auditKeysMsg{res: r}} })
		})
	}
	return d, d.refetch(c, d.id, nil)
}

// auditKeyPanels draw each key: whose it is, its version, whether it signs
// now, and its PEM one line to a row so it can be copied whole.
func auditKeyPanels(c *ctx, res *v1.GetAuditPublicKeyResponse) []panelSpec {
	if len(res.GetPublicKeys()) == 0 {
		return []panelSpec{rowsPanel(c, "Keys", []pair{{"Keys", "none yet"}})}
	}
	var panels []panelSpec
	for _, k := range res.GetPublicKeys() {
		sign := "no: it checks older checkpoints"
		switch {
		case k.GetCurrent():
			sign = "yes: it signs the checkpoints made now"
		case k.GetInstallationId() != res.GetInstallationId():
			sign = "no: brought from another installation"
		}
		pem := strings.Split(strings.TrimSpace(k.GetPublicKeyPem()), "\n")
		p := rowsPanel(c, "Key version "+strconv.Itoa(int(k.GetKeyVersion()))+" of "+clean(k.GetInstallationId()), []pair{
			{"Installation", k.GetInstallationId()}, {"Version", strconv.Itoa(int(k.GetKeyVersion()))}, {"Signs now", sign},
		}, func(int) []string {
			lines := []string{c.st.bold("PEM (Ed25519, RFC 8410)")}
			for _, l := range pem {
				lines = append(lines, "  "+l)
			}
			return lines
		})
		p.wide = true
		panels = append(panels, p)
	}
	return panels
}
