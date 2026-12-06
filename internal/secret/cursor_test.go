// SPDX-License-Identifier: Apache-2.0

package secret

import (
	"bytes"
	"encoding/hex"
	"testing"

	"github.com/amrshadid/nopacs/internal/fault"
)

// TestOpenCursorKnownAnswer guards the sealed token's format against an
// outside implementation: each token was sealed by Python's cryptography
// package (AESGCM over the key HMAC-SHA-256(okm, salt), okm derived by hand
// as knownDerived says, a zero nonce, the header and the context as
// associated data), and OpenCursor opens it to the same bytes.
func TestOpenCursorKnownAnswer(t *testing.T) {
	keys := mustKeys(t, keyLine(1, 1)+keyLine(2, 2))
	for v, sealed := range map[uint32]string{
		1: "0100000001000102030405060708090a0b0c0d0e0f4be9b427d05d3bd5b1afdc5983c60864fcc502502aa5d51698ef0795ad5ab384b48624",
		2: "0100000002000102030405060708090a0b0c0d0e0f6cdf22f8b587eb65f220f615875e5e645b73a1807f8778db7198d8963f059cf34d7df1",
	} {
		raw, err := hex.DecodeString(sealed)
		if err != nil {
			t.Fatal(err)
		}
		got, err := keys.OpenCursor("search/tenant-1", raw)
		if err != nil {
			t.Fatalf("version %d: OpenCursor: %v", v, err)
		}
		if string(got) != "c1 page token bytes" {
			t.Errorf("version %d: opened %q", v, got)
		}
	}
}

// TestSealCursorRoundTrip guards that a sealed token opens to its bytes,
// hides them, carries the key version it was sealed with, and differs each
// time it is sealed (a fresh salt, so a fresh key).
func TestSealCursorRoundTrip(t *testing.T) {
	keys := mustKeys(t, keyLine(1, 1)+keyLine(2, 2))
	plain := []byte("c1 t PATIENT-ID-1234")
	a, err := keys.SealCursor("ctx", plain)
	if err != nil {
		t.Fatal(err)
	}
	b, err := keys.SealCursor("ctx", plain)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(a, b) {
		t.Error("two seals of one token are equal")
	}
	if bytes.Contains(a, []byte("PATIENT-ID")) {
		t.Error("a sealed token shows its bytes")
	}
	if len(a) != len(plain)+CursorOverhead {
		t.Errorf("sealed length %d, want %d", len(a), len(plain)+CursorOverhead)
	}
	if a[0] != cursorFormatV1 || a[4] != 2 {
		t.Errorf("header %x: want format 1, key version 2", a[:5])
	}
	got, err := keys.OpenCursor("ctx", a)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("OpenCursor = %q, %v", got, err)
	}
}

// TestOpenCursorRefuses guards that a token opens only unchanged, for its
// context and under the key file it was sealed with, and that every refusal
// is Invalid with one message: another context, any byte altered, cut
// short, another key file, a version the file does not hold, an empty
// context. A token sealed before a newer version was added still opens.
func TestOpenCursorRefuses(t *testing.T) {
	keys := mustKeys(t, keyLine(1, 1))
	sealed, err := keys.SealCursor("ctx", []byte("token"))
	if err != nil {
		t.Fatal(err)
	}
	refused := func(name string, k *Keys, context string, s []byte) {
		t.Helper()
		got, err := k.OpenCursor(context, s)
		if err == nil || got != nil {
			t.Errorf("%s: opened %q", name, got)
			return
		}
		if fault.KindOf(err) != fault.Invalid || err.Error() != errCursorNotOpened.Error() {
			t.Errorf("%s: err = %v, want the one Invalid refusal", name, err)
		}
	}
	refused("another context", keys, "ctx2", sealed)
	refused("empty context", keys, "", sealed)
	for i := range sealed {
		altered := bytes.Clone(sealed)
		altered[i] ^= 0x01
		refused("byte "+string(rune('0'+i%10))+" altered", keys, "ctx", altered)
	}
	refused("cut short", keys, "ctx", sealed[:len(sealed)-1])
	refused("empty", keys, "ctx", nil)
	refused("another key file", mustKeys(t, keyLine(1, 2)), "ctx", sealed)
	refused("a version the file does not hold", mustKeys(t, keyLine(2, 1)), "ctx", sealed)
	rotated := mustKeys(t, keyLine(1, 1)+keyLine(2, 2))
	if got, err := rotated.OpenCursor("ctx", sealed); err != nil || string(got) != "token" {
		t.Errorf("after a version was added: OpenCursor = %q, %v", got, err)
	}
	if _, err := keys.SealCursor("", []byte("x")); err == nil {
		t.Error("a token was sealed for no context")
	}
	if _, err := keys.SealCursor("ctx", make([]byte, MaxCursorPlaintext+1)); err == nil {
		t.Error("a token past the bound was sealed")
	}
}
