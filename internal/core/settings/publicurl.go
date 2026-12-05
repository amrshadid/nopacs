// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"errors"
	"net/url"
	"strings"
)

// ServerPublicURL is the address clients reach the server at, which the
// absolute URLs of DICOMweb answers (Retrieve URL, BulkDataURI) are built
// on. Empty takes the scheme and host of each request, which is wrong
// behind a reverse proxy that changes either.
const ServerPublicURL = "server.public-url"

// maxPublicURLLength bounds the value: a scheme, a host name (RFC 1035
// 2.3.4) and a path prefix a proxy may mount the server under.
const maxPublicURLLength = 512

// ParsePublicURL reads server.public-url: empty, or an absolute http or
// https URL with a host, no user information, no query and no fragment. A
// path prefix is kept, and a trailing slash dropped, so the caller appends
// "/tenants/..." to the result as it is.
func ParsePublicURL(v string) (string, error) {
	if v == "" {
		return "", nil
	}
	const form = "is an absolute http or https URL such as https://archive.example.org, with no query"
	if len(v) > maxPublicURLLength || strings.ContainsAny(v, " \t\r\n") {
		return "", errors.New(form)
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Hostname() == "" ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(v, "#") {
		return "", errors.New(form)
	}
	return strings.TrimRight(v, "/"), nil
}

// publicURLDefinitions returns the definition of server.public-url, for
// Builtin.
func publicURLDefinitions() []Definition {
	return []Definition{{
		// Empty: a link names the address the client called.
		Name: ServerPublicURL, Default: "",
		Validate: func(v string) error { _, err := ParsePublicURL(v); return err },
	}}
}
