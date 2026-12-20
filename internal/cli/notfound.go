// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// The server answers a missing thing with a sentence that names the kind but
// not the value ("the tenant has no storage with this name"), because the
// request carried it. A person who typed three names, or a script that ran a
// loop, needs the value and its kind in the line: no storage named "nostor" in
// tenant "lab1".
var (
	noTenantRE = regexp.MustCompile(`^no tenant has (?:this|that) name$`)
	noTargetRE = regexp.MustCompile(`^target_tenant: no tenant has (?:this|that) name$`)
	noKeyRE    = regexp.MustCompile(`^no key has (?:this|that) id$`)
	noThingRE  = regexp.MustCompile(`^the tenant has no ([a-z ]+?) with (?:this|that|these) (name|id|label|labels)$`)
	noRefRE    = regexp.MustCompile(`^the tenant has no such (patient|study|series|instance|profile version)$`)
)

// notFoundLine words a call's not-found failure with the value asked for and
// its kind, or returns the call's own line when the sentence is not one this
// knows or the command gave no value to name.
func notFoundLine(cmd *cobra.Command, ce *client.CallError, own string) string {
	if cmd == nil {
		return own
	}
	msg := fault.Message(ce)
	args := cmd.Flags().Args()
	flag := func(name string) string {
		if f := cmd.Flags().Lookup(name); f != nil && f.Changed {
			return f.Value.String()
		}
		return ""
	}
	tenantName := func() string {
		if v := flag("tenant"); v != "" {
			return v
		}
		if len(args) > 0 {
			return args[0]
		}
		return ""
	}
	q := func(s string) string { return `"` + output.Clean(s) + `"` }
	var text string
	switch {
	case noTenantRE.MatchString(msg):
		if v := tenantName(); v != "" {
			text = "no tenant named " + q(v)
		}
	case noTargetRE.MatchString(msg):
		if v := flag("to"); v != "" {
			text = "no tenant named " + q(v)
		}
	case noKeyRE.MatchString(msg):
		v := flag("key-id")
		if v == "" && len(args) > 0 {
			v = args[0]
		}
		if v != "" {
			text = "no key with id " + q(v)
		}
	case noThingRE.MatchString(msg):
		m := noThingRE.FindStringSubmatch(msg)
		if len(args) >= 2 {
			by := m[2]
			switch by {
			case "name":
				by = "named"
			case "id":
				by = "with id"
			default:
				by = "labeled"
			}
			text = "no " + m[1] + " " + by + " " + q(args[len(args)-1]) + " in tenant " + q(args[0])
		}
	case noRefRE.MatchString(msg):
		if len(args) >= 3 && cmd.Name() == "diff" {
			// The server does not say which of the two it lacks.
			text = "tenant " + q(args[0]) + " does not have both " + q(args[1]) + " and " + q(args[2])
		} else if len(args) >= 2 {
			text = "no " + noRefRE.FindStringSubmatch(msg)[1] + " " + q(args[1]) + " in tenant " + q(args[0])
		}
	}
	if text == "" {
		return own
	}
	line := strings.TrimPrefix(ce.What, "nopacs ") + ": " + text
	if ce.RequestID != "" {
		line += " (request id " + ce.RequestID + ")"
	}
	return line
}
