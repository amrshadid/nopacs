// SPDX-License-Identifier: Apache-2.0

package trial

import (
	"context"
	"math"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/deid/check"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive"
)

// LocalTrial is a trial run in the process that asks for it, with no
// server and no tenant: the command line's "profile try --local". Its
// profile is a document the caller expanded (profile.Expand); its files
// are read one at a time, so their number is not bounded by memory.
type LocalTrial struct {
	// Expanded is the profile, expanded.
	Expanded *v1.ExpandedProfile
	// Checksum is the expanded form's checksum (profile.Checksum).
	Checksum string
	// Method is what the engine records in De-identification Method
	// (0012,0063): the version's name, or "unsaved" and the start of the
	// checksum for a document.
	Method string
	// Version is the stored version the document was exported from,
	// answered back; nil for a document.
	Version *v1.ProfileVersion
	// Reception is what the files' conditions read: a receiver's name and
	// AE titles, or nothing.
	Reception engine.Reception
	// Names are the files, in order, each answered under its name.
	Names []string
	// Read reads one file's bytes, at most MaxHeldBytes of them; a
	// file past the bound is refused by the caller.
	Read func(name string) ([]byte, error)
	// HeaderLimit and PixelLimit bound a file's header and an image's
	// pixel work, as receiver.header-limit and deid.pixel-limit do; zero
	// is their default.
	HeaderLimit, PixelLimit int64
	// Codes are lookup codes the caller read on its own machine; a value
	// with no code here is answered as every trial answers one.
	Codes []LookupCode
	// Templates reaches pixel templates the caller read; nil for none, which
	// holds an image a template rule would have filled.
	Templates engine.PixelTemplates
	// Keep, when not nil, is given each file's outcome, for a caller that
	// writes the de-identified files. The answer then holds no element, a
	// file that could not be read or worked on is an outcome of its own and
	// the run goes on, and no stand-in label is given: a rule that writes an
	// archive's label holds the file, since a made-up label would be written
	// into every patient's files alike.
	Keep func(Kept)
}

// Kept is one file's outcome in a run that writes what it de-identifies.
type Kept struct {
	// Name is the file's name as given.
	Name string
	// Result is the file's answer, its verdict and hold; nil with Err.
	Result *v1.TrialResult
	// Trial holds the written file, which the check after passed only when
	// Writable.
	Trial receive.Trial
	// Writable reports a file that passed the check after and needed no
	// lookup code that was not given.
	Writable bool
	// Tables are the lookup tables that had no code for a value of the file.
	Tables []string
	// ReadsLabels reports a profile that writes the archive's labels, which
	// a run with no server does not have.
	ReadsLabels bool
	// Err is why the file could not be read or worked on.
	Err error
}

// TryLocal runs a profile over files as TryProfile does for files sent
// with no receiver named, in this process: each file de-identified by the
// engine in memory, checked after by the separate read, and answered
// element by element with the verdict a receiver would reach on
// de-identification alone. It uses keys made for the call and thrown away,
// and reads no lookup table of a tenant (a lookup with no code in Codes
// answers UNASSIGNED); it writes nothing and sends nothing, Keep's caller
// doing any writing.
func TryLocal(ctx context.Context, t LocalTrial) (*v1.TryProfileResponse, error) {
	if t.Expanded == nil || t.Read == nil {
		return nil, fault.New(fault.Invalid, "a local trial needs a profile and its files")
	}
	limit := t.HeaderLimit
	if limit <= 0 {
		def, _ := settings.MustBuiltin().Lookup(settings.ReceiverHeaderLimit)
		var err error
		if limit, err = settings.ParseHeaderLimit(def.Default); err != nil {
			return nil, fault.Wrap(fault.Internal, err, "trial: the default header limit")
		}
	}
	unassigned := 0
	keys, err := ThrowawayKeys()
	if err != nil {
		return nil, err
	}
	lookups := newLocalLookups(keys, t.Codes, &unassigned)
	en, err := newEngine(t.Expanded, t.Method, keys, lookups, t.Templates)
	if err != nil {
		return nil, err
	}
	out := &v1.TryProfileResponse{Version: t.Version, Checksum: t.Checksum}
	if err := engine.ForReception(t.Expanded); err != nil {
		out.ReceptionRefusal = ReceptionRefusal(err)
	}
	sum := NewSummary()
	// The answer is not sent as one message, so only each file's element
	// bound holds it.
	budget := math.MaxInt
	newCheck := func(maxFileBytes int64) receive.Checker { return check.New(check.Options{MaxFileBytes: maxFileBytes}) }
	rec := t.Reception
	if t.Keep != nil {
		rec.Labels = nil
	}
	for _, name := range t.Names {
		unassigned, lookups.missed = 0, nil
		var tr receive.Trial
		b, err := t.Read(name)
		if err == nil {
			if tr, err = receive.TryFile(ctx, en, b, rec, receive.TrialOptions{Keys: keys, HeaderLimit: limit, PixelLimit: t.PixelLimit, Check: newCheck}); err != nil {
				err = SafeError(err)
			}
		}
		if err != nil {
			if t.Keep == nil || ctx.Err() != nil {
				return nil, err
			}
			t.Keep(Kept{Name: name, Err: err})
			continue
		}
		r := Result(tr, &budget)
		r.Name, r.LookupsUnassigned = name, int32(unassigned) //nolint:gosec // G115: at most engine.MaxLookups per file.
		sum.Add(tr, r)
		if t.Keep != nil {
			r.Elements, r.ElementsOmitted = nil, 0
			t.Keep(Kept{Name: name, Result: r, Trial: tr, Tables: lookups.missed, ReadsLabels: en.ReadsLabels(),
				Writable: r.GetVerdict() == v1.TrialVerdict_TRIAL_VERDICT_PASSED && unassigned == 0 && tr.Written != nil})
		}
		out.Results = append(out.Results, r)
	}
	out.Summary = sum.Proto()
	return out, nil
}
