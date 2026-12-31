// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
)

// maxReceiverPages bounds the pages of receivers read: a tenant holds a
// few receivers, and a server that answers pages without end is not read
// for ever.
const maxReceiverPages = 20

// Caller is who uploads: the key the server knows the client by.
type Caller struct {
	// KeyID is the key's id; empty for the local operator, who holds no
	// key, and whom no STOW-RS receiver lists.
	KeyID string
	// Masked says the key sees no original value (Key.masked): the server
	// takes its upload only at a receiver that de-identifies.
	Masked bool
}

// Who asks the server who the client is (AccessService.WhoAmI).
func Who(ctx context.Context, cl *client.Client) (Caller, error) {
	res, err := client.Call(ctx, cl, "upload", func(ctx context.Context) (*v1.WhoAmIResponse, error) {
		return cl.Access.WhoAmI(ctx, &v1.WhoAmIRequest{})
	})
	if err != nil {
		return Caller{}, err
	}
	k := res.GetPrincipal().GetKey()
	return Caller{KeyID: k.GetId(), Masked: k.GetMasked()}, nil
}

// Receiver is a STOW-RS receiver of the tenant, as the upload reads it.
type Receiver struct {
	Name string `json:"name"`
	// Enabled and Up say whether it takes requests now.
	Enabled bool `json:"enabled"`
	Up      bool `json:"up"`
	// Storage is where what it receives is archived.
	Storage string `json:"storage"`
	// Profile is the profile version that de-identifies what it receives,
	// written NAME@VERSION; empty when AsReceived.
	Profile string `json:"profile,omitempty"`
	// AsReceived says it archives what it receives as sent.
	AsReceived bool `json:"asReceived"`
	// MaxFileBytes and MaxRequestBytes are its bounds on one file and on
	// one request's body (Receiver.max_file_bytes,
	// StowReceiver.max_request_bytes).
	MaxFileBytes    int64 `json:"maxFileBytes"`
	MaxRequestBytes int64 `json:"maxRequestBytes"`
	// QuietPeriod is how long without a file before a reception of it is
	// complete.
	QuietPeriod time.Duration `json:"-"`
	// Listed says it lists the caller's key.
	Listed bool `json:"-"`
	// TakesLabels says it archives files under labels given with them
	// (Receiver.accept_given_labels); false from a server that does not know
	// them.
	TakesLabels bool `json:"-"`
}

// State says in words whether the receiver takes requests now.
func (r Receiver) State() string {
	switch {
	case !r.Enabled:
		return "disabled"
	case !r.Up:
		return "enabled, not up yet: the server answers busy until it is, and the upload waits"
	}
	return "enabled and up"
}

// Deidentification says in words what the receiver does to what it
// receives.
func (r Receiver) Deidentification() string {
	if r.AsReceived {
		return "archives as received (no de-identification)"
	}
	if r.Profile == "" {
		return "de-identifies"
	}
	return "de-identifies with " + r.Profile
}

// Receivers reads the tenant's STOW-RS receivers (ReceiverService,
// ListReceivers; reader may read them), each marked when it lists keyID.
func Receivers(ctx context.Context, cl *client.Client, tenant, keyID string) ([]Receiver, error) {
	var out []Receiver
	token := ""
	for range maxReceiverPages {
		res, err := client.Call(ctx, cl, "upload", func(ctx context.Context) (*v1.ListReceiversResponse, error) {
			return cl.Receivers.ListReceivers(ctx, &v1.ListReceiversRequest{Tenant: tenant, PageSize: 100, PageToken: token})
		})
		if err != nil {
			return nil, err
		}
		for _, r := range res.GetReceivers() {
			st := r.GetStow()
			if st == nil {
				continue
			}
			rc := Receiver{
				Name: r.GetName(), Enabled: r.GetEnabled(), Up: r.GetHealth().GetState() == v1.ReceiverState_RECEIVER_STATE_UP,
				Storage: r.GetStorage(), AsReceived: r.GetAsReceived() != nil,
				MaxFileBytes: r.GetMaxFileBytes(), MaxRequestBytes: st.GetMaxRequestBytes(),
				QuietPeriod: r.GetQuietPeriod().AsDuration(),
				Listed:      keyID != "" && slices.Contains(st.GetKeyIds(), keyID),
				TakesLabels: r.GetAcceptGivenLabels(),
			}
			if p := r.GetProfile(); p != nil {
				rc.Profile = p.GetName() + "@" + strconv.Itoa(int(p.GetVersion()))
			}
			out = append(out, rc)
		}
		if token = res.GetNextPageToken(); token == "" {
			break
		}
	}
	return out, nil
}

