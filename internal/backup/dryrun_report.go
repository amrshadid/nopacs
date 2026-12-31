// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/cli/output"
)

// Print writes the plan in plain words for the person deciding the
// restore: per tenant and storage, the place it would be read at, whether
// it answers, the owner record there and what the restore would do with
// it, then whether the restore would proceed. Every name read from the
// backup or a storage is printed with its control and format characters
// replaced (output.Clean), as a restore's report prints them.
func (p Plan) Print(w io.Writer) error {
	var b strings.Builder
	c := output.Clean
	fmt.Fprintf(&b, "Dry run of a restore of installation %s from a backup made at %s. Nothing was written: no data\n"+
		"directory, no database, no owner record; each storage was opened for reading only.\n", c(p.Installation),
		p.BackupTime.UTC().Format(time.RFC3339))
	if len(p.Relocated) > 0 {
		b.WriteString("\nStorages the restore would read at the copies given, not where the backup names them (and read there from now on):\n")
		for _, x := range p.Relocated {
			fmt.Fprintf(&b, "  %s %s: %s (was %s)\n", x.What, c(x.Name), c(x.To), orNone(c(x.From)))
		}
	}
	if every := p.Backups.Interval; every != "" && every != scheduleWasOff {
		fmt.Fprintf(&b, "\nScheduled backups: the restore would turn them off; one is made every %s.\n", c(every))
	}
	if at := p.Backups.place(); at != "" {
		fmt.Fprintf(&b, "\nBackup target: the restore would remove it from the configuration; it is %s.\n", at)
	}
	for _, t := range p.Tenants {
		fmt.Fprintf(&b, "\nTenant %s:\n", c(t.Tenant))
		if len(t.Storages) == 0 {
			b.WriteString("  no storage\n")
		}
		for _, s := range t.Storages {
			fmt.Fprintf(&b, "  storage %s (%s)\n", c(s.Storage), c(string(s.Type)))
			fmt.Fprintf(&b, "    read at:      %s\n", c(s.Place))
			if s.Was != "" {
				fmt.Fprintf(&b, "    was:          %s\n", c(s.Was))
			}
			if s.Answers {
				b.WriteString("    answers:      yes\n")
			} else {
				fmt.Fprintf(&b, "    answers:      NO: %s\n", c(s.Problem))
			}
			switch {
			case !s.Answers:
			case !s.Found:
				b.WriteString("    owner record: none\n")
			case s.OwnerUnreadable != "":
				fmt.Fprintf(&b, "    owner record: not one this installation writes (%s)\n", c(s.OwnerUnreadable))
			default:
				fmt.Fprintf(&b, "    owner record: installation %s, tenant %s, generation %d\n", c(s.Owner.Installation), c(s.Owner.Tenant),
					s.Owner.Generation)
			}
			pending := ""
			if s.Pending {
				pending = " (marked pending: its record's write was not recorded done)"
			}
			fmt.Fprintf(&b, "    the backup holds owner generation %s%s\n", generationText(s.Held), pending)
			switch {
			case s.AliveProblem != "":
				fmt.Fprintf(&b, "    liveness:     cannot be read: %s\n", c(s.AliveProblem))
			case s.AliveRun != "":
				fmt.Fprintf(&b, "    liveness:     renewed at %s by run %s: a server of this installation may still write it; the\n"+
					"                  restore would watch it for %d seconds and refuse if it changes\n",
					s.AliveWritten.UTC().Format(time.RFC3339), c(s.AliveRun), int(aliveWatch.Seconds()))
			}
			fmt.Fprintf(&b, "    the restore would: %s\n", s.actionText())
		}
		if t.Fenced != "" {
			b.WriteString("  The restore would NOT reconcile this tenant: it would leave it fenced (read only, serving no data),\n" +
				"    its storages as they are.\n")
		}
	}
	if p.Refusal != "" {
		b.WriteString("\nThe restore would REFUSE before writing anything; the reason follows this report.\n")
	} else {
		b.WriteString("\nThe restore would proceed: every storage marked \"take it over\" would have its owner record taken one\n" +
			"generation further at the place shown. Make sure no live installation still writes any of those places.\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// actionText says what the restore would do with the storage.
func (s StoragePlan) actionText() string {
	c := output.Clean
	switch s.Action {
	case ActionTake:
		return fmt.Sprintf("take it over at owner generation %d", s.TakeAt)
	case ActionFence:
		return "leave it as it is and the tenant fenced: " + c(s.Why)
	case ActionLeave:
		return "leave it as it is (the tenant is left fenced for another of its storages)"
	case ActionRefuse:
		return "REFUSE: " + c(s.Why)
	case ActionNotReached:
		return "nothing: it stops at an earlier refusal before reading this storage"
	}
	return string(s.Action)
}
