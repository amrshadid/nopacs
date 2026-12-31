// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newReceiver builds the receiver noun.
func (a *app) newReceiver() *cobra.Command {
	return group("receiver", "Create, list, show, update and delete a tenant's receivers",
		`A receiver is a way for data to arrive at a tenant: a DICOM listener on one
port of the server that admits only the callers it lists (type dimse), or the
tenant's STOW-RS service for the keys it lists (type stow), or the files its
import jobs read from a directory the installation allotted (type import), or
the server's own transfers between tenants (type job). Each
writes what it receives to the server's incoming area and groups it into receptions that
are archived to its storage. The ports and addresses a DIMSE receiver may use
are the installation's to allot (the settings receiver.ports and
receiver.bind-addresses).
Every command takes the tenant first. Adding, changing and removing need the
admin role on the tenant; list and show need the reader role.`,
		a.newReceiverCreate(), a.newReceiverList(), a.newReceiverShow(), a.newReceiverUpdate(), a.newReceiverTryProfile(), a.newReceiverNaming(), a.newReceiverDelete())
}

// newReceiverCreate builds "receiver create".
func (a *app) newReceiverCreate() *cobra.Command {
	var idempotencyKey string
	var f receiverFlags
	var testOnly, existsOk bool
	cmd := &cobra.Command{
		Use:     "create <tenant> <name> --storage NAME [--port N] --aet TITLE [--allow-aet T | --allow-from CIDR | --any-caller] [--enabled] | --type stow --storage NAME [--allow-key ID] [--enabled] | --type import --storage NAME --root NAME --layout plain|pattern [--pattern RE --unit-depth N] [--enabled]",
		Aliases: []string{"add"},
		Short:   "Create a receiver in a tenant",
		Long: `Add a DICOM receiver to a tenant. It listens on its port only when it is
enabled (--enabled), and admits only the callers it lists: a receiver added
with no caller admits nobody, and one is open to everyone only with
--any-caller. A caller is admitted when it matches at least one rule: its
Calling AE Title (--allow-aet), the range its connection comes from
(--allow-from), or both together (--allow-aet-from TITLE@CIDR). The rules are
alternatives: --allow-aet PRISMA1 --allow-from 10.20.0.0/24 admits PRISMA1 from
anywhere and anyone from 10.20.0.0/24, not PRISMA1 only from there; to require
both, give --allow-aet-from PRISMA1@10.20.0.0/24. An AE title is what a caller
says it is, so alone it identifies a caller only on a network the site trusts.

Several receivers of a tenant may listen on one port, so that a site opens one
port in its firewall: give each its own --aet. The title a sender calls names
the receiver, whose callers, profile, naming and services alone apply. Those
enabled on a port need the same --bind-address and TLS files; a receiver that
differs, or has another's title, is refused.

What arrives is archived to the tenant's storage named by --storage, under
labels the naming rule makes. Without --naming-* the default rule is used, which
carries no value the sender gave: its patient label is the keyed hash of the
Patient ID together with the Issuer of Patient ID and its qualifiers, so two
hospitals' patients of one Patient ID are two patients. A file with no issuer
takes the receiver's --namespace in the issuer's place; leave it out for the
tenant's default namespace, under which such a file is named by its Patient ID
alone. A reception is complete after --quiet-period
without a file for its study, or --max-open-time from its first file. Labels
are never withheld: every key that lists the archive, a masked key's too, and
the logs, events, audit entries and webhooks read them. So a rule that puts a
value identifying a person into a label as received ({PatientID},
{PatientName}, {AccessionNumber}, any attribute the DICOM Basic Profile
removes) is refused unless --allow-identifying-labels says it is meant;
{#PatientID} hashes it.

--accept-unknown-classes and --accept-unknown-syntaxes also take SOP classes
and transfer syntaxes the server does not know, such as a vendor's private
class or syntax, kept as sent; both are off by default, so such a store is
refused at negotiation.

With --type stow the receiver is instead the tenant's STOW-RS service,
POST /tenants/<tenant>/dicom-web/studies (PS3.18 10.5): it takes the instances
stored with a key it lists (--allow-key, repeat for more), and that key must
also hold writer or more on the tenant. One added with no key takes nothing. A
key is listed by one stow receiver of a tenant at most. Each part is bounded by
--max-file-size and each request by --max-request-size.

With --type job the receiver never listens either: only the server's own jobs
hand it files, the transfers between tenants (nopacs transfer create). Its
routing, --profile and checks apply to them as to any receiver, so what it
archives is this tenant's own.

With --type import the receiver never listens: it takes the files its import
jobs (nopacs job import) read from a directory under an import root the
installation allotted to the tenant (--root; the settings import.roots and
import.allowed-roots). --layout plain reads nothing of a file's path; --layout
pattern reads it by --pattern, an RE2 pattern with named parts the naming
templates use ({project}, {study}), and makes one unit of work per folder
--unit-depth levels down. A map, a CSV file under the root (--map-file) or one
given with each job, fills one more part (--map-gives) from the row whose
--map-key-column values are the file's --map-key-part values, read from
--map-value-column. Its map file is a path, shown to operators only.

--forward-to names a sender of the tenant (repeat for more): when a reception
is complete and archived, the server makes a send job for it to each, so what
arrives is passed on without anyone asking. It never delays a reception.

--profile NAME@VERSION de-identifies what arrives by that version of one of the
tenant's profiles (nopacs profile list), before anything is archived; a new
version of the profile runs nowhere until a receiver is changed to it.
--as-received archives what arrives as it was sent, which the tenant's setting
receiver.allow-as-received must allow. Try a version on sample files first
(nopacs profile try).

The answer says whether the receiver could start: its health is up, or down
with the reason, such as a port the server could not take.`,
		Example: `  nopacs storage create lab1 main --type dir --root fast
  nopacs receiver create lab1 scanner1 --storage main --port 11112 --aet NOPACS \
      --allow-aet-from PRISMA1@10.20.0.0/24 --enabled
  nopacs receiver create lab1 forwarded --storage main --port 11114 --aet FWD --allow-aet PRISMA1 --forward-to pacs
  nopacs receiver create lab1 research --storage main --port 11115 --aet RESEARCH --allow-aet PRISMA1 --profile research@3
  nopacs receiver create lab1 open --storage main --port 11113 --aet OPEN --any-caller
  nopacs receiver create lab1 web --type stow --storage main --allow-key 7QmXc2LpZ4 --enabled
  nopacs receiver create lab1 old-tree --type import --storage main --root old --layout pattern \
      --pattern '^(?P<project>[^/]+)/(?P<study>[^/]+)/.+$' --unit-depth 2 \
      --naming-patient '{project}_{patient}' --naming-study '{project}_{study}' --naming-series '{#SeriesInstanceUID}' \
      --map-file patients.csv --map-key-column project --map-key-column label --map-key-part project \
      --map-key-part study --map-value-column subject_label --map-gives patient --as-received --enabled`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			r, _, err := f.receiver(cmd, args[1])
			if err != nil {
				return err
			}
			f.noteSeparateRules(a)
			f.noteIdentifying(a, r, r.GetImporter())
			if f.storage == "" || (r.GetDimse() != nil && f.aet == "") {
				return fault.New(fault.Invalid, "a receiver needs --storage, and a dimse receiver --aet")
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.CreateReceiverResponse, error) {
				return c.Receivers.CreateReceiver(ctx, &v1.CreateReceiverRequest{IdempotencyKey: idempotencyKey, Tenant: args[0], Receiver: r, ValidateOnly: testOnly,
					AllowIdentifyingLabels: f.allowIdentifying})
			})
			if !testOnly {
				res, err = existsOK(ctx, cmd, res, err, existsOk, r, func(ctx context.Context) (*v1.CreateReceiverResponse, *v1.Receiver, error) {
					got, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetReceiverResponse, error) {
						return c.Receivers.GetReceiver(ctx, &v1.GetReceiverRequest{Tenant: args[0], Name: args[1]})
					})
					return &v1.CreateReceiverResponse{Receiver: got.GetReceiver()}, got.GetReceiver(), err
				})
			}
			if err != nil {
				return err
			}
			if testOnly {
				return a.receiverTestOnlyOut(res, res.GetReceiver(), res.GetChecks(), args[0])
			}
			if err := messageOut(a, res, func(w io.Writer) error {
				return a.receiverDetails(w, res.GetReceiver(), portSharers(ctx, c, cmd, args[0], res.GetReceiver())...)
			}); err != nil {
				return err
			}
			a.next(nextAfterReceiver(args[0], res.GetReceiver()))
			return nil
		}),
	}
	f.add(cmd, false)
	sectionReceiverFlags(cmd, false)
	addTestOnly(cmd, &testOnly, "what needs no listening (the port free, the TLS files readable and matching, the profile loadable)", false)
	addIdempotencyKeyFlag(cmd, &idempotencyKey)
	addExistsOK(cmd, &existsOk, "")
	return cmd
}