// SetUpCommand is what an admin of the tenant runs to make a STOW-RS
// receiver for the key, the step a person without one is pointed to.
func SetUpCommand(tenant, keyID string) string {
	if keyID == "" {
		keyID = "KEY-ID"
	}
	return "nopacs receiver create " + tenant + " upload --type stow --storage STORAGE --allow-key " + keyID + " --enabled"
}

// Choose picks the receiver an upload goes through: the one named, which
// must list the key, or else the one receiver that lists it. None that
// lists it is NotFound with what an admin runs; several and none named is
// Invalid with their names. The local operator, who holds no key, is
// Unauthenticated: a STOW-RS receiver takes requests by key only.
func Choose(all []Receiver, name, tenant string, who Caller) (Receiver, error) {
	if who.KeyID == "" {
		return Receiver{}, fault.New(fault.Unauthenticated, "an upload goes through a STOW-RS receiver, which takes requests by key: reach the server with --server and a key, or a context, not the local socket")
	}
	var listed []Receiver
	for _, r := range all {
		if r.Listed {
			listed = append(listed, r)
		}
	}
	if name != "" {
		for _, r := range all {
			if r.Name != name {
				continue
			}
			if !r.Listed {
				return Receiver{}, fault.New(fault.NotFound, fmt.Sprintf("the STOW-RS receiver %s does not list your key %s: an admin adds it with nopacs receiver update %s %s --allow-key %s, repeating --allow-key for each key it lists now (the list is replaced whole)", name, who.KeyID, tenant, name, who.KeyID))
			}
			return usable(r, tenant, who)
		}
		return Receiver{}, fault.New(fault.NotFound, fmt.Sprintf("the tenant %s has no STOW-RS receiver named %s", tenant, name))
	}
	switch len(listed) {
	case 0:
		return Receiver{}, fault.New(fault.NotFound, fmt.Sprintf("no STOW-RS receiver of %s lists your key %s; an admin of the tenant makes one: %s", tenant, who.KeyID, SetUpCommand(tenant, who.KeyID)))
	case 1:
		return usable(listed[0], tenant, who)
	}
	names := make([]string, 0, len(listed))
	for _, r := range listed {
		names = append(names, r.Name)
	}
	return Receiver{}, fault.New(fault.Invalid, "several STOW-RS receivers take your key ("+strings.Join(names, ", ")+"): name one with --receiver")
}

// usable refuses, before anything is sent, what the server would refuse:
// a disabled receiver, which answers every request 403 as if the key were
// not listed, so it is named with the command that enables it; and a
// masked key's upload into a receiver that archives as received, where the
// archive would hold the original values the key may not see.
func usable(r Receiver, tenant string, who Caller) (Receiver, error) {
	if !r.Enabled {
		return Receiver{}, fault.New(fault.Precondition, "the receiver "+r.Name+" is disabled and takes no request: an admin of the tenant enables it with nopacs receiver update "+tenant+" "+r.Name+" --enabled")
	}
	if who.Masked && r.AsReceived {
		return Receiver{}, fault.New(fault.Denied, "the receiver "+r.Name+" archives as received, and a key that sees no original value may upload only through a receiver that de-identifies")
	}
	return r, nil
}
