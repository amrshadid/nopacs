// SPDX-License-Identifier: Apache-2.0

package pack

import (
	"fmt"
	"strings"
	"testing"
)

// TestBagTagFilesAreListedInTheTagManifestOnly guards the extra tag files of a
// bag (RFC 8493 2.2.4, 2.2.1): they come after the tag manifest, are listed in
// it with their digests, and are not in the payload manifest or the
// Payload-Oxum; a name that is one of the bag's own, or one in a directory, is
// refused.
func TestBagTagFilesAreListedInTheTagManifestOnly(t *testing.T) {
	pm := withSHA(payloadFiles(2, 50))
	tag := BytesMember("metadata.csv", []byte("a,b\r\n1,2\r\n"))
	bag, err := BagMembers(pm, BagOptions{Root: "bag", Time: testTime, Tags: []Member{tag}})
	if err != nil {
		t.Fatal(err)
	}
	text := func(i int) string { return string(readAll(t, readerOf(t, bag[i]))) }
	if bag[3].Path != "bag/tagmanifest-sha256.txt" || bag[4].Path != "bag/metadata.csv" || !strings.HasPrefix(bag[5].Path, "bag/data/") {
		t.Fatalf("order: %v %v %v", bag[3].Path, bag[4].Path, bag[5].Path)
	}
	if want := fmt.Sprintf("%x  metadata.csv\n", tag.SHA256); !strings.Contains(text(3), want) {
		t.Errorf("tag manifest lacks %q:\n%s", want, text(3))
	}
	if strings.Contains(text(2), "metadata.csv") || !strings.Contains(text(1), "Payload-Oxum: 101.2") {
		t.Errorf("the tag file is in the payload manifest or its Oxum:\n%s\n%s", text(2), text(1))
	}
	for _, name := range []string{"bagit.txt", "tagmanifest-sha256.txt", "sub/x.txt"} {
		if _, err := BagMembers(pm, BagOptions{Tags: []Member{BytesMember(name, []byte("x"))}}); err == nil {
			t.Errorf("tag file %q was accepted", name)
		}
	}
}
