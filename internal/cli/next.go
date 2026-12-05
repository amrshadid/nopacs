// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"strconv"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// stdoutTerminal says whether standard output is a terminal: a person is
// reading it. A test that sets Env.Terminal says so for both ends.
func (a *app) stdoutTerminal() bool {
	if a.env.Terminal != nil {
		return a.env.Terminal(a.env.Stdin, a.env.Stdout)
	}
	return output.IsTerminal(a.env.Stdout)
}

// next writes the line that names the step after a create, on standard
// error, only for a person: a pipe, a script and --json get nothing extra, so
// what they read is exactly what they read before. It keeps every command one
// step and still tells the person what the next one is.
func (a *app) next(text string) {
	if a.opts.json || !a.stdoutTerminal() {
		return
	}
	_, _ = fmt.Fprintf(a.env.Stderr, "Next: %s\n", output.Clean(text))
}

// word quotes a name for the command a Next line shows, as a shell needs.
func word(s string) string { return shellQuote(output.Clean(s)) }

// nextAfterTenant is the step after a tenant is made.
func nextAfterTenant(tenant string) string {
	t := word(tenant)
	return "give it a storage (nopacs storage create " + t + " main --type dir --root NAME), then a profile and a receiver that admits your scanner; nopacs tenant status " + t + " shows what is missing."
}

// nextAfterStorage is the step after a storage is made. A replica is not
// written to by receivers: the server copies its primary's data to it. For a
// primary, a tenant that has receivers is pointed at the one that changes the
// storage, and one that has none at the one that makes a receiver.
func nextAfterStorage(tenant string, st *v1.Storage, receivers []string) string {
	t, name := word(tenant), word(st.GetName())
	if st.GetReplicaOf() != "" {
		return "the server copies " + word(st.GetReplicaOf()) + "'s data to it; nopacs replica list " + t + " shows how far it is."
	}
	if len(receivers) > 0 {
		return "a receiver writes to it once pointed there (nopacs receiver update " + t + " " + word(receivers[0]) + " --storage " + name +
			"); nopacs tenant status " + t + " shows what is still missing."
	}
	return "a receiver writes to it (nopacs receiver create " + t + " scanner1 --storage " + name +
		" --profile NAME@VERSION --aet NOPACS --allow-aet-from SCANNER@10.0.0.0/24 --enabled); nopacs tenant status " + t + " shows what is still missing."
}

// nextAfterReceiver is the step after a receiver is made, by what it is and
// whether it is on.
func nextAfterReceiver(tenant string, r *v1.Receiver) string {
	t, n := word(tenant), word(r.GetName())
	if !r.GetEnabled() {
		return "it is off: nopacs receiver update " + t + " " + n + " --enabled turns it on."
	}
	switch {
	case r.GetDimse() != nil && !admitsCallers(r.GetDimse()):
		return "it admits nobody yet: nopacs receiver update " + t + " " + n + " --allow-aet TITLE (or --allow-aet-from TITLE@CIDR) lets a scanner in."
	case r.GetDimse() != nil:
		return "send to it: point the scanner at this server, port " + strconv.Itoa(int(r.GetDimse().GetPort())) +
			", called AE title " + word(r.GetDimse().GetAeTitle()) + "; then nopacs reception list " + t + " shows what arrives."
	case r.GetStow() != nil:
		return "store to the tenant's STOW-RS service with a key it lists; then nopacs reception list " + t + " shows what arrives."
	case r.GetImporter() != nil:
		return "read files through it with nopacs job import " + t + " " + n + " PATH; then nopacs reception list " + t + " shows what arrives."
	}
	return "nopacs reception list " + t + " shows what arrives."
}

// nextAfterKey is the line after a key is made: what it can do and how it is
// used. A key with no grant can do nothing, so that is said with the command
// that gives it a role.
func nextAfterKey(k *v1.Key, granted bool, tenant string) string {
	use := "Use it with NOPACS_KEY or --key-file, and --server."
	if granted {
		return use
	}
	if tenant == "" {
		tenant = "TENANT"
	}
	return "this key can do nothing yet: nopacs grant set " + word(k.GetId()) + " --role reader --tenant " + word(tenant) + ". " + use
}

// nextAfterProfile is the step after a version is stored.
func nextAfterProfile(tenant string, v *v1.ProfileVersion) string {
	ref := word(v.GetName()) + "@" + strconv.Itoa(int(v.GetVersion()))
	return "try it (nopacs profile try " + word(tenant) + " --profile " + ref + " FILE), then point a receiver at it (--profile " + ref + ")."
}

// nextAfterJob is the step after a job is made and not waited for.
func nextAfterJob(tenant, id string) string {
	return "nopacs job watch " + word(tenant) + " " + word(id) + " (or add --wait)."
}

// nextAfterCorrection is the step after a correction is made and not waited
// for.
func nextAfterCorrection(tenant, id string) string {
	return "nopacs correction show " + word(tenant) + " " + word(id) + " (or add --wait)."
}

// admitsCallers says whether a DIMSE receiver admits anyone: it lists a rule
// or is open to every caller. One that lists none refuses every association.
func admitsCallers(d *v1.DimseReceiver) bool {
	return d.GetAnyCaller() || len(d.GetAllowedCallers().GetRules()) > 0
}

// nextAfterSender is the step after a sender is made: test it, then use it.
func nextAfterSender(tenant string, s *v1.Sender) string {
	t, n := word(tenant), word(s.GetName())
	return "nopacs sender test " + t + " " + n + " checks that it reaches the peer; then a job sends to it (nopacs job create " + t +
		" --sender " + n + " PATIENT) or a receiver forwards to it (nopacs receiver update " + t + " NAME --forward-to " + n + ")."
}

// nextAfterNode is the step after a node is made: try it, then ask it.
func nextAfterNode(tenant string, n *v1.Node) string {
	t, name := word(tenant), word(n.GetName())
	return "nopacs node echo " + t + " " + name + " checks that it answers; then nopacs node query " + t + " " + name + " finds its studies."
}

// nextAfterGrant is the step after a grant: the key can do that now.
func nextAfterGrant() string {
	return "the key can do that now; nopacs whoami, run with that key, shows what it may do."
}

// nextAfterRoute is the step after a rule set is stored: whether the
// receiver runs it, and how to make it.
func nextAfterRoute(tenant, receiver string, rs *v1.RuleSet) string {
	t, r := word(tenant), word(receiver)
	if rs.GetActive() {
		return "receiver " + r + " runs it on each new study; nopacs route get " + t + " " + r + " shows it."
	}
	return "it is stored, not running: nopacs route activate " + t + " " + r + " " + strconv.Itoa(int(rs.GetVersion())) + " makes the receiver run it."
}

// nextAfterWebhook is the step after a webhook is made: test it.
func nextAfterWebhook(tenant, name string) string {
	return "nopacs webhook test " + word(tenant) + " " + word(name) + " sends it a test event to check the platform answers."
}
