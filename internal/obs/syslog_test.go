// SPDX-License-Identifier: Apache-2.0

package obs

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"
)

// syslogMessage is one message read back from a test listener.
type syslogMessage struct {
	pri, version    int
	timestamp       time.Time
	hostname, app   string
	procID          string
	msgID, sd, body string
}

// syslogRE is RFC 5424 6 with no structured data: HEADER SP SD SP MSG.
var syslogRE = regexp.MustCompile(`^<(\d{1,3})>(\d) (\S+) (\S+) (\S+) (\S+) (\S+) (\S+) (.*)$`)

// parseSyslog parses a message per RFC 5424 6.
func parseSyslog(t *testing.T, raw string) syslogMessage {
	t.Helper()
	m := syslogRE.FindStringSubmatch(raw)
	if m == nil {
		t.Fatalf("not an RFC 5424 message: %q", raw)
	}
	var out syslogMessage
	out.pri, _ = strconv.Atoi(m[1])
	out.version, _ = strconv.Atoi(m[2])
	ts, err := time.Parse(time.RFC3339Nano, m[3])
	if err != nil {
		t.Fatalf("timestamp %q: %v", m[3], err)
	}
	out.timestamp = ts
	out.hostname, out.app, out.procID, out.msgID, out.sd, out.body = m[4], m[5], m[6], m[7], m[8], m[9]
	return out
}

// readFramed reads one octet-counted message (RFC 5425 4.3, RFC 6587
// 3.4.1): the length in decimal, a space and that many octets.
func readFramed(t *testing.T, r *bufio.Reader) string {
	t.Helper()
	head, err := r.ReadString(' ')
	if err != nil {
		t.Errorf("read the frame length: %v", err)
		return ""
	}
	n, err := strconv.Atoi(strings.TrimSuffix(head, " "))
	if err != nil {
		t.Errorf("frame length %q: %v", head, err)
		return ""
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		t.Errorf("read %d octets: %v", n, err)
		return ""
	}
	return string(buf)
}

// selfSigned makes a certificate for 127.0.0.1 and the pool that trusts it.
func selfSigned(t *testing.T) (tls.Certificate, *x509.CertPool, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "syslog test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, IsCA: true, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	pemFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(pemFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool, pemFile
}

// logThrough sends the lines through a syslog sink to its listener and
// returns the messages the listener read.
func logThrough(t *testing.T, cfg SyslogConfig, read func() []string) []syslogMessage {
	t.Helper()
	s := newSyslogSink(cfg)
	q := newQueue("syslog", s, 16, QueueBytes, testNotice)
	log := slog.New(newQueuedHandler(LogOptions{Format: JSON, Level: slog.LevelDebug}, q))
	log.Debug("a: debug", "n", 1)
	log.Info("a: info", "n", 2)
	log.Warn("a: warn", "n", 3)
	log.Error("a: error", "n", 4)
	if unwritten, err := q.close(2 * time.Second); err != nil || unwritten != 0 {
		t.Fatalf("close = %d, %v", unwritten, err)
	}
	var out []syslogMessage
	for _, raw := range read() {
		out = append(out, parseSyslog(t, raw))
	}
	return out
}

