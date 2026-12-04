// SPDX-License-Identifier: Apache-2.0

package output

// PeerURL is a peer's URL (a webhook's, a STOW-RS sender's, a DICOMweb
// node's) as a person reads it: "(shortened)" follows it when the server
// answered only its origin (url_withheld), since the caller may not read a
// path that can carry a token. Without the mark the origin would read as
// the place data or events go, which it is not.
func PeerURL(url string, withheld bool) string {
	if withheld {
		return url + " (shortened)"
	}
	return url
}
