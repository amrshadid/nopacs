package cli

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// A script that stands a platform up (tenants, storages, receivers, senders,
// nodes, webhooks, retention rules) is run again after a failure halfway, or
// on every deploy. Without --exists-ok the second run stops at the first
// thing already made (exit 8). With it, a create whose name is taken asks
// the server for what holds the name and compares it with what was asked:
// the same is a success (exit 0, the thing as it is printed), so the run
// goes on; anything else is still exit 8, naming the fields that differ, so
// a script never mistakes another configuration for its own.

// addExistsOK registers --exists-ok on a create.
func addExistsOK(cmd *cobra.Command, on *bool) {
	cmd.Flags().BoolVar(on, "exists-ok", false, "when the name is taken by one made with the same values (every value this command sets, its defaults included; secrets, which the server never answers, are not compared: a tenant's database address or a storage's or sender's credential), answer it and exit 0; when any differs, exit 8 naming the fields")
}

// existsOK turns a create refused because its name is taken into the
// thing that holds the name, when --exists-ok was given and that thing is
// what the request asked for. res and err are the create's answer; asked is
// what the request asked for (the resource it sent, or the request itself
// when it is flat); get reads the thing that holds the name and returns the
// answer to print and the resource to compare. A success, any other error,
// or no --exists-ok returns res and err unchanged.
func existsOK[R any, M proto.Message](ctx context.Context, cmd *cobra.Command, res R, err error, on bool, asked proto.Message, get func(context.Context) (R, M, error)) (R, error) {
	var zero R
	kind := fault.KindOf(err)
	// Only a name taken is read back: a precondition failure (a setting that
	// refuses what was asked, a tenant moved away) is a refusal, and is never
	// turned into a success because something of that name exists.
	if err == nil || !on || kind != fault.Conflict {
		return res, err
	}
	found, have, gerr := get(ctx)
	if gerr != nil {
		// The name was taken but cannot be read: the conflict is the answer,
		// joined with why it could not be compared.
		return zero, errors.Join(err, gerr)
	}
	if diff := differs(withDefaults(asked).ProtoReflect(), have.ProtoReflect(), ""); len(diff) > 0 {
		sort.Strings(diff)
		return zero, fault.New(fault.Conflict, fmt.Sprintf("%s: already exists with other values: %s", what(cmd), strings.Join(diff, ", ")))
	}
	return found, nil
}

// differs lists every field of asked whose value the thing found does not
// hold, by field name, so a flat request (a webhook's) is compared with the
// resource it makes. Every field the create controls is compared, those
// asked leaves unset included: a false, an empty list or an unset choice is
// a value too, and an open, identified or forwarding receiver must never
// pass for a closed one. asked has the contract's defaults filled in first
// (withDefaults), as the server stores them. Not compared: a field the
// thing does not carry (the tenant, the idempotency key, validate_only); a
// secret marked debug_redact, which the server never answers; what the
// server alone sets (serverSet); and what it chooses when asked leaves it
// unset (serverChooses).
func differs(asked, have protoreflect.Message, prefix string) []string {
	var diff []string
	haveFields := have.Descriptor().Fields()
	fields := asked.Descriptor().Fields()
	for i := range fields.Len() {
		fd := fields.Get(i)
		if redacted(fd) || serverSet[fd.Name()] {
			continue
		}
		hd := haveFields.ByName(fd.Name())
		if hd == nil || hd.Kind() != fd.Kind() || hd.Cardinality() != fd.Cardinality() || hd.IsMap() != fd.IsMap() {
			continue
		}
		if serverChooses[fd.FullName()] && !asked.Has(fd) {
			continue
		}
		name := prefix + string(fd.Name())
		av, hv := asked.Get(fd), have.Get(hd)
		switch {
		case fd.IsList() || fd.IsMap():
			if !av.Equal(hv) {
				diff = append(diff, name)
			}
		case fd.Message() != nil:
			if fd.Message().FullName() != hd.Message().FullName() {
				continue
			}
			// A choice made (a oneof's member) is a value of its own, even
			// one that holds nothing (as_received).
			if fd.ContainingOneof() != nil && asked.Has(fd) != have.Has(hd) {
				diff = append(diff, name)
				continue
			}
			sub := differs(av.Message(), hv.Message(), name+".")
			if len(sub) > 0 && strings.HasPrefix(string(fd.Message().FullName()), "google.protobuf.") {
				// A length of time or a moment differs as one value.
				sub = []string{name}
			}
			diff = append(diff, sub...)
		default:
			if !av.Equal(hv) {
				diff = append(diff, name)
			}
		}
	}
	return diff
}

