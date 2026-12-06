// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/brand"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestHomeBannerAndCard guards the title block of the home screen: the big
// letters of the name above the card when the height allows, the card always
// under them and never beside them (framed when the height allows, plain when the menu needs the room), none below 60 columns, the card titled with the name as it is
// written and carrying the server, version, who is signed in and their access.
func TestHomeBannerAndCard(t *testing.T) {
	for _, s := range []struct {
		w, h   int
		banner bool
	}{{80, 40, true}, {120, 46, true}, {80, 30, false}, {59, 25, false}} {
		r := newRig(t, s.w, s.h, addLab)
		if s.h >= 30 {
			r.expect("┌─ NoPACs · medical imaging archive", "│ Server", "│ Version", "│ Signed in", "└─")
		} else {
			// On a low terminal the menu leaves no room for the frame as well as the
			// summary: the facts stand without the box.
			r.expect("Server", "Version", "Signed in", "Access")
			r.refuse("┌─", "└─")
		}
		has := strings.Contains(r.screen(), "███╗   ██╗")
		for _, l := range r.lines() {
			if strings.Contains(l, "██") && strings.Contains(l, "│") {
				t.Errorf("%dx%d: the card stands beside the banner:\n%s", s.w, s.h, r.screen())
				break
			}
		}
		if has != s.banner {
			t.Errorf("%dx%d: banner drawn %v, want %v:\n%s", s.w, s.h, has, s.banner, r.screen())
		}
		r.expect("1  Tenants", "6  Contexts", "lab1")
	}
}

// TestBannerIsTheLetters guards the banner's lines: the name in the block
// letters at a usable width, plain characters with color off, bold with it
// on, and nothing below the minimum width, so the caller shows the plain word.
func TestBannerIsTheLetters(t *testing.T) {
	plain := bannerLines(&ctx{w: 100})
	if len(plain) != brand.Rows || !strings.Contains(plain[0], "███╗   ██╗") {
		t.Fatalf("the banner is not the block letters: %q", plain)
	}
	for _, l := range plain {
		if strings.Contains(l, "\x1b") {
			t.Errorf("a plain banner has an escape sequence: %q", l)
		}
	}
	colored := bannerLines(&ctx{w: 100, st: styler{on: true}})
	if !strings.Contains(strings.Join(colored, "\n"), "\x1b[") {
		t.Errorf("with emphasis on, the letters are not bold")
	}
	if got := bannerLines(&ctx{w: bannerMinWidth - 1}); got != nil {
		t.Errorf("a narrow terminal drew a banner: %q", got)
	}
}

// TestStateDotsAlwaysHaveTheirWord guards the dots: the same mapping on every
// list, the word always after the dot, hollow for off and unknown, and with color
// on the word is still in the text.
func TestStateDotsAlwaysHaveTheirWord(t *testing.T) {
	for text, glyph := range map[string]string{
		"up": dotOn, "ready": dotOn, "starting": dotOn, "down (disabled)": dotOn, "failed": dotOn,
		"disabled": dotOff, "paused": dotOff, "mystery": dotOff,
	} {
		got := withDot(text)
		if got != glyph+" "+text {
			t.Errorf("withDot(%q) = %q, want the %s dot", text, got, glyph)
		}
	}
	if got := withDot(withDot("up")); got != dotOn+" up" {
		t.Errorf("a dot was added twice: %q", got)
	}
	on := styler{on: true}
	for _, text := range []string{"● up", "● starting", "● down (x)", "○ paused"} {
		if got := on.state(text); !strings.Contains(got, strings.TrimLeft(text, "●○ ")[:2]) {
			t.Errorf("the word is missing from %q", got)
		}
	}
	if got := (styler{}).state("● up"); got != "● up" {
		t.Errorf("without color the text changed: %q", got)
	}
	r := newRig(t, 100, 30, addLab)
	r.key("1")
	r.expect("● ready")
}

// TestTablesFillTheHeightAndShowTheirPosition guards the table's shape on every
// list: the rows run down to the footer, which says which row the cursor is on
// and of how many, the paging keys move by a page and to the ends, and the same
// keys scroll a detail screen.
func TestTablesFillTheHeightAndShowTheirPosition(t *testing.T) {
	forSizes2(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) { addTenants(f, 60) })
		r.key("1")
		r.expect("row 1 of 60")
		rows := 0
		for _, l := range r.lines() {
			if strings.Contains(l, "t0") && !strings.Contains(l, "row ") {
				rows++
			}
		}
		// The body is the height less the header, title, footer and command
		// lines, less the lines under the title that say what the list is for
		// and the card of the selected row.
		if rows < h-4-1-1-4-maxPurposeRows {
			t.Errorf("only %d rows are drawn on %d lines", rows, h)
		}
		r.key("pgdown")
		if strings.Contains(r.screen(), "row 1 of") {
			t.Errorf("pgdown did not move")
		}
		r.key("end")
		r.expect("row 60 of 60", "t059")
		r.key("home")
		r.expect("row 1 of 60")
		r.key("enter", "end")
		r.refuse("row 60 of 60")
	})
}
