// SPDX-License-Identifier: Apache-2.0

package api

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/settings"
)

// TestSettingFormsMatchTheContract guards settingFormMessage's use of the
// core's numbers: each form the core names is the contract's form of the
// same name, and one past the last is unspecified.
func TestSettingFormsMatchTheContract(t *testing.T) {
	t.Parallel()
	for f := settings.FormText; f <= settings.FormNetworks; f++ {
		if got := settingFormMessage(f).String(); got != "SETTING_FORM_"+strings.ToUpper(f.String()) {
			t.Errorf("%s is answered %s", f, got)
		}
	}
	if got := settingFormMessage(settings.FormNetworks + 1); got != v1.SettingForm_SETTING_FORM_UNSPECIFIED {
		t.Errorf("a form past the last is answered %s", got)
	}
}
