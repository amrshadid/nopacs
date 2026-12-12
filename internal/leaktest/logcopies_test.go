// SPDX-License-Identifier: Apache-2.0

package leaktest

import (
	"bufio"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// syslogSink is a syslog server over TCP for the test: it reads the
// octet-counted frames the server sends (RFC 6587 3.4.1) and keeps the body
// of each RFC 5424 message, the JSON line, one per line.
type syslogSink struct {
	ln     net.Listener
	bodies syncBuffer
	wg     sync.WaitGroup
	// bad holds what could not be read as a frame, reported by the test.
	bad syncBuffer
}

// startSyslog listens on a free port of the loopback address and reads every
// connection until it closes.
func startSyslog(t *testing.T) *syslogSink {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &syslogSink{ln: ln}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				defer func() { _ = c.Close() }()
				s.read(bufio.NewReader(c))
			}()
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

// read takes frames "LEN SP MSG" until the connection ends; MSG is
// "<PRI>1 TIMESTAMP HOSTNAME APP-NAME PROCID MSGID SD BODY" (RFC 5424 6),
// none of whose header fields holds a space.
func (s *syslogSink) read(r *bufio.Reader) {
	for {
		head, err := r.ReadString(' ')
		if err != nil {
			if head != "" {
				_, _ = s.bad.Write([]byte("a frame cut short: " + head + "\n"))
			}
			return
		}
		n, err := strconv.Atoi(strings.TrimSuffix(head, " "))
		if err != nil || n <= 0 {
			_, _ = s.bad.Write([]byte("a frame length " + strconv.Quote(head) + "\n"))
			return
		}
		msg := make([]byte, n)
		if _, err := io.ReadFull(r, msg); err != nil {
			_, _ = s.bad.Write([]byte("a frame of " + head + "bytes cut short\n"))
			return
		}
		parts := strings.SplitN(string(msg), " ", 8)
		if len(parts) != 8 || !strings.HasPrefix(parts[0], "<") || !strings.HasSuffix(parts[0], ">1") {
			_, _ = s.bad.Write([]byte("not an RFC 5424 message: " + string(msg) + "\n"))
			continue
		}
		_, _ = s.bodies.Write([]byte(strings.TrimSuffix(parts[7], "\n") + "\n"))
	}
}

// close stops listening and waits for every connection to be read whole:
// the server has stopped, so its connections are closed.
func (s *syslogSink) close() {
	_ = s.ln.Close()
	s.wg.Wait()
}

// jsonLines returns the lines of text that are JSON objects, the log's
// lines, leaving out anything else a process printed.
func jsonLines(text string) []string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(l, "{") {
			out = append(out, l)
		}
	}
	return out
}

// checkLogCopies guards the log's other destinations: the file the server
// rotates and the syslog server hold exactly the lines standard error
// holds, no more and no fewer, so the search of standard error for every
// seeded identifier covers them too. A copy that held a line standard
// error does not, or that lost one, fails here.
func checkLogCopies(t *testing.T, s *site) {
	t.Helper()
	s.syslog.close()
	if bad := s.syslog.bad.String(); bad != "" {
		t.Errorf("the syslog destination sent what is not an octet-counted RFC 5424 message:\n%s", bad)
	}
	var file strings.Builder
	names, err := filepath.Glob(filepath.Join(s.dataDir, "logs", "nopacs-server.log*"))
	if err != nil {
		t.Fatal(err)
	}
	// The oldest rotated file first: .N down to .1, then the current one.
	slices.SortFunc(names, func(a, b string) int { return rotation(b) - rotation(a) })
	for _, n := range names {
		b, err := os.ReadFile(n) // #nosec G304 -- the test's own data directory.
		if err != nil {
			t.Fatal(err)
		}
		file.Write(b)
	}
	want := jsonLines(s.log.String())
	if len(want) == 0 {
		t.Fatal("standard error holds no log line")
	}
	for name, got := range map[string][]string{"the log file": jsonLines(file.String()), "the syslog destination": jsonLines(s.syslog.bodies.String())} {
		if missing, extra := lineDifference(want, got); len(missing) > 0 || len(extra) > 0 {
			t.Errorf("%s holds %d lines, standard error %d; %d missing (first %q), %d not on standard error (first %q)",
				name, len(got), len(want), len(missing), first(missing), len(extra), first(extra))
		}
	}
}

// rotation is the number a rotated log file ends in, 0 for the current one.
func rotation(name string) int {
	i := strings.LastIndex(name, ".")
	n, err := strconv.Atoi(name[i+1:])
	if err != nil {
		return 0
	}
	return n
}

// lineDifference returns the lines of want that got lacks and the lines of
// got that want lacks, each line counted as often as it appears.
func lineDifference(want, got []string) (missing, extra []string) {
	count := map[string]int{}
	for _, l := range want {
		count[l]++
	}
	for _, l := range got {
		count[l]--
	}
	for l, n := range count {
		for ; n > 0; n-- {
			missing = append(missing, l)
		}
		for ; n < 0; n++ {
			extra = append(extra, l)
		}
	}
	slices.Sort(missing)
	slices.Sort(extra)
	return missing, extra
}

// first returns the first of lines, cut for a message, or "".
func first(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	if len(lines[0]) > 200 {
		return lines[0][:200]
	}
	return lines[0]
}
