// SPDX-License-Identifier: Apache-2.0

package access

import (
	"crypto/sha256"
	hexenc "encoding/hex"
	"strconv"
	"strings"

	"github.com/amrshadid/nopacs/internal/master"
)

// DetailList is one list an audit entry records under a key of its
// details, such as the callers of a receiver's Query/Retrieve block before
// a change, or the fields a change of configuration replaced.
type DetailList struct {
	// Key names the list in the details.
	Key string
	// None records that there is no list at all, written "none", which is
	// not the same as a list with no items (written as an empty value).
	None bool
	// Items are the list's items in order.
	Items []string
	// Sep joins the items; "," when empty. A list whose items may hold a
	// comma themselves names another.
	Sep string
}

// WithLists returns a copy of details with each list added, never details
// itself. An entry holds at most MaxRequestDetails details of at most
// master.MaxAuditDetailValueLength bytes each, so a list is written whole
// under its key when it fits one value; a longer one is recorded by its
// count (key_count) and the SHA-256 of the whole list, its items joined by
// its separator (key_sha256), which proves it, and its items are written
// over numbered details (key_1, key_2, ...) as far as the bound allows,
// the pieces of every long list in turn, so each list names as many of its
// items as the others leave room for, and the digest stands for the rest.
// An item longer than a value is cut to one; the digest is still of the
// whole.
func WithLists(details map[string]string, lists ...DetailList) map[string]string {
	out := make(map[string]string, MaxRequestDetails)
	for k, v := range details {
		out[k] = v
	}
	type chunked struct {
		key    string
		chunks []string
	}
	var long []chunked
	for _, l := range lists {
		sep := l.Sep
		if sep == "" {
			sep = ","
		}
		joined := strings.Join(l.Items, sep)
		switch {
		case l.None:
			out[l.Key] = "none"
		case escapedLen(joined) <= master.MaxAuditDetailValueLength:
			out[l.Key] = joined
		default:
			sum := sha256.Sum256([]byte(joined))
			out[l.Key+"_count"] = strconv.Itoa(len(l.Items))
			out[l.Key+"_sha256"] = hexenc.EncodeToString(sum[:])
			long = append(long, chunked{key: l.Key, chunks: chunkItems(l.Items, sep, master.MaxAuditDetailValueLength)})
		}
	}
	for i := 0; len(out) < MaxRequestDetails; i++ {
		added := false
		for _, l := range long {
			if i < len(l.chunks) && len(out) < MaxRequestDetails {
				out[l.key+"_"+strconv.Itoa(i+1)] = l.chunks[i]
				added = true
			}
		}
		if !added {
			break
		}
	}
	return out
}

// escapedLen is the length of s once an audit entry has escaped it
// (auditText), which is what a detail's bound holds.
func escapedLen(s string) int { return len(auditText(s, 4*len(s)+4)) }

// chunkItems joins items by sep into pieces of at most n bytes once
// escaped, an item never split; one longer than n is cut to fit, at a
// UTF-8 boundary.
func chunkItems(items []string, sep string, n int) []string {
	var out []string
	cur, started := "", false
	for _, it := range items {
		for cut := n; escapedLen(it) > n && cut > 0; cut -= 8 {
			it = clipUTF8(it, cut)
		}
		switch {
		case !started:
			cur, started = it, true
		case escapedLen(cur+sep+it) <= n:
			cur += sep + it
		default:
			out = append(out, cur)
			cur = it
		}
	}
	if started {
		out = append(out, cur)
	}
	return out
}

// clipUTF8 cuts s to at most n bytes without splitting a UTF-8 sequence.
func clipUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && n < len(s) && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}
