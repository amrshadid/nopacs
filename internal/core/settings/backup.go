// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"errors"
	"strconv"
	"time"
)

// BackupMaxDuration is the longest a backup over the API may run
// (backup.proto, BackupService.CreateBackup): a duration from 1m to 7d
// (ParseBackupMaxDuration), read at the start of each backup. It is
// installation-only, since a backup is the installation's. A backup holds,
// for as long as it runs, a read transaction on the database it is reading
// (on Postgres that holds back the removal of old row versions across the
// whole cluster), the pause of the audit's sealing pass and the server's
// one place for a backup or an export; the server's write stall bound cuts
// only a client that reads nothing, so a client that reads slowly but
// steadily would otherwise keep all three for as long as it likes.
const BackupMaxDuration = "backup.max-duration"

// The settings of the backups the server makes by itself, into a directory
// on its own disks. All are installation-only: such a backup holds every
// tenant.
const (
	// BackupInterval is how often the server makes a backup by itself: "0"
	// for never, or a whole number of days (ParseBackupInterval).
	BackupInterval = "backup.interval"
	// BackupTime is the time of day a scheduled backup starts at, "HH:MM"
	// in the zone of BackupZone (ParseBackupTime).
	BackupTime = "backup.time"
	// BackupZone is the IANA time zone BackupTime is read in
	// (ParseBackupZone).
	BackupZone = "backup.zone"
	// BackupDirectory is the absolute path of the directory scheduled
	// backups are written in (ParseBackupDirectory); empty when there is
	// none, and then none is scheduled unless a backup bucket is set.
	BackupDirectory = "backup.directory"
	// BackupKeep is how many whole backups are kept in the directory or bucket of each
	// kind, the schedule's and those asked for; an older one is removed once
	// a newer one is proven whole (ParseBackupKeep).
	BackupKeep = "backup.keep"
)

// The bounds of backup.max-duration: a minute, the least in which a small
// installation is backed up over a slow link; seven days, past any backup a
// server should hold open.
const (
	MinBackupMaxDuration = time.Minute
	MaxBackupMaxDuration = 7 * 24 * time.Hour
)

// The bounds of the scheduled backups' settings.
const (
	// MinBackupInterval and MaxBackupInterval bound backup.interval when it
	// is not "0": a day, since a backup is due at one time of the day, to a
	// year.
	MinBackupInterval = 24 * time.Hour
	MaxBackupInterval = 365 * 24 * time.Hour
	// MinBackupKeep and MaxBackupKeep bound backup.keep: never fewer than
	// one, so the newest backup always stays.
	MinBackupKeep = 1
	MaxBackupKeep = 1000
	// maxZoneLength bounds the name of a time zone, past any of the IANA
	// database.
	maxZoneLength = 64
)

// ClockTime is a time of day, to the minute.
type ClockTime struct{ Hour, Minute int }

// backupDefinitions returns the definitions of the backup's settings, for
// Builtin.
func backupDefinitions() []Definition {
	return []Definition{{
		// Six hours: room for a large installation's databases over an
		// ordinary link, and short enough that a stuck client gives the
		// databases, the sealing pass and exports back the same day.
		Name: BackupMaxDuration, Default: "6h",
		Validate: func(v string) error { _, err := ParseBackupMaxDuration(v); return err },
	}, {
		// Never: a backup needs a directory only the installation can name.
		Name: BackupInterval, Default: "0",
		Validate: func(v string) error { _, err := ParseBackupInterval(v); return err },
	}, {
		// Night in most places the server's zone is set for, when reception
		// is least busy.
		Name: BackupTime, Default: "02:00",
		Validate: func(v string) error { _, err := ParseBackupTime(v); return err },
	}, {
		// UTC, not the server's own zone: a container's zone is rarely the
		// site's, and a zone nobody wrote down would move the time silently.
		Name: BackupZone, Default: "UTC",
		Validate: func(v string) error { _, err := ParseBackupZone(v); return err },
	}, {
		// A path of the server's own disks: shown only to who may set it.
		Name: BackupDirectory, Default: "", Secret: true,
		Validate: func(v string) error { return ParseBackupDirectory(v) },
	}, {
		// A week of daily backups.
		Name: BackupKeep, Default: "7",
		Validate: func(v string) error { _, err := ParseBackupKeep(v); return err },
	}}
}

// ParseBackupInterval reads backup.interval as days: "0" for never, or a
// duration (ParseDuration) of whole days from 1d to 365d. Zero means never.
func ParseBackupInterval(v string) (int, error) {
	if v == "0" {
		return 0, nil
	}
	const day = 24 * time.Hour
	d, err := ParseDuration(v)
	if err != nil || d < MinBackupInterval || d > MaxBackupInterval || d%day != 0 {
		return 0, errors.New(`is "0" for never, or a whole number of days from 1d to 365d, such as 1d`)
	}
	return int(d / day), nil
}

// ParseBackupTime reads backup.time: "HH:MM", two digits each, from 00:00 to
// 23:59.
func ParseBackupTime(v string) (ClockTime, error) {
	bad := errors.New("is a time of day written HH:MM, from 00:00 to 23:59, such as 02:00")
	if len(v) != 5 || v[2] != ':' {
		return ClockTime{}, bad
	}
	for _, i := range []int{0, 1, 3, 4} {
		if v[i] < '0' || v[i] > '9' {
			return ClockTime{}, bad
		}
	}
	h, m := int(v[0]-'0')*10+int(v[1]-'0'), int(v[3]-'0')*10+int(v[4]-'0')
	if h > 23 || m > 59 {
		return ClockTime{}, bad
	}
	return ClockTime{Hour: h, Minute: m}, nil
}

// ParseBackupZone reads backup.zone: a name of the IANA time zone database,
// such as Europe/Paris. "Local" is refused: it is whatever the server's own
// machine says, which another machine the installation is restored on would
// say differently.
func ParseBackupZone(v string) (*time.Location, error) {
	bad := errors.New("is a time zone's name in the IANA database, such as UTC or Europe/Paris")
	if v == "" || v == "Local" || len(v) > maxZoneLength {
		return nil, bad
	}
	loc, err := time.LoadLocation(v)
	if err != nil {
		return nil, bad
	}
	return loc, nil
}

// ParseBackupDirectory applies the rule of backup.directory: empty for none,
// or an absolute path under the rule of a storage root's
// (ParseDirectoryRoots). What the text cannot say, that it lies apart from
// the archive's own directories, is checked against the server's file
// system (place.CheckBackupDirectory).
func ParseBackupDirectory(v string) error {
	if v == "" {
		return nil
	}
	return checkRootPath(v)
}

// ParseBackupKeep reads backup.keep: a whole number from 1 to 1000.
func ParseBackupKeep(v string) (int, error) {
	n, err := wholeNumber(v, MaxBackupKeep)
	if err != nil || n < MinBackupKeep {
		return 0, errors.New("is a whole number from " + strconv.Itoa(MinBackupKeep) + " to " + strconv.Itoa(MaxBackupKeep))
	}
	return int(n), nil
}

// ParseBackupMaxDuration reads backup.max-duration: a duration
// (ParseDuration) from 1m to 7d.
func ParseBackupMaxDuration(v string) (time.Duration, error) {
	d, err := ParseDuration(v)
	if err != nil || d < MinBackupMaxDuration || d > MaxBackupMaxDuration {
		return 0, errors.New("is a whole number of minutes, hours or days from 1m to 7d, such as 6h")
	}
	return d, nil
}