// serverSet names the fields only the server sets: its times, versions,
// states, health and what it withholds. A create never asks for them, so
// they are never compared.
var serverSet = map[protoreflect.Name]bool{
	"create_time": true, "update_time": true, "etag": true, "health": true,
	"state": true, "state_reason": true, "state_time": true,
	"credential_set": true, "url_withheld": true, "switch_generation": true,
	"rule_set_version": true, "routing": true, "notice_until": true, "studies_due": true,
}

// serverChooses names the fields the server fills with a value of its own
// choosing when a create leaves them unset (a free port): what it chose is
// not a difference. When the create sets one, it is compared. A field the
// server stores empty when left unset (a receiver's address, SOP Classes
// and Transfer Syntaxes, which then follow the installation's settings) is
// not one: empty is a value of its own, and one made with an address or a
// list must never pass for one that follows the installation.
var serverChooses = map[protoreflect.FullName]bool{
	"nopacs.v1.DimseReceiver.port": true,
}

// withDefaults returns a copy of what a create asked for with the
// contract's defaults filled in where it leaves a field unset, as the
// server fills and stores them (each default is the one the field's
// documentation in the contract names), so a create run again with the
// same flags compares equal to what the first one made.
func withDefaults(asked proto.Message) proto.Message {
	m := proto.Clone(asked)
	dur := func(d **durationpb.Duration, v time.Duration) {
		if *d == nil {
			*d = durationpb.New(v)
		}
	}
	switch x := m.(type) {
	case *v1.Receiver:
		dur(&x.QuietPeriod, time.Minute)
		dur(&x.MaxOpenTime, time.Hour)
		if x.MaxFileBytes == 0 {
			x.MaxFileBytes = 1 << 32
		}
		if x.Deidentification == nil {
			x.Deidentification = &v1.Receiver_AsReceived{AsReceived: &v1.AsReceived{}}
		}
		if s := x.GetStow(); s != nil && s.MaxRequestBytes == 0 {
			s.MaxRequestBytes = 1 << 34
		}
	case *v1.Sender:
		if x.MaxAssociations == 0 {
			x.MaxAssociations = 2
		}
		dur(&x.ConnectTimeout, 30*time.Second)
		dur(&x.ResponseTimeout, 5*time.Minute)
		if s := x.GetStow(); s != nil {
			if s.MaxInstancesPerRequest == 0 {
				s.MaxInstancesPerRequest = 64
			}
			if s.MaxRequestBytes == 0 {
				s.MaxRequestBytes = 1 << 28
			}
		}
	case *v1.CreateWebhookRequest:
		if x.Format == v1.WebhookFormat_WEBHOOK_FORMAT_UNSPECIFIED {
			x.Format = v1.WebhookFormat_WEBHOOK_FORMAT_EVENT_JSON
		}
		if x.Mode == v1.WebhookMode_WEBHOOK_MODE_UNSPECIFIED {
			x.Mode = v1.WebhookMode_WEBHOOK_MODE_NOTIFY
		}
	case *v1.Node:
		if x.MaxAssociations == 0 {
			x.MaxAssociations = 2
		}
		dur(&x.ConnectTimeout, 30*time.Second)
		dur(&x.ResponseTimeout, 5*time.Minute)
		if d := x.GetDimse(); d != nil {
			if d.Model == v1.NodeModel_NODE_MODEL_UNSPECIFIED {
				d.Model = v1.NodeModel_NODE_MODEL_STUDY_ROOT
			}
			if d.Method == v1.NodeRetrieveMethod_NODE_RETRIEVE_METHOD_UNSPECIFIED {
				d.Method = v1.NodeRetrieveMethod_NODE_RETRIEVE_METHOD_MOVE
			}
		}
	case *v1.Storage:
		if x.Tier == v1.StorageTier_STORAGE_TIER_UNSPECIFIED {
			x.Tier = v1.StorageTier_STORAGE_TIER_ONLINE
		}
	case *v1.RetentionRule:
		if x.Action == v1.RetentionAction_RETENTION_ACTION_UNSPECIFIED {
			x.Action = v1.RetentionAction_RETENTION_ACTION_REVIEW
		}
	}
	return m
}

// redacted reports whether a field holds a secret the server never answers.
func redacted(fd protoreflect.FieldDescriptor) bool {
	opts, ok := fd.Options().(*descriptorpb.FieldOptions)
	return ok && opts.GetDebugRedact()
}
