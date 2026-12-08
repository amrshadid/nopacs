// SPDX-License-Identifier: Apache-2.0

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
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A script that stands a platform up (tenants, storages, receivers, senders,
// nodes, webhooks, retention rules) is run again after a failure halfway, or
// on every deploy. Without --exists-ok the second run stops at the first
// thing already made (exit 8). With it, a create whose name is taken asks
// the server for what holds the name and compares it with what was asked:
// the same is a success (exit 0, the thing as it is printed), so the run
// goes on; anything else is still exit 8, naming the fields that differ, so
// a script never mistakes another configuration for its own.

// addExistsOK registers --exists-ok on a create. secret names, for the kind
// the command makes, the value the server never answers and so is not
// compared; "" for a kind that holds none.
func addExistsOK(cmd *cobra.Command, on *bool, secret string) {
	note := ""
	if secret != "" {
		note = "; " + secret + ", which the server never answers, is not compared"
	}
	cmd.Flags().BoolVar(on, "exists-ok", false, "when the name is taken by one made with the same values (every value this command sets, its defaults included"+note+"), answer it and exit 0; when any differs, exit 8 naming the fields")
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
		return zero, fault.New(fault.Conflict, fmt.Sprintf("%s: already exists with other values: %s", what(cmd), strings.Join(flagNames(cmd, diff), ", ")))
	}
	return found, nil
}

// flagOfField names the flag of a field whose name is not its flag's.
var flagOfField = map[string]string{"capacity_bytes": "capacity", "event_types": "type"}

