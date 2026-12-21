// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/header"
)

// The bounds of a test of a naming rule the server keeps: at most this many
// samples, each of at most this many values.
const (
	maxNamingSamples      = 20
	maxNamingSampleValues = 512
)

// namingFlagNames are the flags that set a naming rule.
var namingFlagNames = []string{"naming-patient", "naming-study", "naming-series", "naming-extract", "naming-preset"}

// namingFlags are the flags of a naming rule, shared by "receiver create",
// "receiver update" and "receiver naming test".
type namingFlags struct {
	patient, study, series string
	extract                []string
	preset                 string
}

// bind registers the flags on fl.
func (n *namingFlags) bind(fl *pflag.FlagSet) {
	fl.StringVar(&n.patient, "naming-patient", "", "the template of a new patient's label, such as pat-{#PatientIdentity} (the Patient ID with its issuer, the default) or sub-{subject}")
	fl.StringVar(&n.study, "naming-study", "", "the template of a new study's label, such as stu-{#StudyInstanceUID} or ses-{@visit:2} (the patient's visits numbered 01, 02 in order of arrival)")
	fl.StringVar(&n.series, "naming-series", "", "the template of a new series' label, such as ser-{#SeriesInstanceUID} or {SeriesDescription:clean}_run-{@run:2} (01, 02 for series of one description)")
	fl.StringArrayVar(&n.extract, "naming-extract", nil, "read named parts the templates use out of an attribute, written ATTRIBUTE=PATTERN with an RE2 pattern that matches the whole value, such as 'PatientComments=(?P<subject>[^^]+)\\^(?P<visit>.+)'; ATTRIBUTE?=PATTERN gives empty parts when the attribute is missing or does not match; repeat for up to 8")
	fl.StringVar(&n.preset, "naming-preset", "", "start from a ready-made rule, by name (nopacs receiver naming presets lists them with their templates); comes alone")
}

// exclusive marks a preset as given alone.
func (n *namingFlags) exclusive(cmd *cobra.Command) {
	for _, f := range namingFlagNames[:4] {
		cmd.MarkFlagsMutuallyExclusive("naming-preset", f)
	}
}

// given reports whether a flag of the rule was given.
func (n *namingFlags) given(cmd *cobra.Command) bool {
	for _, f := range namingFlagNames {
		if cmd.Flags().Changed(f) {
			return true
		}
	}
	return false
}

// rule returns the naming rule the flags give, nil when none was given. The
// server checks the rule; the command line only says which flags go
// together.
func (n *namingFlags) rule(cmd *cobra.Command) (*v1.NamingRule, error) {
	if !n.given(cmd) {
		return nil, nil
	}
	if n.preset != "" {
		return &v1.NamingRule{Preset: n.preset}, nil
	}
	if n.patient == "" || n.study == "" || n.series == "" {
		return nil, fault.New(fault.Invalid, "a naming rule has three templates: give --naming-patient, --naming-study and --naming-series together, or --naming-preset")
	}
	r := &v1.NamingRule{Patient: n.patient, Study: n.study, Series: n.series}
	for _, e := range n.extract {
		x, err := parseExtract(e)
		if err != nil {
			return nil, err
		}
		r.Extractors = append(r.Extractors, x)
	}
	return r, nil
}

// parseExtract reads one --naming-extract: ATTRIBUTE=PATTERN, or
// ATTRIBUTE?=PATTERN for an optional extractor. A private attribute by its
// creator, (gggg,"CREATOR",ee), may hold "=" in its creator, so the
// attribute ends at its closing parenthesis.
func parseExtract(s string) (*v1.NamingExtractor, error) {
	at := strings.IndexByte(s, '=')
	if strings.HasPrefix(s, "(") {
		if end := strings.IndexByte(s, ')'); end > 0 && end+1 < len(s) {
			if s[end+1] == '=' {
				at = end + 1
			} else if s[end+1] == '?' && end+2 < len(s) && s[end+2] == '=' {
				at = end + 2
			}
		}
	}
	if at <= 0 {
		return nil, fault.New(fault.Invalid, "--naming-extract "+strconv.Quote(s)+": write ATTRIBUTE=PATTERN, such as PatientComments=(?P<subject>.+)")
	}
	attr, pattern := s[:at], s[at+1:]
	optional := strings.HasSuffix(attr, "?")
	return &v1.NamingExtractor{Attribute: strings.TrimSuffix(attr, "?"), Pattern: pattern, Optional: optional}, nil
}

