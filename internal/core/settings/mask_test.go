// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestMaskSettingsRules guards the values the mask's settings take: mask is
// off or on; mask.keep is boxes each once, never full and modified dates
// together; mask.searches-per-hour is 1 to 100000; mask.send-to is sender
// names, each once, at most 32 of them; and every one of them is
// a setting a masked key may never change.
func TestMaskSettingsRules(t *testing.T) {
	t.Parallel()
	for v, ok := range map[string]bool{"off": true, "on": true, "": false, "On": false, "true": false} {
		if _, err := ParseMask(v); (err == nil) != ok {
			t.Errorf("mask %q: accepted %v, want %v", v, err == nil, ok)
		}
	}
	for v, ok := range map[string]bool{
		"": true, "full-dates": true, "modified-dates,patient-characteristics": true,
		"descriptors,full-dates,patient-characteristics,device-identity": true,
		"full-dates,modified-dates":                                      false,
		"full-dates,full-dates":                                          false,
		"full-dates, descriptors":                                        false,
		"retain-uids":                                                    false,
		"names":                                                          false,
		",":                                                              false,
	} {
		if _, err := ParseMaskKeep(v); (err == nil) != ok {
			t.Errorf("mask.keep %q: accepted %v, want %v (%v)", v, err == nil, ok, err)
		}
	}
	got, err := ParseMaskKeep("device-identity,descriptors")
	if err != nil || !slices.Equal(got, []string{"device-identity", "descriptors"}) {
		t.Errorf("mask.keep reads %v (%v)", got, err)
	}
	for v, ok := range map[string]bool{"1": true, "600": true, "100000": true, "0": false, "100001": false, "-1": false, "": false} {
		if _, err := ParseMaskSearchesPerHour(v); (err == nil) != ok {
			t.Errorf("mask.searches-per-hour %q: accepted %v, want %v", v, err == nil, ok)
		}
	}
	for v, ok := range map[string]bool{
		"": true, "pacs": true, "pacs,research-1": true,
		"pacs,pacs": false, "pacs, research": false, "Pacs": false, ",": false, "1pacs": false,
		"a" + strings.Repeat("b", 56): true, "a" + strings.Repeat("b", 57): false,
	} {
		if _, err := ParseMaskSendTo(v); (err == nil) != ok {
			t.Errorf("mask.send-to %q: accepted %v, want %v (%v)", v, err == nil, ok, err)
		}
	}
	var many []string
	for i := range MaxMaskSendTo + 1 {
		many = append(many, "s"+strconv.Itoa(i))
	}
	if _, err := ParseMaskSendTo(strings.Join(many[:MaxMaskSendTo], ",")); err != nil {
		t.Errorf("mask.send-to of %d senders: %v", MaxMaskSendTo, err)
	}
	if _, err := ParseMaskSendTo(strings.Join(many, ",")); err == nil {
		t.Errorf("mask.send-to of %d senders was accepted", MaxMaskSendTo+1)
	}
	for _, name := range []string{Mask, MaskKeep, MaskExactLookup, MaskSearchesPerHour, MaskSendTo} {
		if MaskedRefusal(name) != MaskedMask {
			t.Errorf("a masked key may change %s", name)
		}
	}
}
