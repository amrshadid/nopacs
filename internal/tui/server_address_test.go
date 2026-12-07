// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// addReceiverPanel adds a DICOM receiver through the guided flow, with the
// installation's server.public-url set to public when it is not empty, and
// returns the panel that says what a sender must set.
func addReceiverPanel(t *testing.T, public string) string {
	t.Helper()
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		addPeers(f)
		f.CreateStorage("lab1", &v1.Storage{Name: "fast"})
		addProfile(f, "lab1", "basic")
	})
	if public != "" {
		if _, err := r.m.c.client.Settings.SetSetting(t.Context(), &v1.SetSettingRequest{Setting: &v1.Setting{Name: "server.public-url", Scope: installationScope(), Value: public}}); err != nil {
			t.Fatal(err)
		}
	}
	r.key("1", "enter", "r", "a")
	r.put(lblName, "ct-9")
	r.pick(lblStorage, "fast")
	r.pick(lblDeid, "basic@1")
	r.put(lblAET, "CT9")
	r.pick(lblPort, "11300")
	r.put(lblCallers, "CT9")
	r.submit()
	r.expect("Every step passed; nothing is saved yet.")
	r.key("enter")
	r.expect("What the sender must set to reach receiver ct-9")
	// The panel wraps long lines: compare the words, not the line breaks.
	return strings.Join(strings.Fields(strings.Join(r.m.top().view(r.m.c), " ")), " ")
}

// TestSenderPanelNamesThePublicURL guards the address a person gives a peer:
// with server.public-url set the panel names its host, whatever address the
// program reached the server at; unset, it names the reached host and says
// the setting is not set.
func TestSenderPanelNamesThePublicURL(t *testing.T) {
	set := addReceiverPanel(t, "https://pacs.example.org:8443")
	if !strings.Contains(set, "Host: pacs.example.org (the installation's server.public-url)") || strings.Contains(set, "is not set") {
		t.Errorf("with the setting the panel reads:\n%s", set)
	}
	unset := addReceiverPanel(t, "")
	if !strings.Contains(unset, "Host: ") || !strings.Contains(unset, "server.public-url is not set") || strings.Contains(unset, "pacs.example.org") {
		t.Errorf("without the setting the panel reads:\n%s", unset)
	}
}

// TestServerHostFallsBackToTheReachedHost guards the wording of the guess: a
// loopback or private reached address is said to be no address for a peer
// elsewhere, and the setting's own host wins over any reached address.
func TestServerHostFallsBackToTheReachedHost(t *testing.T) {
	for _, tc := range []struct{ where, public, want string }{
		{"http://127.0.0.1:8080", "", "loopback"},
		{"https://10.1.2.3:8080", "", "private address"},
		{"https://archive.example.net", "", "archive.example.net (the host this program reaches the server at"},
		{"/tmp/x/sock", "", "local socket"},
		{"http://127.0.0.1:8080", "https://peer.example.org/pre", "peer.example.org (the installation's server.public-url)"},
	} {
		if got := serverHost(tc.where, tc.public); !strings.Contains(got, tc.want) {
			t.Errorf("serverHost(%q, %q) = %q, want it to hold %q", tc.where, tc.public, got, tc.want)
		}
	}
}