// receiverTestOnlyOut prints the answer of an add or a change asked with
// --test-only: the receiver as it would be and its checks, and exits 1 when
// a check failed.
func (a *app) receiverTestOnlyOut(res proto.Message, r *v1.Receiver, checks *v1.ReceiverChecks, tenantName string) error {
	what := fmt.Sprintf("receiver %s of tenant %s", output.Clean(r.GetName()), output.Clean(tenantName))
	if err := messageOut(a, res, func(w io.Writer) error {
		if err := testOnlyHeader(w, what); err != nil {
			return err
		}
		if err := a.receiverDetails(w, unsaved(r)); err != nil {
			return err
		}
		return a.receiverChecksTable(w, checks)
	}); err != nil {
		return err
	}
	return testOnlyFailed(checks.GetPassed(), causeFailed, what)
}

// spanText words a length of time in the units a flag takes: 1h, 5m, 90s.
func spanText(d *durationpb.Duration) string {
	if d == nil {
		return "-"
	}
	t := d.AsDuration()
	switch {
	case t >= time.Hour && t%time.Hour == 0:
		return strconv.FormatInt(int64(t/time.Hour), 10) + "h"
	case t >= time.Minute && t%time.Minute == 0:
		return strconv.FormatInt(int64(t/time.Minute), 10) + "m"
	}
	return strconv.FormatInt(int64(t/time.Second), 10) + "s"
}

