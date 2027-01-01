// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"encoding/base64"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestWithoutDefacingTokenTellsNoModality guards what the page token of the
// series without a defacing record tells a caller the series archived as
// received are left out for. The token names the last series examined, and
// anyone can read it: with the modality asked for kept in the statement it
// named a series of that modality, one whose modality the caller is not
// given. In an archive of nothing but such series, larger than one page
// examines, the empty page of every modality must go on from the same row,
// which is the last of the first tenant.MaxDefacingExamined of the list
// that names no modality.
func TestWithoutDefacingTokenTellsNoModality(t *testing.T) {
	if raceDetector {
		t.Skip("the statement does not change under the race detector, and filling the tables under it is slow")
	}
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "tenant.db")
	s, err := OpenTenant(ctx, path, "t1")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	const patients = tenant.MaxDefacingExamined/30 + 2
	fillCatalog(t, db, patients)
	if _, err := db.Exec(`UPDATE series SET as_received = 1`); err != nil {
		t.Fatal(err)
	}
	var last int64
	if err := db.QueryRow(`SELECT id FROM series ORDER BY created DESC, id DESC LIMIT 1 OFFSET ?`, tenant.MaxDefacingExamined-1).Scan(&last); err != nil {
		t.Fatal(err)
	}
	for _, originals := range []tenant.Originals{tenant.OriginalsOmitted, tenant.OriginalsHidden} {
		for _, modality := range []string{"", "MR", "CT"} {
			got, err := s.ListSeries(ctx, tenant.SeriesFilter{WithoutDefacing: true, Modality: modality, Originals: originals}, master.Page{Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Items) != 0 || got.Next == "" {
				t.Fatalf("modality %q: %d series and the token %q, want an empty page that goes on", modality, len(got.Items), got.Next)
			}
			if id := tokenID(t, got.Next); id != last {
				t.Errorf("modality %q: the token names the series %d, want %d, whatever the modality asked for", modality, id, last)
			}
		}
	}
}

// tokenID returns the id of the row a page token of a newest-first list
// names, read as anyone who is answered one can: fields written with their
// length, the version, the list and its binding, then the row's time and
// id.
func tokenID(t *testing.T, token string) int64 {
	t.Helper()
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		t.Fatal(err)
	}
	text, field := string(raw), ""
	for range 5 {
		size, rest, _ := strings.Cut(text, ":")
		n, err := strconv.Atoi(size)
		if err != nil || n > len(rest) {
			t.Fatalf("the token does not read: %q", raw)
		}
		field, text = rest[:n], rest[n:]
	}
	id, err := strconv.ParseInt(field, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return id
}
