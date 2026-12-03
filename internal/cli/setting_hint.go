package cli

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// notListed matches the server's refusal of a host a setting does not list,
// such as "senders[0].host: the installation's sender.destinations does not
// list this host".
var notListed = regexp.MustCompile(`the installation's ([a-z][a-z0-9.\-]*) does not list this host`)

// settingHint is the command that would let a refused create through, when the
// refusal names the setting that lists the hosts allowed (sender.destinations,
// webhook.destinations): the person who got the refusal may not be the
// installation's admin who changes it, but the line they hand over is exact.
// It returns "" for any other failure, or when the command names no host.
func settingHint(cmd *cobra.Command, ce *client.CallError) string {
	if cmd == nil {
		return ""
	}
	m := notListed.FindStringSubmatch(ce.Error())
	if m == nil {
		return ""
	}
	host := ""
	if f := cmd.Flags().Lookup("host"); f != nil && f.Changed {
		host = f.Value.String()
	} else if f := cmd.Flags().Lookup("url"); f != nil && f.Changed {
		if u, err := url.Parse(f.Value.String()); err == nil {
			host = u.Hostname()
		}
	} else if args := cmd.Flags().Args(); strings.HasPrefix(m[1], "webhook") && len(args) >= 3 {
		if u, err := url.Parse(args[2]); err == nil {
			host = u.Hostname()
		}
	}
	if host == "" {
		return ""
	}
	return "an admin of the installation allows it with: nopacs setting add " + m[1] + " " + shellQuote(output.Clean(host))
}

// shellQuote quotes a word for a shell when it needs it.
func shellQuote(s string) string {
	if regexp.MustCompile(`^[A-Za-z0-9._:/@%+=-]+$`).MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