// callerText words the callers a DIMSE receiver admits.
func callerText(d *v1.DimseReceiver) string {
	switch c := d.GetCallers().(type) {
	case *v1.DimseReceiver_AnyCaller:
		return "any caller"
	case *v1.DimseReceiver_AllowedCallers:
		var rules []string
		for _, r := range c.AllowedCallers.GetRules() {
			title, from := r.GetCallingAeTitle(), r.GetAddressRange()
			switch {
			case title != "" && from != "":
				rules = append(rules, title+" from "+from)
			case title != "":
				rules = append(rules, title+" (any address)")
			default:
				rules = append(rules, "any caller from "+from)
			}
		}
		if len(rules) == 0 {
			return "nobody"
		}
		return strings.Join(rules, "; ")
	}
	return "nobody"
}

// countText words a list of UIDs a receiver accepts: the default set when it
// is empty.
func countText(uids []string) string {
	if len(uids) == 0 {
		return "the server's default set"
	}
	return strings.Join(uids, ", ")
}

// unknownDetails says what a DIMSE receiver takes beyond the classes and
// syntaxes the server knows; nothing when it takes neither, the default.
func unknownDetails(d *v1.DimseReceiver) []output.Pair {
	var out []output.Pair
	if d.GetAcceptUnknownClasses() {
		out = append(out, output.Pair{Label: "Unknown classes", Value: "taken, kept as sent (a private class, a later edition's)"})
	}
	if d.GetAcceptUnknownSyntaxes() {
		out = append(out, output.Pair{Label: "Unknown syntaxes", Value: "taken, kept as sent and never de-identified"})
	}
	return out
}

