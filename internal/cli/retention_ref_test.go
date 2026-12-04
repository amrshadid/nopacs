// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"
)

// TestRetentionDisposeNamesStudiesAsPaths guards the help of "retention
// dispose": a study is named as pat-.../stu-... like every other reference,
// not as a site's own ids.
func TestRetentionDisposeNamesStudiesAsPaths(t *testing.T) {
	r := newRig(t)
	help := r.run("retention", "dispose", "--help").stdout
	if strings.Contains(help, "P001/visit1") || !strings.Contains(help, "--study pat-3f9a/stu-81c2 --preview") {
		t.Errorf("retention dispose --help does not use path references:\n%s", help)
	}
}
