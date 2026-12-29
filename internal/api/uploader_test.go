// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"net/http/httptest"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/master"
)

// uploaderMethods are the only methods a key that holds the uploader role
// is let through to by its role: reading the stow receivers that list it
// and the receptions its own requests made. Each handler narrows the
// answer. The methods any authenticated caller makes (WhoAmI, RotateKey,
// ListTenants, ...) are open to it as to every key and are not counted.
var uploaderMethods = map[string]bool{
	nopacsv1connect.ReceiverServiceGetReceiverProcedure:     true,
	nopacsv1connect.ReceiverServiceListReceiversProcedure:   true,
	nopacsv1connect.ReceptionServiceListReceptionsProcedure: true,
	nopacsv1connect.ReceptionServiceGetReceptionProcedure:   true,
}

// onLab1 returns msg with every field that names a tenant set to lab1: the
// field "tenant", the field "name" of a request that has no "tenant", and
// a scope, top-level or inside "setting", so the walk below asks each
// method as a request on a tenant would.
func onLab1(msg proto.Message) proto.Message {
	m := proto.Clone(msg).ProtoReflect()
	fields := m.Descriptor().Fields()
	str := func(fd protoreflect.FieldDescriptor) bool {
		return fd != nil && fd.Kind() == protoreflect.StringKind && !fd.IsList() && fd.ContainingOneof() == nil
	}
	if fd := fields.ByName("tenant"); str(fd) {
		m.Set(fd, protoreflect.ValueOfString("lab1"))
	} else if fd := fields.ByName("name"); str(fd) {
		m.Set(fd, protoreflect.ValueOfString("lab1"))
	}
	scoped := func(target protoreflect.Message) {
		if fd := target.Descriptor().Fields().ByName("scope"); fd != nil && fd.Message() != nil && fd.Message().FullName() == "nopacs.v1.Scope" && !fd.IsList() {
			target.Set(fd, protoreflect.ValueOfMessage(tenantScope("lab1").ProtoReflect()))
		}
	}
	scoped(m)
	if fd := fields.ByName("setting"); fd != nil && fd.Message() != nil && !fd.IsList() {
		scoped(m.Mutable(fd).Message())
	}
	return m.Interface()
}

// TestUploaderAdmittedOnlyByTheList walks every method the server serves
// and holds the uploader role outside every one but uploaderMethods: no
// other method's requirement, asked on a tenant or not, is met by an
// uploader, so a method added later stays closed to it until it is listed
// here and its handler narrows the answer. A filter that searches by a
// Study Instance UID stays operator's alone.
func TestUploaderAdmittedOnlyByTheList(t *testing.T) {
	t.Parallel()
	var m api.Methods
	admitted := map[string]bool{}
	for proc := range contractMethods() {
		msg, known := m.RequestFor(proc)
		if !known {
			t.Errorf("%s: not in the table", proc)
			continue
		}
		reqs := []proto.Message{msg}
		if msg != nil {
			reqs = append(reqs, onLab1(msg))
		}
		for _, req := range reqs {
			need, _ := m.Requirement(proc, req)
			if !need.AdmitsUploader() {
				continue
			}
			admitted[proc] = true
			if !uploaderMethods[proc] {
				t.Errorf("%s admits an uploader (request %v)", proc, req)
			}
		}
	}
	for proc := range uploaderMethods {
		if !admitted[proc] {
			t.Errorf("%s does not admit an uploader on a tenant", proc)
		}
	}
	byUID, _ := m.Requirement(nopacsv1connect.ReceptionServiceListReceptionsProcedure, &v1.ListReceptionsRequest{Tenant: "lab1", StudyInstanceUid: "2.25.1"})
	if byUID.AdmitsUploader() {
		t.Error("ListReceptions by Study Instance UID admits an uploader")
	}
}

// TestSTOWAdmitsUploaderOnItsTenant guards the one HTTP route an uploader
// stores through: STOW-RS on the tenant the path names asks writer there,
// met also by the uploader role, and with no tenant nothing an uploader
// meets.
func TestSTOWAdmitsUploaderOnItsTenant(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest("POST", "/dicomweb/lab1/studies", nil)
	r.SetPathValue("tenant", "lab1")
	r.SetPathValue("rest", "studies")
	if need, _ := api.STOWNeed(r); need != access.OnTenant("lab1", master.RoleWriter).OrUploader() {
		t.Errorf("STOW on lab1: %+v, want writer there or uploader", need)
	}
	r.SetPathValue("tenant", "")
	if need, _ := api.STOWNeed(r); need.AdmitsUploader() {
		t.Errorf("STOW with no tenant: %+v admits an uploader", need)
	}
}
