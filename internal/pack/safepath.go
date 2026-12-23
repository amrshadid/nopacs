// SPDX-License-Identifier: Apache-2.0

package pack

import (
	"fmt"
	"strconv"
	"strings"
)

// SafePathVersion identifies the rules of SafeComponent, SafePath and
// UniquePaths. A package's bytes depend on the paths, so a package made under
// one version must be made again under the same version to give the same
// bytes: any change to what these functions return for any input needs a new
// value here, and the value is stored with the package.
//
// Version 2 reserves, at the root of a plain archive, PlainManifest: a payload
// path equal to it is renamed as a collision is. A bag reserves nothing, since
// every payload path of a bag sits under "data/". It also resolves a file whose
// path is another member's folder ("x" and "x/y"): the later member gets the
// collision suffix on the conflicting component. Version 1 left such a pair as
// it was, which no file system can extract.
//
// Version 3 keeps a path whose folder took that suffix within MaxPathLen: the
// folder's name is shortened by what the rest of the path needs, and a later
// member under the renamed folder has its file name shortened to fit.
// Version 2 could give such a path a few bytes past the bound.
//
// Version 4 keeps the letters and digits of every script instead of mapping
// every non-ASCII character to "_" (the rules are at safeComponent4), and
// finds collisions with Unicode's full case folding on the canonical form, as
// APFS and NTFS compare names. Versions 1 to 3 give what they always gave.
//
// A package's member paths are made once, when it is planned, and stored
// with it; a stored package is served from those paths and they are never
// made again, so the version stored beside them names the rules that made
// them and enters the package's entity tag. Version 4's results follow the
// Unicode tables of the Go toolchain and golang.org/x/text the binary is
// built with: a later toolchain may keep a letter assigned after Unicode 15
// that an earlier one maps to "_", which changes only the paths of packages
// planned after it.
const SafePathVersion = 4

// PathRules is a version of the rules of SafeComponent, SafePath and
// UniquePaths, as a package stores it (SafePathVersion). Versions 1 to 3 are
// one rule set, which maps every character outside [A-Za-z0-9._-] to "_";
// version 4 and any version after it the current one. The zero value is the
// current version.
type PathRules int

// unicode reports whether the rules keep letters of every script (version 4
// and after).
func (r PathRules) unicode() bool { return r <= 0 || r >= 4 }

const (
	// MaxComponentLen is the longest path component, in bytes. A UTF-8 name
	// never has fewer bytes than UTF-16 units, so the bound also keeps a name
	// within the 255 units APFS and NTFS allow; an ASCII name of 100 bytes
	// also fits ustar's name field, so a tar needs no pax block for it (a
	// non-ASCII name always takes one, POSIX.1-2001 pax "path").
	MaxComponentLen = 100
	// MaxPathLen is the longest whole path, in bytes: Windows' MAX_PATH of 260
	// leaves room for the folder a person extracts into.
	MaxPathLen = 240
)

// deviceNames are the names Windows reserves, with or without an extension
// (Win32 "Naming a file"). The superscript digits are reserved too.
var deviceNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
	"COM¹": true, "COM²": true, "COM³": true,
	"LPT¹": true, "LPT²": true, "LPT³": true,
}

// SafeComponent turns any value into one path component that is safe to
// extract on Linux, macOS and Windows, under the current rules
// (SafePathVersion; they are described at safeComponent4).
func SafeComponent(s string) string { return PathRules(SafePathVersion).Component(s) }

// Component is SafeComponent under the rules of version r.
func (r PathRules) Component(s string) string {
	if r.unicode() {
		return safeComponent4(s)
	}
	return safeComponent3(s)
}

// safeComponent3 is SafeComponent under versions 1 to 3:
//
//   - every character outside [A-Za-z0-9._-] becomes "_", which removes the
//     Windows reserved characters (< > : " / \ | ? * and controls), "/" and
//     "\" (no value can add a directory or climb out of one), spaces, and
//     every non-ASCII character. Mapping non-ASCII to "_" also means no two
//     spellings of one name (composed and decomposed Unicode, which APFS
//     and HFS+ treat as one file) can both be produced, without a
//     normalization table;
//   - a trailing "." becomes "_" (Windows drops trailing dots and spaces), so
//     "." and ".." become "_" and "__";
//   - an empty result is "_";
//   - a name whose part before the first "." is a Windows device name in any
//     case (NUL, NUL.txt, COM1, COM¹) gets "_" in front;
//   - the result is cut to MaxComponentLen bytes, keeping a final extension of
//     one to seven characters, then the trailing-dot rule is applied again.
func safeComponent3(s string) string {
	reserved := isDevice(s)
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := b.String()
	if reserved {
		out = "_" + out
	}
	if len(out) > MaxComponentLen {
		// Cut the stem, so a ".dcm" or ".txt" a reader or a person goes by
		// survives; an "extension" is a final dot part of 2 to 8 bytes.
		ext := ""
		if i := strings.LastIndexByte(out, '.'); i > 0 && len(out)-i >= 2 && len(out)-i <= 8 {
			ext = out[i:]
		}
		out = out[:MaxComponentLen-len(ext)] + ext
	}
	out = noTrailingDot(out)
	if out == "" {
		return "_"
	}
	return out
}

