// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestMaskedKeyWidensNoAsReceivedReceiver guards that a masked admin cannot
// widen what a receiver that archives as received lets in: turning it on,
// opening it to any caller, changing its callers or its storage are each
// refused, in the installation's log, since each lets identified data in
// that a person did not let in. Turning it off, or a change that widens
// nothing, stays the key's, and a person makes every one of them. A
// receiver open to any caller is a person's decision on any receiver, one
// that de-identifies included, added or changed.
func TestMaskedKeyWidensNoAsReceivedReceiver(t *testing.T) {
	t.Parallel()
	f := doorsFixture(t) // "plain" archives as received, "deid" runs alpha
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleAdmin))
	set := func(r *v1.Receiver, paths ...string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1", Receiver: r, UpdateMask: mask(paths...)})
		}
	}
	anyCaller := func(name string) *v1.Receiver {
		return &v1.Receiver{Name: name, Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Callers: &v1.DimseReceiver_AnyCaller{AnyCaller: true}}}}
	}
	callers := &v1.Receiver{Name: "plain", Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Callers: &v1.DimseReceiver_AllowedCallers{
		AllowedCallers: &v1.AllowedCallers{Rules: []*v1.CallerRule{{CallingAeTitle: "AGENT", AddressRange: "0.0.0.0/0"}}}}}}}
	openDeid := dimseReceiver("open", "main", 11122)
	openDeid.GetDimse().Callers = &v1.DimseReceiver_AnyCaller{AnyCaller: true}
	openDeid.Deidentification = &v1.Receiver_Profile{Profile: profileRef("alpha")}
	widened := &wantAudit{outcome: master.OutcomeRefused, tenant: "lab1", details: map[string]string{access.DetailMasked: "true", "widened": "enabled"}}
	f.run(t, []tcase{
		{name: "turned off by the masked key", as: masked, call: set(&v1.Receiver{Name: "plain", Enabled: false}, "enabled")},
		{name: "turned on by the masked key", as: masked, call: set(&v1.Receiver{Name: "plain", Enabled: true}, "enabled"),
			code: connect.CodePermissionDenied, msg: access.MessageMaskedIdentified, audit: widened},
		{name: "opened to any caller by the masked key", as: masked, call: set(anyCaller("plain"), "dimse.any_caller"),
			code: connect.CodePermissionDenied, msg: access.MessageMaskedDecision},
		{name: "its callers by the masked key", as: masked, call: set(callers, "dimse.allowed_callers"),
			code: connect.CodePermissionDenied, msg: access.MessageMaskedIdentified},
		{name: "its storage by the masked key", as: masked, call: set(&v1.Receiver{Name: "plain", Storage: "main"}, "storage"),
			code: connect.CodePermissionDenied, msg: access.MessageMaskedIdentified},
		{name: "its quiet period by the masked key", as: masked, call: set(&v1.Receiver{Name: "plain", QuietPeriod: seconds(90)}, "quiet_period")},
		{name: "a de-identifying receiver opened to any caller by the masked key", as: masked, call: set(anyCaller("deid"), "dimse.any_caller"),
			code: connect.CodePermissionDenied, msg: access.MessageMaskedDecision},
		{name: "a receiver added open to any caller by the masked key", as: masked, call: createReceiver("lab1", openDeid),
			code: connect.CodePermissionDenied, msg: access.MessageMaskedDecision},
		{name: "turned on by a person", as: f.lab1Admin, call: set(&v1.Receiver{Name: "plain", Enabled: true}, "enabled")},
		{name: "opened to any caller by a person", as: f.lab1Admin, call: set(anyCaller("plain"), "dimse.any_caller")},
	})
}

