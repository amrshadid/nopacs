// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/fault"
)

// TestReceiversClash guards which bind addresses contend for one port at
// the operating system, that a different port never clashes, and that an
// address has one spelling.
func TestReceiversClash(t *testing.T) {
	r := func(addr string, port int) Receiver {
		return Receiver{Type: ReceiverDIMSE, DIMSE: DIMSEReceiver{Port: port, BindAddress: addr, AETitle: "A"}}
	}
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"", "192.0.2.1", true}, {"192.0.2.1", "192.0.2.1", true}, {"0.0.0.0", "127.0.0.1", true}, {"127.0.0.1", "0.0.0.0", true},
		{"0.0.0.0", "::", true}, {"::", "::1", true}, {"::", "192.0.2.1", true}, {"2001:db8::1", "::", true},
		{"192.0.2.1", "192.0.2.2", false}, {"0.0.0.0", "::1", false}, {"192.0.2.1", "2001:db8::1", false}, {"::1", "::2", false},
	} {
		if got := ReceiversClash(r(c.a, 104), r(c.b, 104)) != nil; got != c.want {
			t.Errorf("ReceiversClash(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
	if ReceiversClash(r("", 104), r("", 105)) != nil {
		t.Error("receivers on two ports clash")
	}
	x := Receiver{Name: "x", Type: ReceiverDIMSE, Storage: "s", DIMSE: DIMSEReceiver{Port: 104, AETitle: "A", BindAddress: "::ffff:192.0.2.1"},
		QuietPeriod: DefaultQuietPeriod, MaxOpenTime: DefaultMaxOpenTime, MaxFileBytes: DefaultMaxFileBytes}
	if fault.KindOf(x.Validate()) != fault.Invalid {
		t.Error("an IPv4-mapped bind address was accepted")
	}
}

// TestReceiversOfOnePortAgreeOnWhatThePortDecides guards the rule of a shared
// port: two receivers of different titles share it; the same title is
// refused whether or not either is enabled; a bind address or a TLS file that
// differs is refused only between two that are enabled, whichever is asked
// first, and the refusal names the setting, the port and the other receiver;
// what is each receiver's own never matters.
func TestReceiversOfOnePortAgreeOnWhatThePortDecides(t *testing.T) {
	files := func(cert, key, ca string) func(*Receiver) {
		return func(r *Receiver) {
			r.DIMSE.TLS = &ReceiverTLS{CertificateFile: cert, PrivateKeyFile: key, ClientCAFile: ca}
		}
	}
	base := func(name, title string, mods ...func(*Receiver)) Receiver {
		r := Receiver{Name: name, Type: ReceiverDIMSE, Enabled: true, DIMSE: DIMSEReceiver{Port: 104, AETitle: title}}
		for _, m := range mods {
			m(&r)
		}
		return r
	}
	tls := files("c.pem", "k.pem", "ca.pem")
	for _, c := range []struct {
		what        string
		first, next func(*Receiver)
		setting     string
	}{
		{"nothing of the port's", func(r *Receiver) { r.MaxFileBytes = 1; r.DIMSE.TransferSyntaxes = []string{"1.2.840.10008.1.2"} },
			func(r *Receiver) { r.DIMSE.AnyCaller = true }, ""},
		{"the same TLS files", tls, files("c.pem", "k.pem", "ca.pem"), ""},
		{"the bind address", func(r *Receiver) { r.DIMSE.BindAddress = "192.0.2.1" }, func(*Receiver) {}, "bind address"},
		{"TLS and none", tls, func(*Receiver) {}, "TLS setting"},
		{"the certificate", tls, files("d.pem", "k.pem", "ca.pem"), "TLS certificate file"},
		{"the key", tls, files("c.pem", "l.pem", "ca.pem"), "TLS private key file"},
		{"the client CA", tls, files("c.pem", "k.pem", ""), "TLS client CA file"},
	} {
		a, b := base("first", "ONE", c.first), base("next", "TWO", c.next)
		for _, p := range [][2]Receiver{{a, b}, {b, a}} {
			err := ReceiversClash(p[0], p[1])
			if c.setting == "" {
				if err != nil {
					t.Errorf("%s: refused: %v", c.what, err)
				}
				continue
			}
			if fault.KindOf(err) != fault.Precondition {
				t.Errorf("%s: %v, want a precondition failure", c.what, err)
				continue
			}
			for _, part := range []string{p[1].Name, "port 104", "another " + c.setting} {
				if !strings.Contains(fault.Message(err), part) {
					t.Errorf("%s: the refusal %q does not say %q", c.what, fault.Message(err), part)
				}
			}
			off := p[1]
			off.Enabled = false
			if err := ReceiversClash(p[0], off); err != nil {
				t.Errorf("%s: refused beside a receiver that is disabled: %v", c.what, err)
			}
			if err := ReceiversClash(off, p[0]); err != nil {
				t.Errorf("%s: a receiver that is disabled is refused: %v", c.what, err)
			}
		}
	}
	for _, enabled := range []bool{true, false} {
		a, b := base("first", "ONE"), base("next", "ONE")
		a.Enabled = enabled
		if err := ReceiversClash(b, a); err == nil || !strings.Contains(fault.Message(err), "first already has the AE title ONE on port 104") {
			t.Errorf("one title twice on a port, the other enabled %v: %v", enabled, err)
		}
	}
	if err := ReceiversClash(base("first", "ONE"), base("next", "one")); err != nil {
		t.Errorf("titles that differ in case, which are two titles (PS3.5 6.2), are refused: %v", err)
	}
}
