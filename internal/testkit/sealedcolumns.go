// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"slices"
	"strings"
	"testing"
)

// plainColumns are the columns of bytes, "table.column", that hold nothing
// sealed with the installation key, each with what it holds. A rotation of
// the key does not read them. A column whose name ends in "sha256" holds a
// SHA-256 and needs no line.
var plainColumns = map[string]string{
	"api_keys.hash":                 "a key's SHA-256",
	"key_requests.hash":             "a key's SHA-256",
	"key_requests.code_hash":        "a keyed digest, its key's version beside it",
	"schema_migrations.checksum":    "a migration's SHA-256",
	"audit_anchors.digest":          "a digest of the audit chain",
	"audit_checkpoints.digest":      "a digest of the audit chain",
	"audit_checkpoints.head":        "a digest of the audit chain",
	"audit_checkpoints.previous":    "a digest of the audit chain",
	"audit_checkpoints.signature":   "a signature, its key's version beside it",
	"correction_edits.new_line":     "a manifest's line",
	"correction_edits.restore_line": "a manifest's line",
	"corrections.restore_line":      "a manifest's line",
	"datasets.digest":               "a snapshot's SHA-256",
	"import_arrivals.path_key":      "a path's digest",
	"import_files.path_key":         "a path's digest",
	"import_units.cursor_key":       "a path's digest",
	"import_units.folder_key":       "a path's digest",
	"import_jobs.map_csv":           "a map file as it was given",
	"package_files.content":         "a file of a download package",
	"profile_versions.expanded":     "a profile's text",
	"profile_versions.source":       "a profile's text",
	"series_devices.sealed":         "sealed with a key made from the tenant's UID secret, which a rotation does not change",
	"study_identities.sealed":       "sealed with a key made from the tenant's UID secret, which a rotation does not change",
}

// CheckSealedColumns fails unless every column of bytes of a database is
// either one a rotation of the installation key seals again (sealed) or in
// plainColumns, and unless every sealed one is there: columns and sealed are
// "table.column". A column added for a sealed value and left out of both
// would hold a value the rotation misses, unseen until the day the old key
// is gone.
func CheckSealedColumns(t testing.TB, columns, sealed []string) {
	t.Helper()
	if len(columns) == 0 {
		t.Fatal("the database has no column of bytes; the test read nothing")
	}
	for _, c := range columns {
		_, plain := plainColumns[c]
		plain = plain || strings.HasSuffix(c, "sha256")
		switch isSealed := slices.Contains(sealed, c); {
		case isSealed && plain:
			t.Errorf("%s is listed both as sealed and as not", c)
		case !isSealed && !plain:
			t.Errorf("%s is a column of bytes that is neither sealed again by a rotation nor said to hold something else: "+
				"add it to the sealed columns of package sqlkit, or here with what it holds", c)
		}
	}
	for _, c := range sealed {
		if !slices.Contains(columns, c) {
			t.Errorf("%s is sealed again by a rotation, and is not a column of bytes of the database", c)
		}
	}
}
