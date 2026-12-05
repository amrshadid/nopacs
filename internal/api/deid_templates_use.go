// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"slices"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// templateUses returns where the tenant's pixel templates are in force:
// each profile version a receiver de-identifies with, or a rule of the rule
// set it runs names, whose expanded form has a pixel rule that fills by
// template, with the receivers whose files it decides, in order of profile
// name and version (deid.proto, ListPixelTemplatesResponse.used_by); and
// the tenant's base profile (deid.base-profile), whose pixel rules a
// reception stacks under every de-identifying receiver's
// (profile.Reception), with every receiver that de-identifies. A version
// no receiver runs is not listed, since no file meets its templates.
func (c *core) templateUses(ctx context.Context, st tenant.Store) ([]*v1.PixelTemplateUse, error) {
	p, ok := st.(tenant.Pipeline)
	if !ok {
		return nil, fault.New(fault.Internal, "api: the tenant's store keeps no receivers")
	}
	profiles, ok := st.(tenant.Profiles)
	if !ok {
		return nil, errNoProfiles
	}
	receivers, err := tenantReceivers(ctx, p)
	if err != nil {
		return nil, err
	}
	runs := map[tenant.ProfileRef][]string{}
	note := func(ref tenant.ProfileRef, receiver string) {
		if !ref.IsZero() && !slices.Contains(runs[ref], receiver) {
			runs[ref] = append(runs[ref], receiver)
		}
	}
	base, err := c.tenantBase(ctx, p)
	if err != nil {
		return nil, err
	}
	for _, r := range receivers {
		if r.Deidentifies() {
			note(r.Profile, r.Name)
			if base != nil {
				note(base.ref, r.Name)
			}
		}
		rs, err := p.RuleSet(ctx, r.Name, 0)
		switch {
		case fault.KindOf(err) == fault.NotFound:
			continue
		case err != nil:
			return nil, err
		}
		for _, a := range rs.Archive {
			note(a.Profile, r.Name)
		}
		for _, f := range rs.Forward {
			note(f.Profile, r.Name)
		}
	}
	var out []*v1.PixelTemplateUse
	for ref, names := range runs {
		fills, err := fillsByTemplate(ctx, profiles, ref)
		if err != nil {
			return nil, err
		}
		if fills {
			slices.Sort(names)
			out = append(out, &v1.PixelTemplateUse{Profile: &v1.ProfileVersionName{Name: ref.Name, Version: ref.Version}, Receivers: names})
		}
	}
	slices.SortFunc(out, func(a, b *v1.PixelTemplateUse) int {
		if c := strings.Compare(a.GetProfile().GetName(), b.GetProfile().GetName()); c != 0 {
			return c
		}
		return int(a.GetProfile().GetVersion() - b.GetProfile().GetVersion())
	})
	return out, nil
}

// fillsByTemplate reports whether the stored profile version ref has a
// pixel rule that fills by the tenant's templates, in its expanded form, so
// a base's rule counts too. A version that no longer loads fills nothing
// here; its receivers' files are held, which is reported elsewhere.
func fillsByTemplate(ctx context.Context, profiles tenant.Profiles, ref tenant.ProfileRef) (bool, error) {
	v, err := profiles.ProfileVersion(ctx, ref.Name, ref.Version)
	if fault.KindOf(err) == fault.NotFound {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if loaded, lerr := profile.Load(v.Name, v.Version, v.Source, v.Expanded, v.Checksum); lerr == nil {
		for _, r := range loaded.Expanded().GetPixelRules() {
			if _, ok := r.GetRule().GetAction().(*v1.PixelRule_RedactByTemplate); ok {
				return true, nil
			}
		}
	}
	return false, nil
}