// namingText words a receiver's naming rule.
func namingText(n *v1.NamingRule) string {
	if n == nil {
		return "default"
	}
	text := fmt.Sprintf("patient %s, study %s, series %s", n.GetPatient(), n.GetStudy(), n.GetSeries())
	for _, e := range n.GetExtractors() {
		optional := ""
		if e.GetOptional() {
			optional = " (optional)"
		}
		text += fmt.Sprintf("; extract %s from %s%s", e.GetPattern(), e.GetAttribute(), optional)
	}
	return text
}

// receiverType names a receiver's type: dimse, stow, import or job.
func receiverType(r *v1.Receiver) string {
	switch {
	case r.GetStow() != nil:
		return "stow"
	case r.GetImporter() != nil:
		return "import"
	case r.GetJob() != nil:
		return "job"
	}
	return "dimse"
}

// receiverDetails writes one receiver as labeled lines.
func (a *app) receiverDetails(w io.Writer, r *v1.Receiver, extra ...output.Pair) error {
	enabled := "no"
	if r.GetEnabled() {
		enabled = "yes"
	}
	typ := receiverType(r)
	pairs := []output.Pair{
		{Label: "Name", Value: r.GetName()},
		{Label: "Type", Value: typ},
		{Label: "Enabled", Value: enabled},
		{Label: "Health", Value: output.ReceiverHealth(r.GetHealth())},
	}
	if r.GetHealth().GetSince() != nil {
		pairs = append(pairs, output.Pair{Label: "Health since", Value: a.when(r.GetHealth().GetSince())})
	}
	pairs = append(pairs, output.Pair{Label: "Storage", Value: r.GetStorage()})
	if d := r.GetDimse(); d != nil {
		tls := "none (plain TCP)"
		if t := d.GetTls(); t != nil {
			tls = "certificate " + t.GetCertificateFile() + ", private key " + t.GetPrivateKeyFile()
			if t.GetClientCaFile() != "" {
				tls += ", client certificates verified against " + t.GetClientCaFile()
			}
		}
		pairs = append(pairs,
			output.Pair{Label: "Port", Value: strconv.Itoa(int(d.GetPort()))},
			output.Pair{Label: "Bind address", Value: output.Dash(d.GetBindAddress())},
			output.Pair{Label: "AE title", Value: d.GetAeTitle()},
			output.Pair{Label: "Admits", Value: callerText(d)},
			output.Pair{Label: "TLS", Value: tls},
			output.Pair{Label: "SOP classes", Value: countText(d.GetSopClasses())},
			output.Pair{Label: "Transfer syntaxes", Value: countText(d.GetTransferSyntaxes())})
		pairs = append(pairs, unknownDetails(d)...)
		pairs = append(pairs, qrDetails(d.GetQueryRetrieve())...)
		pairs = append(pairs, commitDetails(d.GetCommitment())...)
		pairs = append(pairs, wlDetails(d.GetWorklist())...)
		pairs = append(pairs, rejectionDetails(d.GetRejections())...)
	}
	if s := r.GetStow(); s != nil {
		keys := "no key"
		if len(s.GetKeyIds()) > 0 {
			keys = strings.Join(s.GetKeyIds(), ", ")
		}
		pairs = append(pairs,
			output.Pair{Label: "Takes keys", Value: keys},
			output.Pair{Label: "Max request size", Value: output.Bytes(s.GetMaxRequestBytes())})
		pairs = append(pairs, rejectionDetails(s.GetRejections())...)
	}
	if im := r.GetImporter(); im != nil {
		pairs = append(pairs, importDetails(im)...)
	}
	pairs = append(pairs, output.Pair{Label: "Naming", Value: namingText(r.GetNaming())})
	if w := output.IdentifyingWords(r); w != "" {
		pairs = append(pairs, output.Pair{Label: "Warning", Value: w})
	}
	pairs = append(pairs,
		output.Pair{Label: "Quiet period", Value: spanText(r.GetQuietPeriod())},
		output.Pair{Label: "Max open time", Value: spanText(r.GetMaxOpenTime())},
		output.Pair{Label: "Max file size", Value: output.Bytes(r.GetMaxFileBytes())})
	if ns := r.GetNamespace(); ns != "" {
		pairs = append(pairs, output.Pair{Label: "Namespace", Value: ns})
	}
	// A receiver that follows the tenant's defacing says nothing of it.
	if r.GetDeface() != v1.DefaceMode_DEFACE_MODE_UNSPECIFIED {
		pairs = append(pairs, output.Pair{Label: "Defacing", Value: defaceText(r.GetDeface())})
	}
	if j := joinText(r); j != "" {
		pairs = append(pairs, output.Pair{Label: "Results", Value: j})
	}
	if len(r.GetForwardTo()) > 0 {
		pairs = append(pairs, output.Pair{Label: "Forwards to", Value: strings.Join(r.GetForwardTo(), ", ")})
	}
	if v := r.GetRuleSetVersion(); v > 0 {
		pairs = append(pairs, output.Pair{Label: "Routing", Value: "rule set version " + strconv.Itoa(int(v)) + " (nopacs route get)"})
	}
	switch {
	case r.GetProfile() != nil:
		pairs = append(pairs, output.Pair{Label: "De-identification", Value: "profile " + r.GetProfile().GetName() + "@" + strconv.Itoa(int(r.GetProfile().GetVersion()))})
	case r.GetAsReceived() != nil:
		pairs = append(pairs, output.Pair{Label: "De-identification", Value: "none: archived as received"})
	}
	pairs = append(pairs, output.Pair{Label: "Given labels", Value: output.GivenLabels(r.GetAcceptGivenLabels())})
	pairs = append(pairs, extra...)
	pairs = append(pairs,
		output.Pair{Label: "Created", Value: a.when(r.GetCreateTime())},
		output.Pair{Label: "Updated", Value: a.when(r.GetUpdateTime())})
	pairs = append(pairs, a.verboseOnly("Etag", r.GetEtag())...)
	return output.Details(w, a.style(), pairs)
}

