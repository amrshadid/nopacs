// SPDX-License-Identifier: Apache-2.0

package output

import (
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// SettingForm words a setting's form: "duration", "size", "yes or no", "one
// of manual, auto".
func SettingForm(d *v1.SettingDefinition) string {
	switch d.GetForm() {
	case v1.SettingForm_SETTING_FORM_BOOL:
		return "true or false"
	case v1.SettingForm_SETTING_FORM_CHOICE:
		return "one of " + strings.Join(d.GetChoices(), ", ")
	case v1.SettingForm_SETTING_FORM_UNSPECIFIED:
		return "text"
	}
	return strings.ToLower(strings.TrimPrefix(d.GetForm().String(), "SETTING_FORM_"))
}

// SettingRange words what a setting accepts beyond its form: its range, and
// the value outside it that turns the setting off; "" when neither.
func SettingRange(d *v1.SettingDefinition) string {
	var parts []string
	if d.GetMinimum() != "" || d.GetMaximum() != "" {
		parts = append(parts, d.GetMinimum()+" to "+d.GetMaximum())
	}
	if d.GetHasOffValue() {
		v := d.GetOffValue()
		if v == "" {
			v = "empty"
		}
		parts = append(parts, v+" for "+d.GetOffMeaning())
	}
	return strings.Join(parts, "; ")
}

// SettingApplies says which value applies on the scope a definition was
// read for, and whose it is: the tenant's own, the installation's, or the
// built-in default.
func SettingApplies(d *v1.SettingDefinition) (value, from string) {
	switch {
	case d.GetTenantValueSet():
		return d.GetTenantValue(), "the tenant's own"
	case d.GetInstallationValueSet():
		return d.GetInstallationValue(), "installation"
	}
	return d.GetDefaultValue(), "built-in default"
}
