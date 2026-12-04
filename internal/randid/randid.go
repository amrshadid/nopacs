// SPDX-License-Identifier: Apache-2.0

package randid

import (
	"crypto/rand"
	"encoding/base32"
	"encoding/hex"
)

// Alphabet is the base32 id's alphabet: a to z, then 2 to 7. Every five bits
// are one character, so 10 random bytes are exactly 16 characters and 16
// bytes are 26.
const Alphabet = "abcdefghijklmnopqrstuvwxyz234567"

// encoding is Alphabet without padding: an id holds no "=", which a URL's
// query and a shell word would each have to quote.
var encoding = base32.NewEncoding(Alphabet).WithPadding(base32.NoPadding)

// Base32 returns n random bytes in Alphabet, ceil(8n/5) characters.
func Base32(n int) string { return encoding.EncodeToString(random(n)) }

// Hex returns n random bytes in lowercase hex, 2n characters.
func Hex(n int) string { return hex.EncodeToString(random(n)) }

// ID returns a new id of 128 random bits in Alphabet, 26 characters: ids made
// by any number of servers on one master do not collide.
func ID() string { return Base32(16) }

// random returns n bytes from the operating system's random source. Since Go
// 1.24 crypto/rand.Read never returns an error: on a system whose source
// fails it ends the program rather than answer bytes that are not random, so
// an id is never made from zeros.
func random(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}
