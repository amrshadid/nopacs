// SPDX-License-Identifier: Apache-2.0

package blobtest

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/fault"
)

// conditional returns the store as a blob.Conditional when the driver
// declares it, failing the test when it declares it and is not one, and
// skipping the test when it does not declare it or is marked as a server
// that does not enforce conditions (testConditionalRefused tests that).
func (e *env) conditional() blob.Conditional {
	e.Helper()
	if !e.d.Conditional {
		e.Skip("the driver does not declare conditional writes")
	}
	if e.d.NonEnforcing {
		e.Skip("the driver is marked as a server that does not enforce conditional writes; ConditionalRefused tests the refusal")
	}
	c, ok := e.s.(blob.Conditional)
	if !ok {
		e.Fatal("the driver declares conditional writes and its store is not a blob.Conditional")
	}
	return c
}

// putIf writes data under the condition. A storage that says it does not
// enforce conditions fails the test, since the driver was not marked as one
// that does not: a skip here would let a server that cannot hold the contract
// pass unseen.
func (e *env) putIf(c blob.Conditional, key string, data []byte, current blob.Version) (blob.Written, error) {
	e.Helper()
	w, err := c.PutIf(e.ctx, key, bytes.NewReader(data), current)
	if errors.Is(err, blob.ErrConditionalUnsupported) {
		e.Fatalf("the storage does not enforce conditional writes and the driver is not marked as one that does not: %v", err)
	}
	return w, err
}

// mustPutIf is putIf, failing on an error.
func (e *env) mustPutIf(c blob.Conditional, key string, data []byte, current blob.Version) {
	e.Helper()
	w, err := e.putIf(c, key, data, current)
	if err != nil {
		e.Fatalf("PutIf(%q, %q) = %v", key, current, err)
	}
	if w.Size != int64(len(data)) {
		e.Fatalf("PutIf(%q) says it wrote %d bytes, want %d", key, w.Size, len(data))
	}
}

// refused checks that err is the refusal of a PutIf whose condition failed.
func (e *env) refused(err error, what string) {
	e.Helper()
	if err == nil || fault.KindOf(err) != fault.Precondition || !errors.Is(err, blob.ErrVersionChanged) {
		e.Fatalf("%s = %v, want a Precondition error with blob.ErrVersionChanged", what, err)
	}
}

// holds checks that key holds exactly want.
func (e *env) holds(key string, want []byte) {
	e.Helper()
	r, err := e.s.Read(e.ctx, key, 0, -1)
	if err != nil {
		e.Fatalf("Read(%q): %v", key, err)
	}
	got, err := io.ReadAll(r)
	_ = r.Close() // The bytes are checked next.
	if err != nil || !bytes.Equal(got, want) {
		e.Fatalf("%q holds %d bytes (%v), want the %d bytes written", key, len(got), err, len(want))
	}
}

