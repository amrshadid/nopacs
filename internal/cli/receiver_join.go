// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// joinArchivedHelp explains --join-archived on receiver create and update.
const joinArchivedHelp = "file an application's result (a segmentation, a structured report, a secondary capture) in the archived study it names, " +
	"keeping the archive's study, series, instance and frame of reference UIDs it references and taking the study's patient and study values, " +
	"instead of making a new study of it; only at a receiver that de-identifies, and a key that sees only de-identified data cannot set it. " +
	"Off by default; --join-archived=false turns it off"

// joinUnknownHelp explains --join-unknown on receiver create and update.
const joinUnknownHelp = "with --join-archived, what becomes of a file that names no study the receiver can join it to (none archived, one archived as received, " +
	"or an instance the tenant holds): refuse, the default, holds it (join_refused) and tells the sender it failed; new-study files it as a new study, its UIDs remapped"

// joinUnknownModes are the words --join-unknown takes, by the contract's
// value.
var joinUnknownModes = map[string]v1.JoinUnknown{
	"refuse":    v1.JoinUnknown_JOIN_UNKNOWN_REFUSE,
	"new-study": v1.JoinUnknown_JOIN_UNKNOWN_NEW_STUDY,
}

// addJoinFlags registers --join-archived and --join-unknown.
func addJoinFlags(cmd *cobra.Command, f *receiverFlags) {
	fl := cmd.Flags()
	fl.BoolVar(&f.joinArchived, "join-archived", false, joinArchivedHelp)
	fl.StringVar(&f.joinUnknown, "join-unknown", "", joinUnknownHelp)
}

// join sets the receiver's join fields from --join-archived and
// --join-unknown, with the mask path of each given.
func (f *receiverFlags) join(cmd *cobra.Command, r *v1.Receiver, paths *[]string) error {
	fl := cmd.Flags()
	if fl.Changed("join-archived") {
		r.JoinArchived = f.joinArchived
		*paths = append(*paths, "join_archived")
	}
	if fl.Changed("join-unknown") {
		m, ok := joinUnknownModes[f.joinUnknown]
		if !ok {
			return fault.New(fault.Invalid, fmt.Sprintf("--join-unknown %q is not refuse or new-study", output.Clean(f.joinUnknown)))
		}
		r.JoinUnknown = m
		*paths = append(*paths, "join_unknown")
	}
	return nil
}

// joinText is a receiver's join setting as a person reads it, "" for a
// receiver that does not join.
func joinText(r *v1.Receiver) string {
	if !r.GetJoinArchived() {
		return ""
	}
	if r.GetJoinUnknown() == v1.JoinUnknown_JOIN_UNKNOWN_NEW_STUDY {
		return "results join their archived study; one that names none is filed as a new study"
	}
	return "results join their archived study; one that names none is held (join_refused)"
}
