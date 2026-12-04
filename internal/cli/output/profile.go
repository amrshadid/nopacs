// SPDX-License-Identifier: Apache-2.0

package output

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// ProfileOneof writes a profile rule's selector or action in one short line:
// its kind, and its arguments as compact JSON when it has any, such as "keyword
// PatientName" or "replace {"constant":"ANON"}". The command line and the
// interactive program word a comparison of profile versions the same way.
func ProfileOneof(m proto.Message) string {
	b, err := profile.Canonical(m)
	if err != nil {
		return "?"
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(b, &obj) != nil || len(obj) == 0 {
		return string(b)
	}
	var parts []string
	for k, v := range obj {
		switch {
		case string(v) == "{}":
			parts = append(parts, k)
		case len(v) > 0 && v[0] == '"':
			var s string
			_ = json.Unmarshal(v, &s)
			parts = append(parts, k+" "+s)
		default:
			parts = append(parts, k+" "+string(v))
		}
	}
	// A map has no order: a line that changed between two runs would read as a
	// change in the profile.
	sort.Strings(parts)
	return Clean(strings.Join(parts, " "))
}

// RuleText names the rule an element was decided by: its name or its position,
// with its base; "default" when no rule decided.
func RuleText(rule int32, name, origin string) string {
	if rule == 0 {
		return "default"
	}
	t := name
	if t == "" {
		t = "rule " + strconv.Itoa(int(rule))
	}
	if origin != "" {
		t += " (" + origin + ")"
	}
	return t
}
