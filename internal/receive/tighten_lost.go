// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"maps"
	"slices"
	"strings"

	"github.com/amrshadid/go-dicom/dataset"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// What the older version would still take out of its archived file and the
// newer one leaves. A newer version may drop a rule: over files the older
// one had cleared that loosens nothing, but where an earlier build of the
// older version let a value through, the new revision, or the file counted
// unchanged, would name the newer version and hold the value, and no later
// run of either would look for it. Such a file is held until the older
// version itself has been run over it.

// covered are the paths whose archived value the newer version's run takes
// out at least as far as the older version's.
type covered struct {
	older, newer []*v1.ExpandedRule
	// deciders are the older version's deciding rules, by path.
	deciders map[string]int
	// made are the newer run's entries that changed their element, by path.
	made map[string]engine.Entry
	// gone are the items the newer run removed; after the data set it left.
	gone  []string
	after *dataset.Dataset
}

// coveredBy reads the newer version's run, whose data set is after, for
// paths of the older version's run r.
func coveredBy(o TightenOptions, r, newer *engine.Record, after *dataset.Dataset) covered {
	c := covered{older: o.OlderRules, newer: o.Rules, deciders: make(map[string]int, len(r.Entries)), made: map[string]engine.Entry{},
		gone: removedItems(newer), after: after}
	for _, e := range r.Entries {
		c.deciders[e.Path] = e.Rule
	}
	for _, e := range newer.Entries {
		if e.Changed {
			c.made[e.Path] = e
		}
	}
	return c
}

// has reports whether the newer run took out what the archived file holds at
// path: the element, or an item around it, is gone; or its value was
// replaced; or it was cut by an action that lets through no more than the
// older version's there. A clean in the place of a removal, or of a redact
// by another pattern, may leave what the older version takes out.
func (c covered) has(path string) bool {
	if slices.ContainsFunc(c.gone, func(g string) bool { return strings.HasPrefix(path, g+"/") }) {
		return true
	}
	e, changed := c.made[path]
	if !changed {
		if removedItem(path) {
			return false
		}
		parent, at, ok := locate(c.after, compacted(path, c.gone))
		if ok {
			_, ok = parent.Get(at)
		}
		return !ok
	}
	if !cutsAgain[e.Action] || topPixelData(e) {
		return true
	}
	was := c.deciders[path]
	if was < 0 || was >= len(c.older) || e.Rule < 0 || e.Rule >= len(c.newer) {
		return was < 0 && e.Rule < 0
	}
	return profile.ActionSupersedes(c.newer[e.Rule].GetRule().GetAction(), c.older[was].GetRule().GetAction())
}

// firstMissed returns the first of the paths, in order, that the newer run
// does not cover, and false when it covers them all.
func (c covered) firstMissed(paths map[string]bool) (string, bool) {
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		if paths[path] && !c.has(path) {
			return path, true
		}
	}
	return "", false
}

// cleanedPaths are the paths the run r changed by clean, the image's own
// pixels left out.
func cleanedPaths(r *engine.Record) map[string]bool {
	out := map[string]bool{}
	for _, e := range r.Entries {
		if e.Changed && e.Action == "clean" && !topPixelData(e) {
			out[e.Path] = true
		}
	}
	return out
}