// checkMessages verifies what a listener received: the header per RFC 5424
// (version 1, a facility local0 PRI from the level, the app name, the process
// id, no message id or structured data) and the JSON line as the body.
func checkMessages(t *testing.T, got []syslogMessage, facility int) {
	t.Helper()
	if len(got) != 4 {
		t.Fatalf("%d messages, want 4", len(got))
	}
	wantMsg := []string{"a: debug", "a: info", "a: warn", "a: error"}
	wantSev := []int{7, 6, 4, 3}
	for i, m := range got {
		if m.version != 1 || m.app != SyslogAppName || m.msgID != "-" || m.sd != "-" {
			t.Errorf("message %d header = %+v", i, m)
		}
		if m.pri != facility*8+wantSev[i] {
			t.Errorf("message %d PRI = %d, want %d", i, m.pri, facility*8+wantSev[i])
		}
		if m.procID != strconv.Itoa(os.Getpid()) {
			t.Errorf("message %d PROCID = %q", i, m.procID)
		}
		if d := time.Since(m.timestamp); d < -time.Minute || d > time.Minute {
			t.Errorf("message %d timestamp %v is not now", i, m.timestamp)
		}
		var body struct {
			Msg string `json:"msg"`
			N   int    `json:"n"`
		}
		if err := json.Unmarshal([]byte(m.body), &body); err != nil {
			t.Fatalf("message %d body %q: %v", i, m.body, err)
		}
		if body.Msg != wantMsg[i] || body.N != i+1 {
			t.Errorf("message %d body = %+v", i, body)
		}
	}
}

// TestSyslogOverTLSFramesAndParses guards the default transport: each line
// is an RFC 5424 message, octet-counted (RFC 5425 4.3), over TLS checked
// against the given authority.
func TestSyslogOverTLSFramesAndParses(t *testing.T) {
	cert, pool, _ := selfSigned(t)
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var msgs []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		for range 4 {
			msgs = append(msgs, readFramed(t, r))
		}
	}()
	got := logThrough(t, SyslogConfig{Address: ln.Addr().String(), Transport: SyslogTLS, RootCAs: pool, Facility: 16}, func() []string {
		<-done
		return msgs
	})
	checkMessages(t, got, 16)
}

// TestSyslogRefusesAnUntrustedCertificate guards the check of the server's
// certificate: with no matching authority nothing is sent and the line is
// counted dropped.
func TestSyslogRefusesAnUntrustedCertificate(t *testing.T) {
	cert, _, _ := selfSigned(t)
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.(*tls.Conn).Handshake()
			_ = c.Close()
		}
	}()
	s := newSyslogSink(SyslogConfig{Address: ln.Addr().String(), Transport: SyslogTLS})
	err = s.write(item{level: slog.LevelInfo, time: time.Now(), line: []byte("{}\n")})
	if err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Errorf("error = %v, want a certificate refusal", err)
	}
}

// TestSyslogOverTCPFramesAndParses guards plain TCP: the same octet-counted
// frames (RFC 6587 3.4.1).
func TestSyslogOverTCPFramesAndParses(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var msgs []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		for range 4 {
			msgs = append(msgs, readFramed(t, r))
		}
	}()
	got := logThrough(t, SyslogConfig{Address: ln.Addr().String(), Transport: SyslogTCP, Facility: 23}, func() []string {
		<-done
		return msgs
	})
	checkMessages(t, got, 23)
}

// TestSyslogOverUDPSendsOneMessagePerDatagram guards UDP: no length prefix,
// one message to a datagram (RFC 5426 3.1).
func TestSyslogOverUDPSendsOneMessagePerDatagram(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	got := logThrough(t, SyslogConfig{Address: pc.LocalAddr().String(), Transport: SyslogUDP, Facility: 16}, func() []string {
		var msgs []string
		buf := make([]byte, 65536)
		_ = pc.SetReadDeadline(time.Now().Add(5 * time.Second))
		for range 4 {
			n, _, err := pc.ReadFrom(buf)
			if err != nil {
				t.Fatalf("read a datagram: %v", err)
			}
			msgs = append(msgs, string(buf[:n]))
		}
		return msgs
	})
	checkMessages(t, got, 16)
}

// TestSyslogKeepsALineFeedInsideOneFrame guards the reason for octet
// counting: a message that holds a line feed arrives whole.
func TestSyslogKeepsALineFeedInsideOneFrame(t *testing.T) {
	s := newSyslogSink(SyslogConfig{Address: "x:1", Transport: SyslogTCP, Facility: 16})
	frame := string(s.frame(s.message(item{level: slog.LevelInfo, time: time.Now(), line: []byte("one\ntwo\n")})))
	r := bufio.NewReader(strings.NewReader(frame))
	msg := readFramed(t, r)
	if !strings.HasSuffix(msg, " - - one\ntwo") {
		t.Errorf("message = %q, want the body with its inner line feed and no trailing one", msg)
	}
	if _, err := r.ReadByte(); !errors.Is(err, io.EOF) {
		t.Errorf("the frame holds more than its message")
	}
}

