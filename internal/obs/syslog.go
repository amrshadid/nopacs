// SPDX-License-Identifier: Apache-2.0

package obs

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

// Syslog transports.
const (
	// SyslogTLS is syslog over TLS (RFC 5425), the default.
	SyslogTLS = "tls"
	// SyslogTCP is syslog over plain TCP (RFC 6587), for a trusted network.
	SyslogTCP = "tcp"
	// SyslogUDP is syslog over UDP (RFC 5426), one message to a datagram.
	SyslogUDP = "udp"
)

// Default ports: RFC 5425 4.1 gives TLS 6514; plain TCP (RFC 6587) and UDP
// (RFC 5426 3.2) use 514.
const (
	syslogTLSPort   = "6514"
	syslogPlainPort = "514"
)

// SyslogAppName is the APP-NAME of every message (RFC 5424 6.2.5).
const SyslogAppName = "nopacs-server"

// syslogFacilities are the facility codes of RFC 5424 6.2.1, Table 1.
var syslogFacilities = map[string]int{
	"kern": 0, "user": 1, "mail": 2, "daemon": 3, "auth": 4, "syslog": 5, "lpr": 6, "news": 7,
	"uucp": 8, "cron": 9, "authpriv": 10, "ftp": 11, "ntp": 12, "audit": 13, "alert": 14, "clock": 15,
	"local0": 16, "local1": 17, "local2": 18, "local3": 19, "local4": 20, "local5": 21, "local6": 22, "local7": 23,
}

// SyslogFacility returns the code of a facility's name, or false.
func SyslogFacility(name string) (int, bool) {
	n, ok := syslogFacilities[strings.ToLower(name)]
	return n, ok
}

// SyslogConfig is a syslog server the log is sent to.
type SyslogConfig struct {
	// Address is HOST:PORT; a bare HOST gets the transport's default port.
	Address string
	// Transport is SyslogTLS, SyslogTCP or SyslogUDP; empty is TLS.
	Transport string
	// RootCAs are the authorities the server's certificate is checked
	// against; nil means the system's roots. Only TLS uses it.
	RootCAs *x509.CertPool
	// Facility is the facility code (see SyslogFacility).
	Facility int
}

