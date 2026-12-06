// SPDX-License-Identifier: Apache-2.0

package s3

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/fileerr"
)

// certFileEnv is the variable Go's crypto/x509 reads, on Linux and the other
// Unix systems but macOS, for the file of the system's trusted roots: the
// usual way a container is given a private authority's certificate.
const certFileEnv = "SSL_CERT_FILE"

// maxCertFile bounds what tlsFailure reads of that file to tell whether it
// holds a certificate: a system bundle is about 200 KiB.
const maxCertFile = 8 << 20

// certFileRead is said after a problem with that file: crypto/x509 loads
// the trusted roots once per process, so a file mended later is not seen
// until a restart.
const certFileRead = " (read once per process; restart after changing it)"

// certFileChecked holds certFileProblem's answer by path, so a storage that
// keeps failing does not read the file again at every attempt: Go read it
// once, and the answer stands for what Go saw.
var certFileChecked sync.Map

// maxNamesShown bounds the names a certificate's wrong-name message lists.
const maxNamesShown = 3

// tlsFailure returns the reason for a failed TLS handshake with the storage,
// when err is one, worded for the person who must fix it; "" when it is
// not. Without it every such failure read "the storage could not be
// reached", and an operator could not tell a missing or unreadable
// authority file from a server that is down. The reasons hold no
// credential, no URL and nothing else the server chose but its
// certificate's names, cut to the characters a host name has, and its
// validity times.
func tlsFailure(err error) string {
	var unknown x509.UnknownAuthorityError
	var name x509.HostnameError
	var invalid x509.CertificateInvalidError
	var record tls.RecordHeaderError
	var verify *tls.CertificateVerificationError
	switch {
	case errors.Is(err, http.ErrSchemeMismatch):
		// net/http turns a plain HTTP answer to a TLS hello into this
		// error, which no longer carries the record header error below.
		return "the storage did not answer in TLS (the endpoint may be plain http)"
	case errors.As(err, &unknown):
		return "the storage's TLS certificate is not trusted (signed by an unknown authority)" + certFileProblem(runtime.GOOS)
	case errors.As(err, &name):
		return "the storage's TLS certificate is for another name (it names " + certNames(name.Certificate) + ", not " + hostOnly(name.Host) + ")"
	case errors.As(err, &invalid) && invalid.Reason == x509.Expired && invalid.Cert != nil:
		// The certificate out of its dates may be an authority of the chain
		// rather than the server's own, and renewing the server's would not
		// mend it.
		which := "the storage's TLS certificate"
		if invalid.Cert.IsCA {
			which = "a certificate of the storage's TLS chain (an authority)"
		}
		if time.Now().Before(invalid.Cert.NotBefore) {
			return which + " is not valid until " + invalid.Cert.NotBefore.UTC().Format(time.RFC3339) +
				" (check this machine's clock)"
		}
		return which + " expired at " + invalid.Cert.NotAfter.UTC().Format(time.RFC3339)
	case errors.As(err, &invalid):
		return "the storage's TLS certificate is not valid for a server (its issuer or its uses do not allow it)"
	case errors.As(err, &verify):
		// The system's own verifier (macOS) words some refusals, an
		// untrusted authority among them, in an error of no type of its own.
		return "the storage's TLS certificate is not trusted by this system" + certFileProblem(runtime.GOOS)
	case errors.As(err, &record):
		return "the storage did not answer in TLS (the endpoint may be plain http)"
	}
	return ""
}

// tlsRefused reports whether err is a TLS handshake the storage's
// certificate or protocol failed: trying again meets the same certificate,
// so the retryer gives up at once instead of after its backoff.
func tlsRefused(err error) bool {
	var verify *tls.CertificateVerificationError
	var record tls.RecordHeaderError
	return errors.As(err, &verify) || errors.As(err, &record) || errors.Is(err, http.ErrSchemeMismatch)
}

// certFileProblem says, after an unknown authority, why SSL_CERT_FILE did
// not supply it when it is set and is the cause: the file cannot be read by
// this process (a CA copied into a container as root, mode 600, read by the
// image's user), or holds no certificate. Go's root loader skips such a
// file without a word and falls back to the image's own bundle, so the
// handshake reports only an unknown authority. Empty when the variable is
// not set, the file is readable and holds a certificate, or goos is macOS,
// where Go asks the system's verifier and never reads the file: naming it
// there would blame a file that plays no part.
func certFileProblem(goos string) string {
	path := os.Getenv(certFileEnv)
	if path == "" || goos == "darwin" {
		return ""
	}
	if v, ok := certFileChecked.Load(path); ok {
		return v.(string)
	}
	problem := readCertFile(path)
	if problem != "" {
		problem = "; " + certFileEnv + " " + path + problem + certFileRead
	}
	certFileChecked.Store(path, problem)
	return problem
}

// readCertFile returns why the file at path supplies no trusted root, worded
// to follow its path, or "" when it holds a certificate.
func readCertFile(path string) string {
	f, err := os.Open(path) // #nosec G304 G703 -- the file of trusted roots the process environment names, as crypto/x509 reads it.
	if err != nil {
		return " cannot be read" + fileerr.Why(err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxCertFile))
	if err != nil {
		return " cannot be read" + fileerr.Why(err)
	}
	for block, rest := pem.Decode(data); block != nil; block, rest = pem.Decode(rest) {
		if block.Type == "CERTIFICATE" {
			if _, err := x509.ParseCertificate(block.Bytes); err == nil {
				return ""
			}
		}
	}
	return " holds no PEM certificate"
}

// certNames lists the DNS names and addresses a certificate is for, at most
// maxNamesShown, each cut to the characters a host name or an address has.
func certNames(c *x509.Certificate) string {
	if c == nil {
		return "no name"
	}
	var names []string
	for _, n := range c.DNSNames {
		names = append(names, hostOnly(n))
	}
	for _, ip := range c.IPAddresses {
		names = append(names, ip.String())
	}
	if len(names) == 0 {
		return "no name"
	}
	more := len(names) - maxNamesShown
	if more > 0 {
		names = names[:maxNamesShown]
	}
	out := strings.Join(names, ", ")
	if more > 0 {
		out += " and " + strconv.Itoa(more) + " more"
	}
	return out
}

// hostOnly returns s with every character a host name, a wildcard or an
// address does not have replaced by "?", at most 253 of them: a hostile
// server chooses its certificate's names, and they must not carry words or
// control characters into a log.
func hostOnly(s string) string {
	if len(s) > 253 {
		s = s[:253]
	}
	b := []byte(s)
	for i, c := range b {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '-', c == '*', c == ':', c == '[', c == ']':
		default:
			b[i] = '?'
		}
	}
	return string(b)
}
