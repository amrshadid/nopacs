// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/servecmd"
	"github.com/amrshadid/nopacs/internal/server"
)

// uploaderOpen are the routes a key that holds the uploader role on a
// tenant is let through to on a real server: storing over STOW-RS, the
// four reads of its receivers and its receptions, the calls every key
// makes whatever its grants (who it is, the tenants it holds a grant on,
// the built-in profile bases and the audit seal's public key, which hold
// nothing of a tenant), and the two calls made with no key at all (asking
// for a key and its state). Every other route refuses it; RotateKey, asked
// with no id, is refused as a rotation of another key.
var uploaderOpen = []string{
	api.STOWPattern,
	"/nopacs.v1.AccessService/KeyRequestStatus",
	"/nopacs.v1.AccessService/RequestKey",
	"/nopacs.v1.AccessService/WhoAmI",
	"/nopacs.v1.AuditSealService/GetAuditPublicKey",
	"/nopacs.v1.ProfileService/ListProfileBases",
	"/nopacs.v1.ReceiverService/GetReceiver",
	"/nopacs.v1.ReceiverService/ListReceivers",
	"/nopacs.v1.ReceptionService/GetReception",
	"/nopacs.v1.ReceptionService/ListReceptions",
	"/nopacs.v1.TenantService/ListTenants",
}

// localOnly are the methods only the local operator on the server's own
// socket makes, refused to every key: no control's key passes them.
var localOnly = map[string]bool{"/nopacs.v1.AccessService/ReinstateKeys": true}

// tokenRoute reports whether route is one whose token is in its path.
func tokenRoute(route string) bool {
	return strings.Contains(route, "{token}")
}

