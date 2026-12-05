// SPDX-License-Identifier: Apache-2.0

package mcpgate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"
)

// Bounds of what the gateway holds. Each table has a bound per key as well
// as a whole one, so the holder of one key cannot fill a table and lock
// every other person out.
const (
	// maxCodes bounds the codes waiting to be exchanged, and maxCodesPerKey
	// those of one key: a sign-in needs one, for a minute.
	maxCodes       = 1024
	maxCodesPerKey = 8
	// maxFamilies bounds the approvals kept, and maxFamiliesPerKey those of
	// one key: a new approval past it drops that key's oldest, which signs
	// out the assistant that held it.
	maxFamilies       = 4096
	maxFamiliesPerKey = 32
)

// Store keeps the gateway's table of approvals across restarts, as one
// sealed document. Load answers nil and no error when nothing was saved
// yet; Save replaces the document atomically, so a crash leaves the old one
// or the new one, never a part.
type Store interface {
	Load() ([]byte, error)
	Save(doc []byte) error
}

// family is one approval, kept for as long as its refresh token works: the
// key it was made with (a digest, never the key), its current generation
// (the one refresh token of it that works), when it was made, and when its
// current refresh token expires.
type family struct {
	Key     string `json:"k"`
	Gen     int64  `json:"g"`
	Created int64  `json:"c"`
	Expires int64  `json:"e"`
}

// familyFile is the document a Store keeps.
type familyFile struct {
	Version  int                `json:"v"`
	Families map[string]*family `json:"f"`
}

// familyContext is the seal context of the document.
const familyContext = "families"

// code is an authorization code waiting to be exchanged: everything the
// token request must match, and the key it will be a token for.
type code struct {
	clientID, redirect, challenge, family, key, keyDigest string
	keyExpires                                            time.Time
	expires                                               time.Time
}

// redeemedCode is a code already exchanged.
type redeemedCode struct {
	family  string
	expires time.Time
}

// state is what the gateway holds: the codes in memory (they live a
// minute), and the table of approvals, saved through save after every
// change before the change is answered, so a restart neither forgets a
// rotation nor brings a revoked approval back.
type state struct {
	mu sync.Mutex
	// codes are the codes not yet exchanged, by a digest of the code.
	codes map[string]*code
	// redeemed are the codes already exchanged, by digest, with the
	// approval they began, until they would have expired: a code
	// presented again revokes it (OAuth 2.1 4.1.3).
	redeemed map[string]redeemedCode
	// families are the approvals, by id. An approval revoked, dropped or
	// expired is removed, so its tokens are refused as unknown: the table
	// never needs room to revoke.
	families map[string]*family
	// save writes the table; nil keeps it in memory only.
	save func(doc []byte) error
	// dirty says a revocation is held in memory that the file does not
	// have yet, since its save failed: it is refused here all the same,
	// and the save is tried again (retry) until the file has it.
	dirty bool
	// tried is when the last save was tried, so retries are spaced.
	tried time.Time
	// seal seals the table's document.
	seal func(plain []byte) ([]byte, error)
}

// The refusals of the table.
var (
	// errBusy refuses a new code or approval past the bounds.
	errBusy = errors.New("too many approvals are held or wait to be exchanged; try again later")
	// errSave refuses a change the table could not save: answered as a
	// failure, never made only in memory, so a restart cannot undo it.
	errSave = errors.New("the gateway could not save its table of approvals")
	// errReused says a refresh token of an earlier generation was
	// presented: its approval is revoked.
	errReused = errors.New("the refresh token was already used; every token of its approval is now revoked")
)

// newState makes an empty state.
func newState() *state {
	return &state{codes: map[string]*code{}, redeemed: map[string]redeemedCode{}, families: map[string]*family{}}
}

// keyDigest is what the tables name a key by: a digest, so neither the
// memory nor the file holds a key.
func keyDigest(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:16])
}

// codeKey is the map key of a code: a digest, so the map holds no code.
func codeKey(c string) string {
	sum := sha256.Sum256([]byte(c))
	return string(sum[:])
}

// addCode keeps a new code, within the bound per key and the whole bound.
func (s *state) addCode(c string, rec *code, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range s.codes {
		if !now.Before(v.expires) {
			delete(s.codes, k)
		}
	}
	if len(s.codes) >= maxCodes {
		return errBusy
	}
	n := 0
	for _, v := range s.codes {
		if v.keyDigest == rec.keyDigest {
			n++
		}
	}
	if n >= maxCodesPerKey {
		return errBusy
	}
	s.codes[codeKey(c)] = rec
	return nil
}

// takeCode removes a code and returns it, whether or not it has expired,
// so a code is tried once. A code already exchanged revokes its approval
// and returns nil, as does one never issued.
func (s *state) takeCode(c string, now time.Time) *code {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := codeKey(c)
	rec, ok := s.codes[k]
	if !ok {
		if r, again := s.redeemed[k]; again {
			s.dropLocked(r.family)
		}
		return nil
	}
	delete(s.codes, k)
	for rk, r := range s.redeemed {
		if !now.Before(r.expires) {
			delete(s.redeemed, rk)
		}
	}
	// Past the bound a redeemed code is not remembered; presented again it
	// is then refused as unknown, without revoking its approval.
	if len(s.redeemed) < maxCodes {
		s.redeemed[k] = redeemedCode{family: rec.family, expires: rec.expires}
	}
	return rec
}

// roomForFamily says whether a new approval could be kept now.
func (s *state) roomForFamily(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
	return len(s.families) < maxFamilies
}