// isDevice reports whether the part of s before its first "." names a Windows
// device, ignoring case. The test is on the original value so the superscript
// forms are caught before they are mapped to "_".
func isDevice(s string) bool {
	base := s
	if i := strings.IndexByte(s, '.'); i >= 0 {
		base = s[:i]
	}
	// Windows also ignores trailing spaces before the extension.
	return deviceNames[strings.ToUpper(strings.TrimRight(base, " "))]
}

// SafePath joins components made safe by SafeComponent with "/". When the
// path is longer than MaxPathLen the longest components are shortened one
// byte at a time (the last keeps its extension) until it fits; it is an
// error when it cannot. Under version 4 one character with its combining
// marks is removed at a time instead of one byte, so no cut splits a
// character or parts a letter from its marks. The rules are the current ones
// (SafePathVersion).
func SafePath(components ...string) (string, error) {
	return PathRules(SafePathVersion).Path(components...)
}

// Path is SafePath under the rules of version r.
func (r PathRules) Path(components ...string) (string, error) {
	if len(components) == 0 {
		return "", fmt.Errorf("pack: a path needs at least one component")
	}
	parts := make([]string, len(components))
	total := len(components) - 1
	for i, c := range components {
		parts[i] = r.Component(c)
		total += len(parts[i])
	}
	for total > MaxPathLen {
		longest := 0
		for i, p := range parts {
			if len(p) > len(parts[longest]) {
				longest = i
			}
		}
		if !r.unicode() {
			if len(parts[longest]) <= 1 {
				return "", fmt.Errorf("pack: %d components cannot fit in %d bytes", len(parts), MaxPathLen)
			}
			parts[longest] = cutOne(parts[longest], longest == len(parts)-1)
			total--
			continue
		}
		if lastCluster(parts[longest]) == 0 {
			return "", fmt.Errorf("pack: %d components cannot fit in %d bytes", len(parts), MaxPathLen)
		}
		before := len(parts[longest])
		parts[longest] = cutOneCluster(parts[longest], longest == len(parts)-1)
		total -= before - len(parts[longest])
	}
	return strings.Join(parts, "/"), nil
}

// cutOne removes one byte from the end of a component's stem (before the
// extension, for the last component) and keeps the result safe.
func cutOne(p string, keepExt bool) string {
	stem, ext := p, ""
	if i := strings.LastIndexByte(p, '.'); keepExt && i > 0 && len(p)-i <= 8 {
		stem, ext = p[:i], p[i:]
	}
	if len(stem) <= 1 {
		stem, ext = p[:len(p)-1], ""
	} else {
		stem = stem[:len(stem)-1]
	}
	return noTrailingDot(stem + ext)
}

// noTrailingDot replaces each dot at the end of s by "_": Windows drops
// trailing dots, which would make two names one.
func noTrailingDot(s string) string {
	t := strings.TrimRight(s, ".")
	return t + strings.Repeat("_", len(s)-len(t))
}

// UniquePaths resolves, in the order given, every collision among paths made
// by SafePath, as a case-insensitive file system sees them, and returns the
// final paths. Three rules:
//
//   - a directory is spelled as its first use spells it: "Study/a.dcm" then
//     "study/b.dcm" becomes "Study/b.dcm" (on APFS and NTFS they are one
//     folder);
//   - a path equal to an earlier one ignoring case gets "-2", "-3", ... before
//     its last extension, the first number whose result is unused, and the
//     stem is shortened when needed to stay within MaxPathLen;
//   - a name that is a file in one path and a folder in another cannot both be
//     extracted ("x" and "x/y"): the later member's component gets the suffix,
//     as a collision does, so "x" then "x/y" gives "x" and "x-2/y", and "x/y"
//     then "x" gives "x/y" and "x-2". Every later member under the renamed
//     folder follows it.
//
// Under version 4 "ignoring case" is Unicode's full case folding of the
// canonical form, so "É" and "é", "Ω" and "ω", "Straße" and "STRASSE" are one
// name, as APFS (case-insensitive and normalization-insensitive) and NTFS
// may see them; a shortened stem is cut between characters, never inside one
// or between a letter and its marks. Versions 1 to 3 fold ASCII case only
// (strings.ToLower), which is all their paths hold.
//
// The first of a set of colliding paths is unchanged, so the same input gives
// the same output on every run. The rules are the current ones
// (SafePathVersion).
func UniquePaths(paths []string) []string { return UniquePathsAvoiding(nil, paths) }

