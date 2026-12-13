// SPDX-License-Identifier: Apache-2.0

package pack

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// BagOptions describes one bag (RFC 8493).
type BagOptions struct {
	// Root is the top-level directory holding the bag in the archive, or ""
	// for none. RFC 8493 says nothing of serializing a bag into an archive;
	// one top-level directory is the convention readers expect.
	Root string
	// Time gives Bagging-Date (RFC 8493 2.2.2), as a calendar date in UTC.
	Time time.Time
	// GroupID, Index and Count describe a bag that is one part of several:
	// Bag-Group-Identifier and "Bag-Count: Index of Count" (RFC 8493 2.2.2).
	// They are written when Count is above zero.
	GroupID      string
	Index, Count int
	// Tags are further tag files at the bag's top level: files that describe
	// the payload without being part of it (RFC 8493 2.2.4, 2.2.1). They are
	// archived after the tag manifest and listed in it, so a validator checks
	// them as it checks the other tag files. Their paths are relative to the
	// bag and have no directory; a tag file may not be named as one of the
	// bag's own.
	Tags []Member
}

// BagMembers returns the members of a bag whose payload is the given
// members, in archive order: bagit.txt, bag-info.txt, manifest-sha256.txt,
// tagmanifest-sha256.txt, then every payload file under data/ (RFC 8493 2.1).
// The tag files are generated in memory from the members' SHA-256, so their
// sizes, and the archive's, are known without reading the payload. Paths of
// the payload are relative to the bag; the returned members carry Root and
// "data/" in front. The payload is not modified.
func BagMembers(payload []Member, o BagOptions) ([]Member, error) {
	if o.Count > 0 && (o.Index < 1 || o.Index > o.Count) {
		return nil, fmt.Errorf("pack: bag part %d of %d", o.Index, o.Count)
	}
	if strings.ContainsAny(o.GroupID, "\r\n") {
		return nil, fmt.Errorf("pack: bag group identifier holds a line break")
	}
	root := rootPrefix(o.Root)

	data := make([]Member, len(payload))
	var oxum int64
	var man strings.Builder
	for i, m := range payload {
		if err := m.validate(); err != nil {
			return nil, err
		}
		oxum += m.Size
		fmt.Fprintf(&man, "%x  %s\n", m.SHA256, bagPath("data/"+m.Path))
		data[i] = m
		data[i].Path = root + "data/" + m.Path
	}

	// RFC 8493 2.1.1: exactly these two lines, UTF-8 without a byte order mark.
	bagit := BytesMember(root+"bagit.txt", []byte("BagIt-Version: 1.0\nTag-File-Character-Encoding: UTF-8\n"))

	var info strings.Builder
	if o.Count > 0 && o.GroupID != "" {
		fmt.Fprintf(&info, "Bag-Group-Identifier: %s\n", o.GroupID)
	}
	if o.Count > 0 {
		fmt.Fprintf(&info, "Bag-Count: %d of %d\n", o.Index, o.Count)
	}
	// RFC 8493 2.2.2: Bagging-Date is YYYY-MM-DD; Payload-Oxum is the octet
	// count and the file count of the payload, joined by a dot.
	fmt.Fprintf(&info, "Bagging-Date: %s\n", o.Time.UTC().Format("2006-01-02"))
	fmt.Fprintf(&info, "Payload-Oxum: %s.%d\n", strconv.FormatInt(oxum, 10), len(payload))
	infoM := BytesMember(root+"bag-info.txt", []byte(info.String()))

	manM := BytesMember(root+"manifest-sha256.txt", []byte(man.String()))

	// RFC 8493 2.2.1: the tag manifest lists the other tag files, not itself.
	var tag strings.Builder
	for _, t := range []Member{bagit, infoM, manM} {
		fmt.Fprintf(&tag, "%x  %s\n", t.SHA256, bagPath(strings.TrimPrefix(t.Path, root)))
	}
	extra := make([]Member, len(o.Tags))
	for i, t := range o.Tags {
		if err := t.validate(); err != nil {
			return nil, err
		}
		switch t.Path {
		case "bagit.txt", "bag-info.txt", "manifest-sha256.txt", "tagmanifest-sha256.txt":
			return nil, fmt.Errorf("pack: tag file %q is one of the bag's own", t.Path)
		}
		if strings.Contains(t.Path, "/") {
			return nil, fmt.Errorf("pack: tag file %q is not at the bag's top level", t.Path)
		}
		fmt.Fprintf(&tag, "%x  %s\n", t.SHA256, bagPath(t.Path))
		extra[i] = t
		extra[i].Path = root + t.Path
	}
	tagM := BytesMember(root+"tagmanifest-sha256.txt", []byte(tag.String()))

	out := append([]Member{bagit, infoM, manM, tagM}, extra...)
	out = append(out, data...)
	return out, nil
}

// bagPath percent-encodes the three characters RFC 8493 2.1.3 requires
// encoded in a manifest path: LF, CR and the percent sign itself.
func bagPath(p string) string {
	if !strings.ContainsAny(p, "\r\n%") {
		return p
	}
	r := strings.NewReplacer("%", "%25", "\n", "%0A", "\r", "%0D")
	return r.Replace(p)
}

// PlainManifest is the name of the manifest at the root of a plain archive.
const PlainManifest = "manifest-sha256.txt"

// PlainLayout returns the members of a plain archive: manifest-sha256.txt
// first, in the format `sha256sum -c` reads, then the payload, all under
// Root when it is not empty. The payload is not modified.
func PlainLayout(payload []Member, root string) ([]Member, error) {
	pre := rootPrefix(root)
	out := make([]Member, 0, len(payload)+1)
	out = append(out, Member{}) // the manifest, placed first once made
	var man strings.Builder
	for _, m := range payload {
		if err := m.validate(); err != nil {
			return nil, err
		}
		fmt.Fprintf(&man, "%s%x  %s\n", sumEscapePrefix(m.Path), m.SHA256, sumEscape(m.Path))
		m.Path = pre + m.Path
		out = append(out, m)
	}
	out[0] = BytesMember(pre+PlainManifest, []byte(man.String()))
	return out, nil
}

// sumEscapePrefix and sumEscape follow sha256sum: a line whose name holds a
// backslash or a newline starts with a backslash and writes those two as \\
// and \n, so `sha256sum -c` reads the name back.
func sumEscapePrefix(name string) string {
	if strings.ContainsAny(name, "\\\n") {
		return "\\"
	}
	return ""
}

func sumEscape(name string) string {
	return strings.NewReplacer("\\", "\\\\", "\n", "\\n").Replace(name)
}

func rootPrefix(root string) string {
	if root == "" {
		return ""
	}
	return strings.Trim(root, "/") + "/"
}
