// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestEveryCallWithNoDeadlineIsLong guards the calls whose contract says
// no deadline is applied when the client sends none: each is among the
// long methods, which the server's default deadline does not reach. A
// call left off the list was ended at the default (30 seconds) although
// its contract said otherwise, and logged as failed: a watch of the event
// feed, cut twice a minute, and a switch of a storage, answered with a
// deadline while its drain ran on.
func TestEveryCallWithNoDeadlineIsLong(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "api", "proto", "nopacs", "v1", "*.proto"))
	if err != nil || len(files) == 0 {
		t.Fatalf("the contract's files: %v (%d)", err, len(files))
	}
	service := regexp.MustCompile(`^service (\w+) \{`)
	rpc := regexp.MustCompile(`^rpc (\w+)\(`)
	var want []string
	for _, file := range files {
		f, err := os.Open(file) //nolint:gosec // G304: the repository's own proto files.
		if err != nil {
			t.Fatal(err)
		}
		var svc string
		var comment strings.Builder
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			switch {
			case strings.HasPrefix(line, "//"):
				comment.WriteString(strings.TrimPrefix(line, "//") + " ")
				continue
			case service.MatchString(line):
				svc = service.FindStringSubmatch(line)[1]
			case rpc.MatchString(line) && svc != "":
				// A comment's lines run together, so a phrase broken
				// over two lines is still found.
				text := strings.Join(strings.Fields(strings.ToLower(comment.String())), " ")
				if strings.Contains(text, "no deadline is applied") {
					want = append(want, "/nopacs.v1."+svc+"/"+rpc.FindStringSubmatch(line)[1])
				}
			}
			comment.Reset()
		}
		_ = f.Close()
		if err := sc.Err(); err != nil {
			t.Fatal(err)
		}
	}
	// The calls known to say so: a phrase reworded in the contract must not
	// empty the list unseen.
	for _, known := range []string{"/nopacs.v1.MonitorService/Watch", "/nopacs.v1.ReplicaService/SwitchStorage"} {
		if !slices.Contains(want, known) {
			t.Errorf("the contract no longer says of %s that no deadline is applied; found %v", known, want)
		}
	}
	long := longMethods()
	for _, proc := range want {
		if !slices.Contains(long, proc) {
			t.Errorf("%s: its contract says no deadline is applied, but it is not a long method, so the default deadline ends it", proc)
		}
	}
}