// newReceiverNaming builds "receiver naming".
func (a *app) newReceiverNaming() *cobra.Command {
	return group("naming", "Test a naming rule and list the ready-made ones",
		`A receiver's naming rule makes the labels of what it archives: the patient's,
the study's and the series'. Each label is a template of placeholders: an
attribute's value ({SeriesDescription}), its keyed hash ({#PatientID}), a part
an extractor read out of an attribute ({subject}), or a counter ({@visit} the
study's visit number, {@run} the series' run number). "test" shows what a rule
gives on sample values or files before it is set; "presets" lists the
ready-made rules to start from.`,
		a.newReceiverNamingTest(), a.newReceiverNamingPresets())
}

// newReceiverNamingTest builds "receiver naming test".
func (a *app) newReceiverNamingTest() *cobra.Command {
	var n namingFlags
	var values []string
	var show bool
	cmd := &cobra.Command{
		Use:   "test <tenant> <receiver> [FILE...] [--value ATTRIBUTE=VALUE...] [--naming-* flags] [--show-values]",
		Short: "Show the labels a naming rule gives sample files or values, writing nothing",
		Long: `Run the receiver's naming rule, or the rule the --naming-* flags give as
"receiver update" would set it, over sample DICOM files on this machine and
over the values --value gives (together one more sample), and show the labels
each would get, or why it would be held. The rule is checked as setting it
would check it, so a mistake is named here first.

Nothing is written and no number is taken: {@visit} and {@run} are shown as
their first number. A file's text attributes are sent, never its pixels. A
keyed hash is shown only to an admin of the tenant; to others it is <hash>.
--show-values also shows the parts each extractor took out, which a masked
key is never shown. At most 20 samples.`,
		Example: `  nopacs receiver naming test lab1 scanner1 study/0001.dcm study/0002.dcm
  nopacs receiver naming test lab1 scanner1 --value 'PatientComments=SUB042^V2' --value SeriesDescription='T1 MPRAGE' \
      --naming-extract 'PatientComments=(?P<subject>[^^]+)\^(?P<visit>.+)' \
      --naming-patient 'sub-{subject}' --naming-study 'ses-{@visit:2}' --naming-series '{SeriesDescription:clean}_run-{@run:2}' --show-values
  nopacs receiver naming test lab1 scanner1 scan.dcm --naming-preset bids`,
		Args: cobra.MinimumNArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			rule, err := n.rule(cmd)
			if err != nil {
				return err
			}
			files := args[2:]
			count := len(files)
			if len(values) > 0 {
				count++
			}
			if count == 0 {
				return fault.New(fault.Invalid, "give a sample: one or more DICOM files, or --value ATTRIBUTE=VALUE")
			}
			if count > maxNamingSamples {
				return fault.New(fault.Invalid, "a test names at most "+strconv.Itoa(maxNamingSamples)+" samples")
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			var reads func(naming.Tag) bool
			if len(files) > 0 {
				reads = namingReads(rule)
				if rule == nil {
					// The receiver's own rule, so a file's attributes it
					// reads are sent first; a key that may not read the
					// receiver still tests, with the attributes in tag
					// order.
					if res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetReceiverResponse, error) {
						return c.Receivers.GetReceiver(ctx, &v1.GetReceiverRequest{Tenant: args[0], Name: args[1]})
					}); err == nil {
						reads = namingReads(res.GetReceiver().GetNaming())
					}
				}
			}
			var samples []*v1.NamingSample
			var names []string
			for _, path := range files {
				s, err := fileSample(path, maxNamingSampleValues, reads)
				if err != nil {
					return err
				}
				samples, names = append(samples, s), append(names, path)
			}
			if len(values) > 0 {
				s := &v1.NamingSample{Values: map[string]string{}}
				for _, v := range values {
					k, val, ok := strings.Cut(v, "=")
					if !ok || k == "" {
						return fault.New(fault.Invalid, "--value "+strconv.Quote(v)+": write ATTRIBUTE=VALUE, such as PatientComments=SUB042^V2")
					}
					s.Values[k] = val
				}
				samples, names = append(samples, s), append(names, "--value")
			}
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.TestNamingResponse, error) {
				return c.Receivers.TestNaming(ctx, &v1.TestNamingRequest{Tenant: args[0], Receiver: args[1], Naming: rule, Samples: samples, ShowValues: show})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error { return a.namingTestOut(w, names, res, show) })
		}),
	}
	n.bind(cmd.Flags())
	n.exclusive(cmd)
	cmd.Flags().StringArrayVar(&values, "value", nil, "an attribute's value for one more sample, written ATTRIBUTE=VALUE with a keyword or (gggg,eeee); repeat for more attributes of the same sample")
	cmd.Flags().BoolVar(&show, "show-values", false, "also show the parts each extractor took out of each sample (never to a masked key)")
	return cmd
}