// newReceiverList builds "receiver list".
func (a *app) newReceiverList() *cobra.Command {
	var l listFlags
	cmd := &cobra.Command{
		Use:   "list <tenant>",
		Short: "List a tenant's receivers with their health",
		Long: `List a tenant's receivers ordered by name, each with whether it accepts data
now: up, or down with the reason (disabled, a port in use, a certificate that
cannot be read, too little free space, and so on). Receivers of one port share
it, told apart by their AE titles. A removed receiver is not listed.`,
		Example: `  nopacs receiver list lab1
  nopacs receiver list lab1 --json`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := l.check(); err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			receivers, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]*v1.Receiver, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListReceiversResponse, error) {
					return c.Receivers.ListReceivers(ctx, &v1.ListReceiversRequest{Tenant: args[0], PageSize: size, PageToken: token})
				})
				if err != nil {
					return nil, "", err
				}
				return res.GetReceivers(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			return listOut(a, "receivers", receivers, more, func() error {
				rows := make([][]string, 0, len(receivers))
				for _, r := range receivers {
					port, aet := "-", "-"
					if d := r.GetDimse(); d != nil {
						port, aet = strconv.Itoa(int(d.GetPort())), d.GetAeTitle()
					}
					rows = append(rows, []string{r.GetName(), receiverType(r), port, aet, r.GetStorage(), receiverProfileText(r), output.ReceiverHealth(r.GetHealth())})
				}
				return a.write(func(w io.Writer) error {
					if err := output.Table(w, a.style(), []string{"NAME", "TYPE", "PORT", "AET", "STORAGE", "PROFILE", "HEALTH"}, rows); err != nil {
						return err
					}
					for _, warn := range identifyingWarnings(receivers) {
						if _, err := io.WriteString(w, "warning: "+warn+"\n"); err != nil {
							return err
						}
					}
					return nil
				})
			})
		}),
	}
	l.add(cmd)
	return cmd
}

