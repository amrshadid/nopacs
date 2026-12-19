// SPDX-License-Identifier: Apache-2.0

package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"

	"github.com/amrshadid/nopacs/internal/fault"
)

// cursorFormatV1 is the first byte of every sealed page token. A later
// format takes a new byte, so a token always says how it is to be opened.
const cursorFormatV1 = 0x01

// cursorSaltSize is the length of a sealed token's random salt: 128 bits,
// so two tokens draw the same salt, and so the same key, with a chance of
// about 2^-64 after 2^32 tokens (the birthday bound), far below what NIST
// SP 800-38D 8 asks of a key and nonce pair.
const cursorSaltSize = 16

// cursorHeaderSize is the format byte, the 4-byte key version and the salt.
const cursorHeaderSize = 1 + 4 + cursorSaltSize

// cursorTagSize is the length of the GCM tag behind the ciphertext.
const cursorTagSize = 16

// MaxCursorPlaintext bounds what SealCursor seals and so what OpenCursor
// reads: the bytes of the longest database cursor, whose base64 form is at
// most 1,536 characters (1,536 x 3/4 = 1,152). Sealed, it is 1,152 + 37 =
// 1,189 bytes, 1,586 in unpadded base64: within a search's page token bound
// of 2 KiB.
const MaxCursorPlaintext = 1152

// CursorOverhead is how many bytes SealCursor adds to a plaintext: the
// header (format, key version, salt) and the GCM tag.
const CursorOverhead = cursorHeaderSize + cursorTagSize

// errCursorNotOpened is the one error OpenCursor returns, whatever the
// reason, so a forged token learns nothing of which part to fix next.
var errCursorNotOpened = fault.New(fault.Invalid, "secret: a sealed page token does not open")

// SealCursor seals the bytes of a page token for the given context with the
// installation key's highest version, and returns:
//
//	format (1 byte, 0x01) | key version (4 bytes, big-endian) | salt (16 random bytes) |
//	AES-256-GCM ciphertext and 16-byte tag
//
// The token's own key is HMAC-SHA-256 (RFC 2104) of the salt under the key
// derived for SearchCursor from that version, and its nonce is twelve zero
// bytes: each key seals one token, so a nonce is never used twice under a
// key, however many tokens the server makes (NIST SP 800-38D 8.2 asks the
// pair to be unique; a random nonce under one key would bound the tokens to
// 2^32, section 8.3, which a busy server could pass). The header and the
// context are authenticated, not encrypted: OpenCursor must be given the
// same context, so a token made for one list, tenant or order does not open
// for another. An empty context is refused, since it would bind the token to
// nothing.
func (k *Keys) SealCursor(context string, plaintext []byte) ([]byte, error) {
	if context == "" {
		return nil, fault.New(fault.Internal, "secret: a page token must be sealed for a context")
	}
	if len(plaintext) > MaxCursorPlaintext {
		return nil, fault.New(fault.Internal, "secret: a page token's cursor is at most 1,152 bytes")
	}
	version := k.SealVersion()
	var salt [cursorSaltSize]byte
	if _, err := rand.Read(salt[:]); err != nil {
		return nil, fault.Wrap(fault.Internal, err, "secret: no random salt")
	}
	aead, err := k.cursorAEAD(version, salt[:])
	if err != nil {
		return nil, err
	}
	out := make([]byte, cursorHeaderSize, cursorHeaderSize+len(plaintext)+cursorTagSize)
	out[0] = cursorFormatV1
	binary.BigEndian.PutUint32(out[1:5], version)
	copy(out[5:cursorHeaderSize], salt[:])
	var nonce [12]byte
	return aead.Seal(out, nonce[:], plaintext, additionalData(out[:cursorHeaderSize], context)), nil
}

// OpenCursor returns the bytes of a page token SealCursor made for the same
// context with the newest key version k holds (see onlyNewest: a token
// someone made under a version they saw could ask a masked key's search for
// what lies past a sort value it is never shown). A token of another format
// or version, made with another key file or for another context, altered or
// cut short, fails with kind Invalid and one fixed message, and never returns
// part of a plaintext.
func (k *Keys) OpenCursor(context string, sealed []byte) ([]byte, error) {
	if context == "" || len(sealed) < CursorOverhead || len(sealed) > CursorOverhead+MaxCursorPlaintext || sealed[0] != cursorFormatV1 {
		return nil, errCursorNotOpened
	}
	version := binary.BigEndian.Uint32(sealed[1:5])
	if k.onlyNewest(version) != nil {
		return nil, errCursorNotOpened
	}
	aead, err := k.cursorAEAD(version, sealed[5:cursorHeaderSize])
	if err != nil {
		return nil, errCursorNotOpened
	}
	var nonce [12]byte
	plaintext, err := aead.Open(nil, nonce[:], sealed[cursorHeaderSize:], additionalData(sealed[:cursorHeaderSize], context))
	if err != nil {
		return nil, errCursorNotOpened
	}
	return plaintext, nil
}

// cursorAEAD returns the AES-256-GCM of one token: its key is HMAC-SHA-256
// of salt under the key derived for SearchCursor from version, made for the
// call and cleared after it, so neither key leaves the package.
func (k *Keys) cursorAEAD(version uint32, salt []byte) (cipher.AEAD, error) {
	d, err := k.DeriveVersion(SearchCursor, version)
	if err != nil {
		return nil, err
	}
	dd, err := d.need(SearchCursor)
	if err != nil {
		return nil, err
	}
	key := hmacSHA256(dd.key, salt)
	clear(dd.key[:])
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "secret: a page token's key is not an AES key")
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "secret: a page token's key is not an AES key")
	}
	return aead, nil
}