// namingReads returns whether the naming rule n reads an attribute
// (naming.SpecReads): a preset's rule as this program knows it, the
// default rule for none.
func namingReads(n *v1.NamingRule) func(naming.Tag) bool {
	spec, ok := namingSpec(n)
	if !ok {
		return nil
	}
	return naming.SpecReads(spec)
}

// namingSpec returns the naming rule n as written: a preset's rule as this
// program knows it, the default rule for none; false for a preset it does
// not know.
func namingSpec(n *v1.NamingRule) (naming.Spec, bool) {
	if n == nil {
		return naming.DefaultSpec(), true
	}
	if n.GetPreset() != "" {
		return naming.PresetSpec(n.GetPreset())
	}
	spec := naming.Spec{Patient: n.GetPatient(), Study: n.GetStudy(), Series: n.GetSeries()}
	for _, e := range n.GetExtractors() {
		spec.Extractors = append(spec.Extractors, naming.Extractor{Attribute: e.GetAttribute(), Pattern: e.GetPattern(), Optional: e.GetOptional()})
	}
	return spec, true
}

// identifyingPlaceholders returns the placeholders of the naming rule n that
// put a value identifying a person into labels as received, as the server
// judges them (naming.Rule.Identifying over PS3.15 Table E.1-1), and whether
// the rule could be read here at all. The rule of an import receiver im is
// read with the parts its path gives; a rule that uses parts im does not
// show (a change that names no import), or a preset this program does not
// know, is the server's alone to judge.
func identifyingPlaceholders(n *v1.NamingRule, im *v1.ImportReceiver) ([]string, bool) {
	spec, ok := namingSpec(n)
	if !ok {
		return nil, false
	}
	rule, err := naming.ParseWithParts(spec, naming.ImportGiven(im.GetPathPattern(), im.GetMapGives()))
	if err != nil {
		return nil, false
	}
	return rule.Identifying(func(t naming.Tag) bool { return profile.Identifies(uint32(t)) }), true
}

// identifyingWords says what a naming rule of a receiver that archives as
// received lets every reader of its labels see, empty when it puts nothing
// identifying into them: labels are never withheld, so a masked key, the
// logs, events, audit entries and webhooks read them as they are.
func identifyingWords(r *v1.Receiver) string {
	if r.GetAsReceived() == nil || r.GetNaming() == nil {
		return ""
	}
	names, _ := identifyingPlaceholders(r.GetNaming(), r.GetImporter())
	if len(names) == 0 {
		return ""
	}
	return "labels hold " + strings.Join(names, ", ") + " as received, read by every key that lists the archive, a masked key's too, " +
		"and by the logs, events, audit entries and webhooks; a hashed placeholder, such as {#" + strings.SplitN(names[0], " of ", 2)[0] + "}, would not"
}

// noteIdentifying says on standard error, before a rule that --allow-identifying-labels lets
// through is sent, what its labels will let every reader see. A rule this
// program cannot read alone (an import's parts) is noted in general words.
func (f *receiverFlags) noteIdentifying(a *app, r *v1.Receiver) {
	if !f.allowIdentifying || r.GetNaming() == nil || r.GetProfile() != nil {
		return
	}
	names, read := identifyingPlaceholders(r.GetNaming(), r.GetImporter())
	switch {
	case !read:
		a.line("warning: --allow-identifying-labels keeps readable any placeholder of the naming rule that identifies a person; labels are never withheld")
	case len(names) > 0:
		a.line("warning: " + identifyingWords(&v1.Receiver{Naming: r.GetNaming(), Type: r.GetType(), Deidentification: &v1.Receiver_AsReceived{AsReceived: &v1.AsReceived{}}}))
	}
}