// newReceiverShow builds "receiver show".
func (a *app) newReceiverShow() *cobra.Command {
	return &cobra.Command{
		Use:   "show <tenant> <name>",
		Short: "Show one receiver with its health now",
		Long: `Show one receiver of a tenant: its port, AE title, the callers it admits, its
TLS files, its naming rule and limits, and whether it accepts data now. "Shares
port with" names the receivers on the same port. "Used by" names the nodes that
pull studies in through it; a transfer into the tenant lands through a receiver of type job, which the server checks.`,
		Example: `  nopacs receiver show lab1 scanner1`,
		Args:    exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetReceiverResponse, error) {
				return c.Receivers.GetReceiver(ctx, &v1.GetReceiverRequest{Tenant: args[0], Name: args[1]})
			})
			if err != nil {
				return err
			}
			used := append(portSharers(ctx, c, cmd, args[0], res.GetReceiver()), receiverUsedBy(ctx, c, cmd, args[0], args[1])...)
			if rc := res.GetReceiver().GetRefusedLately(); rc != nil {
				used = append(used, output.Pair{Label: "Refused lately", Value: a.refusedText(args[0], args[1], rc)})
			}
			return messageOut(a, res, func(w io.Writer) error { return a.receiverDetails(w, res.GetReceiver(), used...) })
		}),
	}
}

