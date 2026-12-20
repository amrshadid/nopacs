// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestEveryJobKindHasAWord guards a job's screen against a blank kind: every
// kind the contract can name has a word.
func TestEveryJobKindHasAWord(t *testing.T) {
	t.Parallel()
	kinds := (&v1.Job{}).ProtoReflect().Descriptor().Oneofs().ByName("kind").Fields()
	for i := range kinds.Len() {
		j := &v1.Job{}
		m := j.ProtoReflect()
		m.Set(kinds.Get(i), m.NewField(kinds.Get(i)))
		if jobKindWord(j) == "" {
			t.Errorf("a job of kind %s has no word", kinds.Get(i).Name())
		}
	}
}
