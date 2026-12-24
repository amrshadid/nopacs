// SPDX-License-Identifier: Apache-2.0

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

// fixCase is one refusal the server words the same way every time and the
// command that mends it. The server's sentences name the cause and not the
// remedy, and the remedy is what a person asks next, so the line after the
// error says it. hint returns "" when the command cannot name the fix (a value
// the command did not carry).
type fixCase struct {
	// re matches the error's text, the server's message and its reason.
	re *regexp.Regexp
	// hint builds the line from the match and the command that failed.
	hint func(f fixInput) string
}

// fixInput is what a hint is made from.
type fixInput struct {
	cmd *cobra.Command
	// match is the submatches of the case's pattern.
	match []string
	// tenant is the tenant the command acts on, or "".
	tenant string
	// detail is the server's reason and facts, when it gave them.
	detail client.Detail
}

// fixCases is the one table of how-to-fix lines. A case is added here, with its
// own test, when a refusal is common enough that a person meets it on the way
// to a first archive.
var fixCases = []fixCase{
	{notListed, func(f fixInput) string {
		host := ""
		if fl := f.cmd.Flags().Lookup("host"); fl != nil && fl.Changed {
			host = fl.Value.String()
		} else if fl := f.cmd.Flags().Lookup("url"); fl != nil && fl.Changed {
			if u, err := url.Parse(fl.Value.String()); err == nil {
				host = u.Hostname()
			}
		} else if args := f.cmd.Flags().Args(); strings.HasPrefix(f.match[1], "webhook") && len(args) >= 3 {
			if u, err := url.Parse(args[2]); err == nil {
				host = u.Hostname()
			}
		}
		if host == "" {
			return ""
		}
		return "an admin of the installation allows it with: nopacs setting add " + f.match[1] + " " + shellQuote(output.Clean(host))
	}},
	{regexp.MustCompile(`the port is not among those the installation's ([a-z][a-z0-9.\-]*) allows for this host`), func(f fixInput) string {
		// The host is listed with ports that leave this one out: widening that
		// line is one remove and one add, so no other line is touched.
		port := ""
		if fl := f.cmd.Flags().Lookup("port"); fl != nil && fl.Changed {
			port = fl.Value.String()
		}
		host := ""
		if fl := f.cmd.Flags().Lookup("host"); fl != nil && fl.Changed {
			host = fl.Value.String()
		}
		if port == "" {
			return ""
		}
		line := "ports=...," + port
		if host != "" {
			line = output.Clean(host) + " ports=...," + port
		}
		return "the installation lists other ports for that host; an admin of the installation reads its line with: nopacs setting get " + f.match[1] +
			", then replaces it with one that lists port " + port + " too: nopacs setting remove " + f.match[1] + " 'OLD LINE', nopacs setting add " + f.match[1] +
			" '" + line + "'"
	}},
	{regexp.MustCompile(`storage\.directory: the directory (?:is not empty|is, contains or lies inside)`), func(f fixInput) string {
		if fl := f.cmd.Flags().Lookup("path"); fl == nil {
			return ""
		}
		// Without --path a storage takes the tenant's own folder under the
		// root, which holds the folders of its other storages.
		return "give it a folder of its own, new or empty, under the root: --path NAME"
	}},
	{regexp.MustCompile(`its certificate is not trusted by`), func(fixInput) string {
		return "if the address is right and the server's authority is yours, trust it with --ca-file PEMFILE (or NOPACS_CA_FILE, or \"nopacs context add NAME --server URL --key-file PATH --ca-file PEMFILE\"); trying again alone changes nothing"
	}},
	{regexp.MustCompile(`the installation lists no directory root named (\S+)`), func(f fixInput) string {
		return "an admin of the installation allows it with: nopacs setting add storage.directory-roots " + word(f.match[1]) + "=/path/to/dir"
	}},
	{regexp.MustCompile(`the port (\d+) is not among the ports the installation allotted to this tenant`), func(f fixInput) string {
		if f.tenant == "" {
			return ""
		}
		return "an admin of the installation allots it with: nopacs setting add receiver.ports " + f.match[1] + " --tenant " + word(f.tenant)
	}},
	{regexp.MustCompile(`does not allow a receiver that archives as received; name a profile version`), func(f fixInput) string {
		if f.tenant == "" {
			return ""
		}
		t := word(f.tenant)
		return "give --profile NAME@VERSION (the tenant's profiles: nopacs profile list " + t + "; none yet: nopacs profile create " + t +
			" NAME --base annex-e/basic:2026d), or, for test data only, an admin of the installation lets receivers keep what arrives as received with: nopacs setting set receiver.allow-as-received true --tenant " + t
	}},
	{regexp.MustCompile(`the tenant has no profile version ([^\s@]+)@\d+`), func(f fixInput) string {
		if f.tenant == "" {
			return ""
		}
		return "the tenant's versions of " + word(f.match[1]) + ": nopacs profile versions " + word(f.tenant) + " " + word(f.match[1])
	}},
	{regexp.MustCompile(`every port of the tenant's setting receiver\.ports is held`), func(f fixInput) string {
		if f.tenant == "" {
			return ""
		}
		return "an admin of the installation allots more with: nopacs setting add receiver.ports 11112 --tenant " + word(f.tenant) + ", or give --port a port already allotted that no receiver uses"
	}},
	{regexp.MustCompile(`set allow_identifying_labels to keep the labels readable`), func(fixInput) string {
		return "give --allow-identifying-labels to keep the labels readable as they are, or write each placeholder hashed, such as {#PatientID}"
	}},
	{regexp.MustCompile(`no key has (?:this|that) id`), func(fixInput) string {
		return "find the id with: nopacs key list"
	}},
	{regexp.MustCompile(`no tenant has (?:this|that) name`), func(fixInput) string {
		return "the tenants are listed by: nopacs tenant list"
	}},
	{regexp.MustCompile(`the tenant has no (patient|study|series) with (?:this|these) labels?`), func(f fixInput) string {
		if f.tenant == "" {
			return ""
		}
		list := map[string]string{"patient": "patients", "study": "studies", "series": "series"}[f.match[1]]
		return "the labels are listed by: nopacs catalog " + list + " " + word(f.tenant)
	}},
	{regexp.MustCompile(`the tenant has no (storage|receiver|sender|node|webhook|hold|job|correction|reception|worklist step|quarantined file|retention rule|profile) with (?:this|that) (?:name|id)`), func(f fixInput) string {
		if f.tenant == "" {
			return ""
		}
		cmdName := map[string]string{"worklist step": "worklist list", "quarantined file": "quarantine list", "retention rule": "retention rule list"}[f.match[1]]
		if cmdName == "" {
			cmdName = f.match[1] + " list"
		}
		return "they are listed by: nopacs " + cmdName + " " + word(f.tenant)
	}},
	{regexp.MustCompile(`the tenant has no such profile version`), func(f fixInput) string {
		if f.tenant == "" {
			return ""
		}
		if args := f.cmd.Flags().Args(); len(args) >= 2 {
			// The profile may be typed as NAME@VERSION; the command takes its name.
			name, _, _ := strings.Cut(args[1], "@")
			return "its versions are listed by: nopacs profile versions " + word(f.tenant) + " " + word(name)
		}
		return "the profiles are listed by: nopacs profile list " + word(f.tenant)
	}},
	{regexp.MustCompile(`a hold covers the data`), func(f fixInput) string {
		if f.tenant == "" {
			return ""
		}
		id := f.detail.Metadata["hold"]
		if id == "" {
			return "a hold covers it: nopacs hold list " + word(f.tenant) + " --state active; release one with nopacs hold release " + word(f.tenant) + " HOLD_ID --reason TEXT --yes"
		}
		return "a hold covers it: nopacs hold show " + word(f.tenant) + " " + word(id) + "; release it with nopacs hold release " + word(f.tenant) + " " + word(id) + " --reason TEXT --yes"
	}},
}

