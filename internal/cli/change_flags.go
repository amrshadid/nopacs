// SPDX-License-Identifier: Apache-2.0

package cli

import "github.com/spf13/cobra"

// addIdempotencyKeyFlag adds --idempotency-key to a command that makes
// something: a key of the caller's own, so the command run again with it
// after a lost answer is answered what the first run made, within a day,
// instead of making it twice.
func addIdempotencyKeyFlag(cmd *cobra.Command, to *string) {
	cmd.Flags().StringVar(to, "idempotency-key", "", "a key of your own (1 to 64 of A-Z, a-z, 0-9, . _ : -): run again with it within a day, the command answers what the first run made")
}

// addIdempotencyKeyFlagWithAlias adds --idempotency-key, and --request-id
// as a hidden name of the same flag, to a command that took --request-id
// before the flag was named for what it is: scripts written against the
// old name keep working, while "audit list --request-id" alone filters by
// the id the server gives each request.
func addIdempotencyKeyFlagWithAlias(cmd *cobra.Command, to *string) {
	addIdempotencyKeyFlag(cmd, to)
	cmd.Flags().StringVar(to, "request-id", "", "the old name of --idempotency-key")
	_ = cmd.Flags().MarkHidden("request-id")
	cmd.MarkFlagsMutuallyExclusive("idempotency-key", "request-id")
}

// addIfMatchFlag adds --if-match to a command that changes a resource: the
// etag a read printed (RFC 9110 13.1.1 names the same condition for HTTP),
// so the change is made only on the resource as it was read and is refused
// (exit 5) when another change came in between.
func addIfMatchFlag(cmd *cobra.Command, to *string) {
	cmd.Flags().StringVar(to, "if-match", "", "the etag a read printed (show --verbose, or --json): change only that version, refused (exit 5) when another change came since")
}

// flagText returns the value of cmd's string flag name, "" when cmd has no
// such flag, for a helper shared by commands of which only some take it.
func flagText(cmd *cobra.Command, name string) string {
	v, err := cmd.Flags().GetString(name)
	if err != nil {
		return ""
	}
	return v
}
