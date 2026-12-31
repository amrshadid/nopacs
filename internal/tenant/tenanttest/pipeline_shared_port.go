// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testSharedPort guards the receivers of one port as a store keeps them
// (tenant.ReceiversClash): two of different titles are stored enabled; the
// title of one is refused to the other, on adding and on changing; a TLS
// setting that differs is refused to a receiver that is or becomes enabled,
// and taken from one that stays disabled; and once the others are disabled
// the port's setting can be changed.
func testSharedPort(e *penv) {
	e.createStorage("store")
	const port = 15000
	at := T0
	add := func(name, title string, enabled bool, tls *tenant.ReceiverTLS) error {
		r := receiverOf(name, "store", port)
		r.Enabled, r.DIMSE.AETitle, r.DIMSE.TLS = enabled, title, tls
		_, err := e.p.CreateReceiver(e.ctx, r, T0, e.audit(), nil)
		return err
	}
	change := func(r tenant.Receiver, fields ...tenant.ReceiverField) error {
		at = at.Add(time.Second)
		_, err := e.p.UpdateReceiver(e.ctx, r, fields, at, e.audit(), nil)
		return err
	}
	refused := func(what string, err error, says ...string) {
		e.Helper()
		e.wantPrecondition(what, err)
		for _, s := range says {
			if !strings.Contains(fault.Message(err), s) {
				e.Errorf("%s: the refusal %q does not say %q", what, fault.Message(err), s)
			}
		}
	}
	files := &tenant.ReceiverTLS{CertificateFile: "c.pem", PrivateKeyFile: "k.pem"}
	e.ok("the first receiver of a port", add("one", "ONE", true, nil))
	e.ok("a second title on the port", add("two", "TWO", true, nil))
	refused("a title the port has", add("three", "ONE", true, nil), "one", "AE title ONE")
	refused("a title the port has, disabled", add("three", "TWO", false, nil), "two", "AE title TWO")
	refused("another TLS setting", add("three", "THREE", true, files), "one", "TLS setting")
	e.ok("another TLS setting, disabled", add("three", "THREE", false, files))
	refused("enabling it", change(tenant.Receiver{Name: "three", Enabled: true}, tenant.FieldEnabled), "one", "TLS setting")
	refused("changing a title to one the port has", change(tenant.Receiver{Name: "two", DIMSE: tenant.DIMSEReceiver{AETitle: "ONE"}}, tenant.FieldDIMSEAETitle),
		"one", "AE title ONE")
	refused("changing TLS on a shared port", change(tenant.Receiver{Name: "one", DIMSE: tenant.DIMSEReceiver{TLS: files}}, tenant.FieldDIMSETLS),
		"two", "TLS setting")
	e.ok("disabling the other", change(tenant.Receiver{Name: "two"}, tenant.FieldEnabled))
	e.ok("changing TLS then", change(tenant.Receiver{Name: "one", DIMSE: tenant.DIMSEReceiver{TLS: files}}, tenant.FieldDIMSETLS))
	e.ok("enabling the one that agrees now", change(tenant.Receiver{Name: "three", Enabled: true}, tenant.FieldEnabled))
	refused("enabling the one that does not", change(tenant.Receiver{Name: "two", Enabled: true}, tenant.FieldEnabled), "TLS setting")
	e.ok("changing it and enabling it at once", change(tenant.Receiver{Name: "two", Enabled: true, DIMSE: tenant.DIMSEReceiver{TLS: files}},
		tenant.FieldEnabled, tenant.FieldDIMSETLS))
}