// LoadRootCAs reads a PEM file of certificate authorities.
func LoadRootCAs(path string) (*x509.CertPool, error) {
	pem, err := os.ReadFile(path) //nolint:gosec // G304: the path is the operator's own setting.
	if err != nil {
		return nil, fmt.Errorf("read the syslog CA file: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("the syslog CA file %s holds no PEM certificate", path)
	}
	return pool, nil
}

// withDefaultPort adds the transport's default port to a bare host.
func withDefaultPort(address, transport string) string {
	if _, _, err := net.SplitHostPort(address); err == nil {
		return address
	}
	port := syslogPlainPort
	if transport == SyslogTLS {
		port = syslogTLSPort
	}
	// An IPv6 address without a port arrives bare or in brackets.
	return net.JoinHostPort(strings.Trim(address, "[]"), port)
}

// Timing of the connection: a dial or a write that takes longer fails the
// line, and a failed connection is not tried again for a while, growing from
// one second to a minute, so an unreachable server costs the queue's
// goroutine almost nothing.
const (
	syslogIOTimeout  = 3 * time.Second
	syslogBackoffMin = time.Second
	syslogBackoffMax = time.Minute
)

// syslogSink sends each line as one RFC 5424 message.
type syslogSink struct {
	cfg      SyslogConfig
	address  string
	hostname string
	pid      string

	conn    net.Conn
	backoff time.Duration
	retryAt time.Time
	now     func() time.Time
	dial    func(network, address string, cfg *tls.Config) (net.Conn, error)
}

// newSyslogSink returns a sink that connects when the first line is written,
// so a syslog server that is down at start does not stop the server.
func newSyslogSink(cfg SyslogConfig) *syslogSink {
	if cfg.Transport == "" {
		cfg.Transport = SyslogTLS
	}
	host, err := os.Hostname()
	if err != nil {
		host = ""
	}
	return &syslogSink{
		cfg:      cfg,
		address:  withDefaultPort(cfg.Address, cfg.Transport),
		hostname: headerField(host, 255),
		pid:      strconv.Itoa(os.Getpid()),
		now:      time.Now,
		dial:     dialSyslog,
	}
}

// dialSyslog connects within the timeout; tlsConfig is used for TLS only.
func dialSyslog(network, address string, tlsConfig *tls.Config) (net.Conn, error) {
	d := &net.Dialer{Timeout: syslogIOTimeout}
	if tlsConfig == nil {
		return d.Dial(network, address)
	}
	return tls.DialWithDialer(d, network, address, tlsConfig)
}

// headerField makes a value fit a header field of RFC 5424 6.2: printable
// ASCII without spaces, at most limit octets, "-" when nothing is left.
func headerField(s string, limit int) string {
	var b strings.Builder
	for _, r := range s {
		if r > 32 && r < 127 {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if len(out) > limit {
		out = out[:limit]
	}
	if out == "" {
		return "-"
	}
	return out
}

// severity maps a level to a syslog severity (RFC 5424 6.2.1, Table 2):
// debug 7, info 6, warn 4, error 3.
func severity(l slog.Level) int {
	switch {
	case l >= slog.LevelError:
		return 3
	case l >= slog.LevelWarn:
		return 4
	case l >= slog.LevelInfo:
		return 6
	default:
		return 7
	}
}

// message builds one syslog message (RFC 5424 6):
//
//	<PRI>1 TIMESTAMP HOSTNAME APP-NAME PROCID MSGID STRUCTURED-DATA MSG
//
// with no message id and no structured data, and the log line as MSG. The
// MSG carries no byte order mark, so a receiver treats it as text of unknown
// encoding, which a JSON line is.
func (s *syslogSink) message(it item) []byte {
	pri := s.cfg.Facility*8 + severity(it.level)
	msg := bytes.TrimRight(it.line, "\r\n")
	var b bytes.Buffer
	b.WriteString("<" + strconv.Itoa(pri) + ">1 ")
	b.WriteString(it.time.UTC().Format("2006-01-02T15:04:05.000000Z"))
	b.WriteString(" " + s.hostname + " " + SyslogAppName + " " + s.pid + " - - ")
	b.Write(msg)
	return b.Bytes()
}

// frame returns what goes on the wire: over TLS and TCP the message
// preceded by its length in octets and a space (RFC 5425 4.3, RFC 6587
// 3.4.1), which keeps a message with a line feed in one piece; over UDP the
// message alone, one to a datagram (RFC 5426 3.1).
func (s *syslogSink) frame(msg []byte) []byte {
	if s.cfg.Transport == SyslogUDP {
		return msg
	}
	return append([]byte(strconv.Itoa(len(msg))+" "), msg...)
}

// maxDatagram is the largest UDP payload; a longer message cannot be sent.
const maxDatagram = 65507

// write sends one line, connecting first when there is no connection.
func (s *syslogSink) write(it item) error {
	out := s.frame(s.message(it))
	if s.cfg.Transport == SyslogUDP && len(out) > maxDatagram {
		return errors.New("a log line is longer than a UDP datagram")
	}
	if s.conn == nil {
		if err := s.connect(); err != nil {
			return err
		}
	}
	_ = s.conn.SetWriteDeadline(s.now().Add(syslogIOTimeout))
	if _, err := s.conn.Write(out); err != nil {
		s.fail()
		return fmt.Errorf("send to the syslog server: %w", err)
	}
	return nil
}

// connect dials, unless a recent failure says to wait.
func (s *syslogSink) connect() error {
	if now := s.now(); now.Before(s.retryAt) {
		return errors.New("the syslog server is unreachable; waiting before trying again")
	}
	network := "tcp"
	var tlsConfig *tls.Config
	switch s.cfg.Transport {
	case SyslogUDP:
		network = "udp"
	case SyslogTLS:
		host, _, _ := net.SplitHostPort(s.address)
		tlsConfig = &tls.Config{RootCAs: s.cfg.RootCAs, ServerName: host, MinVersion: tls.VersionTLS12}
	}
	c, err := s.dial(network, s.address, tlsConfig)
	if err != nil {
		s.fail()
		return fmt.Errorf("connect to the syslog server: %w", err)
	}
	s.conn = c
	s.backoff = 0
	return nil
}

// fail drops the connection and sets the time of the next attempt.
func (s *syslogSink) fail() {
	if s.conn != nil {
		_ = s.conn.Close()
		s.conn = nil
	}
	switch {
	case s.backoff == 0:
		s.backoff = syslogBackoffMin
	case s.backoff < syslogBackoffMax:
		s.backoff = min(2*s.backoff, syslogBackoffMax)
	}
	s.retryAt = s.now().Add(s.backoff)
}

// close closes the connection.
func (s *syslogSink) close() error {
	if s.conn == nil {
		return nil
	}
	err := s.conn.Close()
	s.conn = nil
	return err
}
