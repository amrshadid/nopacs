// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"strings"

	"github.com/amrshadid/nopacs/internal/tui"
)

// placeholders turns the registry's templates into the capitals a reader types
// over: the registry writes "{tenant}", the page writes TENANT.
var placeholders = strings.NewReplacer("{tenant}", "TENANT", "{name}", "NAME", "{other}", "OTHER")

// screenSection is the heading a place stands under: the installation's places
// together, the tenant's own screen, and the rest of a tenant's places under
// the group their top screen has on the tenant's menu.
func screenSection(p tui.Place, byID map[string]tui.Place) string {
	if p.ID == "tenant" {
		return "Tenant"
	}
	for cur, seen := p, 0; cur.Parent != "" && seen < 16; seen++ {
		if cur.Parent == "tenant" {
			if cur.Group != "" {
				return cur.Group
			}
			return "Tenant"
		}
		next, ok := byID[cur.Parent]
		if !ok {
			break
		}
		cur = next
	}
	return "Installation"
}

// screenKeys lists the keys a place's screen offers: the letter of each
// screen it opens.
func screenKeys(p tui.Place, ps []tui.Place) string {
	var keys []string
	for _, c := range ps {
		if c.Parent == p.ID && c.Key != "" {
			keys = append(keys, fmt.Sprintf("`%s` %s", c.Key, strings.ToLower(c.Words)))
		}
	}
	if len(keys) == 0 {
		return "none of its own"
	}
	return strings.Join(keys, ", ")
}

// screenActions lists what the place's own screen offers on a row or on the
// whole list: a letter, where the action has one every screen shares, then its
// words. Actions without a letter are reached by tab on a list and by enter on
// a detail screen.
func screenActions(p tui.Place) string {
	if len(p.Actions) == 0 {
		return "none"
	}
	return strings.Join(p.Actions, "; ")
}

// renderScreens lists every place of the interactive program, grouped as the
// program's menus group them, from the registry the program itself runs on.
func renderScreens(string) (string, error) {
	ps := tui.Places()
	byID := make(map[string]tui.Place, len(ps))
	for _, p := range ps {
		byID[p.ID] = p
	}
	var order []string
	groups := map[string][]tui.Place{}
	for _, p := range ps {
		s := screenSection(p, byID)
		if _, ok := groups[s]; !ok {
			order = append(order, s)
		}
		groups[s] = append(groups[s], p)
	}
	var b strings.Builder
	b.WriteString("`nopacs`, typed alone in a terminal, opens the interactive program: a set of screens, each one a place. A place\n" +
		"that does something has a command of the command line that does the same, so nothing a screen does is out of\n" +
		"reach of a script, and every place says what it is for under its title. This page lists them all, read from the same table the program is built on.\n\n" +
		"Arrow keys move, Enter opens the line under the cursor, Esc goes back and `?` opens the help of the screen you\n" +
		"are on; those work everywhere and are not repeated in the table. The table lists what is particular to a place.\n\n" +
		"Each table has these columns:\n\n" +
		"- **Place** is the screen's title and, in code, its path: the name the bar (`/`) matches and tests use. TENANT and NAME stand for the tenant and the thing the screen is opened on.\n" +
		"- **Purpose** is what the screen is for. The program draws it under the title; a form draws its own introduction instead, which says the same in more words.\n" +
		"- **Who may open it** is who the program offers the screen to. It only keeps the program from offering what would be refused: the server checks every call whatever the screen is.\n" +
		"- **Keys** are the letters on this screen that open another place.\n" +
		"- **Actions** are what the screen's own list or detail view offers: a letter where the action has one that means the same on every screen (a add, e change, d remove, t test, u undo, space mark), then its words. The others are chosen from the menu that tab opens on a list, or with enter on a detail view.\n" +
		"- **API methods** are every method of the nopacs API the screen calls, as `Service.Method`; see the [API reference](api.md).\n" +
		"- **Command** is the command of the command line that does the same; see the [command reference](commands.md).\n" +
		"- **Undo** says how a change made here is taken back, or that it cannot be. A screen that only reads says so.\n\n" +
		"On a terminal too narrow for a list's columns the program leaves out the last columns, whole, rather than cutting every cell; what a left-out column holds is read in the pane under the list.\n")
	for _, s := range order {
		fmt.Fprintf(&b, "\n## %s\n\n| Place | Purpose | Who may open it | Keys | Actions | API methods | Command | Undo |\n|---|---|---|---|---|---|---|---|\n", s)
		for _, p := range groups[s] {
			methods := "none"
			if len(p.Methods) > 0 {
				quoted := make([]string, len(p.Methods))
				for i, m := range p.Methods {
					quoted[i] = "`" + m + "`"
				}
				methods = strings.Join(quoted, ", ")
			}
			command := "none"
			if p.Command != "" {
				command = "`" + placeholders.Replace(p.Command) + "`"
			}
			undo := "nothing to undo: it only reads"
			if p.Undo != "" {
				undo = placeholders.Replace(p.Undo)
			}
			purpose := placeholders.Replace(p.Purpose)
			if purpose == "" {
				purpose = "a form: it explains itself in its introduction"
			}
			fmt.Fprintf(&b, "| %s (`%s`) | %s | %s | %s | %s | %s | %s | %s |\n",
				cell(placeholders.Replace(p.Title)), p.ID, cell(purpose), cell(p.Audience()),
				cell(screenKeys(p, ps)), cell(screenActions(p)), cell(methods), cell(command), cell(undo))
		}
	}
	return b.String(), nil
}
