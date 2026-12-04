// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// detailRepeated is the detail of the entry of a request answered with what
// an earlier request of the same idempotency key made: "true".
const detailRepeated = "repeated"

// idempotencyKeyField is the field of every create that carries the key a
// client chooses; a request's fingerprint is taken without it.
const idempotencyKeyField = "idempotency_key"

// raceWait bounds how long a create that failed for a conflict while it
// carried an idempotency key waits for the claim of a request that won a
// race against it: that request's change is already committed, so its claim
// is readable at once but for the time a read takes to see a commit; a
// conflict with no claim behind it waits this long, then is answered.
const raceWait = time.Second

// withIdempotencyKey returns d carrying the idempotency key a create was
// given (access.Decision.WithClientRequestID) and the fingerprint of req,
// the create's request (requestFingerprint), or an Invalid error naming the
// field idempotency_key for one that is not valid; empty carries nothing.
func (c *core) withIdempotencyKey(d access.Decision, req proto.Message, key string) (access.Decision, error) {
	if key == "" {
		return d, nil
	}
	if err := master.ValidateClientRequestID(key); err != nil {
		return d, invalid(idempotencyKeyField, "is 1 to 64 of A-Z, a-z, 0-9, '.', '_', ':' and '-'")
	}
	fp, err := c.requestFingerprint(c.keys.SealVersion(), req)
	if err != nil {
		return d, err
	}
	return d.WithClientRequestID(key).WithClientRequestFingerprint(fp), nil
}

// requestFingerprint returns the fingerprint of req under version of the
// installation key: the HMAC (secret.Keys.FingerprintMAC) of req's
// deterministic encoding without its idempotency key, as
// "hmac-v<version>:<hex>". Keyed, so a request that carried a secret or a
// patient's values is never kept as a plain hash a reader of the database
// could test guesses against; with its version, so a request sent again
// after a rotation is digested under the key the first was.
func (c *core) requestFingerprint(version uint32, req proto.Message) (string, error) {
	m := proto.Clone(req)
	if f := m.ProtoReflect().Descriptor().Fields().ByName(idempotencyKeyField); f != nil {
		m.ProtoReflect().Clear(f)
	}
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(m)
	if err != nil {
		return "", fault.Wrap(fault.Internal, err, "a request's fingerprint cannot be taken")
	}
	mac, err := c.keys.FingerprintMAC(version, b)
	if err != nil {
		return "", err
	}
	return "hmac-v" + strconv.FormatUint(uint64(version), 10) + ":" + hex.EncodeToString(mac), nil
}

// sameRequest reports whether req is the request whose fingerprint a claim
// kept, digested under the version that claim's was. A claim kept with no
// fingerprint is taken as the same request.
func (c *core) sameRequest(kept string, req proto.Message) (bool, error) {
	if kept == "" {
		return true, nil
	}
	rest, ok := strings.CutPrefix(kept, "hmac-v")
	version, _, found := strings.Cut(rest, ":")
	v, err := strconv.ParseUint(version, 10, 32)
	if !ok || !found || err != nil {
		return false, fault.New(fault.Internal, "a kept request fingerprint cannot be read")
	}
	fp, err := c.requestFingerprint(uint32(v), req)
	if err != nil {
		return false, err
	}
	return fp == kept, nil
}

// errKeyReused is the refusal of a request whose idempotency key the same
// caller gave the same method with another request within the window:
// answering the first's result would tell the caller its request was made
// when another was.
func errKeyReused() error {
	return fault.New(fault.Precondition, fault.ReasonIdempotencyKeyReused+
		": this idempotency key was given with another request within the last day; send this request with a key of its own")
}

// claimOf returns the claim an earlier request of d's caller, method and
// idempotency key took within master.RequestRepeatWindow, read from the log
// the change was written in (st, or the master's when nil); the zero claim
// when none did or d carries no key.
func (c *core) claimOf(ctx context.Context, d access.Decision, st tenant.Store) (master.Claim, error) {
	id := d.ClientRequestID()
	if id == "" {
		return master.Claim{}, nil
	}
	var rc master.RequestClaims = c.master
	if st != nil {
		rc = st
	}
	caller := "local:" + d.Principal().LocalUser()
	if k := d.Principal().KeyID(); k != "" {
		caller = "key:" + k
	}
	r, err := rc.RequestClaim(ctx, caller, d.Method(), id, c.now().Add(-master.RequestRepeatWindow))
	if fault.KindOf(err) == fault.NotFound {
		return master.Claim{}, nil
	}
	return r, err
}

