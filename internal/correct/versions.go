// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A delete's preview shows what each storage will do with the bytes it
// purges, and on a versioned S3 bucket that depends on the storage's
// purge_versions, which an admin may change during the delete's grace. So
// the setting each storage holds when the delete is made is recorded on
// every series it touches there (tenant.CorrectionSeries.PurgeVersions),
// resolved here before the prepare (a storage the store is not told of is
// recorded as off, while an S3 storage's default is on), and its purge
// passes the recorded choice to the storage call by call
// (blob.VersionChooser) rather than following the setting of the day. A
// purge that finds the setting changed since logs it and does what was
// recorded. A replica keeps its own setting: the series a delete records
// are its primaries'. Corrections of other kinds show no purge to confirm,
// and purge as each storage's setting says when they purge.

// versionsKey is the context key of the choice a purge's removals make on
// each storage: whether every version of an object goes.
type versionsKey struct{}

// choosingVersions returns ctx carrying the choices, by storage name, a
// purge's removals make (purgeKey, purgeOlderMeta).
func choosingVersions(ctx context.Context, choices map[string]bool) context.Context {
	if len(choices) == 0 {
		return ctx
	}
	return context.WithValue(ctx, versionsKey{}, choices)
}

// chosenVersions answers the choice ctx carries for the storage named, and
// whether it carries one.
func chosenVersions(ctx context.Context, storage string) (versions, chosen bool) {
	choices, _ := ctx.Value(versionsKey{}).(map[string]bool)
	versions, chosen = choices[storage]
	return versions, chosen
}

// storageVersions answers, for each storage a delete of target would touch
// as the catalog holds it now (its primaries), whether a purge there
// removes every version of an object (blob.VersionChooser.PurgesVersions):
// what the delete's prepare records. A storage that keeps no versions (a
// directory) answers false, which changes nothing there. A storage that
// cannot be opened fails the delete before anything is prepared: its
// record could not be written either.
func (e *Engine) storageVersions(ctx context.Context, target tenant.CorrectionTarget, now time.Time) (map[string]bool, error) {
	p, err := e.cfg.Store.PreviewDelete(ctx, target, now)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(p.Storages))
	for _, name := range p.Storages {
		st, err := e.cfg.OpenStorage(ctx, name)
		if err != nil {
			return nil, fault.Wrap(fault.Unavailable, err, "the storage "+name+" cannot be opened to read its purge_versions")
		}
		vc, ok := st.(blob.VersionChooser)
		out[name] = ok && vc.PurgesVersions()
	}
	return out, nil
}

// purgeChoices answers the choices a correction's purge makes on each
// storage of its series: for a delete, what its prepare recorded there;
// for any other kind, none. A storage whose setting changed since is
// logged once.
func (e *Engine) purgeChoices(ctx context.Context, c tenant.Correction, seriesList []tenant.CorrectionSeries) map[string]bool {
	if c.Kind != record.KindDelete {
		return nil
	}
	out := map[string]bool{}
	for _, s := range seriesList {
		if _, seen := out[s.Storage]; seen {
			continue
		}
		out[s.Storage] = s.PurgeVersions
		st, err := e.cfg.OpenStorage(ctx, s.Storage)
		if err != nil {
			continue
		}
		if vc, ok := st.(blob.VersionChooser); ok && vc.PurgesVersions() != s.PurgeVersions {
			e.cfg.Log.Info("a storage's purge_versions changed since the delete was made; its purge does what the delete recorded",
				"correction", c.ID, "storage", s.Storage, "purge_versions_recorded", s.PurgeVersions, "purge_versions_now", vc.PurgesVersions())
		}
	}
	return out
}

// purgeOn removes key from st, the storage named, as Purge does, or as the
// choice ctx carries for that storage says when the store takes one.
func purgeOn(ctx context.Context, st blob.Store, storage, key string) ([]blob.Removal, error) {
	if versions, chosen := chosenVersions(ctx, storage); chosen {
		if vc, ok := st.(blob.VersionChooser); ok {
			return vc.PurgeChosen(ctx, key, versions)
		}
	}
	return st.Purge(ctx, key)
}

// purgeOlderOn removes the older versions of key from st, the storage
// named, as PurgeOlder does, or under the choice ctx carries for it; a
// store that keeps no versions answers none.
func purgeOlderOn(ctx context.Context, st blob.Store, storage, key string) ([]blob.Removal, error) {
	if versions, chosen := chosenVersions(ctx, storage); chosen {
		if vc, ok := st.(blob.VersionChooser); ok {
			return vc.PurgeOlderChosen(ctx, key, versions)
		}
	}
	vp, ok := st.(blob.VersionPurger)
	if !ok {
		return nil, nil
	}
	return vp.PurgeOlder(ctx, key)
}