// TestSyslogUnreachableDropsAndBacksOff guards a server that is down: the
// first line fails after one attempt, later lines wait out the backoff
// without dialing, and the connection is tried again once it has passed.
func TestSyslogUnreachableDropsAndBacksOff(t *testing.T) {
	now := time.Now()
	dials := 0
	s := newSyslogSink(SyslogConfig{Address: "127.0.0.1:1", Transport: SyslogTCP})
	s.now = func() time.Time { return now }
	s.dial = func(string, string, *tls.Config) (net.Conn, error) {
		dials++
		return nil, errors.New("connection refused")
	}
	it := item{level: slog.LevelInfo, time: now, line: []byte("{}\n")}
	for range 5 {
		if err := s.write(it); err == nil {
			t.Fatal("a write to an unreachable server succeeded")
		}
	}
	if dials != 1 {
		t.Errorf("%d dials in the first second, want 1", dials)
	}
	now = now.Add(syslogBackoffMin + time.Millisecond)
	_ = s.write(it)
	if dials != 2 {
		t.Errorf("%d dials after the backoff, want 2", dials)
	}
	// The wait doubles, up to a minute.
	if s.backoff != 2*syslogBackoffMin {
		t.Errorf("backoff = %v, want %v", s.backoff, 2*syslogBackoffMin)
	}
}

// TestSyslogReconnectsWhenTheServerClosesTheConnection guards a collector
// that ends the connection (a restart, an idle limit): the next line is not
// written into the dead connection and lost, it goes to a new one at once.
func TestSyslogReconnectsWhenTheServerClosesTheConnection(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan string, 4)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				// One frame, then the server closes.
				r := bufio.NewReader(c)
				if m := readFramed(t, r); m != "" {
					got <- m
				}
			}()
		}
	}()
	s := newSyslogSink(SyslogConfig{Address: ln.Addr().String(), Transport: SyslogTCP})
	defer s.close()
	for i := 1; i <= 3; i++ {
		it := item{level: slog.LevelInfo, time: time.Now(), line: []byte(fmt.Sprintf("{\"n\":%d}\n", i))}
		if err := s.write(it); err != nil {
			t.Fatalf("line %d: %v", i, err)
		}
		select {
		case m := <-got:
			if !strings.HasSuffix(m, fmt.Sprintf(`{"n":%d}`, i)) {
				t.Errorf("line %d arrived as %q", i, m)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("line %d never arrived", i)
		}
		time.Sleep(50 * time.Millisecond) // the server's close reaches the client
	}
	if s.backoff != 0 {
		t.Errorf("backoff = %v after a server that only closed connections", s.backoff)
	}
}

// TestSyslogUDPTruncatesALongMessage guards the datagram size: a message over
// the bound is cut on a character boundary and still sent, never refused.
func TestSyslogUDPTruncatesALongMessage(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	s := newSyslogSink(SyslogConfig{Address: pc.LocalAddr().String(), Transport: SyslogUDP})
	defer s.close()
	// Three-octet characters, so the bound falls inside one.
	body := strings.Repeat("\u20ac", 6000)
	if err := s.write(item{level: slog.LevelInfo, time: time.Now(), line: []byte(body + "\n")}); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 65536)
	_ = pc.SetReadDeadline(time.Now().Add(5 * time.Second))
	n, _, err := pc.ReadFrom(buf)
	if err != nil {
		t.Fatal(err)
	}
	if n > maxUDPMessage || n < maxUDPMessage-3 || !utf8.Valid(buf[:n]) {
		t.Errorf("datagram of %d octets, valid UTF-8 %v; want at most %d, cut on a character", n, utf8.Valid(buf[:n]), maxUDPMessage)
	}
}

