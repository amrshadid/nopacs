// SPDX-License-Identifier: Apache-2.0

package secret

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/fault"
)

// TestAddKeyVersion guards a version added to a key file: the old lines stay
// byte for byte, a last line with no end among them; the new
// key is the next version and its own; the file is private as a new one is
// and nothing is left beside it; what the old version sealed opens, and new
// values are sealed under the new one.
func TestAddKeyVersion(t *testing.T) {
	path := filepath.Join(privateDir(t), "key")
	old := keyLine(1, 1) + strings.TrimSuffix(keyLine(4, 2), "\n")
	writePrivate(t, path, []byte(old))
	before, err := LoadKeyFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sealed := mustSeal(t, before, testContext, []byte(testPlaintext))

	keys, err := AddKeyVersion(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := keys.VersionNumbers(); !slices.Equal(got, []uint32{1, 4, 5}) || keys.SealVersion() != 5 {
		t.Errorf("versions %v, sealing with %d; want 1, 4, 5 and 5", got, keys.SealVersion())
	}
	text, err := os.ReadFile(path) //nolint:gosec // G304: the test's own file.
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(text), old+"\n") {
		t.Error("the old lines did not stay as they were")
	}
	if plain, err := keys.Open(testContext, sealed); err != nil || string(plain) != testPlaintext {
		t.Errorf("a value the old version sealed does not open: %v", err)
	}
	if v, ok := SealedVersion(mustSeal(t, keys, testContext, []byte(testPlaintext))); !ok || v != 5 {
		t.Errorf("a new value is sealed under version %d, want 5", v)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 {
		t.Errorf("%d files in the directory, want the key file alone (%v)", len(entries), err)
	}
	if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("the file's mode is %v, want 0600 (%v)", info.Mode(), err)
	}
	again, err := AddKeyVersion(path)
	if err != nil || again.SealVersion() != 6 {
		t.Fatalf("a second version: %v", err)
	}
}

// TestAddKeyVersionNeverLosesTheOldFile guards the moment before the rename:
// the old file is whole under its name, the new one whole beside it and
// private. A process that died there left that new file, which holds every
// key: the next version added removes it.
func TestAddKeyVersionNeverLosesTheOldFile(t *testing.T) {
	path := filepath.Join(privateDir(t), "key")
	old := []byte(keyLine(1, 1))
	writePrivate(t, path, old)
	dir := filepath.Dir(path)
	left := filepath.Join(dir, tempPrefix(path)+"0011223344556677")
	writePrivate(t, left, old)
	seen := false
	fsys := fileSystem{beforeRename: func() {
		seen = true
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, old) { //nolint:gosec // G304: the test's own file.
			t.Errorf("before the rename the key file is not the old one (%v)", err)
		}
		if _, err := os.Stat(left); err == nil {
			t.Error("a file an earlier write left is still there")
		}
		names, err := filepath.Glob(filepath.Join(dir, tempPrefix(path)+"*"))
		if err != nil || len(names) != 1 {
			t.Fatalf("%d new files beside the old one (%v)", len(names), err)
		}
		if keys, err := LoadKeyFile(names[0]); err != nil || keys.SealVersion() != 2 {
			t.Errorf("the new file beside the old one is not whole and private: %v", err)
		}
	}}
	if _, err := fsys.addKeyVersion(path); err != nil {
		t.Fatal(err)
	}
	if !seen {
		t.Fatal("the rename was not reached through its seam")
	}
}

// TestAddKeyVersionReadsBackTheNewFile guards the last look before the old
// file is replaced: a new file that came out cut, without an old key or with
// another key under its version, never takes the old one's place, and
// nothing is left beside it.
func TestAddKeyVersionReadsBackTheNewFile(t *testing.T) {
	old := keyLine(1, 1) + keyLine(2, 2)
	for name, spoiled := range map[string]string{
		"cut":                     old[:len(old)-9],
		"without the new version": old,
		"without an old version":  keyLine(1, 1) + keyLine(3, 3),
		"with an old key changed": keyLine(1, 9) + keyLine(2, 2) + keyLine(3, 3),
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(privateDir(t), "key")
			writePrivate(t, path, []byte(old))
			spoiledIt := false
			fsys := fileSystem{afterWrite: func(tmp string) {
				spoiledIt = true
				if err := os.WriteFile(tmp, []byte(spoiled), 0o600); err != nil {
					t.Fatal(err)
				}
			}}
			keys, err := fsys.addKeyVersion(path)
			if !spoiledIt {
				t.Fatal("the new file was not reached through its seam")
			}
			if err == nil || keys != nil {
				t.Errorf("a new file that does not read back was taken (%v)", err)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != old { //nolint:gosec // G304: the test's own file.
				t.Errorf("the key file is no longer the old one (%v)", err)
			}
			if entries, err := os.ReadDir(filepath.Dir(path)); err != nil || len(entries) != 1 {
				t.Errorf("%d files in the directory, want the key file alone (%v)", len(entries), err)
			}
		})
	}
}

