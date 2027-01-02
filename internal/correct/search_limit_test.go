// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/search"
)

// logged is a log handler that keeps the messages written to it.
type logged struct {
	mu   sync.Mutex
	msgs []string
}

// Enabled takes every level.
func (*logged) Enabled(context.Context, slog.Level) bool { return true }

// Handle keeps the message.
func (l *logged) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.msgs = append(l.msgs, r.Message)
	return nil
}

// WithAttrs returns the handler as it is.
func (l *logged) WithAttrs([]slog.Attr) slog.Handler { return l }

// WithGroup returns the handler as it is.
func (l *logged) WithGroup(string) slog.Handler { return l }

// has reports whether a message holds text.
func (l *logged) has(text string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, m := range l.msgs {
		if strings.Contains(m, text) {
			return true
		}
	}
	return false
}

// TestDeleteReadsTheNextHeaderWithinTheHeaderLimit guards the bound a
// correction reads an archived file's header within: the installation's
// receiver.header-limit, as the catalog rebuild reads it. With a limit under
// the next instance's header, the delete of the first leaves the series with
// no search value and says so in a warning, and with no limit set it gives
// the next file's values; on each database type. It also guards the warning
// of a series whose next file cannot be read, which names the series' search
// values as missing until a later write.
func TestDeleteReadsTheNextHeaderWithinTheHeaderLimit(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		l := newLongSearch(t, pg)
		log := &logged{}
		tight := l.engineWith(func(c *Config) {
			c.Judge = passAllJudge{}
			c.Log = slog.New(log)
			c.HeaderLimit = func(context.Context) (int64, error) { return 1 << 20, nil }
		})
		if _, err := l.deleteNow(tight, l.first()); err != nil {
			t.Fatal(err)
		}
		l.wantFound("the header past the limit", `PatientName == "Later^Patient"`, 0)
		if !log.has("could not be read after a delete") {
			t.Errorf("no warning was logged for the series whose next file cannot be read: %q", log.msgs)
		}
	})
}

// TestUndoOfADeleteReadsALineCutToWhatASearchNames guards the line an undo
// hands the database's transaction: the data set of an instance whose line
// omitted it is read from its file and cut to the elements a search can
// name, outside the transaction, so the write lock is not held while the
// sequences that made the header long are parsed. The row it gives is the
// one the whole data set gives, extra attributes included.
func TestUndoOfADeleteReadsALineCutToWhatASearchNames(t *testing.T) {
	l := newLongSearch(t, false)
	d, err := l.deleteNow(l.e, l.first())
	if err != nil {
		t.Fatal(err)
	}
	c, err := l.p.Correction(l.ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	line := l.e.lineShownAgain(l.ctx, c).Line
	if line == nil {
		t.Fatal("the delete's line cannot be read again")
	}
	if n := len(line); n > 64<<10 {
		t.Errorf("the undo's line is %d bytes, want the cut data set of at most 64 KiB", n)
	}
	got, ok := search.ExtractLine(line, longSOP+"1")
	if !ok {
		t.Fatal("the line keeps no data set")
	}
	in, err := sidecar.ParseInstance(line)
	if err != nil || in.DatasetOmitted || !bytes.Contains(in.Dataset, []byte("First^Patient")) {
		t.Fatalf("the line's data set is omitted or lacks the patient's name: %v", err)
	}
	if cell, _ := got.Cell("PatientName"); len(cell.Texts) == 0 || !strings.Contains(cell.Texts[0], "First") {
		t.Errorf("the row of the cut line gives the patient %v, want First^Patient", cell.Texts)
	}
	x, err := search.CheckExtra("RequestingPhysician")
	if err != nil {
		t.Fatal(err)
	}
	if v := search.ExtractExtras(got.Header, []search.Extra{x})["RequestingPhysician"]; !strings.Contains(strings.Join(v.Texts, ""), "First^Physician") {
		t.Errorf("the extra attribute read from the cut line is %v", v)
	}
}
