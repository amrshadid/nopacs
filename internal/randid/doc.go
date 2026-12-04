// SPDX-License-Identifier: Apache-2.0

// Package randid makes the archive's random ids, each from the operating
// system's random source, in one of two encodings stated once here: lowercase
// base32 (Alphabet) for the ids people read and type (an audit entry's, a
// catalog row's, a request's), and lowercase hex for the ids of records and
// files whose form is already fixed by what reads them.
//
// Every id it returns is a word a URL, a file name, a shell and
// master.ValidateID all take as they are. The ids carry no secret: a key, a
// webhook secret or a nonce is made where the secret type lives.
//
// It is not part of the core, which draws no randomness: a core rule that
// needs an id is given one.
package randid