// testConditionalPut guards the conditions of PutIf: a key that holds nothing
// is created only by NoVersion, once; an object is replaced only by the
// version read, once; a version that is out of date or an object that was
// deleted refuses the write and leaves the object as it was.
func testConditionalPut(e *env) {
	c := e.conditional()
	const key = "cas/record"
	v, err := c.Version(e.ctx, key)
	if err != nil || v != blob.NoVersion {
		e.Fatalf("Version of a key that holds nothing = %q, %v, want NoVersion", v, err)
	}
	// A stale version cannot create an object that is not there.
	_, err = e.putIf(c, key, []byte("never"), blob.Version(`"deadbeef"`))
	e.refused(err, "PutIf with a version on a key that holds nothing")
	if _, err := e.s.Stat(e.ctx, key); fault.KindOf(err) != fault.NotFound {
		e.Fatalf("a refused PutIf left an object: Stat = %v", err)
	}
	e.mustPutIf(c, key, []byte("one"), blob.NoVersion)
	e.holds(key, []byte("one"))
	_, err = e.putIf(c, key, []byte("two"), blob.NoVersion)
	e.refused(err, "a second create-if-absent")
	e.holds(key, []byte("one"))

	v1, err := c.Version(e.ctx, key)
	if err != nil || v1 == blob.NoVersion {
		e.Fatalf("Version of an object = %q, %v, want a version", v1, err)
	}
	if again, err := c.Version(e.ctx, key); err != nil || again != v1 {
		e.Fatalf("Version twice with no write between = %q then %q (%v), want the same", v1, again, err)
	}
	e.mustPutIf(c, key, []byte("two"), v1)
	e.holds(key, []byte("two"))
	v2, err := c.Version(e.ctx, key)
	if err != nil || v2 == v1 || v2 == blob.NoVersion {
		e.Fatalf("Version after a write of other bytes = %q (was %q), %v, want another version", v2, v1, err)
	}
	_, err = e.putIf(c, key, []byte("three"), v1)
	e.refused(err, "PutIf with the version before the last write")
	e.holds(key, []byte("two"))

	// A plain Put changes the version too: the writer that read before it is
	// refused.
	e.put(key, []byte("plain"))
	_, err = e.putIf(c, key, []byte("four"), v2)
	e.refused(err, "PutIf with the version before a plain Put")
	e.holds(key, []byte("plain"))

	v3, err := c.Version(e.ctx, key)
	if err != nil {
		e.Fatal(err)
	}
	if err := e.s.Delete(e.ctx, key); err != nil {
		e.Fatal(err)
	}
	_, err = e.putIf(c, key, []byte("five"), v3)
	e.refused(err, "PutIf with the version of an object deleted since")
	e.mustPutIf(c, key, []byte("six"), blob.NoVersion)
	e.holds(key, []byte("six"))

	// ReadVersioned gives the bytes with the version that guards them.
	b, vr, err := blob.ReadVersioned(e.ctx, e.s, key)
	if err != nil || string(b) != "six" {
		e.Fatalf("ReadVersioned = %q, %v", b, err)
	}
	if now, err := c.Version(e.ctx, key); err != nil || now != vr {
		e.Fatalf("ReadVersioned's version %q is not the object's %q (%v)", vr, now, err)
	}
	if b, vr, err := blob.ReadVersioned(e.ctx, e.s, "cas/absent"); err != nil || b != nil || vr != blob.NoVersion {
		e.Fatalf("ReadVersioned of an absent key = %q, %q, %v, want nothing and NoVersion", b, vr, err)
	}
}

// testConditionalRefusals guards the inputs a conditional write refuses
// before it changes anything: a key that is not valid, an object over
// blob.MaxConditionalBytes, and a reader that fails midway.
func testConditionalRefusals(e *env) {
	c := e.conditional()
	for _, k := range BadKeys()[:12] {
		_, err := c.PutIf(e.ctx, k, strings.NewReader("x"), blob.NoVersion)
		if fault.KindOf(err) != fault.Invalid {
			e.Fatalf("PutIf(%q) = %v, want Invalid", k, err)
		}
		if _, err := c.Version(e.ctx, k); fault.KindOf(err) != fault.Invalid {
			e.Fatalf("Version(%q) = %v, want Invalid", k, err)
		}
	}
	_, err := e.putIf(c, "cas/big", make([]byte, blob.MaxConditionalBytes+1), blob.NoVersion)
	if fault.KindOf(err) != fault.Invalid {
		e.Fatalf("PutIf of one byte over the bound = %v, want Invalid", err)
	}
	if _, err := e.s.Stat(e.ctx, "cas/big"); fault.KindOf(err) != fault.NotFound {
		e.Fatalf("a refused PutIf left an object: Stat = %v", err)
	}
	e.mustPutIf(c, "cas/limit", make([]byte, blob.MaxConditionalBytes), blob.NoVersion)

	boom := errors.New("the input failed")
	_, err = c.PutIf(e.ctx, "cas/failed", io.MultiReader(strings.NewReader("part"), failingReader{boom}), blob.NoVersion)
	if err == nil || !errors.Is(err, boom) {
		e.Fatalf("PutIf whose input failed = %v, want the input's error", err)
	}
	if _, err := e.s.Stat(e.ctx, "cas/failed"); fault.KindOf(err) != fault.NotFound {
		e.Fatalf("a PutIf whose input failed left an object: Stat = %v", err)
	}
}

