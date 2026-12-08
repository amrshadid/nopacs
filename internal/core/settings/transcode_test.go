// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"runtime"
	"testing"
)

// TestParseTranscodeMaxBytes guards transcode.max-bytes: a size from 1 MiB
// to 64 GiB, so a bound that would refuse an ordinary CT slice, or pass any
// memory a server has, is refused when it is set.
func TestParseTranscodeMaxBytes(t *testing.T) {
	for v, want := range map[string]int64{"1MiB": 1 << 20, "1GiB": 1 << 30, "64GiB": 64 << 30} {
		if got, err := ParseTranscodeMaxBytes(v); err != nil || got != want {
			t.Errorf("%q: %d, %v, want %d", v, got, err, want)
		}
	}
	for _, v := range []string{"", "0", "1023KiB", "65GiB", "lots"} {
		if _, err := ParseTranscodeMaxBytes(v); err == nil {
			t.Errorf("%q was accepted", v)
		}
	}
}

// TestParseTranscodeMaxConcurrent guards transcode.max-concurrent: empty is
// the number of CPUs (at least 1), else a whole number from 1 to 1024.
func TestParseTranscodeMaxConcurrent(t *testing.T) {
	if got, err := ParseTranscodeMaxConcurrent(""); err != nil || got != max(runtime.NumCPU(), 1) {
		t.Errorf("empty: %d, %v, want the CPUs", got, err)
	}
	for v, want := range map[string]int{"1": 1, "8": 8, "1024": 1024} {
		if got, err := ParseTranscodeMaxConcurrent(v); err != nil || got != want {
			t.Errorf("%q: %d, %v, want %d", v, got, err, want)
		}
	}
	for _, v := range []string{"0", "1025", "-1", "two", "1.5"} {
		if _, err := ParseTranscodeMaxConcurrent(v); err == nil {
			t.Errorf("%q was accepted", v)
		}
	}
}
