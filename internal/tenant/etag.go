// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
)

// etagTimePrefix begins the etag of a resource whose store records when a
// person last changed it; etagContentPrefix the etag of one whose store
// records only its content. The prefix keeps one kind from ever reading as
// the other.
const (
	etagTimePrefix    = "t"
	etagContentPrefix = "c"
)

// maxETagLength bounds an etag a caller gives: the longest either kind
// makes, so anything longer is refused before it is read.
const maxETagLength = 1 + 2*sha256.Size

// ETag returns the etag of a resource last changed at updated (AIP-154):
// an opaque string that changes with every change the resource's update
// time records, and stays the same while nothing changes it. Every resource
// with an update time is given its etag here, so one rule decides when two
// readers saw the same version. The zero time, a resource not stored (as a
// validate_only answer shows it), has no etag: "".
func ETag(updated time.Time) string {
	if updated.IsZero() {
		return ""
	}
	return etagTimePrefix + strconv.FormatInt(updated.UTC().UnixMicro(), 36)
}

// ContentETag returns the etag of a resource whose store keeps no update
// time, from its whole stored content as parts: the SHA-256 of the parts,
// each prefixed by its length, so no two contents give one etag.
func ContentETag(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(strconv.Itoa(len(p)) + ":" + p))
	}
	return etagContentPrefix + hex.EncodeToString(h.Sum(nil))
}

// ParseETag returns the update time an etag ETag made names, for a change
// to carry to its store, which compares it with the stored one in its
// transaction (an Updated set in a change). Empty gives the zero time: no
// condition. Anything else, also a content etag, is Invalid.
func ParseETag(etag string) (time.Time, error) {
	if etag == "" {
		return time.Time{}, nil
	}
	rest, ok := strings.CutPrefix(etag, etagTimePrefix)
	if !ok || rest == "" || len(etag) > maxETagLength {
		return time.Time{}, invalid("the etag is not one this archive gave")
	}
	us, err := strconv.ParseInt(rest, 36, 64)
	if err != nil || us < 0 {
		return time.Time{}, invalid("the etag is not one this archive gave")
	}
	return time.UnixMicro(us).UTC(), nil
}

// ValidateContentETag returns an Invalid error unless etag is empty or of
// the form ContentETag makes: a resource whose etag is of its content (a
// pixel template) is never named by an etag of its update time, which would
// otherwise be compared and answered as stale rather than as the mistake
// it is.
func ValidateContentETag(etag string) error {
	if etag == "" {
		return nil
	}
	rest, ok := strings.CutPrefix(etag, etagContentPrefix)
	if !ok || len(rest) != 2*sha256.Size {
		return invalid("the etag is not one this archive gave for a resource of its kind")
	}
	if _, err := hex.DecodeString(rest); err != nil || strings.ToLower(rest) != rest {
		return invalid("the etag is not one this archive gave for a resource of its kind")
	}
	return nil
}

// StaleETag returns the error of a change whose etag is not the stored
// resource's: Aborted, its message beginning with the reason STALE_ETAG
// (which the API answers as the error's reason), naming what (a receiver,
// a storage), so the caller reads it again rather than overwrite a change
// another made after its read.
func StaleETag(what string) error {
	return fault.New(fault.Aborted, fault.ReasonStaleETag+": the "+what+" changed after it was read (its etag is not the one given); read it again and make the change on what it holds now")
}

// NextUpdated returns the update time a change of a resource stored with
// update time stored writes when made at now: now, to the microsecond the
// stores keep, or one microsecond past stored when now is not after it (a
// change in the same clock tick, as a coarse clock gives, or a clock
// stepped back). Every change so moves the resource's etag (ETag) forward,
// and an etag read before it never passes as current. Every store writes a
// changed resource's update time through it, in the change's transaction,
// from the row it read there.
func NextUpdated(stored, now time.Time) time.Time {
	n := now.UTC().Truncate(time.Microsecond)
	if s := stored.UTC().Truncate(time.Microsecond); !n.After(s) {
		return s.Add(time.Microsecond)
	}
	return n
}

// CheckUpdated returns StaleETag(what) when want, the update time an etag
// named, is set and is not stored, the resource's update time as its
// store read it in the change's transaction; nil otherwise.
func CheckUpdated(what string, want, stored time.Time) error {
	if want.IsZero() || want.Equal(stored) {
		return nil
	}
	return StaleETag(what)
}