// failingReader fails every read with err.
type failingReader struct{ err error }

func (f failingReader) Read([]byte) (int, error) { return 0, f.err }

// testConditionalRace guards the point of the primitive: writers that all
// read the same version and write at once cannot all win. Of many creators of
// a key that holds nothing, exactly one succeeds; of many replacers of one
// version, exactly one succeeds; the object after each round is the winner's
// bytes, whole, and every loser is refused as a precondition failure.
func testConditionalRace(e *env) {
	c := e.conditional()
	const writers = 16
	// Each round's bytes differ from every other round's: an object rewritten
	// with the bytes it already holds may keep its version.
	round := 0
	race := func(key string, current blob.Version) (winner int) {
		e.Helper()
		round++
		text := func(w int) string { return fmt.Sprintf("round %d writer %02d", round, w) }
		var wg sync.WaitGroup
		results := make([]error, writers)
		start := make(chan struct{})
		for w := range writers {
			wg.Go(func() {
				<-start
				_, results[w] = c.PutIf(e.ctx, key, strings.NewReader(text(w)), current)
			})
		}
		close(start)
		wg.Wait()
		winner = -1
		for w, err := range results {
			switch {
			case err == nil && winner >= 0:
				e.Fatalf("%s: writers %d and %d both won", key, winner, w)
			case err == nil:
				winner = w
			case errors.Is(err, blob.ErrConditionalUnsupported):
				e.Fatalf("the storage does not enforce conditional writes and the driver is not marked as one that does not: %v", err)
			case fault.KindOf(err) != fault.Precondition || !errors.Is(err, blob.ErrVersionChanged):
				e.Fatalf("%s: writer %d lost with %v, want a Precondition error with blob.ErrVersionChanged", key, w, err)
			}
		}
		if winner < 0 {
			e.Fatalf("%s: no writer won", key)
		}
		e.holds(key, []byte(text(winner)))
		return winner
	}
	for i := range 3 {
		race(fmt.Sprintf("cas/create-%d", i), blob.NoVersion)
	}
	const key = "cas/replace"
	e.mustPutIf(c, key, []byte("start"), blob.NoVersion)
	for range 3 {
		v, err := c.Version(e.ctx, key)
		if err != nil {
			e.Fatal(err)
		}
		race(key, v)
	}
}

// testConditionalRefused guards a store on a storage that does not enforce
// conditions, which only a driver marked NonEnforcing runs: PutIf is refused
// as Unavailable with blob.ErrConditionalUnsupported and writes nothing, and
// Version still answers.
func testConditionalRefused(e *env) {
	if !e.d.NonEnforcing {
		e.Skip("the driver is not marked as a server that does not enforce conditional writes")
	}
	c, ok := e.s.(blob.Conditional)
	if !ok {
		e.Fatal("the store is not a blob.Conditional")
	}
	_, err := c.PutIf(e.ctx, "cas/refused", bytes.NewReader([]byte("x")), blob.NoVersion)
	if fault.KindOf(err) != fault.Unavailable || !errors.Is(err, blob.ErrConditionalUnsupported) {
		e.Fatalf("PutIf on a storage that does not enforce conditions = %v, want Unavailable with blob.ErrConditionalUnsupported", err)
	}
	if _, err := e.s.Stat(e.ctx, "cas/refused"); fault.KindOf(err) != fault.NotFound {
		e.Fatalf("a refused PutIf left an object: Stat = %v", err)
	}
	if v, err := c.Version(e.ctx, "cas/refused"); err != nil || v != blob.NoVersion {
		e.Fatalf("Version = %q, %v, want NoVersion", v, err)
	}
}