// TestAddKeyVersionRefuses guards what is refused with the file as it was: a
// link in the file's place, a file others may read, a file with no room or
// no version left, and no file.
func TestAddKeyVersionRefuses(t *testing.T) {
	for _, c := range []struct {
		name string
		make func(t *testing.T, path string)
		kind fault.Kind
	}{
		{"a link", func(t *testing.T, path string) {
			target := filepath.Join(privateDir(t), "elsewhere")
			writePrivate(t, target, []byte(keyLine(1, 1)))
			if err := os.Symlink(target, path); err != nil {
				t.Skipf("no symbolic links here: %v", err)
			}
		}, fault.Precondition},
		{"the highest version", func(t *testing.T, path string) { writePrivate(t, path, []byte(keyLine(MaxKeyVersion, 1))) }, fault.Precondition},
		{"no room", func(t *testing.T, path string) {
			var text strings.Builder
			for v := uint32(1); text.Len()+len(keyLine(v, 1)) <= maxKeyFileSize; v++ {
				text.WriteString(keyLine(v, byte(v)))
			}
			writePrivate(t, path, []byte(text.String()))
		}, fault.Precondition},
		{"no file", func(*testing.T, string) {}, fault.NotFound},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(privateDir(t), "key")
			c.make(t, path)
			before, _ := os.ReadFile(path) //nolint:gosec // G304: the test's own file.
			_, err := AddKeyVersion(path)
			if fault.KindOf(err) != c.kind {
				t.Errorf("AddKeyVersion: %v, want the kind %v", err, c.kind)
			}
			if after, _ := os.ReadFile(path); !bytes.Equal(before, after) { //nolint:gosec // G304: the test's own file.
				t.Error("a refusal changed the file")
			}
		})
	}
}

// TestAddKeyVersionSyncFailure guards a directory that cannot be synced: an
// error, so nothing is sealed under a version a power loss may take back;
// and the same when a rotation goes on (SyncKeyFile).
func TestAddKeyVersionSyncFailure(t *testing.T) {
	path := filepath.Join(privateDir(t), "key")
	writePrivate(t, path, []byte(keyLine(1, 1)))
	fsys := fileSystem{syncDir: func(string) error { return errors.New("a disk error") }}
	if keys, err := fsys.addKeyVersion(path); err == nil || keys != nil {
		t.Errorf("a version whose directory is not synced was given out (%v)", err)
	}
	if err := fsys.syncKeyFile(path); err == nil {
		t.Error("a directory that is not synced was taken as synced")
	}
	if err := SyncKeyFile(path); err != nil {
		t.Errorf("SyncKeyFile: %v", err)
	}
}

// rotationRule says what a purpose's key does when a version is added.
type rotationRule string

const (
	// namesItsVersion: what the key made keeps the version beside it and is
	// checked or opened with that version for good.
	namesItsVersion rotationRule = "names its version"
	// staysFirst: the key is the first version's whatever is added.
	staysFirst rotationRule = "stays the first version's"
	// newestOnly: what the key made is taken under the newest version only,
	// whatever version it names. It is good for a short time, grants
	// something to whoever presents it over the network, and is made again
	// by asking again.
	newestOnly rotationRule = "is taken under the newest version only"
)