// newReceiverUpdate builds "receiver update".
func (a *app) newReceiverUpdate() *cobra.Command {
	var ifMatch string
	var force, testOnly bool
	var forceReason string
	var f receiverFlags
	cmd := &cobra.Command{
		Use:     "update <tenant> <name> [flags of the fields to change]",
		Aliases: []string{"set"},
		Short:   "Change some fields of a receiver",
		Long: `Change the fields of a receiver that the flags name, and no other. A change of
the port, address, AE title, TLS, callers, SOP classes or transfer syntaxes
restarts the listener after the stores in flight finish, and no other receiver
of its port. To change the address or TLS files of a shared port, disable its
other receivers, change this one, then give each of the others the same as it
is enabled again. A change of the storage, naming rule, quiet period, longest open time or size bound applies to what
arrives from then on.

Callers are replaced whole: --allow-aet, --allow-from and --allow-aet-from set
the list (each is a rule of its own; --allow-aet-from TITLE@CIDR requires both), --any-caller opens the receiver to everyone, and --no-callers closes
it. --sop-class "" and --transfer-syntax "" return to the server's default
set. A stow receiver's keys are replaced whole by --allow-key, and --no-keys
closes it. The three naming templates are given together, and --default-naming
returns to the default rule; a rule whose labels would hold a value that
identifies a person as received needs --allow-identifying-labels, as on create. --forward-to replaces the list of senders each
reception is sent to when it is archived, and --forward-to "" stops forwarding.
--profile NAME@VERSION or --as-received changes what the receiver does to what
arrives from then on; nothing already archived changes. Changing from one
profile version to another needs the new version tried first over the
receiver's last receptions ("receiver try-profile") with no file it would hold;
--force with --force-reason TEXT points the receiver at a version that was not
tried or whose trial held files, and the reason is audited.
--enabled=false stops a receiver without removing it. An import receiver's
--root, --layout, --pattern, --unit-depth, --map-file and --map-* flags each
change that field alone, and are refused while one of its jobs is queued or
running.`,
		Example: `  nopacs receiver update lab1 scanner1 --profile research@5 --force --force-reason "the site's new rule, tried on another receiver"
  nopacs receiver update lab1 scanner1 --quiet-period 5m
  nopacs receiver update lab1 scanner1 --allow-aet PRISMA1 --allow-aet SKYRA2
  nopacs receiver update lab1 scanner1 --enabled=false
  nopacs receiver update lab1 scanner1 --forward-to pacs --forward-to archive2
  nopacs receiver update lab1 scanner1 --profile research@4
  nopacs receiver update lab1 web --allow-key 7QmXc2LpZ4 --allow-key 9FvTb8RkW3
  nopacs receiver update lab1 old-tree --pattern '^(?P<project>[^/]+)/arc[0-9]{3}/(?P<study>[^/]+)/.+$' --unit-depth 3`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			r, paths, err := f.receiver(cmd, args[1])
			if err != nil {
				return err
			}
			f.noteSeparateRules(a)
			if len(paths) == 0 {
				return fault.New(fault.Invalid, "nothing to change: give at least one flag, such as --quiet-period")
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			// A change that gives only a naming rule carries no import
			// configuration: the stored receiver's is read, so the rule is
			// judged with the parts its layout gives.
			im := r.GetImporter()
			if im == nil && f.allowIdentifying && r.GetNaming() != nil {
				im = storedImporter(ctx, c, cmd, args[0], args[1])
			}
			f.noteIdentifying(a, r, im)
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.UpdateReceiverResponse, error) {
				return c.Receivers.UpdateReceiver(ctx, &v1.UpdateReceiverRequest{Etag: ifMatch, Tenant: args[0], Receiver: r, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths},
					Force: force, ForceReason: forceReason, ValidateOnly: testOnly, AllowIdentifyingLabels: f.allowIdentifying})
			})
			if err != nil {
				return err
			}
			if testOnly {
				return a.receiverTestOnlyOut(res, res.GetReceiver(), res.GetChecks(), args[0])
			}
			return messageOut(a, res, func(w io.Writer) error {
				return a.receiverDetails(w, res.GetReceiver(), portSharers(ctx, c, cmd, args[0], res.GetReceiver())...)
			})
		}),
	}
	f.add(cmd, true)
	sectionReceiverFlags(cmd, true)
	cmd.Flags().BoolVar(&force, "force", false, "point the receiver at a profile version that was not tried or whose trial held files; needs --force-reason")
	cmd.Flags().StringVar(&forceReason, "force-reason", "", "why the change is forced; audited")
	addTestOnly(cmd, &testOnly, "check the receiver as the change would leave it, without listening", false)
	addIfMatchFlag(cmd, &ifMatch)
	return cmd
}

// newReceiverDelete builds "receiver delete".
func (a *app) newReceiverDelete() *cobra.Command {
	var cf confirmFlags
	cmd := &cobra.Command{
		Use:     "delete <tenant> <name> [--yes | --dry-run]",
		Aliases: []string{"remove"},
		Short:   "Stop a receiver and delete its configuration",
		Long: `Stop a receiver, after the stores in flight finish, and remove its
configuration. Its receptions stay and those in progress go on to their end,
and its name stays held, so a name in a record always means one receiver, while
a reception or a quarantined file names it. A repeated command finds no
receiver and exits 4.

On a terminal the command asks for the receiver's name to be typed again;
--yes skips the question, and without a terminal --yes is required (exit 2
otherwise, nothing sent). --dry-run says what it would do and sends nothing.`,
		Example: `  nopacs receiver delete lab1 scanner1 --dry-run
  nopacs receiver delete lab1 scanner1 --yes`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if ok, err := a.gate(cf, "the name of receiver", args[1], "removed",
				fmt.Sprintf("stop receiver %q of tenant %q and remove its configuration; its receptions stay", output.Clean(args[1]), output.Clean(args[0]))); !ok {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.DeleteReceiverResponse, error) {
				return c.Receivers.DeleteReceiver(ctx, &v1.DeleteReceiverRequest{Tenant: args[0], Name: args[1]})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "receiver %s of tenant %s stopped and removed; its receptions stay\n", output.Clean(args[1]), output.Clean(args[0]))
				return err
			})
		}),
	}
	cf.add(cmd)
	return cmd
}