// flagNames words the fields that differ as the flags a person gave: a field
// whose name (or whose path joined with hyphens) is one of the command's flags
// is written as that flag, "--quiet-period" for quiet_period, and any other
// stays as the contract names it. The list is sorted.
func flagNames(cmd *cobra.Command, fields []string) []string {
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		parts := strings.Split(f, ".")
		name := f
		for _, try := range []string{flagOfField[parts[len(parts)-1]], parts[len(parts)-1], strings.Join(parts, "-")} {
			if try == "" {
				continue
			}
			try = strings.ReplaceAll(try, "_", "-")
			if cmd.Flags().Lookup(try) != nil {
				name = "--" + try
				break
			}
		}
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// existsFirst is existsOK for a create whose server checks something before it
// reads the name (a storage's directory must be empty), so a rerun over a
// filled directory is refused for that and never reaches "the name is taken".
// It reads the thing that holds the name first: found, it is compared with what
// was asked (the same is the answer, another is a conflict naming the fields);
// not there, or not readable, the create goes on and answers as it would
// without the flag. done is true when the answer is the thing found.
func existsFirst[R any, M proto.Message](ctx context.Context, cmd *cobra.Command, asked proto.Message, get func(context.Context) (R, M, error)) (res R, done bool, err error) {
	found, have, gerr := get(ctx)
	if gerr != nil {
		return res, false, nil
	}
	if diff := differs(withDefaults(asked).ProtoReflect(), have.ProtoReflect(), ""); len(diff) > 0 {
		return res, false, fault.New(fault.Conflict, fmt.Sprintf("%s: already exists with other values: %s", what(cmd), strings.Join(flagNames(cmd, diff), ", ")))
	}
	return found, true, nil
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
// server fills and stores them, so a create run again with the same flags
// compares equal to what the first one made. A default the tenant package
// names (a receiver's quiet period, a sender's timeouts) is read from that
// package, the table the server fills from too, so a new value there changes
// both sides at once; only a default the server keeps in its own code is
// written here.
func withDefaults(asked proto.Message) proto.Message {
	m := proto.Clone(asked)
	dur := func(d **durationpb.Duration, v time.Duration) {
		if *d == nil {
			*d = durationpb.New(v)
		}
	}
	switch x := m.(type) {
	case *v1.Receiver:
		dur(&x.QuietPeriod, tenant.DefaultQuietPeriod)
		dur(&x.MaxOpenTime, tenant.DefaultMaxOpenTime)
		if x.MaxFileBytes == 0 {
			x.MaxFileBytes = tenant.DefaultMaxFileBytes
		}
		if x.Deidentification == nil {
			x.Deidentification = &v1.Receiver_AsReceived{AsReceived: &v1.AsReceived{}}
		}
		if s := x.GetStow(); s != nil && s.MaxRequestBytes == 0 {
			s.MaxRequestBytes = tenant.DefaultMaxRequestBytes
		}
		if q := x.GetDimse().GetQueryRetrieve(); q != nil && q.Transcode == v1.Transcode_TRANSCODE_UNSPECIFIED {
			q.Transcode = v1.Transcode_TRANSCODE_LOSSLESS
		}
	case *v1.Sender:
		if x.MaxAssociations == 0 {
			x.MaxAssociations = tenant.DefaultSenderAssociations
		}
		dur(&x.ConnectTimeout, tenant.DefaultConnectTimeout)
		dur(&x.ResponseTimeout, tenant.DefaultResponseTimeout)
		if d := x.GetDimse(); d != nil {
			d.Host = strings.ToLower(d.Host)
			d.CalledAeTitle = strings.Trim(d.CalledAeTitle, " ")
			d.CallingAeTitle = strings.Trim(d.CallingAeTitle, " ")
			if d.Transcode == v1.Transcode_TRANSCODE_UNSPECIFIED {
				d.Transcode = v1.Transcode_TRANSCODE_LOSSLESS
			}
		}
		if s := x.GetStow(); s != nil {
			if s.Transcode == v1.Transcode_TRANSCODE_UNSPECIFIED {
				s.Transcode = v1.Transcode_TRANSCODE_LOSSLESS
			}
			if s.MaxInstancesPerRequest == 0 {
				s.MaxInstancesPerRequest = tenant.DefaultStowInstances
			}
			if s.MaxRequestBytes == 0 {
				s.MaxRequestBytes = tenant.DefaultStowRequest
			}
		}
	case *v1.CreateWebhookRequest:
		if x.Format == v1.WebhookFormat_WEBHOOK_FORMAT_UNSPECIFIED {
			x.Format = v1.WebhookFormat(enumDefault(x.Format.Descriptor(), "WEBHOOK_FORMAT_", tenant.DefaultWebhookFormat))
		}
		if x.Mode == v1.WebhookMode_WEBHOOK_MODE_UNSPECIFIED {
			x.Mode = v1.WebhookMode(enumDefault(x.Mode.Descriptor(), "WEBHOOK_MODE_", tenant.DefaultWebhookMode))
		}
	case *v1.Node:
		if x.MaxAssociations == 0 {
			x.MaxAssociations = tenant.DefaultNodeAssociations
		}
		dur(&x.ConnectTimeout, tenant.DefaultConnectTimeout)
		dur(&x.ResponseTimeout, tenant.DefaultResponseTimeout)
		if d := x.GetDimse(); d != nil {
			d.Host = strings.ToLower(d.Host)
			d.CalledAeTitle = strings.Trim(d.CalledAeTitle, " ")
			d.CallingAeTitle = strings.Trim(d.CallingAeTitle, " ")
			d.StoreAeTitle = strings.Trim(d.StoreAeTitle, " ")
			if d.Model == v1.NodeModel_NODE_MODEL_UNSPECIFIED {
				d.Model = v1.NodeModel(enumDefault(d.Model.Descriptor(), "NODE_MODEL_", tenant.DefaultNodeModel))
			}
			if d.Method == v1.NodeRetrieveMethod_NODE_RETRIEVE_METHOD_UNSPECIFIED {
				d.Method = v1.NodeRetrieveMethod(enumDefault(d.Method.Descriptor(), "NODE_RETRIEVE_METHOD_", tenant.DefaultNodeMethod))
			}
		}
	case *v1.Storage:
		if x.Tier == v1.StorageTier_STORAGE_TIER_UNSPECIFIED {
			x.Tier = v1.StorageTier(enumDefault(x.Tier.Descriptor(), "STORAGE_TIER_", tenant.DefaultStorageTier))
		}
		if s3 := x.GetS3(); s3 != nil {
			// The store keeps the endpoint in its one spelling, answers
			// purge_versions always, and the recall fields only for the
			// archive tier (zero days meaning the default, no tier meaning
			// the standard one).
			if e, err := tenant.NormalizeEndpoint(s3.Endpoint); err == nil {
				s3.Endpoint = e
			}
			if s3.PurgeVersions == nil {
				s3.PurgeVersions = proto.Bool(true)
			}
			if x.Tier == v1.StorageTier_STORAGE_TIER_ARCHIVE {
				if s3.RecallDays == 0 {
					s3.RecallDays = tenant.DefaultRecallDays
				}
				if s3.RecallTier == v1.S3RecallTier_S3_RECALL_TIER_UNSPECIFIED {
					s3.RecallTier = v1.S3RecallTier_S3_RECALL_TIER_STANDARD
				}
			} else {
				s3.RecallDays, s3.RecallTier = 0, v1.S3RecallTier_S3_RECALL_TIER_UNSPECIFIED
			}
		}
	case *v1.RetentionRule:
		if x.Action == v1.RetentionAction_RETENTION_ACTION_UNSPECIFIED {
			x.Action = v1.RetentionAction(enumDefault(x.Action.Descriptor(), "RETENTION_ACTION_", tenant.DefaultRetentionAction))
		}
	}
	return m
}

// enumDefault returns the contract's enum value for a default the tenant
// package names as a lowercase word (the port's spelling of the value, the
// contract's name without its prefix, lowercased), so the command line
// reads the defaults of a webhook's format and mode, a node's model and
// method, a storage's tier and a retention rule's action from the constants
// the server stores, never from literals of its own. A word the contract has
// no value for is a programming error, found by the first run.
func enumDefault[T ~string](d protoreflect.EnumDescriptor, prefix string, def T) protoreflect.EnumNumber {
	v := d.Values().ByName(protoreflect.Name(prefix + strings.ToUpper(string(def))))
	if v == nil {
		panic(fmt.Sprintf("the default %q is not a value of %s", def, d.FullName()))
	}
	return v.Number()
}

// redacted reports whether a field holds a secret the server never answers.
func redacted(fd protoreflect.FieldDescriptor) bool {
	opts, ok := fd.Options().(*descriptorpb.FieldOptions)
	return ok && opts.GetDebugRedact()
}
