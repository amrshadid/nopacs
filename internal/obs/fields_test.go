// SPDX-License-Identifier: Apache-2.0

package obs

import (
	"encoding/json"
	"log/slog"
	"sort"
	"strings"
	"testing"
)

// TestFieldRegistryIsWellFormed guards the registry that the log reference and
// the scan of the tree stand on: keys sorted and unique (so the lookup finds
// each), every key lowercase words joined by underscores (a key with a space
// breaks collectors), and each with a known kind and a meaning.
func TestFieldRegistryIsWellFormed(t *testing.T) {
	t.Parallel()
	kinds := map[FieldKind]bool{KindLabel: true, KindID: true, KindCount: true, KindDuration: true, KindTime: true, KindProgramText: true,
		KindErrorText: true, KindAddress: true, KindPeerUID: true, KindPath: true, KindBoolean: true, KindState: true}
	if !sort.SliceIsSorted(fields, func(i, j int) bool { return fields[i].Key < fields[j].Key }) {
		t.Fatal("the registry is not sorted by key")
	}
	for i, f := range fields {
		if i > 0 && fields[i-1].Key == f.Key {
			t.Errorf("the key %q is listed twice", f.Key)
		}
		for _, r := range f.Key {
			if (r < 'a' || r > 'z') && r != '_' {
				t.Errorf("the key %q has a character other than a lowercase letter or an underscore", f.Key)
				break
			}
		}
		if !kinds[f.Kind] {
			t.Errorf("the key %q has the unknown kind %q", f.Key, f.Kind)
		}
		if len(f.Meaning) < 10 || f.Meaning[len(f.Meaning)-1] != '.' {
			t.Errorf("the key %q has no meaning written as a sentence", f.Key)
		}
		if got, ok := LookupField(f.Key); !ok || got != f {
			t.Errorf("LookupField(%q) did not return its entry", f.Key)
		}
	}
	if _, ok := LookupField("no_such_key"); ok {
		t.Error("LookupField found a key that is not in the registry")
	}
}

// TestOwnEventsAreWhatTheLogWrites guards the lines the log writes of itself,
// which the scan of log calls cannot see: each key they declare is in the
// registry, and the dropped-lines notice carries exactly the keys declared
// for it, so the published schema cannot drift from the line.
func TestOwnEventsAreWhatTheLogWrites(t *testing.T) {
	for _, e := range OwnEvents() {
		for _, k := range e.Keys {
			if _, ok := LookupField(k); !ok {
				t.Errorf("%q declares the key %q, which is not registered", e.Message, k)
			}
		}
	}
	var fields map[string]any
	if err := json.Unmarshal(droppedNotice(LogOptions{Format: JSON, Level: slog.LevelInfo}, "file", 2).line, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["msg"] != DroppedMessage {
		t.Fatalf("the notice is %v", fields)
	}
	var got []string
	for k := range fields {
		if k != "time" && k != "level" && k != "msg" {
			got = append(got, k)
		}
	}
	sort.Strings(got)
	want := append([]string(nil), OwnEvents()[0].Keys...)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("the notice carries %v, its declaration %v", got, want)
	}
}
