// SPDX-License-Identifier: Apache-2.0

package secret

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/fileerr"
)

// VersionNumbers returns the key versions k holds, lowest first.
func (k *Keys) VersionNumbers() []uint32 {
	r := k.ring()
	if r == nil {
		return nil
	}
	out := make([]uint32, 0, len(r.aeads))
	for v := range r.aeads {
		out = append(out, v)
	}
	slices.Sort(out)
	return out
}

// SealedVersion returns the key version the header of a sealed value names,
// and false for bytes that are not a sealed value's. It opens nothing: the
// header is authenticated only by Open.
func SealedVersion(sealed []byte) (uint32, bool) {
	if len(sealed) < headerSize+overhead || sealed[0] != formatV1 {
		return 0, false
	}
	return binary.BigEndian.Uint32(sealed[1:headerSize]), true
}

// AddKeyVersion adds one new random key to the key file at path, under the
// version after its highest, and returns the keys the file then holds. Every
// line the file held stays as it was, so what any version sealed or signed
// still opens and verifies.
//
// The new file is written whole beside the old one, with the narrowest
// permission the system has, synced, read back and compared, and only then
// renamed over it, so at every moment the name holds the old file or the new
// one, both whole. A nil error means the new file is on the disk under its
// name; on any error nothing may be sealed under the new version, since the
// name may hold the old file after a power loss.
//
// A path that is a symbolic link is refused: the rename would replace the
// link and leave the file it names as it was. The caller makes sure nothing
// else writes the file meanwhile (the data directory's lock).
func AddKeyVersion(path string) (*Keys, error) { return system.addKeyVersion(path) }

// addKeyVersion is AddKeyVersion on fsys.
func (fsys fileSystem) addKeyVersion(path string) (*Keys, error) {
	text, err := fsys.readKeyText(path)
	if err != nil {
		return nil, err
	}
	defer clear(text)
	old, err := parseKeyText(text, path)
	if err != nil {
		return nil, err
	}
	if info, err := os.Lstat(path); err != nil {
		return nil, fault.Wrap(fault.Internal, err, "secret: the key file "+path+" cannot be checked"+fileerr.Why(err))
	} else if !info.Mode().IsRegular() {
		return nil, fault.New(fault.Precondition, "secret: "+path+" is a link to the key file, not the file itself, and a rotation replaces the file; "+
			"put the file itself there. Nothing was changed")
	}
	if old.SealVersion() >= MaxKeyVersion {
		return nil, fault.New(fault.Precondition, "secret: the key file "+path+" holds the highest version there is; nothing was changed")
	}
	next := old.SealVersion() + 1
	line, err := newKeyLine(next)
	if err != nil {
		return nil, err
	}
	defer clear(line)
	// The old lines byte for byte, the last one ended when it was not.
	whole := make([]byte, 0, len(text)+1+len(line))
	whole = append(whole, text...)
	if whole[len(whole)-1] != '\n' {
		whole = append(whole, '\n')
	}
	whole = append(whole, line...)
	defer clear(whole)
	if len(whole) > maxKeyFileSize {
		return nil, fault.New(fault.Precondition, "secret: the key file "+path+" has no room for another version ("+
			strconv.Itoa(maxKeyFileSize)+" bytes at most); nothing was changed")
	}

	dir := filepath.Dir(path)
	if err := removeLeftTemps(dir, path); err != nil {
		return nil, err
	}
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return nil, fault.Wrap(fault.Internal, err, "secret: no random name could be made")
	}
	tmp := filepath.Join(dir, tempPrefix(path)+hex.EncodeToString(suffix))
	// Gone already once it has been renamed.
	defer func() { _ = os.Remove(tmp) }()
	if err := writeKeyText(tmp, whole); err != nil {
		return nil, fault.Wrap(fault.Internal, err, "secret: the new key file cannot be written beside "+path+fileerr.Why(err)+"; nothing was changed")
	}
	if fsys.afterWrite != nil {
		fsys.afterWrite(tmp)
	}
	// Read back before it takes the old file's place: a file that does not
	// hold every old key would lose what only that key opens.
	if written, err := fsys.loadKeyFile(tmp); err != nil || !written.extends(old, next) {
		return nil, fault.New(fault.Internal, "secret: the new key file written beside "+path+" does not read back as it was written; nothing was changed")
	}
	if fsys.beforeRename != nil {
		fsys.beforeRename()
	}
	if err := os.Rename(tmp, path); err != nil {
		return nil, fault.Wrap(fault.Internal, err, "secret: the new key file cannot take the place of "+path+fileerr.Why(err)+
			"; the old file is in place and nothing was changed. A key file mounted as a file of its own cannot be replaced: mount its directory")
	}
	sync := syncDir
	if fsys.syncDir != nil {
		sync = fsys.syncDir
	}
	if err := sync(dir); err != nil {
		return nil, fault.Wrap(fault.Internal, err, "secret: the key file "+path+" holds its new version, but its directory could not be synced, "+
			"so after a power loss the old file may be back; nothing was sealed under the new version. Check the disk, then rotate again")
	}
	keys, err := fsys.loadKeyFile(path)
	if err != nil {
		return nil, err
	}
	if !keys.extends(old, next) {
		return nil, fault.New(fault.Internal, "secret: the key file "+path+" was changed by something else while its new version was added; nothing was sealed under it")
	}
	return keys, nil
}

// SyncKeyFile flushes the directory of the key file at path to the disk, so
// the file now under that name is there after a power loss. A rotation that
// goes on after one was stopped calls it before it seals anything: the
// process may have ended between the rename and its own sync.
func SyncKeyFile(path string) error { return system.syncKeyFile(path) }

// syncKeyFile is SyncKeyFile on fsys.
func (fsys fileSystem) syncKeyFile(path string) error {
	sync := syncDir
	if fsys.syncDir != nil {
		sync = fsys.syncDir
	}
	if err := sync(filepath.Dir(path)); err != nil {
		return fault.Wrap(fault.Internal, err, "secret: the directory of the key file "+path+" could not be synced; nothing was sealed under its newest version. Check the disk, then rotate again")
	}
	return nil
}

// extends reports whether k holds every version old holds, with the same
// key, and next as its highest and only other one. Keys are compared by
// what is extracted from them, in constant time.
func (k *Keys) extends(old *Keys, next uint32) bool {
	r, o := k.ring(), old.ring()
	if r == nil || o == nil || r.sealVersion != next || len(r.prks) != len(o.prks)+1 {
		return false
	}
	for v, prk := range o.prks {
		same, ok := r.prks[v]
		if !ok || subtle.ConstantTimeCompare(prk[:], same[:]) != 1 {
			return false
		}
	}
	return true
}

// removeLeftTemps removes the files a process killed while it wrote a key
// file at path left beside it: each may hold every key. None was ever the
// key file, so nothing was sealed under a version only such a file holds.
func removeLeftTemps(dir, path string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fault.Wrap(fault.Internal, err, "secret: the directory "+dir+" cannot be read"+fileerr.Why(err))
	}
	for _, e := range entries {
		if !e.Type().IsRegular() || !strings.HasPrefix(e.Name(), tempPrefix(path)) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fault.Wrap(fault.Internal, err, "secret: "+filepath.Join(dir, e.Name())+", left by an interrupted write of the key file, cannot be removed"+fileerr.Why(err))
		}
	}
	return nil
}
