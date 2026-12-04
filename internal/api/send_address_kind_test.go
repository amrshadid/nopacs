// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/settings"
)

// TestSenderDestinationsKeepsAddressKinds guards that a value of
// sender.destinations that drops private-address or link-local from the line
// of a host name a sender uses is refused when the setting is changed, as a
// value that drops the host is, rather than the sender's next send failing at
// dial time; a value that keeps the flag, or that drops a flag no sender's
// host needs, is taken.
func TestSenderDestinationsKeepsAddressKinds(t *testing.T) {
	t.Parallel()
	f := newSenderFixture(t)
	f.setSetting(installation(), settings.SenderDestinations, "pacs.lab.example private-address link-local\nother.lab.example private-address")
	f.addedSenders(t, dimseTo("pacs", "pacs.lab.example", 104))
	set := func(value string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: settings.SenderDestinations, Scope: installation(), Value: value}})
		}
	}
	f.run(t, []tcase{
		{name: "private-address dropped", as: f.instAdmin, call: set("pacs.lab.example link-local\nother.lab.example private-address"), code: connect.CodeFailedPrecondition, msg: "private address"},
		{name: "link-local dropped", as: f.instAdmin, call: set("pacs.lab.example private-address\nother.lab.example private-address"), code: connect.CodeFailedPrecondition, msg: "link-local address"},
		{name: "a flag of a host no sender uses dropped", as: f.instAdmin, call: set("pacs.lab.example private-address link-local\nother.lab.example")},
		{name: "both kept", as: f.instAdmin, call: set("pacs.lab.example link-local private-address")},
	})
}
