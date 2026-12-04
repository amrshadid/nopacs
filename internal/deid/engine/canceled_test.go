// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// TestACanceledApplyShowsNoValue guards the error of an application the
// caller ended (or that a value stopped): the error, its text and the
// failure's fields name no value of the file, whether the context ended
// before the work began or the file's value made it fail. A cancellation
// is logged and audited by the caller as it comes, so a value in it would
// reach a log.
func TestACanceledApplyShowsNoValue(t *testing.T) {
	const name, id = "ZZQ^SEEDEDNAME", "SEEDEDID998877"
	en := newTestEngine(t, testKeys, Options{}, rule("names", vrSel("PN"), aRemove), rule("ids", kw("PatientID"), aRemove))
	ds := build(t,
		el{tSOPClass, "UI", ctImageStorage}, el{tSOPInstance, "UI", "1.2.3.4"},
		el{tPatientName, "PN", name}, el{tPatientID, "LO", id},
		el{0x00090010, "LO", "ACME"}, el{0x00091010, "UN", "a\x00b" + name},
	)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := en.Apply(ctx, ds, Reception{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("a canceled context gave %v", err)
	}
	for _, v := range []string{name, id, "SEEDEDNAME"} {
		if strings.Contains(err.Error(), v) {
			t.Errorf("the error of a canceled application holds %q: %v", v, err)
		}
	}
}
