// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"regexp"
	"testing"

	"github.com/amrshadid/nopacs/internal/access"
)

// TestNoTenantSentenceIsTheServers guards that the line which names a missing
// tenant matches the sentence the server really answers
// (access.MessageNoTenant): the command line once looked for another word
// ("that" for "this"), so a person who mistyped a tenant was never shown the
// name they typed.
func TestNoTenantSentenceIsTheServers(t *testing.T) {
	if !noTenantRE.MatchString(access.MessageNoTenant) {
		t.Errorf("the pattern for a missing tenant does not match the server's own sentence %q", access.MessageNoTenant)
	}
}

// TestNotFoundSentencesAreTheServers guards that every sentence the server
// answers for a missing key, labeled thing or profile version is one the
// command line words with the value typed: it once knew "that" where the
// server says "this", and not "label", "labels" or "profile version".
func TestNotFoundSentencesAreTheServers(t *testing.T) {
	for re, sentences := range map[*regexp.Regexp][]string{
		noTargetRE: {"target_tenant: " + access.MessageNoTenant},
		noKeyRE:    {"no key has this id", "no key has that id"},
		noThingRE:  {"the tenant has no patient with this label", "the tenant has no study with these labels", "the tenant has no series with these labels", "the tenant has no storage with this name", "the tenant has no job with this id"},
		noRefRE:    {"the tenant has no such profile version", "the tenant has no such patient"},
	} {
		for _, s := range sentences {
			if !re.MatchString(s) {
				t.Errorf("%v does not match the server's sentence %q", re, s)
			}
		}
	}
}

// TestUnknownBaseNamesTheCommandThatListsThem guards the words of a refusal
// of an unknown base: the command that lists the bases, and the position of
// the --base typed, counted from one.
func TestUnknownBaseNamesTheCommandThatListsThem(t *testing.T) {
	got := rewordRefusal(`profile create: bases[1]: "annex-e/nothing:2026d" is not a base this server ships; ListProfileBases names them`)
	if got != `profile create: --base #1: "annex-e/nothing:2026d" is not a base this server ships; nopacs profile bases lists them` {
		t.Errorf("an unknown base: %q", got)
	}
}