// fixHint returns the line that says how to mend a refused call, or "" when no
// case of the table matches or the command lacks a value the line needs. The
// person who got the refusal may not be the admin who can mend it, but the line
// they hand over is exact.
func fixHint(cmd *cobra.Command, ce *client.CallError) string {
	if cmd == nil {
		return ""
	}
	text := ce.Error()
	detail, _ := client.DetailOf(ce)
	tenant := ""
	if fl := cmd.Flags().Lookup("tenant"); fl != nil && fl.Changed {
		tenant = fl.Value.String()
	} else if args := cmd.Flags().Args(); len(args) > 0 {
		tenant = args[0]
	}
	for _, c := range fixCases {
		if m := c.re.FindStringSubmatch(text); m != nil {
			if h := c.hint(fixInput{cmd: cmd, match: m, tenant: tenant, detail: detail}); h != "" {
				return h
			}
		}
	}
	return ""
}

// shellQuote quotes a word for a shell when it needs it.
func shellQuote(s string) string {
	if regexp.MustCompile(`^[A-Za-z0-9._:/@%+=-]+$`).MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

var (
	baseListRE  = regexp.MustCompile(`ListProfileBases names them`)
	baseIndexRE = regexp.MustCompile(`\bbases\[(\d+)\]`)
)

// rewordRefusal puts a server's sentence in the words of this command line:
// the API method that names the bases becomes the command that lists them,
// and a position in the server's list, which it counts from one, becomes the
// position of the --base the person typed.
func rewordRefusal(line string) string {
	line = baseListRE.ReplaceAllString(line, "nopacs profile bases lists them")
	return baseIndexRE.ReplaceAllStringFunc(line, func(m string) string {
		return "--base #" + baseIndexRE.FindStringSubmatch(m)[1]
	})
}
