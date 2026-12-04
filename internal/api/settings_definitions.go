// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// ListSettingDefinitions answers every setting the server knows, with what
// it says of itself (package core/settings, the one list) and the values
// that apply on the scope asked, so a program needs no list of its own.
// Every value is shown as GetSetting shows it (shownValue).
func (s settingsService) ListSettingDefinitions(ctx context.Context, req *v1.ListSettingDefinitionsRequest) (*v1.ListSettingDefinitionsResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.SettingsServiceListSettingDefinitionsProcedure)
	if err != nil {
		return nil, err
	}
	scope, err := scopeOf("scope", req.GetScope())
	if err != nil {
		return nil, c.fail(d, err)
	}
	st, err := c.sinkFor(ctx, d, scope, scopeDetails(scope))
	if err != nil {
		return nil, err
	}
	out := &v1.ListSettingDefinitionsResponse{Definitions: make([]*v1.SettingDefinition, 0, len(c.settings.Names()))}
	for _, name := range c.settings.Names() {
		def, _ := c.settings.Lookup(name)
		m, err := c.definitionMessage(ctx, d, st, def)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		out.Definitions = append(out.Definitions, m)
	}
	c.done(d, st)
	return out, nil
}

// definitionMessage returns def as the contract writes it, with its values
// on the installation and, when st is a tenant's store, on that tenant.
func (c *core) definitionMessage(ctx context.Context, d access.Decision, st tenant.Store, def settings.Definition) (*v1.SettingDefinition, error) {
	m := &v1.SettingDefinition{
		Name: def.Name, Form: settingFormMessage(def.Form), DefaultValue: def.Default,
		Minimum: def.Min, Maximum: def.Max, Choices: def.Choices,
		HasOffValue: def.OffMeans != "", OffValue: def.Off, OffMeaning: def.OffMeans,
		TenantOverride: def.TenantOverride, SetByInstallation: def.TenantSetByInstallation, TenantOnly: def.TenantOnly,
		Secret: def.Secret, Meaning: def.Meaning, Source: v1.SettingSource_SETTING_SOURCE_BUILT_IN,
		RefusedToMasked: settings.MaskedRefusal(def.Name) != settings.MaskedNone,
	}
	if !def.TenantOnly {
		v, set, err := c.settingOn(ctx, nil, def.Name)
		if err != nil {
			return nil, err
		}
		if set {
			m.InstallationValue, m.InstallationValueSet = shownValue(d, def.Name, v), true
			m.Source = v1.SettingSource_SETTING_SOURCE_INSTALLATION
		}
	}
	if st != nil && def.TenantOverride {
		v, set, err := c.settingOn(ctx, st, def.Name)
		if err != nil {
			return nil, err
		}
		if set {
			m.TenantValue, m.TenantValueSet = v, true
			m.Source = v1.SettingSource_SETTING_SOURCE_TENANT
		}
	}
	return m, nil
}

// settingFormMessage returns a form as the contract writes it: the
// contract's numbers are the core's (SETTING_FORM_TEXT is settings.FormText,
// and so on, which a test holds), and a form the contract does not name is
// unspecified.
func settingFormMessage(f settings.Form) v1.SettingForm {
	if _, named := v1.SettingForm_name[int32(f)]; !named { //nolint:gosec // G115: a form is a small number.
		return v1.SettingForm_SETTING_FORM_UNSPECIFIED
	}
	return v1.SettingForm(f) //nolint:gosec // G115: a form is a small number.
}