// refusingConn is a connection whose writes the host refuses as too large.
type refusingConn struct{ net.Conn }

func (refusingConn) Write([]byte) (int, error)        { return 0, syscall.EMSGSIZE }
func (refusingConn) SetWriteDeadline(time.Time) error { return nil }
func (refusingConn) Close() error                     { return nil }

// TestSyslogDatagramTooLargeDropsOnlyThatLine guards the host's size limit:
// a refused datagram is that line's loss, not the server's failure, so the
// connection stays and no backoff starts.
func TestSyslogDatagramTooLargeDropsOnlyThatLine(t *testing.T) {
	s := newSyslogSink(SyslogConfig{Address: "127.0.0.1:1", Transport: SyslogUDP})
	s.conn = refusingConn{}
	err := s.write(item{level: slog.LevelInfo, time: time.Now(), line: []byte("{}\n")})
	if !errors.Is(err, syscall.EMSGSIZE) {
		t.Fatalf("error = %v, want the refusal", err)
	}
	if s.conn == nil || s.backoff != 0 {
		t.Errorf("the connection was dropped (conn %v) or a backoff set (%v)", s.conn, s.backoff)
	}
}

// TestSyslogFacilityAndPort guards the names and the defaults.
func TestSyslogFacilityAndPort(t *testing.T) {
	for name, want := range map[string]int{"kern": 0, "daemon": 3, "authpriv": 10, "LOCAL0": 16, "local7": 23} {
		if got, ok := SyslogFacility(name); !ok || got != want {
			t.Errorf("facility %s = %d, %v, want %d", name, got, ok, want)
		}
	}
	if _, ok := SyslogFacility("local8"); ok {
		t.Error("local8 is not a facility")
	}
	for _, c := range []struct{ in, transport, want string }{
		{"logs.example.org", SyslogTLS, "logs.example.org:6514"},
		{"logs.example.org", SyslogTCP, "logs.example.org:514"},
		{"logs.example.org", SyslogUDP, "logs.example.org:514"},
		{"logs.example.org:9000", SyslogTLS, "logs.example.org:9000"},
		{"::1", SyslogTLS, "[::1]:6514"},
		{"[::1]:7000", SyslogTLS, "[::1]:7000"},
	} {
		if got := withDefaultPort(c.in, c.transport); got != c.want {
			t.Errorf("withDefaultPort(%q, %s) = %q, want %q", c.in, c.transport, got, c.want)
		}
	}
}

// TestLoadRootCAs guards the CA file: a PEM certificate loads and anything
// else is refused with its path.
func TestLoadRootCAs(t *testing.T) {
	_, _, good := selfSigned(t)
	if _, err := LoadRootCAs(good); err != nil {
		t.Errorf("a PEM certificate was refused: %v", err)
	}
	bad := filepath.Join(t.TempDir(), "bad.pem")
	if err := os.WriteFile(bad, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRootCAs(bad); err == nil || !strings.Contains(err.Error(), bad) {
		t.Errorf("error = %v, want one naming the file", err)
	}
	if _, err := LoadRootCAs(filepath.Join(t.TempDir(), "absent.pem")); err == nil {
		t.Error("a missing file was accepted")
	}
}

// TestHeaderFieldKeepsPrintableAscii guards the header fields: a host name
// with a space or a non-ASCII letter still makes a valid header.
func TestHeaderFieldKeepsPrintableAscii(t *testing.T) {
	if got := headerField("my hosté", 255); got != "myhost" {
		t.Errorf("got %q", got)
	}
	if got := headerField("", 255); got != "-" {
		t.Errorf("got %q, want -", got)
	}
	if got := headerField(strings.Repeat("a", 300), 255); len(got) != 255 {
		t.Errorf("length = %d", len(got))
	}
}
