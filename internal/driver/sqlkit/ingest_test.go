// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"sort"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/reception"
)

// TestUnendedNamesEveryEnd guards the count a study's settled flag is read
// from: the states its SQL leaves out are exactly those a reception ends in,
// so a new end added to the state machine cannot leave a study open forever,
// nor a new middle step read as settled.
func TestUnendedNamesEveryEnd(t *testing.T) {
	var ends []string
	for _, s := range reception.States() {
		if s.Ended() {
			ends = append(ends, "'"+string(s)+"'")
		}
	}
	sort.Strings(ends)
	open, close := strings.LastIndex(ingestStudyUnendedSQL, "("), strings.LastIndex(ingestStudyUnendedSQL, ")")
	named := strings.Split(ingestStudyUnendedSQL[open+1:close], ", ")
	sort.Strings(named)
	if strings.Join(named, ",") != strings.Join(ends, ",") {
		t.Errorf("the count leaves out %v, the states a reception ends in are %v", named, ends)
	}
}