// fileSample reads a DICOM file's text attributes as a sample, at most
// most of them: first those reads reports (the attributes the rule reads,
// nil for none), then the rest by tag, so the bound never cuts one the
// rule names, a private or high-group one included, for one it does not.
func fileSample(path string, most int, reads func(naming.Tag) bool) (*v1.NamingSample, error) {
	f, err := output.OpenRegular(path)
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "cannot read "+path)
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "cannot read "+path)
	}
	h, err := header.ReadOutline(f, st.Size(), header.MaxHeader)
	if err != nil {
		return nil, fault.New(fault.Invalid, path+" is not a DICOM file this server reads: "+output.Clean(err.Error()))
	}
	tv, _ := h.TextValues(most, reads)
	s := &v1.NamingSample{Values: make(map[string]string, len(tv))}
	for t, v := range tv {
		s.Values[t.String()] = v
	}
	return s, nil
}

// namingTestOut writes one row for each sample: its labels, or where it
// would be held, and with show the parts taken out.
func (a *app) namingTestOut(w io.Writer, names []string, r *v1.TestNamingResponse, show bool) error {
	rows := make([][]string, 0, len(r.GetResults()))
	for i, x := range r.GetResults() {
		name := ""
		if i < len(names) {
			name = names[i]
		}
		held := ""
		if x.GetFault() != "" {
			held = x.GetFaultLabel() + ": " + x.GetFault()
			if x.GetFaultAttribute() != "" {
				held += " (" + attributeName(x.GetFaultAttribute()) + ")"
			}
		}
		row := []string{name, output.Dash(x.GetPatientLabel()), output.Dash(x.GetStudyLabel()), output.Dash(x.GetSeriesLabel()), output.Dash(held)}
		if show {
			row = append(row, output.Dash(partsText(x.GetParts())))
		}
		rows = append(rows, row)
	}
	head := []string{"SAMPLE", "PATIENT", "STUDY", "SERIES", "HELD"}
	if show {
		head = append(head, "PARTS")
	}
	return output.Table(w, a.style(), head, rows)
}

// partsText words extracted parts as name=value, by name.
func partsText(parts map[string]string) string {
	names := make([]string, 0, len(parts))
	for k := range parts {
		names = append(names, k)
	}
	sort.Strings(names)
	out := make([]string, len(names))
	for i, k := range names {
		out[i] = k + "=" + output.Clean(parts[k])
	}
	return strings.Join(out, " ")
}

// newReceiverNamingPresets builds "receiver naming presets".
func (a *app) newReceiverNamingPresets() *cobra.Command {
	return &cobra.Command{
		Use:   "presets <tenant>",
		Short: "List the ready-made naming rules, each with its templates",
		Long: `List the naming rules the server knows by name, with what each gives and its
templates and extractors in full. Start from one with --naming-preset NAME on
"receiver create" or "receiver update", which stores the rule it spells out,
or copy its templates into --naming-* flags and adapt them; try either first
with "receiver naming test".`,
		Example: `  nopacs receiver naming presets lab1
  nopacs receiver update lab1 scanner1 --naming-preset bids`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListNamingPresetsResponse, error) {
				return c.Receivers.ListNamingPresets(ctx, &v1.ListNamingPresetsRequest{Tenant: args[0]})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				for i, p := range res.GetPresets() {
					if i > 0 {
						if _, err := io.WriteString(w, "\n"); err != nil {
							return err
						}
					}
					if err := output.Details(w, a.style(), []output.Pair{
						{Label: "Preset", Value: p.GetName()}, {Label: "Gives", Value: p.GetDescription()},
						{Label: "Rule", Value: namingText(p.GetRule())}}); err != nil {
						return err
					}
				}
				return nil
			})
		}),
	}
}