// UniquePathsAvoiding is UniquePaths for a set that shares its folder with
// files the layout adds: each reserved path is taken before the first of
// paths, so a path equal to one (in any case) gets the suffix and never
// shadows the layout's own file. Version 2 reserves PlainManifest for the
// plain layout; the bag's tag files cannot collide, as its payload sits under
// data/.
func UniquePathsAvoiding(reserved, paths []string) []string {
	return PathRules(SafePathVersion).UniqueAvoiding(reserved, paths)
}

// Unique is UniquePaths under the rules of version r.
func (r PathRules) Unique(paths []string) []string { return r.UniqueAvoiding(nil, paths) }

// UniqueAvoiding is UniquePathsAvoiding under the rules of version r.
func (r PathRules) UniqueAvoiding(reserved, paths []string) []string {
	fold := strings.ToLower
	if r.unicode() {
		fold = newNameFolder()
	}
	suffixed := suffixedBytes
	if r.unicode() {
		suffixed = suffixedClusters
	}
	dirs := make(map[string]string) // folded directory path, "a/b/" -> its spelling
	taken := make(map[string]bool)  // folded full path of a file
	for _, res := range reserved {
		taken[fold(res)] = true
	}
	// used says a name is a file or a folder already, in any case.
	used := func(folded string) bool { _, dir := dirs[folded+"/"]; return taken[folded] || dir }
	out := make([]string, len(paths))
	for i, p := range paths {
		comps := strings.Split(p, "/")
		prefix, foldedPrefix := "", ""
		for j := 0; j < len(comps)-1; j++ {
			folded := foldedPrefix + fold(comps[j])
			foldedPrefix = folded + "/"
			spelled, ok := dirs[foldedPrefix]
			if !ok {
				name := comps[j]
				// A file of this name came first: the folder takes the suffix,
				// within what the rest of this path leaves of MaxPathLen, so
				// the longer folder never pushes the whole path past it.
				rest := len(p) - (len(strings.Join(comps[:j+1], "/")))
				for n := 2; taken[fold(prefix+name)]; n++ {
					name = suffixed(comps[j], "-"+strconv.Itoa(n), MaxPathLen-len(prefix)-rest)
				}
				spelled = prefix + name + "/"
				dirs[foldedPrefix] = spelled
				if name != comps[j] {
					// The new name is a folder from now on, so a later file of
					// that name is renamed instead of shadowing it.
					if _, ok := dirs[fold(spelled)]; !ok {
						dirs[fold(spelled)] = spelled
					}
				}
			}
			prefix = spelled
		}
		name := comps[len(comps)-1]
		if len(prefix)+len(name) > MaxPathLen {
			// A folder renamed for an earlier member made this path longer:
			// its file name is shortened to fit, keeping its extension.
			name = suffixed(name, "", MaxPathLen-len(prefix))
		}
		cand := prefix + name
		for n := 2; used(fold(cand)); n++ {
			cand = prefix + suffixed(name, "-"+strconv.Itoa(n), MaxPathLen-len(prefix))
		}
		taken[fold(cand)] = true
		out[i] = cand
	}
	return out
}

// splitExt splits name before its last extension: a final dot part of at
// most 8 bytes that is not the whole name.
func splitExt(name string) (stem, ext string) {
	if i := strings.LastIndexByte(name, '.'); i > 0 && len(name)-i <= 8 {
		return name[:i], name[i:]
	}
	return name, ""
}

// suffixedBytes puts suffix before the last extension of name, shortening the
// stem by bytes so the whole is at most limit bytes (versions 1 to 3, whose
// names are ASCII).
func suffixedBytes(name, suffix string, limit int) string {
	stem, ext := splitExt(name)
	if over := len(stem) + len(suffix) + len(ext) - min(limit, MaxComponentLen); over > 0 {
		stem = stem[:max(len(stem)-over, 1)]
	}
	return stem + suffix + ext
}

// suffixedClusters is suffixedBytes for names of any script: the stem is cut
// between characters, a letter kept with its marks, and keeps at least its
// first character. A cut name has the trailing-dot and device rules applied
// again (finish4): "CONab.dcm" cut to "CON.dcm", or "qqqq.dddddddddd" (no
// extension of at most 8 bytes) cut to "qqqq.", would otherwise be a device
// or lose its dot on Windows. When the device prefix takes the name past the
// bound, one more character is cut.
func suffixedClusters(name, suffix string, limit int) string {
	stem, ext := splitExt(name)
	lim := min(limit, MaxComponentLen)
	over := len(stem) + len(suffix) + len(ext) - lim
	if over <= 0 {
		return stem + suffix + ext
	}
	first := firstCluster(stem)
	keep := max(clusterCut(stem, len(stem)-over), first)
	for {
		out := finish4(stem[:keep] + suffix + ext)
		if len(out) <= lim || keep <= first {
			return out
		}
		keep = max(lastCluster(stem[:keep]), first)
	}
}