// TestMaskedKeyPutsNoValueIntoLabelsNorClearsTLS guards three more
// refusals to a masked admin. A naming rule with a plain placeholder
// ({PatientID}, {StudyDate}) would put received values into labels, which
// are never withheld, so it is refused on any receiver; a hashed one stays
// allowed. A receiver's TLS, cleared or with other certificate or key
// files, decides whether the sender's originals cross the wire in clear,
// so it is a person's decision on every receiver, added or changed. And
// the AE title of a receiver that archives as received may admit callers
// set up for another title, so it is refused there, while its namespace,
// which lets nothing more in, stays the key's. A person makes each change.
func TestMaskedKeyPutsNoValueIntoLabelsNorClearsTLS(t *testing.T) {
	t.Parallel()
	f := doorsFixture(t) // "plain" archives as received, "deid" runs alpha
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleAdmin))
	set := func(name string, r *v1.Receiver, paths ...string) func(clients) outcome {
		r.Name = name
		return func(c clients) outcome {
			return call(c.receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1", Receiver: r, UpdateMask: mask(paths...)})
		}
	}
	// A person keeps plain labels on an as-received receiver only by saying
	// so (allow_identifying_labels).
	setAllowing := func(name string, r *v1.Receiver, paths ...string) func(clients) outcome {
		r.Name = name
		return func(c clients) outcome {
			return call(c.receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1", Receiver: r, UpdateMask: mask(paths...), AllowIdentifyingLabels: true})
		}
	}
	plainRule := func() *v1.Receiver {
		return &v1.Receiver{Naming: &v1.NamingRule{Patient: "{PatientID}", Study: "{StudyDate}", Series: "{#SeriesInstanceUID}"}}
	}
	hashedRule := &v1.Receiver{Naming: &v1.NamingRule{Patient: "pat-{#PatientID}", Study: "stu-{#StudyInstanceUID}", Series: "ser-{#SeriesInstanceUID}"}}
	dimse := func(d *v1.DimseReceiver) *v1.Receiver { return &v1.Receiver{Type: &v1.Receiver_Dimse{Dimse: d}} }
	withTLS := dimseReceiver("secure", "main", 11122)
	withTLS.Deidentification = &v1.Receiver_Profile{Profile: profileRef("alpha")}
	withTLS.GetDimse().Tls = &v1.ReceiverTls{CertificateFile: "server.pem", PrivateKeyFile: "server.key"}
	f.run(t, []tcase{
		{name: "a plain naming rule on the as-received receiver", as: masked, call: set("plain", plainRule(), "naming"),
			code: connect.CodePermissionDenied, msg: access.MessageMaskedIdentified,
			audit: &wantAudit{outcome: master.OutcomeRefused, tenant: "lab1", details: map[string]string{access.DetailMasked: "true", "widened": "naming"}}},
		{name: "a hashed naming rule on the as-received receiver", as: masked, call: set("plain", hashedRule, "naming")},
		{name: "TLS cleared on the as-received receiver", as: masked, call: set("plain", dimse(&v1.DimseReceiver{}), "dimse.tls"),
			code: connect.CodePermissionDenied, msg: access.MessageMaskedDecision},
		{name: "TLS cleared on the de-identifying receiver", as: masked, call: set("deid", dimse(&v1.DimseReceiver{}), "dimse.tls"),
			code: connect.CodePermissionDenied, msg: access.MessageMaskedDecision},
		{name: "the certificate file", as: masked, call: set("deid", dimse(&v1.DimseReceiver{Tls: &v1.ReceiverTls{CertificateFile: "other.pem"}}), "dimse.tls.certificate_file"),
			code: connect.CodePermissionDenied, msg: access.MessageMaskedDecision},
		{name: "the private key file", as: masked, call: set("deid", dimse(&v1.DimseReceiver{Tls: &v1.ReceiverTls{PrivateKeyFile: "other.key"}}), "dimse.tls.private_key_file"),
			code: connect.CodePermissionDenied, msg: access.MessageMaskedDecision},
		{name: "a receiver added with TLS", as: masked, call: createReceiver("lab1", withTLS),
			code: connect.CodePermissionDenied, msg: access.MessageMaskedDecision},
		{name: "the as-received receiver's AE title", as: masked, call: set("plain", dimse(&v1.DimseReceiver{AeTitle: "OTHER"}), "dimse.ae_title"),
			code: connect.CodePermissionDenied, msg: access.MessageMaskedIdentified},
		{name: "the de-identifying receiver's AE title", as: masked, call: set("deid", dimse(&v1.DimseReceiver{AeTitle: "OTHER"}), "dimse.ae_title")},
		{name: "the as-received receiver's namespace", as: masked, call: set("plain", &v1.Receiver{Namespace: "other"}, "namespace")},
		{name: "a plain naming rule by a person", as: f.lab1Admin, call: setAllowing("plain", plainRule(), "naming")},
		{name: "TLS cleared by a person", as: f.lab1Admin, call: set("plain", dimse(&v1.DimseReceiver{}), "dimse.tls")},
		{name: "the AE title by a person", as: f.lab1Admin, call: set("plain", dimse(&v1.DimseReceiver{AeTitle: "OTHER2"}), "dimse.ae_title")},
	})
}

// TestMaskedKeyLiftsNoDeleteHold guards that a masked admin may not let the
// values a delete holds arrive again: the data may have been deleted
// because consent was withdrawn, and a success against a UID the key
// guessed would tell it the delete holds that UID. It is refused by the
// check, before the correction is read, so a correction that does not
// exist is refused alike.
func TestMaskedKeyLiftsNoDeleteHold(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleAdmin))
	f.run(t, []tcase{
		{name: "a masked admin", as: masked, call: allowCall(correctionULID, &v1.HeldValue{Kind: v1.HeldValueKind_HELD_VALUE_KIND_INSTANCE, Value: "1.2.3.4"}),
			code: connect.CodePermissionDenied, msg: access.MessageMaskedDecision, audit: maskedDecision("only a person")},
	})
}
