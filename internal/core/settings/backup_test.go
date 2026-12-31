// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"testing"
	"time"
)

// TestBackupMaxDuration guards backup.max-duration: built in, installation
// only, 6h by default; its bounds, 1m and 7d, taken, and a value outside
// them or not a duration refused.
func TestBackupMaxDuration(t *testing.T) {
	tab := MustBuiltin()
	d, ok := tab.Lookup(BackupMaxDuration)
	if !ok || d.Default != "6h" || d.TenantOverride {
		t.Fatalf("the definition: %+v %v", d, ok)
	}
	for v, want := range map[string]time.Duration{"1m": time.Minute, "6h": 6 * time.Hour, "7d": 7 * 24 * time.Hour} {
		if got, err := ParseBackupMaxDuration(v); err != nil || got != want {
			t.Errorf("%s: %v %v", v, got, err)
		}
	}
	for _, v := range []string{"59s", "8d", "0", "", "6 hours", "-1h"} {
		if _, err := ParseBackupMaxDuration(v); err == nil {
			t.Errorf("%q was taken", v)
		}
	}
}

// TestBackupSchedule guards the rules of the scheduled backups' settings: an
// interval is whole days, so a backup is due at one time of a day; a time is
// two digits each side; a zone is named, never the machine's own; at least
// one backup is always kept; and the directory is absolute or none.
func TestBackupSchedule(t *testing.T) {
	for v, want := range map[string]int{"0": 0, "1d": 1, "48h": 2, "2w": 14, "365d": 365} {
		if got, err := ParseBackupInterval(v); err != nil || got != want {
			t.Errorf("interval %s: %v %v", v, got, err)
		}
	}
	for v, want := range map[string]ClockTime{"00:00": {}, "02:30": {Hour: 2, Minute: 30}, "23:59": {Hour: 23, Minute: 59}} {
		if got, err := ParseBackupTime(v); err != nil || got != want {
			t.Errorf("time %s: %v %v", v, got, err)
		}
	}
	for _, v := range []string{"UTC", "Europe/Paris"} {
		if got, err := ParseBackupZone(v); err != nil || got.String() != v {
			t.Errorf("zone %s: %v %v", v, got, err)
		}
	}
	refused := map[string]struct {
		values []string
		rule   func(string) error
	}{
		"interval":  {[]string{"", "12h", "36h", "366d", "-1d", "0d"}, func(v string) error { _, err := ParseBackupInterval(v); return err }},
		"time":      {[]string{"", "2:00", "24:00", "02:60", "02-00", "+2:00", "02:00:00"}, func(v string) error { _, err := ParseBackupTime(v); return err }},
		"zone":      {[]string{"", "Local", "Mars/Olympus", "../etc", "+02:00"}, func(v string) error { _, err := ParseBackupZone(v); return err }},
		"keep":      {[]string{"", "0", "1001", "-1", "07"}, func(v string) error { _, err := ParseBackupKeep(v); return err }},
		"directory": {[]string{"backups", "/", "/srv/../etc", "/srv/", "/srv/a\nb"}, ParseBackupDirectory},
	}
	for name, r := range refused {
		for _, v := range r.values {
			if r.rule(v) == nil {
				t.Errorf("%s: %q was taken", name, v)
			}
		}
	}
	for _, v := range []string{"", "/srv/backups", `D:\backups`} {
		if err := ParseBackupDirectory(v); err != nil {
			t.Errorf("directory %q: %v", v, err)
		}
	}
}
