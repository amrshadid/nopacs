// SPDX-License-Identifier: Apache-2.0

package profile_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// manyPatterns returns a document of the most rules, each with the most
// conditions, every condition the pattern of(rule, condition).
func manyPatterns(of func(r, c int) string) *v1.ProfileDocument {
	doc := &v1.ProfileDocument{}
	for r := range profile.MaxRules {
		rule := rl("", kw("PatientName"), remove())
		for c := range profile.MaxConditions {
			rule.When = append(rule.When, pattern(modality, of(r, c)))
		}
		doc.Rules = append(doc.Rules, rule)
	}
	return doc
}

// bestOf runs f n times and returns the shortest time one run took.
func bestOf(n int, f func()) time.Duration {
	best := time.Duration(1<<63 - 1)
	for range n {
		start := time.Now()
		f()
		best = min(best, time.Since(start))
	}
	return best
}

// TestPatternSizeIsBounded guards that a regular expression is bounded by
// what it compiles to, not by its text: a short pattern with a large
// repetition or a large character class repeated is refused before the
// regexp package compiles it, so one check cannot cost minutes and
// gigabytes.
func TestPatternSizeIsBounded(t *testing.T) {
	cat := testCatalog(t)
	for _, c := range []struct {
		pattern string
		ok      bool
	}{
		{`CT|MR`, true},
		{`[A-Z]{1,100}`, true},
		{`\pL+`, true},
		{`\pL{999}`, false},
		{`x{101}`, false},
		{`(?:a{10}){10}`, true},
		{`\pL{20}`, false},
		{`[\pL\pN]{14}`, false},
	} {
		doc := &v1.ProfileDocument{Rules: []*v1.ProfileRule{rl("", kw("PatientName"), remove(), pattern(modality, c.pattern))}}
		_, problems := profile.Expand(doc, cat)
		if c.ok != (len(problems) == 0) {
			t.Errorf("%s: problems %v, want ok %v", c.pattern, problems, c.ok)
		}
		if !c.ok && (len(problems) != 1 || problems[0].Code != profile.CodeBadPattern || problems[0].Field != "when[1].pattern") {
			t.Errorf("%s: problems %v", c.pattern, problems)
		}
	}
}

// TestPatternBudgetBoundsADocument guards that the patterns of a whole
// document are bounded together, counted for each condition, so the most
// rules with the most conditions, each pattern within its own bound, are
// refused in well under a second with one problem, never compiled whole.
func TestPatternBudgetBoundsADocument(t *testing.T) {
	cat := testCatalog(t)
	// The bound is relative to this machine's speed now: a document of the
	// same size whose patterns are small costs the same walk through the
	// rules and conditions, so the budget scales with load instead of
	// being a number of seconds a loaded machine can pass. Compiling every
	// pattern whole costs far more than this, so the budget still fails
	// the check it exists for. The fastest of a few runs on
	// each side is taken, as a pause hits one run, not all.
	small := manyPatterns(func(int, int) string { return `CT|MR` })
	calibration := bestOf(3, func() { _, _ = profile.Expand(small, cat) })
	budget := max(15*calibration, 100*time.Millisecond)
	for _, c := range []struct {
		name string
		of   func(r, c int) string
	}{
		{"one large pattern repeated", func(int, int) string { return `\pL{7}` }},
		{"distinct patterns", func(r, c int) string { return fmt.Sprintf(`[A-Z]{50}%d`, r*profile.MaxConditions+c) }},
		{"patterns past their own bound", func(int, int) string { return `\pL{999}` }},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc := manyPatterns(c.of)
			var problems []profile.Problem
			took := bestOf(3, func() { _, problems = profile.Expand(doc, cat) })
			if took > budget {
				t.Errorf("the check took %v, more than %v (15 times the %v of a document of small patterns)", took, budget, calibration)
			}
			tooLarge := 0
			for _, p := range problems {
				if p.Code == profile.CodeTooLarge {
					tooLarge++
				}
			}
			if len(problems) == 0 {
				t.Fatal("the document was accepted")
			}
			if problems[0].Code == profile.CodeTooLarge && tooLarge != 1 {
				t.Errorf("the budget's problem is given %d times", tooLarge)
			}
			// The budget stops the check at the condition that passes it,
			// not after every pattern was compiled.
			if p := problems[0]; p.Rule == 0 || !strings.HasSuffix(p.Field, ".pattern") {
				t.Errorf("the first problem is not at a condition: %v", p)
			}
		})
	}
	// Within the budget, a document of many small patterns is valid.
	if _, problems := profile.Expand(small, cat); len(problems) > 0 {
		t.Errorf("small patterns: %v", problems[0])
	}
}

// TestNoPatternIsCompiledPastTheBudget guards that once the patterns of a
// check pass its budget, no further pattern is compiled: the last
// condition's pattern is not RE2, and it is not reported, as it would be
// were it compiled after the budget's problem.
func TestNoPatternIsCompiledPastTheBudget(t *testing.T) {
	last := profile.MaxRules*profile.MaxConditions - 1
	doc := manyPatterns(func(r, c int) string {
		if r*profile.MaxConditions+c == last {
			return `(`
		}
		return fmt.Sprintf(`[A-Z]{50}%d`, r*profile.MaxConditions+c)
	})
	_, problems := profile.Expand(doc, testCatalog(t))
	tooLarge := 0
	for _, p := range problems {
		switch p.Code {
		case profile.CodeTooLarge:
			tooLarge++
		case profile.CodeBadPattern:
			t.Errorf("a pattern past the budget was compiled: %v", p)
		}
	}
	if tooLarge != 1 {
		t.Errorf("the budget's problem is given %d times, want once", tooLarge)
	}
}

// TestPatternMatchesTheWholeValue guards that a valid pattern compiled
// once still matches only the whole value.
func TestPatternMatchesTheWholeValue(t *testing.T) {
	p := mustCompile(t, &v1.ProfileDocument{Rules: []*v1.ProfileRule{
		rl("a", kw("PatientName"), remove(), pattern(modality, `C|CT`)),
		rl("b", kw("PatientID"), remove(), pattern(modality, `C|CT`)),
	}}, testCatalog(t))
	for v, want := range map[string]string{"CT": "remove", "C": "remove", "CTX": "keep", "XCT": "keep", strings.Repeat("C", 2): "keep"} {
		if got := actionName(p.Decide(profile.Location{Tag: patientName, VR: "PN"}, facts{modality: v}).Action); got != want {
			t.Errorf("%q: %s, want %s", v, got, want)
		}
	}
}