// repeatOf returns what an earlier request of d's caller, method and
// idempotency key made within master.RequestRepeatWindow; "" when none did
// or d carries no key. A retry so found is answered without a second
// change; one whose request differs from the first's (its fingerprint) is
// refused IDEMPOTENCY_KEY_REUSED. Two requests at once are held apart by
// the claim in the change's transaction; the one that loses is served
// again (racing) and finds the claim here.
func (c *core) repeatOf(ctx context.Context, d access.Decision, st tenant.Store, req proto.Message) (string, error) {
	if p, ok := ctx.Value(raceProbeKey{}).(*raceProbe); ok && d.ClientRequestID() != "" {
		p.c, p.d, p.st = c, d, st
	}
	r, err := c.claimOf(ctx, d, st)
	if err != nil || r.Result == "" {
		return "", err
	}
	same, err := c.sameRequest(r.Fingerprint, req)
	if err != nil {
		return "", err
	}
	if !same {
		return "", errKeyReused()
	}
	return r.Result, nil
}

// keyedCreate gives d the idempotency key of a create and the fingerprint
// of its request (withIdempotencyKey), and returns what an earlier request
// of the same caller, method and key made within master.RequestRepeatWindow
// (repeatOf), "" when none did: the create then goes on and its entry
// claims the key. A create that only validates (validate_only) saves
// nothing, so it neither claims a key nor is answered by one: d is returned
// as it is.
func (c *core) keyedCreate(ctx context.Context, d access.Decision, st tenant.Store, req proto.Message, key string, validate bool) (access.Decision, string, error) {
	if validate {
		return d, "", nil
	}
	d, err := c.withIdempotencyKey(d, req, key)
	if err != nil {
		return d, "", err
	}
	first, err := c.repeatOf(ctx, d, st, req)
	return d, first, err
}

// raceProbeKey is the context key of the raceProbe a create served by
// racing fills.
type raceProbeKey struct{}

// raceProbe is what a create served by racing learned of its idempotency
// key: the check's decision carrying it and the log its claim is in, set by
// repeatOf. A create that carried no key, or only validated, leaves it
// empty, and is never served again.
type raceProbe struct {
	c  *core
	d  access.Decision
	st tenant.Store
}

// racing serves a create, f, and serves it once more only when it lost a
// race to another request with its idempotency key: it failed for a
// conflict (the claim's own refusal, master.RequestRepeated, or a name the
// first request took) and that request's claim can be read within
// raceWait. Served again, the create finds the claim (repeatOf) and is
// answered what the first made, or IDEMPOTENCY_KEY_REUSED for another
// request, so a client that retried while its first request still ran is
// never told its request failed when it succeeded. A conflict with no claim
// behind it, such as a name taken by another, is answered as it is, with
// the one entry its request wrote.
func racing[Req proto.Message, Resp any](ctx context.Context, key string, req Req, f func(context.Context, Req) (Resp, error)) (Resp, error) {
	probe := &raceProbe{}
	out, err := f(context.WithValue(ctx, raceProbeKey{}, probe), req)
	if err == nil || key == "" || probe.c == nil {
		return out, err
	}
	// A handler answers its error in the API's form, so the conflict is
	// read from its code too.
	var rep *master.RequestRepeated
	if !errors.As(err, &rep) && fault.KindOf(err) != fault.Conflict && connect.CodeOf(err) != connect.CodeAlreadyExists {
		return out, err
	}
	if !probe.c.claimAppears(ctx, probe.d, probe.st) {
		return out, err
	}
	// Served again without the probe: f runs at most twice.
	return f(ctx, req)
}

// claimAppears reports whether the claim of d's idempotency key can be
// read, waiting at most raceWait for the request that took it to commit.
func (c *core) claimAppears(ctx context.Context, d access.Decision, st tenant.Store) bool {
	deadline := time.Now().Add(raceWait)
	for {
		if r, err := c.claimOf(ctx, d, st); err == nil && r.Result != "" {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// repeatFacts are the facts of the entry of a request answered with what
// an earlier one made, result.
func repeatFacts(result string) access.Facts {
	return access.Facts{Object: result, Details: map[string]string{detailRepeated: "true"}}
}
