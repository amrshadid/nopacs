// SPDX-License-Identifier: Apache-2.0

package testkit

// ReadFrontend returns the statements recorded of what a Postgres client
// sends, when it comes in these parts.
func ReadFrontend(parts ...[]byte) []string {
	s := &Statements{}
	f := &frontendReader{s: s, statements: map[string]string{}, portals: map[string]string{}}
	for _, p := range parts {
		_, _ = f.Write(p) // It never fails.
	}
	return s.Take()
}