// TestUploaderKeyOpensOnlyWhatItsRoleSays guards the uploader role on a
// real server holding two archived studies: every route the server
// registers and every method of the API, read from the server and the
// contract so one added later is walked too, is called with an uploader's
// key on its tenant, and only uploaderOpen let it through; the rest
// (catalog, search, images, metadata, thumbnails, export, study links,
// the event feed, every change) answer permission denied with the access
// check's own message. The same requests made with a key that is admin on
// the tenant and on the installation pass that check, so each refusal is
// the role's, and a handler that let an uploader in and refused it for
// another reason would show. The key then stores through the receiver that
// lists it, and its answer has no Retrieve URL.
func TestUploaderKeyOpensOnlyWhatItsRoleSays(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a server process and stores two studies over the network; left out under -short")
	}
	empty := shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", empty); err != nil {
		t.Fatal(err)
	}
	routes, err := servecmd.ServedRoutes(t.Context(), empty)
	if err != nil {
		t.Fatal(err)
	}
	s := newStudyLinkSite(t)
	s.neverBlock()
	var made struct {
		Key struct {
			ID string `json:"id"`
		} `json:"key"`
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(post(t, s.hc, "/nopacs.v1.AccessService/CreateKey", `{"holder":"upload test"}`), &made); err != nil || made.Secret == "" {
		t.Fatalf("CreateKey: %v", err)
	}
	post(t, s.hc, "/nopacs.v1.AccessService/SetGrant", `{"keyId":"`+made.Key.ID+`","scope":{"tenant":"`+s.tenant+`"},"role":"ROLE_UPLOADER"}`)
	// The control: a key that is admin on the tenant and on the
	// installation, so every route the uploader is refused answers it past
	// the access check.
	var ctrl struct {
		Key struct {
			ID string `json:"id"`
		} `json:"key"`
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(post(t, s.hc, "/nopacs.v1.AccessService/CreateKey", `{"holder":"control"}`), &ctrl); err != nil || ctrl.Secret == "" {
		t.Fatalf("CreateKey: %v", err)
	}
	post(t, s.hc, "/nopacs.v1.AccessService/SetGrant", `{"keyId":"`+ctrl.Key.ID+`","scope":{"tenant":"`+s.tenant+`"},"role":"ROLE_ADMIN"}`)
	post(t, s.hc, "/nopacs.v1.AccessService/SetGrant", `{"keyId":"`+ctrl.Key.ID+`","scope":{"installation":{}},"role":"ROLE_ADMIN"}`)
	post(t, s.hc, "/nopacs.v1.ReceiverService/UpdateReceiver", `{"tenant":"`+s.tenant+`","receiver":{"name":"web","stow":{"keyIds":["`+s.keyID+`","`+made.Key.ID+`"]}},"updateMask":"stow.keyIds"}`)

	inputs := map[string]protoreflect.MethodDescriptor{}
	protoregistry.GlobalFiles.RangeFiles(func(fd protoreflect.FileDescriptor) bool {
		for i := range fd.Services().Len() {
			sd := fd.Services().Get(i)
			for j := range sd.Methods().Len() {
				inputs["/"+string(sd.FullName())+"/"+string(sd.Methods().Get(j).Name())] = sd.Methods().Get(j)
			}
		}
		return true
	})
	if len(routes) < 100 {
		t.Fatalf("the server registers %d routes", len(routes))
	}
	values := map[string]string{"tenant": s.tenant, "token": "x", "patient": "p", "study": ctStudyUID, "series": "t", "instance": "1.2.3", "part": "1", "rest": "studies"}
	var open []string
	refused := 0
	type call struct{ route, method, path, body string }
	var denied []call
	for _, route := range routes {
		method, path, plain := strings.Cut(route, " ")
		if !plain {
			method, path = http.MethodPost, route
		}
		if path == server.HealthCheckProcedure || path == server.HealthWatchProcedure {
			// The health service answers whoever asks, with or without a key.
			continue
		}
		path = routeWildcard.ReplaceAllStringFunc(path, func(w string) string { return values[strings.Trim(w, "{}.")] })
		body, headers := "", bearer(made.Secret)
		if md, rpc := inputs[path]; rpc {
			body = "{}"
			if f := md.Input().Fields().ByName("tenant"); f != nil && f.Kind() == protoreflect.StringKind {
				body = `{"tenant":"` + s.tenant + `"}`
			} else if f := md.Input().Fields().ByName("scope"); f != nil && f.Message() != nil && f.Message().FullName() == "nopacs.v1.Scope" {
				body = `{"scope":{"tenant":"` + s.tenant + `"}}`
			}
			headers.Set("Content-Type", "application/json")
			if md.IsStreamingServer() {
				headers.Set("Content-Type", "application/connect+json")
			}
		}
		if strings.HasSuffix(path, "/") {
			path += "probe"
		}
		a := s.send(method, path, body, headers)
		switch {
		case a.unauthenticated() && tokenRoute(route):
			// A package's or a study link's route takes its token from the
			// path and no key at all.
			refused++
		case a.unauthenticated():
			t.Errorf("%s: the uploader's key is not known: %d %q", route, a.status, a.body)
		case a.status == http.StatusForbidden || bytes.Contains(a.body, []byte(`"code":"permission_denied"`)):
			// Refused by the access check itself, with its message, never
			// by a handler that let the key through and refused it after.
			if !bytes.Contains(a.body, []byte(access.MessageDenied)) {
				t.Errorf("%s: refused with %q, not by the access check", route, a.body)
			}
			refused++
			denied = append(denied, call{route, method, path, body})
		default:
			open = append(open, route)
		}
	}
	slices.Sort(open)
	want := slices.Clone(uploaderOpen)
	slices.Sort(want)
	if !slices.Equal(open, want) || refused < 200 {
		t.Errorf("an uploader's key opens %v and is refused by %d routes, want only %v open", open, refused, want)
	}

	// The same requests with the control's key pass the access check: a
	// refusal above is the uploader's role, not the request's shape.
	for _, c := range denied {
		if localOnly[c.route] {
			continue
		}
		headers := bearer(ctrl.Secret)
		if c.body != "" {
			headers.Set("Content-Type", "application/json")
			if md := inputs[c.path]; md != nil && md.IsStreamingServer() {
				headers.Set("Content-Type", "application/connect+json")
			}
		}
		if a := s.send(c.method, c.path, c.body, headers); bytes.Contains(a.body, []byte(access.MessageDenied)) {
			t.Errorf("%s: the control's key is refused too: %d %q", c.route, a.status, a.body)
		}
	}

	// RotateKey of its own key, as any key may.
	rot := s.send(http.MethodPost, "/nopacs.v1.AccessService/RotateKey", `{"id":"`+made.Key.ID+`","overlap":"3600s"}`,
		http.Header{"Authorization": {"Bearer " + made.Secret}, "Content-Type": {"application/json"}})
	if rot.status != http.StatusOK {
		t.Errorf("the uploader rotates its own key: %d %s", rot.status, rot.body)
	}

	status, answer := s.store(made.Secret, "studies", stowPart{file: "CT_small.dcm"})
	if status != http.StatusOK || !bytes.Contains(answer, []byte(`"00081199"`)) || bytes.Contains(answer, []byte(`"00081190"`)) {
		t.Errorf("the uploader's store: %d %s", status, answer)
	}
}
