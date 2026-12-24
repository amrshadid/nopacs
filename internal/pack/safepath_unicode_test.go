// SPDX-License-Identifier: Apache-2.0

package pack

import (
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// TestSafeComponentKeepsLettersOfEveryScript guards the reason for version
// 4: a value in Cyrillic, CJK, accented Latin, Arabic, Hebrew or Devanagari
// keeps its letters, digits and marks, and a composed and a decomposed
// spelling of one name give one result (NFC, Unicode UAX #15).
func TestSafeComponentKeepsLettersOfEveryScript(t *testing.T) {
	if SafePathVersion != 4 {
		t.Fatalf("version %d: the table below is for version 4", SafePathVersion)
	}
	tests := []struct{ in, want string }{
		{"Тело", "Тело"},
		{"頭部", "頭部"},
		{"Kopf ärztlich", "Kopf_ärztlich"},
		{"Kopf a\u0308rztlich", "Kopf_ärztlich"}, // decomposed: the same result
		{"Müller^Jörg", "Müller_Jörg"},
		{"e\u0301", "\u00e9"},
		{"\u00e9", "\u00e9"},
		{"رأس", "رأس"},
		{"را\u0654س", "رأس"}, // the hamza as a mark composes as NFC says
		{"ראש", "ראש"},
		{"רֹאשׁ", "רֹאשׁ"},     // pointed Hebrew keeps its points, marks after letters
		{"सिर", "सिर"},         // Devanagari vowel signs (Mc, Mn) after their letter
		{"q\u0301", "q\u0301"}, // a mark with no composed form stays with its letter
		{"\u0301a", "_a"},      // a mark that follows nothing kept is mapped
		{".\u0301", "._"},
		{"T1 ax\u0301", "T1_ax\u0301"},
		{"١٢٣", "١٢٣"},         // Arabic-Indic digits (Nd)
		{"Ⅻ〇", "Ⅻ〇"},           // letter numbers (Nl)
		{"T1 ½ x²", "T1___x_"}, // other numbers (No) are mapped
		{"CT Kopf/Hals", "CT_Kopf_Hals"},
		{"Тело.", "Тело_"},
		{"", "_"},
		{"..", "__"},
		{"1.2.840.10008.5.1.4.1.1.2", "1.2.840.10008.5.1.4.1.1.2"},
	}
	for _, tc := range tests {
		if got := SafeComponent(tc.in); got != tc.want {
			t.Errorf("SafeComponent(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestSafeComponentMapsWhatIsNotALetter guards what version 4 never keeps:
// the bidirectional overrides and isolates, zero-width and other format
// characters, controls, every kind of space, the fullwidth forms of the
// Windows reserved characters (they are punctuation, so NFC keeps them and the
// category maps them), the two currency signs East Asian code pages show as
// "\", emoji, private use, U+FFFD and bytes that are not UTF-8, and the
// invisible letters and marks Unicode lists as default ignorable.
func TestSafeComponentMapsWhatIsNotALetter(t *testing.T) {
	for _, x := range []string{
		"\u202a", "\u202b", "\u202c", "\u202d", "\u202e", // embeddings and overrides
		"\u2066", "\u2067", "\u2068", "\u2069", // isolates
		"\u200b", "\u200c", "\u200d", "\ufeff", "\u200e", "\u200f", "\u00ad", "\u2060", // zero-width, marks, soft hyphen
		"\x00", "\x1f", "\x7f", "\u0085", "\t", // controls
		" ", "\u00a0", "\u3000", "\u2028", // spaces and separators
		"／", "＼", "：", "＊", "？", "＂", "＜", "＞", "｜", "﹨", "∕", "⧸", // forms of / \ : * ? " < > |
		"¥", "₩", // shown as "\" by code pages 932 and 949
		"🧠", "\U0001F469\u200d\u2695\ufe0f", "\U0001F1EF\U0001F1F5", // emoji, a ZWJ sequence, a flag
		"\ue000", "\U000F0000", "\ufffd", "\xff", "\xed\xa0\x80", "\ufffe", "\U0010FFFF", // private use, replacement, invalid, surrogate, noncharacters
		"\u3164", "\uffa0", // Hangul fillers (letters, but invisible)
	} {
		in := "a" + x + "b"
		if got, want := SafeComponent(in), "a"+strings.Repeat("_", utf8.RuneCountInString(strings.ToValidUTF8(norm.NFC.String(x), "\ufffd")))+"b"; got != want {
			t.Errorf("SafeComponent(%q) = %q, want %q", in, got, want)
		}
	}
	// Invisible marks after a letter: the combining grapheme joiner and the
	// variation selectors.
	for _, x := range []string{"\u034f", "\ufe0f", "\ufe00", "\U000e0100", "\u180b"} {
		if got := SafeComponent("a" + x); got != "a_" {
			t.Errorf("SafeComponent(%q) = %q, want %q", "a"+x, got, "a_")
		}
	}
}

// TestSafeComponentDeviceNamesUnderVersion4 guards the Windows device rule
// (Win32 "Naming a file") on letters of every script. Windows reserves only
// the ASCII names and their superscript-digit forms; a fullwidth "ＣＯＮ" is
// not a device to the file system, and NFC keeps it, but a program on an ANSI
// code page may turn it into "CON" by its best-fit mapping, so the rule is
// judged on the NFKC form too and it gets "_" in front, as the ASCII name
// does. The same mapping turns "Ć", "Ç" and "Ò" into "C" and "O", so the rule
// is also judged without the marks of the NFKD form. A letter of another
// script that only looks like a Latin one ("ᑕ") has no decomposition to it
// and stays as it is. COM0 and LPT0 are reserved too, as Microsoft's current
// "Naming Files" lists them.
func TestSafeComponentDeviceNamesUnderVersion4(t *testing.T) {
	tests := []struct{ in, want string }{
		{"CON", "_CON"},
		{"con", "_con"},
		{"Nul.txt", "_Nul.txt"},
		{"CON ", "_CON_"},
		{"COM\u00b9", "_COM_"},
		{"LPT\u00b2.dcm", "_LPT_.dcm"},
		{"ＣＯＮ", "_ＣＯＮ"},
		{"ｃｏｍ１.dcm", "_ｃｏｍ１.dcm"},
		{"ＮＵＬ．txt", "_ＮＵＬ_txt"},
		{"C\u0301ON", "_\u0106ON"},
		{"\u0106ON", "_\u0106ON"},
		{"\u00c7ON.dcm", "_\u00c7ON.dcm"},
		{"C\u00d2N", "_C\u00d2N"},
		{"CON\u0301", "_CO\u0143"},
		{"ᑕON", "ᑕON"},
		{"COM0", "_COM0"},
		{"lpt0.dcm", "_lpt0.dcm"},
		{"ＣＯＭ０", "_ＣＯＭ０"},
		{"CON\u200b", "CON_"},
		{"CONSOLE", "CONSOLE"},
		{"Конь", "Конь"},
	}
	for _, tc := range tests {
		if got := SafeComponent(tc.in); got != tc.want {
			t.Errorf("SafeComponent(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestSafeComponentCutsBetweenCharacters guards the length bound on names of
// several bytes a character: the cut to MaxComponentLen bytes falls between
// characters, a letter keeps all its marks, and the extension survives.
func TestSafeComponentCutsBetweenCharacters(t *testing.T) {
	cluster := norm.NFC.String("q\u0301\u0323") // two marks, put in canonical order
	tests := []struct{ in, want string }{
		{strings.Repeat("頭", 50), strings.Repeat("頭", 33)},                   // 99 bytes: a fourth byte would split a character
		{strings.Repeat("頭", 50) + ".dcm", strings.Repeat("頭", 32) + ".dcm"}, // 96 + 4
		{strings.Repeat("q\u0301", 40), strings.Repeat("q\u0301", 33)},       // 99 bytes: never "q" without its mark
		{strings.Repeat(cluster, 30), strings.Repeat(cluster, 20)},           // 5 bytes a letter with its marks
		{strings.Repeat("é", 150), strings.Repeat("é", 50)},
		{"a" + strings.Repeat("ж", 60), "a" + strings.Repeat("ж", 49)},
	}
	for _, tc := range tests {
		got := SafeComponent(tc.in)
		if got != tc.want {
			t.Errorf("SafeComponent(%.20q...) = %q (%d bytes), want %q", tc.in, got, len(got), tc.want)
		}
		if len(got) > MaxComponentLen || !utf8.ValidString(got) {
			t.Errorf("%q: %d bytes, valid %v", got, len(got), utf8.ValidString(got))
		}
	}
	// A whole path past MaxPathLen is shortened a character at a time.
	long := strings.Repeat("頭", 33)
	got, err := SafePath(long, long, long+".dcm")
	if err != nil || len(got) > MaxPathLen || !utf8.ValidString(got) || !strings.HasSuffix(got, ".dcm") || strings.Count(got, "/") != 2 {
		t.Fatalf("SafePath: %q (%d bytes), %v", got, len(got), err)
	}
	marks := strings.Repeat("q\u0301", 33)
	got, err = SafePath(marks, marks, marks+".dcm")
	if err != nil || len(got) > MaxPathLen || !strings.HasSuffix(got, ".dcm") {
		t.Fatalf("SafePath: %q (%d bytes), %v", got, len(got), err)
	}
	for _, c := range strings.Split(strings.TrimSuffix(got, ".dcm"), "/") {
		if strings.Count(c, "q") != strings.Count(c, "\u0301") {
			t.Fatalf("SafePath parted a letter from its mark: %q", got)
		}
	}
	// Components are cut down to one character each and no further: 60 of
	// them fit in 60*3+59 = 239 bytes, 61 cannot.
	comps := make([]string, 60)
	for i := range comps {
		comps[i] = "頭部"
	}
	got, err = SafePath(comps...)
	if err != nil || got != strings.Repeat("頭/", 59)+"頭" {
		t.Fatalf("60 components: %q, %v", got, err)
	}
	if _, err := SafePath(append(comps, "頭部")...); err == nil {
		t.Fatal("61 components of one character each accepted in 240 bytes")
	}
}

// TestSafeComponentIsIdempotentUnderVersion4 guards the promises of every
// result over values drawn from many scripts and classes: it is valid UTF-8,
// in NFC, at most MaxComponentLen bytes, holds no separator, control or
// format character, is no device name, and is its own SafeComponent.
func TestSafeComponentIsIdempotentUnderVersion4(t *testing.T) {
	pool := []rune("aZ09._- /\\:*?\"<>|\x00\x1f\x7féeüßÆΩωЖжТ頭部日本رأסשאक\u093f\u0301\u0308\u0323\u0654" +
		"\u200b\u200d\u202e\u2066\ufeff\u034f\ufe0f／＼：ＣＯＮ¹½Ⅻ١🧠\ue000\ufffd\u3164\u00a0\u3000")
	r := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // G404: a fixed sequence of test values, not a secret.
	var values []string
	for i := 0; i < 3000; i++ {
		n := r.IntN(80)
		if i%10 == 0 {
			n = 60 + r.IntN(100)
		}
		var b strings.Builder
		for j := 0; j < n; j++ {
			b.WriteRune(pool[r.IntN(len(pool))])
		}
		values = append(values, b.String())
	}
	values = append(values, "CON", "ＣＯＮ", "COM¹", "x\xff\xfe", strings.Repeat("頭", 34)+".dcm")
	for _, v := range values {
		got := SafeComponent(v)
		switch {
		case !utf8.ValidString(got):
			t.Fatalf("%q -> %q: not UTF-8", v, got)
		case !norm.NFC.IsNormalString(got):
			t.Fatalf("%q -> %q: not NFC", v, got)
		case len(got) > MaxComponentLen || got == "":
			t.Fatalf("%q -> %q: %d bytes", v, got, len(got))
		case strings.ContainsAny(got, "/\\:*?\"<>| "):
			t.Fatalf("%q -> %q: a reserved character", v, got)
		case strings.HasSuffix(got, "."):
			t.Fatalf("%q -> %q: a trailing dot", v, got)
		case isDevice4(got):
			t.Fatalf("%q -> %q: a device name", v, got)
		}
		for _, c := range got {
			if unicode.In(c, unicode.Cc, unicode.Cf, unicode.Co, unicode.Cs, unicode.Z, unicode.S) {
				t.Fatalf("%q -> %q: holds %U", v, got, c)
			}
		}
		if again := SafeComponent(got); again != got {
			t.Fatalf("not idempotent: %q -> %q -> %q", v, got, again)
		}
	}
}

// TestUniquePathsFoldsUnicodeCase guards collisions under version 4: names
// that a case-insensitive APFS or NTFS sees as one ("Straße" and "STRASSE",
// "É" and "é", "Ω" and "ω", Cyrillic case pairs, a decomposed spelling) get
// the collision suffix or join the first folder, as ASCII case pairs do; a
// stem shortened for the suffix is cut between characters. Version 3, which
// folds with strings.ToLower only, keeps "STRASSE" apart, as it always did.
func TestUniquePathsFoldsUnicodeCase(t *testing.T) {
	stem := strings.Repeat("頭", 32) + ".dcm" // 100 bytes
	in := []string{
		"Straße/a.dcm",
		"STRASSE/b.dcm",
		"É.dcm",
		"é.dcm",
		"e\u0301.dcm",
		"Ω/x",
		"ω/y",
		"Тело.dcm",
		"ТЕЛО.dcm",
		"s/" + stem,
		"s/" + stem,
	}
	want := []string{
		"Straße/a.dcm",
		"Straße/b.dcm",
		"É.dcm",
		"é-2.dcm",
		"e\u0301-3.dcm",
		"Ω/x",
		"Ω/y",
		"Тело.dcm",
		"ТЕЛО-2.dcm",
		"s/" + stem,
		"s/" + strings.Repeat("頭", 31) + "-2.dcm",
	}
	for run := 0; run < 3; run++ {
		if got := UniquePaths(in); !reflect.DeepEqual(got, want) {
			t.Fatalf("run %d:\n got %q\nwant %q", run, got, want)
		}
	}
	for _, p := range UniquePaths(in) {
		if !utf8.ValidString(p) {
			t.Fatalf("%q is not UTF-8", p)
		}
	}
	if got := PathRules(3).Unique([]string{"Straße/a.dcm", "STRASSE/b.dcm"}); got[1] != "STRASSE/b.dcm" {
		t.Errorf("version 3 folded ß: %q", got)
	}
}

// TestEarlierPathRulesAreUnchanged guards the bytes of packages stored under
// versions 1 to 3: a non-ASCII value still becomes "_" for each character,
// and a path and a collision come out as they always did, whatever the
// current version is.
func TestEarlierPathRulesAreUnchanged(t *testing.T) {
	tests := []struct{ in, want string }{
		{"Тело", "____"},
		{"頭部", "__"},
		{"Kopf ärztlich", "Kopf__rztlich"},
		{"رأس", "___"},
		{"ראש", "___"},
		{"ＣＯＮ", "___"},
		{"a\u202eb", "a_b"},
		{"e\u0301", "e_"},
		{"COM0", "COM0"},
		{"\u0106ON", "_ON"},
		{strings.Repeat("頭", 50) + ".dcm", strings.Repeat("_", 50) + ".dcm"},
		{strings.Repeat("頭", 150), strings.Repeat("_", 100)},
	}
	for _, v := range []PathRules{1, 2, 3} {
		for _, tc := range tests {
			if got := v.Component(tc.in); got != tc.want {
				t.Errorf("version %d: Component(%q) = %q, want %q", v, tc.in, got, tc.want)
			}
		}
		got, err := v.Path("Тело", "頭部 CT", "IM:1.dcm")
		if err != nil || got != "____/___CT/IM_1.dcm" {
			t.Errorf("version %d: Path = %q, %v", v, got, err)
		}
		long := strings.Repeat("ж", 100)
		got, err = v.Path(long, long, long+".dcm")
		if err != nil || got != strings.Repeat("_", 79)+"/"+strings.Repeat("_", 79)+"/"+strings.Repeat("_", 76)+".dcm" {
			t.Errorf("version %d: Path = %q, %v", v, got, err)
		}
		if got := v.Unique([]string{"s/a.dcm", "S/A.dcm"}); !reflect.DeepEqual(got, []string{"s/a.dcm", "s/A-2.dcm"}) {
			t.Errorf("version %d: Unique = %q", v, got)
		}
	}
}

// TestUniquePathsJoinsCasePairsFoldingMisses guards two kinds of pairs full
// case folding alone leaves apart: Cherokee capitals and small letters, which
// cases.Fold turns into each other, and the Turkish dotless "ı", which NTFS's
// upcase table maps to "I". Each later spelling joins the first folder or
// takes the collision suffix.
func TestUniquePathsJoinsCasePairsFoldingMisses(t *testing.T) {
	in := []string{"\u13a0/a.dcm", "\uab70/a.dcm", "Kadın/a.dcm", "KADIN/a.dcm", "x/\u13f4.dcm", "x/\u13fc.dcm"}
	want := []string{"\u13a0/a.dcm", "\u13a0/a-2.dcm", "Kadın/a.dcm", "Kadın/a-2.dcm", "x/\u13f4.dcm", "x/\u13fc-2.dcm"}
	if got := UniquePaths(in); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

// TestNameFolderJoinsEveryKeptLetterWithItsUpperCase guards the fold over
// the whole of Unicode's letters: every character version 4 keeps folds as
// its simple upper case does, so no case pair a case-insensitive file system
// may join is left apart.
func TestNameFolderJoinsEveryKeptLetterWithItsUpperCase(t *testing.T) {
	fold := newNameFolder()
	checked := 0
	for r := rune(0); r <= unicode.MaxRune; r++ {
		ascii := r < utf8.RuneSelf && unicode.IsLetter(r)
		if !ascii && !keptBase(r) {
			continue
		}
		up := unicode.ToUpper(r)
		if up == r {
			continue
		}
		checked++
		if a, b := fold(string(r)), fold(string(up)); a != b {
			t.Errorf("%U %q folds to %q, its upper case %U %q to %q", r, r, a, up, up, b)
		}
	}
	if checked < 1000 {
		t.Fatalf("only %d letters with an upper case checked", checked)
	}
}

// TestUniquePathsKeepsACutNameSafe guards a name shortened after a folder
// took the collision suffix, and a component shortened to fit MaxPathLen:
// a cut that leaves a device name ("CONab.dcm" to "CON.dcm", "CONab" to
// "CON") or a trailing dot ("qqqq.dddddddddd" to "qqqq.") has both rules
// applied again under version 4. Version 3 keeps what it always gave, as it
// serves stored packages only.
func TestUniquePathsKeepsACutNameSafe(t *testing.T) {
	a, b := strings.Repeat("a", 100), strings.Repeat("b", 100)
	device := []string{"x", "x/" + a + "/" + b + "/" + strings.Repeat("c", 26) + "/CONab.dcm"}
	dot := []string{"x", "x/y", "x/y/z", "x/y/z/w", "x/y/z/w/v", "x/y/z/w/v/" + a + "/" + b + "/" + strings.Repeat("c", 12) + "/qqqq.dddddddddd"}
	for _, in := range [][]string{device, dot} {
		for _, p := range in {
			if len(p) > MaxPathLen {
				t.Fatalf("an input of %d bytes", len(p))
			}
		}
		got := UniquePaths(in)
		last := got[len(got)-1]
		name := last[strings.LastIndexByte(last, '/')+1:]
		if len(last) > MaxPathLen || isDevice4(name) || strings.HasSuffix(name, ".") || !strings.HasPrefix(last, "x-2/") {
			t.Errorf("got %q (%d bytes): the name %q", last, len(last), name)
		}
	}
	if got := PathRules(3).Unique(device); !strings.HasSuffix(got[1], "/CON.dcm") {
		t.Errorf("version 3 changed: %q", got[1])
	}
	// SafePath cuts the longest component first: "CONab" to "CONa", then to
	// "CON", which takes the prefix.
	comps := []string{"CONab"}
	for i := 0; i < 48; i++ {
		comps = append(comps, "xxxx")
	}
	p, err := SafePath(comps...)
	if err != nil || len(p) > MaxPathLen {
		t.Fatalf("SafePath: %q (%d bytes), %v", p, len(p), err)
	}
	for _, c := range strings.Split(p, "/") {
		if isDevice4(c) || strings.HasSuffix(c, ".") {
			t.Fatalf("SafePath gave the component %q in %q", c, p)
		}
	}
}

// TestBagAndPlainManifestsKeepNonASCIIPaths guards the manifests of a path
// that keeps its letters: a bag's manifest line holds the path as UTF-8
// (RFC 8493 2.1.3 encodes only CR, LF and "%"), the plain manifest holds it
// as sha256sum writes it, and the lengths the part cut counts are the lengths
// written.
func TestBagAndPlainManifestsKeepNonASCIIPaths(t *testing.T) {
	path, err := SafePath("Тело", "頭部 ärztlich", "IM-1.dcm")
	if err != nil {
		t.Fatal(err)
	}
	pm := withSHA([]*testFile{{path: path, size: 10, seed: 1}})
	bag, err := BagMembers(pm, BagOptions{Root: "b", Time: testTime})
	if err != nil {
		t.Fatal(err)
	}
	man := string(memberBytes(t, bag, "b/manifest-sha256.txt"))
	if want := fmt.Sprintf("%x  data/%s\n", pm[0].SHA256, path); man != want || int64(len(man)) != BagManifestLine(path) {
		t.Fatalf("bag manifest %q (%d bytes), want %q (%d)", man, len(man), want, BagManifestLine(path))
	}
	plain, err := PlainLayout(pm, "p")
	if err != nil {
		t.Fatal(err)
	}
	man = string(memberBytes(t, plain, "p/"+PlainManifest))
	if want := fmt.Sprintf("%x  %s\n", pm[0].SHA256, path); man != want || int64(len(man)) != PlainManifestLine(path) {
		t.Fatalf("plain manifest %q, want %q", man, want)
	}
}

// memberBytes returns the content of the member of ms at path.
func memberBytes(t *testing.T, ms []Member, path string) []byte {
	t.Helper()
	for _, m := range ms {
		if m.Path == path {
			return readAll(t, readerOf(t, m))
		}
	}
	t.Fatalf("no member %q", path)
	return nil
}

// TestOutsideReadersNonASCIITemplatePaths guards the archives of paths made
// under version 4: Python's tarfile (which reads the pax "path" record) and
// zipfile (which asserts the UTF-8 flag, APPNOTE 4.4.4 bit 11) read back
// every name byte for byte, in NFC as it was written.
func TestOutsideReadersNonASCIITemplatePaths(t *testing.T) {
	py := python(t)
	var files []*testFile
	for i, segs := range [][]string{
		{"Тело", "Kopf ärztlich", "IM-1.dcm"},
		{"頭部", "CT 頭部 造影", "IM-2.dcm"},
		{"رأس", "ראש", "IM-3.dcm"},
		{"Kopf a\u0308rztlich", strings.Repeat("頭", 40), "IM-4.dcm"},
	} {
		p, err := SafePath(segs...)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, &testFile{path: p, size: int64(100 + i), seed: byte(i)})
	}
	if files[0].path != "Тело/Kopf_ärztlich/IM-1.dcm" {
		t.Fatalf("path %q", files[0].path)
	}
	dir := t.TempDir()
	for _, f := range []struct {
		format Format
		name   string
		script string
		args   []string
	}{
		{Tar, "a.tar", pyListTar, []string{fmt.Sprint(testTime.Unix())}},
		{Zip, "a.zip", pyListZip, nil},
	} {
		arch := filepath.Join(dir, f.name)
		writeArchive(t, newContainer(t, f.format, members(files)), arch)
		got := run(t, dir, py, append([]string{"-I", "-X", "utf8", "-c", f.script, arch}, f.args...)...)
		if g, w := sortedLines(got), expectedListing(files); strings.Join(g, "\n") != strings.Join(w, "\n") {
			t.Fatalf("python reads %s as\n%s\nwant\n%s", f.name, got, strings.Join(w, "\n"))
		}
	}
}
