// SPDX-License-Identifier: Apache-2.0

package check

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/amrshadid/go-dicom/config"

	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/deid/textmatch"
)

// rawLists is the automaton of the byte forms of a version's list terms
// in one received character set.
type rawLists struct {
	m *textmatch.Matcher
	// targets are, per raw pattern, the list patterns it is a form of.
	targets [][]rawListTarget
	anyG0   bool
	// refused is set when the forms in this character set pass
	// profile.MaxRawFormBytes, or their writing its budget: a file
	// received in it with these lists is refused (CauseTooManyNeedles).
	refused bool
}

// rawListTarget is a term a raw pattern is a byte form of.
type rawListTarget struct {
	pat int
	// short is set for a form under DefaultMinLength bytes, of a script
	// written without spaces, matched only outside the values of standard
	// binary elements, as a needle's short form is; g0 for a form in a
	// 7-bit set of two-byte characters, matched only inside a run the file
	// shifted into it (rawForm).
	short, g0 bool
}

// maxListCharsets is how many received character sets one version's raw
// automata are kept for; a site's files come in a few. The memory they
// hold is counted against the cache of stored versions' lists
// (profile.TextLists.Retain).
const maxListCharsets = 8

// rawListCache is a version's raw automata by received character set.
type rawListCache struct {
	mu sync.Mutex
	// ascii reports lists of terms of ASCII only, whose raw forms are the
	// same in every character set: one set serves every file.
	ascii bool
	by    map[string]*rawEntry
	clock uint64
}

// rawEntry is one character set's raw automaton, or its build under way.
type rawEntry struct {
	done chan struct{}
	r    *rawLists
	used uint64
}

// rawListsFor returns the raw automaton of lists in the source encodings,
// built once per character set, by one caller while the others wait,
// outside the lock, and kept with the lists (profile.TextLists.Derived),
// the least recently used set dropped past maxListCharsets. A character
// set is known by its encodings, sorted and each once; lists of ASCII only
// have one set for every file.
func rawListsFor(l *profile.TextLists, source []string) *rawLists {
	cache, _ := l.Derived(func() any {
		c := &rawListCache{by: map[string]*rawEntry{}, ascii: true}
		l.EachTerm(func(_ int, folded string, _ bool) {
			if !plainASCII([]byte(folded)) {
				c.ascii = false
			}
		})
		return c
	}).(*rawListCache)
	key := ""
	if !cache.ascii {
		encs := slices.Clone(source)
		slices.Sort(encs)
		key = strings.Join(slices.Compact(encs), `\`)
	}
	cache.mu.Lock()
	cache.clock++
	if e, ok := cache.by[key]; ok {
		e.used = cache.clock
		cache.mu.Unlock()
		<-e.done
		return e.r
	}
	e := &rawEntry{done: make(chan struct{}), used: cache.clock}
	cache.by[key] = e
	var dropped []*rawEntry
	for len(cache.by) > maxListCharsets {
		oldest := ""
		for k, x := range cache.by {
			if k != key && (oldest == "" || x.used < cache.by[oldest].used) {
				oldest = k
			}
		}
		dropped = append(dropped, cache.by[oldest])
		delete(cache.by, oldest)
	}
	cache.mu.Unlock()
	for _, d := range dropped {
		<-d.done
		l.Retain(-d.r.bytes())
	}
	if cache.ascii {
		source = []string{utf8Encoding}
	}
	e.r = buildRawLists(l, source)
	l.Retain(e.r.bytes())
	close(e.done)
	return e.r
}

// bytes is the memory of the automaton.
func (r *rawLists) bytes() int64 {
	if r == nil || r.m == nil {
		return 0
	}
	return int64(r.m.Nodes()) * automatonNodeBytes
}

// buildRawLists writes each term in the byte forms the raw search reads,
// as a needle's are written (form.encodings): each case and Unicode form
// in UTF-8 (profile.RawForms), and in the received character set, across
// its encodings and in each alone, escape sequences taken out, ASCII
// letters upper-cased as the raw bytes are when read. A form under
// DefaultMinLength bytes is kept only for a term of a script written
// without spaces, as short. A term of ASCII has the same bytes in every
// character set a file may be received in (PS3.5 6.1), so only the terms
// outside ASCII add forms of a set; past profile.MaxRawFormBytes in all,
// or past the budget of writing them, the set is refused. It is built
// under no file's context, since what it builds is kept for every file:
// a file's check canceled must not leave a set refused for the others.
func buildRawLists(l *profile.TextLists, source []string) *rawLists {
	out := &rawLists{}
	index := map[string]int{}
	var patterns [][]byte
	total := 0
	budget := int64(workBudget)
	enc := newEncoder(config.WithLogger(context.Background(), slog.New(slog.DiscardHandler)), source, &budget)
	l.EachTerm(func(pat int, folded string, unspaced bool) {
		if out.refused {
			return
		}
		raws, err := form{text: folded, unspaced: unspaced}.encodings(enc, DefaultMinLength)
		if err != nil || budget < 0 {
			out.refused = true
			return
		}
		// The UTF-8 forms, and of the received set's forms at most the
		// bytes the version's bound counted for the term
		// (profile.CharsetCap), the whole within profile.MaxRawFormBytes:
		// no valid version has a file refused for its character set. In a
		// set of one encoding every form fits, as counted; in a set of
		// several (ISO 2022 code extensions) a form past either bound is
		// left to the search of the decoded text.
		utf := map[string]bool{}
		for _, b := range profile.RawForms(folded) {
			utf[string(b)] = true
		}
		other, charsetCap := 0, l.CharsetCap(pat)
		for _, r := range raws {
			at, ok := index[string(r.bytes)]
			if !utf[string(r.bytes)] {
				if other+len(r.bytes) > charsetCap || (!ok && total+len(r.bytes) > profile.MaxRawFormBytes) {
					continue
				}
				other += len(r.bytes)
			}
			if !ok {
				total += len(r.bytes)
				at = len(patterns)
				index[string(r.bytes)] = at
				patterns = append(patterns, r.bytes)
				out.targets = append(out.targets, nil)
			}
			out.targets[at] = append(out.targets[at], rawListTarget{pat: pat, short: r.short, g0: r.g0})
			out.anyG0 = out.anyG0 || r.g0
		}
	})
	if out.refused {
		return &rawLists{refused: true}
	}
	if len(patterns) > 0 {
		out.m = textmatch.New(patterns)
	}
	return out
}
