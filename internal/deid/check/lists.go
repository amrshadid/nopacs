// SPDX-License-Identifier: Apache-2.0

package check

import (
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// The terms of a profile's text lists are searched for in every file
// whatever it holds (engine.NeedleList): in the decoded text of every
// element, by the lists' own automaton of folded terms, as the needles'
// forms are; and in the raw bytes, by an automaton of their byte forms in
// UTF-8 and in the character set the file was received in. The text's
// automaton is built once per version (profile.TextLists, shared through
// the profile's cache of compiled lists), the raw one once per version and
// character set (rawListsFor); a file pays for the passes over its text,
// and its reservation counts the automata it searches with (listsBytes).
// A term stands as profile.TermStands says, the rule clean cuts by, so
// the check finds again what clean leaves and no more. A finding is
// KindListTerm at its path, never the term.
//
// A list's terms are words of text. A standard element the data dictionary
// gives binary VRs only (an ICC profile, a LUT, image, overlay and
// waveform data) is not searched for them, in its loose readings or its
// raw bytes, whatever VR it was sent with, since 10,000 names of four
// letters each occur by chance in a few hundred kilobytes of random bytes
// (listsSkipped). An Encapsulated Document (0042,0011) is read by its MIME
// Type (0042,0012): a document of text (a CDA's XML, plain text, JSON) is
// searched as text; any other (a PDF, whose text is compressed), sent as OB
// or as UN, or one labeled text whose bytes are not (textUnsearchable),
// cannot be searched, and a file that keeps one under a profile with lists
// is held as KindListUnsearchable (listsUnsearchable). Everything else is
// searched: a standard text element sent as OB (the dictionary says it is
// text), UN, any private value, and a tag the dictionary does not know.

// listsText searches the folded text hay of the value at path for the
// lists' terms.
func (s *searcher) listsText(path string, hay []byte) error {
	if s.listsOff {
		return nil
	}
	for _, l := range s.set.lists {
		m := l.Matcher()
		at, err := m.Scan(s.ctx, hay, &s.budget, func(pat, end int) {
			if start := end - m.Len(pat); l.Stands(hay, pat, start, end) {
				s.foundListTerm(path, false)
			}
		})
		if err != nil {
			return s.refused(s.read+at, err)
		}
	}
	return nil
}

// listsStream searches the value at [off, end) of the file, read as a
// stream as stream reads it, for the lists' terms, one list at a time.
func (s *searcher) listsStream(path string, off, end int64) error {
	if s.listsOff {
		return nil
	}
	for _, l := range s.set.lists {
		text := newFoldReader(profile.NFCReader(sectionOf(s.p.src, off, end)))
		var at int64
		var err error
		s.buf, at, err = scanStream(s.ctx, l.Matcher(), text, s.window(end-off), s.buf, &s.budget, nil, func(win []byte, pat, start, end int, _ int64) {
			if l.Stands(win, pat, start, end) {
				s.foundListTerm(path, false)
			}
		})
		if err != nil {
			return s.refused(s.read+int(at), err)
		}
	}
	return nil
}

// foundListTerm records a term of a list found at path.
func (s *searcher) foundListTerm(path string, raw bool) {
	s.listFound = true
	s.fs.add(Finding{Path: path, Kind: KindListTerm, Raw: raw})
}

// prepareLists builds, or takes from the lists' cache, the raw automata of
// the file's lists in its received character set, before the check takes
// its memory, so the reservation counts them; it refuses a set whose forms
// pass their bound.
func (s *searcher) prepareLists() error {
	s.listRaws = s.listRaws[:0]
	for _, l := range s.set.lists {
		rl := rawListsFor(l, s.source)
		if rl.refused {
			return &Refusal{Cause: CauseTooManyNeedles}
		}
		s.listRaws = append(s.listRaws, rl)
	}
	return nil
}

// automatonNodeBytes is what a node of an automaton holds: 19 bytes
// (textmatch.Matcher), and the room its slices were made with.
const automatonNodeBytes = 24

// listsBytes is the memory of the automata the file's lists are searched
// with: the text's and the raw bytes' in its character set.
func (s *searcher) listsBytes() int64 {
	var n int64
	for i, l := range s.set.lists {
		if m := l.Matcher(); m != nil {
			n += int64(m.Nodes())
		}
		if i < len(s.listRaws) && s.listRaws[i].m != nil {
			n += int64(s.listRaws[i].m.Nodes())
		}
	}
	return n * automatonNodeBytes
}

// rawListsSearch searches the raw bytes outside the image data and the
// standard binary values for the byte forms of the lists' terms, unless a
// term was already found in the text, which holds the file whatever else
// is found.
func (s *searcher) rawListsSearch() error {
	if s.listFound {
		return nil
	}
	for i, l := range s.set.lists {
		rl := s.listRaws[i]
		if rl.m == nil {
			continue
		}
		for _, seg := range s.p.segs {
			var sh *shifter
			if rl.anyG0 {
				sh = newShifter()
			}
			prepare := func(win []byte, fresh, from, to int, base int64) {
				upperASCII(win[fresh:])
				if sh != nil {
					sh.feed(win[from:to], seg[0]+base+int64(from))
				}
			}
			found := func(win []byte, pat, start, end int, base int64) {
				off := seg[0] + base + int64(start)
				if s.p.inListsSkipped(off) {
					return
				}
				for _, t := range rl.targets[pat] {
					if (t.g0 && !sh.in(off, seg[0]+base+int64(end))) || !l.Stands(win, t.pat, start, end) || s.composesAfter(win, start, end) {
						continue
					}
					s.fs.add(Finding{Path: s.p.locate(off), Kind: KindListTerm, Raw: true})
					s.listFound = true
					return
				}
			}
			var err error
			s.buf, _, err = scanStream(s.ctx, rl.m, sectionOf(s.p.src, seg[0], seg[1]), s.window(seg[1]-seg[0]), s.buf, &s.budget, prepare, found)
			if err != nil {
				return budgetRefusal(err)
			}
		}
	}
	return nil
}
