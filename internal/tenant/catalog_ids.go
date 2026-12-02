package tenant

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
)

// The stable ids of the catalog's subjects, sessions and scans. A label
// changes on a relabel, a move and a merge, and a Study or Series Instance
// UID is withheld from a masked key for data archived as received, so
// neither is what a platform built on the archive can keep as its
// reference. Each row is given an id when it is first made: a kind prefix
// and IDRandomLength characters of lowercase base32 (RFC 4648 6, without
// padding), 80 random bits, never derived from a UID, a label or a value
// of a header, so an id tells nothing of the data and is answered to every
// caller, masked keys included. A relabel, a move and an edit keep it; a
// merge keeps the surviving subject's, and the absorbed one's answers
// not found with ErrMerged; a delete hides it with its row and an undo
// brings it back; a rebuild reads it from each scan's metadata file. The
// databases keep their own integer keys: the id is a column beside them,
// unique in the tenant.

// The kind prefixes of an id.
const (
	SubjectIDPrefix = label.SubjectIDPrefix
	SessionIDPrefix = label.SessionIDPrefix
	ScanIDPrefix    = label.ScanIDPrefix
)

// IDRandomLength is how many characters follow an id's prefix.
const IDRandomLength = label.IDTail

// MaxCatalogIDLength is the longest id: a prefix and its characters.
const MaxCatalogIDLength = 4 + IDRandomLength

// MaxMergeSteps bounds how many merges one lookup of an absorbed id follows
// (a subject merged into one that was merged since).
const MaxMergeSteps = 64

// idEncoding is lowercase base32 without padding: 10 random bytes are
// exactly 16 characters, each a letter or a digit 2 to 7, which a URL, a
// file name and a shell word all take as they are.
var idEncoding = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// newID returns a new id of the kind prefix: 80 bits from the operating
// system's random source, which never fails on the systems the archive runs
// on (crypto/rand.Read panics rather than answer bytes that are not random).
func newID(prefix string) string {
	var b [IDRandomLength * 5 / 8]byte
	_, _ = rand.Read(b[:])
	return prefix + idEncoding.EncodeToString(b[:])
}

// NewSubjectID returns a new subject id.
func NewSubjectID() string { return newID(SubjectIDPrefix) }

// NewSessionID returns a new session id.
func NewSessionID() string { return newID(SessionIDPrefix) }

// NewScanID returns a new scan id.
func NewScanID() string { return newID(ScanIDPrefix) }

// CatalogIDLevel returns the level an id names ("subject", "session" or
// "scan", the words of a correction's level), and false for a text that is
// not an id: a prefix, then IDRandomLength characters of the encoding.
func CatalogIDLevel(s string) (string, bool) {
	if !label.IDShaped(s) {
		return "", false
	}
	switch s[:4] {
	case SubjectIDPrefix:
		return "subject", true
	case SessionIDPrefix:
		return "session", true
	}
	return "scan", true
}

// ValidateCatalogID returns an Invalid error unless s is an id of the level
// named ("subject", "session" or "scan"); with level empty, of any level.
func ValidateCatalogID(level, s string) error {
	got, ok := CatalogIDLevel(s)
	if !ok || (level != "" && got != level) {
		what := "an id"
		if level != "" {
			what = "a " + level + "'s id"
		}
		return invalid(what + " is sub_, ses_ or scn_ for its level, then 16 of a-z and 2-7")
	}
	return nil
}

// CatalogIDs are the ids of a scan, its session and its subject.
type CatalogIDs struct {
	Subject, Session, Scan string
}

// IsZero reports whether no id is given.
func (ids CatalogIDs) IsZero() bool { return ids == CatalogIDs{} }

// Validate returns an Invalid error unless ids is zero or holds an id of
// each level.
func (ids CatalogIDs) Validate() error {
	if ids.IsZero() {
		return nil
	}
	for _, x := range []struct{ level, id string }{{"subject", ids.Subject}, {"session", ids.Session}, {"scan", ids.Scan}} {
		if err := ValidateCatalogID(x.level, x.id); err != nil {
			return err
		}
	}
	return nil
}

// Fill returns ids with each level that is empty given a new id: the ids a
// commit gives the rows it makes.
func (ids CatalogIDs) Fill() CatalogIDs {
	if ids.Subject == "" {
		ids.Subject = NewSubjectID()
	}
	if ids.Session == "" {
		ids.Session = NewSessionID()
	}
	if ids.Scan == "" {
		ids.Scan = NewScanID()
	}
	return ids
}

// CatalogRef is what an id names now: the row's level, its labels to that
// depth (a subject's alone, a session's with its subject's, all three for
// a scan) and the ids of the row and the rows above it.
type CatalogRef struct {
	// Level is "subject", "session" or "scan".
	Level string
	// Path is the row's labels to its level.
	Path label.Path
	// IDs are the row's id and its parents', to its level; the levels
	// below it are empty.
	IDs CatalogIDs
}

// CatalogIDReads finds a row of the catalog by its id.
type CatalogIDReads interface {
	// ResolveCatalogID answers what the id names in the catalog now. An id
	// no row holds is NotFound; one a merge absorbed is NotFound with a
	// *Merged in its chain naming the surviving row's id (followed through
	// later merges, at most MaxMergeSteps, to the row the catalog holds;
	// when that row is gone too, a bare NotFound). An id deleted is
	// NotFound until an undo brings its row back. A text that is not an id
	// is Invalid.
	ResolveCatalogID(ctx context.Context, id string) (CatalogRef, error)
}

// ReasonMerged is the reason of a lookup by the id of a subject a merge
// absorbed, as the API contract names it: the caller is told the id of the
// subject that holds the data now. fault's table of reasons holds the word.
const ReasonMerged = fault.ReasonMerged

// Merged is in the chain of the NotFound of an absorbed id: Into is the id
// of the row that holds the data now, and Correction the merge that
// absorbed the last id followed.
type Merged struct {
	Into, Correction string
}

// Error names the surviving id, which tells nothing of the data.
func (m *Merged) Error() string { return "merged into " + m.Into }

// MergedError returns the NotFound of an id merged into into.
func MergedError(into, correction string) error {
	return fault.Wrap(fault.NotFound, &Merged{Into: into, Correction: correction},
		ReasonMerged+": the id was merged into "+into+" by the correction "+correction)
}

// ErrCatalogIDsMoved is in the chain of the refusal of a commit whose ids
// are not those of the rows it meets: another commit made the subject or
// the session first, with ids of its own. The caller reads the catalog
// again and writes the scan's metadata file with the ids it holds before
// it commits, so no metadata file names an id the catalog does not keep.
var ErrCatalogIDsMoved = errors.New("another commit made the scan's subject or session first, with other ids")

// CatalogIDsMovedError returns that refusal, a precondition.
func CatalogIDsMovedError() error {
	return fault.Wrap(fault.Precondition, ErrCatalogIDsMoved, "the catalog gives the scan's subject or session other ids than the commit; "+
		"read them again")
}

// ValidateIDOrPath returns an Invalid error for a request that names a row
// both by an id and by labels, refused whole: the two could name two rows.
// A request says which one it gives in its own fields; a label never has
// an id's shape (label.IDShaped), so the two never read alike either.
func ValidateIDOrPath(id string, p label.Path) error {
	if id != "" && (p.Subject != "" || p.Session != "" || p.Scan != "") {
		return invalid("a row is named by its id or by its labels, never both")
	}
	return nil
}