// startFamily records a new approval of a key, at generation 1, until
// expires. Past the bound per key the key's oldest approval is dropped;
// past the whole bound the new one is refused.
func (s *state) startFamily(id, key string, expires, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
	if len(s.families) >= maxFamilies {
		return errBusy
	}
	var mine []string
	for fid, f := range s.families {
		if f.Key == key {
			mine = append(mine, fid)
		}
	}
	for len(mine) >= maxFamiliesPerKey {
		oldest := 0
		for i, fid := range mine {
			if s.families[fid].Created < s.families[mine[oldest]].Created {
				oldest = i
			}
		}
		delete(s.families, mine[oldest])
		mine = append(mine[:oldest], mine[oldest+1:]...)
	}
	s.families[id] = &family{Key: key, Gen: 1, Created: now.Unix(), Expires: expires.Unix()}
	if err := s.saveLocked(); err != nil {
		delete(s.families, id)
		return err
	}
	return nil
}

// current checks a refresh token's generation against its approval: an
// approval not in the table is refused, and an earlier generation revokes
// the approval (OAuth 2.1 4.3.1), before the archive is asked anything.
func (s *state) current(id string, gen int64, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.families[id]
	switch {
	case f == nil || now.Unix() >= f.Expires:
		return errTokenRevoked
	case f.Gen != gen:
		s.dropLocked(id)
		return errReused
	}
	return nil
}

// advance moves an approval from generation gen to the next, until
// expires, and returns the new generation. When another request moved it
// first, the token was presented twice and the approval is revoked. When
// the table cannot be saved the move is undone and refused, so the token
// presented stays the current one.
func (s *state) advance(id string, gen int64, expires, now time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.families[id]
	switch {
	case f == nil || now.Unix() >= f.Expires:
		return 0, errTokenRevoked
	case f.Gen != gen:
		s.dropLocked(id)
		return 0, errReused
	}
	before := *f
	f.Gen++
	f.Expires = expires.Unix()
	if err := s.saveLocked(); err != nil {
		*f = before
		return 0, err
	}
	return f.Gen, nil
}

// live says whether an approval is in the table and not expired.
func (s *state) live(id string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.families[id]
	return f != nil && now.Unix() < f.Expires
}

// dropLocked revokes an approval by removing it, and saves the table. A
// failed save leaves it removed in memory, refused, and marks the table
// dirty so the save is tried again; the caller holds s.mu.
func (s *state) dropLocked(id string) {
	if _, ok := s.families[id]; !ok {
		return
	}
	delete(s.families, id)
	s.saveDropLocked()
}

// dropKey revokes every approval made with a key (by its digest), as when
// the archive refuses the key, and says how many it dropped.
func (s *state) dropKey(key string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for id, f := range s.families {
		if f.Key == key {
			delete(s.families, id)
			n++
		}
	}
	if n > 0 {
		s.saveDropLocked()
	}
	return n
}

// saveDropLocked saves the table after a revocation, marking it dirty when
// the save fails. The caller holds s.mu.
func (s *state) saveDropLocked() {
	if s.saveLocked() != nil {
		s.dirty = true
	}
}

// retry saves the table again when a revocation is not in the file yet, at
// most once a second; it answers the save's error, nil when nothing was
// due or the save worked.
func (s *state) retry(now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.dirty || now.Sub(s.tried) < time.Second {
		return nil
	}
	s.tried = now
	return s.saveLocked()
}

// pruneLocked removes the approvals whose refresh token has expired. The
// caller holds s.mu.
func (s *state) pruneLocked(now time.Time) {
	for id, f := range s.families {
		if now.Unix() >= f.Expires {
			delete(s.families, id)
		}
	}
}

// saveLocked writes the table, sealed. The caller holds s.mu, so saves
// never interleave.
func (s *state) saveLocked() error {
	if s.save == nil {
		return nil
	}
	plain, err := json.Marshal(familyFile{Version: 1, Families: s.families})
	if err != nil {
		return errSave
	}
	defer clear(plain)
	doc, err := s.seal(plain)
	if err != nil {
		return errSave
	}
	if s.save(doc) != nil {
		return errSave
	}
	s.dirty = false
	return nil
}

// loadFamilies reads the table a Store kept, dropping what has expired. A
// document that is missing, cannot be read or does not open leaves the
// table empty, which refuses every refresh token issued before: the
// gateway fails closed, and the people it served sign in again.
func (g *Gateway) loadFamilies(store Store) {
	g.st.seal = func(plain []byte) ([]byte, error) { return g.cfg.Keys.Seal(sealContext+familyContext, plain) }
	g.st.save = store.Save
	doc, err := store.Load()
	switch {
	case err != nil:
		g.log("the table of approvals could not be read, so every assistant signs in again: %s", err.Error())
		return
	case doc == nil:
		return
	}
	plain, err := g.cfg.Keys.Open(sealContext+familyContext, doc)
	if err != nil {
		g.log("the table of approvals does not open under this gateway's key, so every assistant signs in again")
		return
	}
	defer clear(plain)
	var f familyFile
	if json.Unmarshal(plain, &f) != nil || f.Version != 1 {
		g.log("the table of approvals cannot be read, so every assistant signs in again")
		return
	}
	now := g.now()
	for id, fam := range f.Families {
		if fam != nil && now.Unix() < fam.Expires && len(g.st.families) < maxFamilies {
			g.st.families[id] = fam
		}
	}
}
