// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// rejectionFlags are the flags of a receiver's rejection policy
// (receiver.proto, RejectionPolicy). The policy is set whole: any of them
// gives the whole policy, the ones left out at their defaults, and
// --no-rejections removes it.
type rejectionFlags struct {
	callers, titles []string
	scope, before   string
	removed         bool
}

// rejectionFlagNames are the flags that give the policy.
var rejectionFlagNames = []string{"rejection-caller", "rejection-title", "rejection-scope", "rejection-before-storage"}

// rejectionTitleWords are the titles a flag names, by the words a person
// types and by their codes (PS3.16 CID 7010).
var rejectionTitleWords = map[string]v1.RejectionTitle{
	"quality": v1.RejectionTitle_REJECTION_TITLE_QUALITY, "113001": v1.RejectionTitle_REJECTION_TITLE_QUALITY,
	"patient-safety": v1.RejectionTitle_REJECTION_TITLE_PATIENT_SAFETY, "113037": v1.RejectionTitle_REJECTION_TITLE_PATIENT_SAFETY,
	"worklist": v1.RejectionTitle_REJECTION_TITLE_INCORRECT_WORKLIST_ENTRY, "113038": v1.RejectionTitle_REJECTION_TITLE_INCORRECT_WORKLIST_ENTRY,
	"retention": v1.RejectionTitle_REJECTION_TITLE_RETENTION_EXPIRED, "113039": v1.RejectionTitle_REJECTION_TITLE_RETENTION_EXPIRED,
	"withdrawn": v1.RejectionTitle_REJECTION_TITLE_WITHDRAWN, "131360": v1.RejectionTitle_REJECTION_TITLE_WITHDRAWN,
}

// rejectionTitleText names each title as a person reads it.
var rejectionTitleText = map[v1.RejectionTitle]string{
	v1.RejectionTitle_REJECTION_TITLE_QUALITY:                  "quality (113001)",
	v1.RejectionTitle_REJECTION_TITLE_PATIENT_SAFETY:           "patient-safety (113037)",
	v1.RejectionTitle_REJECTION_TITLE_INCORRECT_WORKLIST_ENTRY: "worklist (113038)",
	v1.RejectionTitle_REJECTION_TITLE_RETENTION_EXPIRED:        "retention (113039)",
	v1.RejectionTitle_REJECTION_TITLE_WITHDRAWN:                "withdrawn (131360)",
}

// add registers the flags; --no-rejections on set only.
func (f *rejectionFlags) add(cmd *cobra.Command, forSet bool) {
	fl := cmd.Flags()
	fl.StringArrayVar(&f.callers, "rejection-caller", nil, "apply the rejection notes (IHE IOCM) of the caller written TITLE@CIDR or @CIDR, "+
		"TITLE+sha256:DIGEST or +sha256:DIGEST for the client certificate it proves itself with over TLS (the receiver needs --tls-client-ca-file), "+
		"or for stow a key id; never an AE title alone; any --rejection-* flag sets the whole rejection policy; repeat for more (at most 64)")
	fl.StringArrayVar(&f.titles, "rejection-title", nil, "a rejection title the receiver applies: quality, patient-safety, worklist, retention or withdrawn "+
		"(or its code, such as 113001); a note of any other title is archived as a document; repeat for more")
	fl.StringVar(&f.scope, "rejection-scope", "", "which instances a note may hide: receiver, those that arrived through this receiver (default), or tenant")
	fl.StringVar(&f.before, "rejection-before-storage", "", "how long a note's reference to an instance not archived yet waits for it, 0s to 24h (default 1h)")
	if forSet {
		fl.BoolVar(&f.removed, "no-rejections", false, "remove the rejection policy: every rejection note is then archived as a document")
		for _, n := range rejectionFlagNames {
			cmd.MarkFlagsMutuallyExclusive("no-rejections", n)
		}
	}
}

// given reports whether a flag spoke of the policy.
func (f *rejectionFlags) given(cmd *cobra.Command) bool {
	fl := cmd.Flags()
	if fl.Lookup("no-rejections") != nil && fl.Changed("no-rejections") {
		return true
	}
	for _, n := range rejectionFlagNames {
		if fl.Changed(n) {
			return true
		}
	}
	return false
}

// policy returns the policy the flags give, nil for --no-rejections, and
// false when no flag spoke of it.
func (f *rejectionFlags) policy(cmd *cobra.Command) (*v1.RejectionPolicy, bool, error) {
	if !f.given(cmd) {
		return nil, false, nil
	}
	if f.removed {
		return nil, true, nil
	}
	p := &v1.RejectionPolicy{Callers: nonEmpty(f.callers)}
	for _, t := range f.titles {
		v, ok := rejectionTitleWords[strings.ToLower(strings.TrimSpace(t))]
		if !ok {
			return nil, true, fault.New(fault.Invalid, "--rejection-title "+output.Clean(t)+" is none of quality, patient-safety, worklist, retention or withdrawn")
		}
		p.Titles = append(p.Titles, v)
	}
	switch f.scope {
	case "", "receiver":
		p.Scope = v1.RejectionScope_REJECTION_SCOPE_RECEIVER
	case "tenant":
		p.Scope = v1.RejectionScope_REJECTION_SCOPE_TENANT
	default:
		return nil, true, fault.New(fault.Invalid, "--rejection-scope is receiver or tenant")
	}
	if f.before != "" {
		d, err := parseDuration("rejection-before-storage", f.before)
		if err != nil {
			return nil, true, err
		}
		p.BeforeStorage = d
	}
	return p, true, nil
}

// rejectionDetails returns a receiver's rejection policy as labeled values;
// none for a receiver without one.
func rejectionDetails(p *v1.RejectionPolicy) []output.Pair {
	if p == nil {
		return nil
	}
	titles := make([]string, 0, len(p.GetTitles()))
	for _, t := range p.GetTitles() {
		titles = append(titles, rejectionTitleText[t])
	}
	callers := "nobody"
	if len(p.GetCallers()) > 0 {
		callers = strings.Join(p.GetCallers(), ", ")
	}
	scope := "only instances that arrived through this receiver"
	if p.GetScope() == v1.RejectionScope_REJECTION_SCOPE_TENANT {
		scope = "any instance of the tenant"
	}
	return []output.Pair{
		{Label: "Rejection notes", Value: "applied from the callers listed: a note hides (or deletes) the instances it names in its study"},
		{Label: "Rejection callers", Value: callers},
		{Label: "Rejection titles", Value: output.Dash(strings.Join(titles, ", "))},
		{Label: "Rejection reach", Value: scope},
		{Label: "Rejection waits", Value: p.GetBeforeStorage().AsDuration().String() + " for an instance not archived yet"},
	}
}