// rotationRules are the rule of every purpose, with its reason. The question
// each answers is what the holder of an old key file can do with the key over
// the network, reaching neither the database nor a storage: a rotation is
// made because someone may hold one. What is short-lived and grants something
// is newestOnly; what must verify for good names its version. A new purpose
// is given a rule here after its users were read for it.
var rotationRules = map[Purpose]struct {
	rule rotationRule
	why  string
	// made presents what the key of version 1 made to keys, for a purpose
	// that is newestOnly; nil for ConfirmToken, whose token names no version
	// and is compared with the one Derive's key makes.
	made func(keys, old *Keys) error
}{
	AuditSeal:          {rule: namesItsVersion, why: "a checkpoint must verify for good; putting a false one in the log takes the database"},
	Backup:             {rule: namesItsVersion, why: "a backup must open for good; no file is taken over the network"},
	ConfirmToken:       {rule: newestOnly, why: "it confirms a delete; the preview is asked for again"},
	CorrectionRecord:   {rule: namesItsVersion, why: "a record must verify for good; putting a false one in place takes the storage"},
	OwnerRecord:        {rule: namesItsVersion, why: "a record must verify for good; putting a false one in place takes the storage"},
	HoldRecord:         {rule: namesItsVersion, why: "a record must verify for good; putting a false one in place takes the storage"},
	DownloadLink:       {rule: newestOnly, why: "it opens a file in the name of any key whose id is known; a link is made again", made: presentLink},
	AuditURL:           {rule: namesItsVersion, why: "a digest in an audit entry: it grants nothing, and no request is checked against it"},
	RequestFingerprint: {rule: namesItsVersion, why: "a digest the server makes of a request and compares itself: nobody presents one"},
	RetrieveStudy:      {rule: staysFirst, why: "a study is asked for once among the retrieves that have not ended, told by comparing keys the server makes itself: nobody presents one"},
	KeyRequestCode:     {rule: newestOnly, why: "the code makes an admin approve a key, and is told from the request's id; the key is asked for again", made: presentCode},
	KeyRequestDigest:   {rule: newestOnly, why: "what the code is compared with, under the version of its request", made: presentCodeDigest},
	SearchCursor:       {rule: newestOnly, why: "it starts a masked key's list past a sort value that key is never shown; the list is begun again", made: presentCursor},
	MaskDateShift:      {rule: staysFirst, why: "a second shift of a patient's dates beside the first would tell them"},
}

// presentLink, presentCode, presentCodeDigest and presentCursor hand keys
// what old made under its newest version, as a request does.
func presentLink(keys, old *Keys) error {
	_, err := keys.LinkMAC(old.SealVersion(), []byte("link"))
	return err
}

func presentCode(keys, old *Keys) error {
	_, err := keys.RequestCodeMAC(old.SealVersion(), []byte("id"))
	return err
}

func presentCodeDigest(keys, old *Keys) error {
	_, err := keys.RequestDigestMAC(old.SealVersion(), []byte("code"))
	return err
}

func presentCursor(keys, old *Keys) error {
	token, err := old.SealCursor("list", []byte("cursor"))
	if err != nil {
		return err
	}
	_, err = keys.OpenCursor("list", token)
	return err
}

// TestEveryPurposeHasARotationRule guards what a version added to the key
// file does to every derived key: each purpose has a rule here, a new one
// fails until it is given one, and Derive does what the rule says, while the
// key of the version something names stays what it was. What is taken under
// the newest version only is taken from version 1 while that is the newest,
// and refused once version 2 exists.
func TestEveryPurposeHasARotationRule(t *testing.T) {
	one, two := mustKeys(t, keyLine(1, 1)), mustKeys(t, keyLine(1, 1)+keyLine(2, 2))
	for p, label := range labels {
		r, ok := rotationRules[p]
		if !ok {
			t.Errorf("the purpose %s has no rule for a rotation: read what its key makes, and add it", label)
			continue
		}
		if r.why == "" {
			t.Errorf("the rule of %s says no reason", label)
		}
		first, err := one.Derive(p)
		if err != nil {
			t.Fatal(err)
		}
		next, err := two.Derive(p)
		if err != nil {
			t.Fatal(err)
		}
		want := uint32(2)
		if r.rule == staysFirst {
			want = 1
		}
		if next.Version() != want || bytes.Equal(derivedBytes(first), derivedBytes(next)) != (want == 1) {
			t.Errorf("%s %s, but after a rotation its key is version %d's", label, r.rule, next.Version())
		}
		if !bytes.Equal(derivedBytes(first), derivedBytes(mustDerive(t, two, p, 1))) {
			t.Errorf("%s: the key of version 1 is another after a rotation", label)
		}
		if (r.made != nil) != (r.rule == newestOnly && p != ConfirmToken) {
			t.Errorf("%s %s, and what its key makes is not presented here to show it", label, r.rule)
		}
		if r.made == nil {
			continue
		}
		if err := r.made(one, one); err != nil {
			t.Errorf("%s: refused under the newest version: %v", label, err)
		}
		if err := r.made(two, one); err == nil {
			t.Errorf("%s: what version 1 made is taken once version 2 exists", label)
		}
	}
	if len(rotationRules) != len(labels) {
		t.Errorf("%d rules for %d purposes", len(rotationRules), len(labels))
	}
}
