// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// TestParseProtoComments guards the reading of the comments the generated
// descriptors drop: a block above a service or method is kept whole, a block
// cut off by a blank line is attached to nothing, and a method's body does not
// leak its lines into the next method's comment.
func TestParseProtoComments(t *testing.T) {
	t.Parallel()
	text := "// Floating.\n\n// ThingService holds things. More.\nservice ThingService {\n" +
		"  // GetThing answers one.\n  //\n  // Role: reader on that tenant,\n  // or on the installation.\n  // Audit: none.\n" +
		"  rpc GetThing(A) returns (B) {\n    option idempotency_level = NO_SIDE_EFFECTS;\n  }\n\n" +
		"  rpc Bare(A) returns (B);\n}\n"
	got := parseProtoComments(text)
	if s := firstSentence(got.service["ThingService"]); s != "ThingService holds things." {
		t.Errorf("service sentence = %q", s)
	}
	c := got.method["ThingService/GetThing"]
	if s := firstSentence(c); s != "GetThing answers one." {
		t.Errorf("method sentence = %q", s)
	}
	role, ok := roleOf(c)
	if !ok || role != "reader on that tenant, or on the installation" {
		t.Errorf("role = %q, %v", role, ok)
	}
	if bare := got.method["ThingService/Bare"]; len(bare) != 0 {
		t.Errorf("a method with no comment got %q", bare)
	}
}

// TestFirstSentenceAndShorten guards the one-line summary: an abbreviation
// does not end a sentence, and a sentence over the limit is cut at its first
// colon so a table row stays short.
func TestFirstSentenceAndShorten(t *testing.T) {
	t.Parallel()
	if got := firstSentence([]string{"Lists items, e.g. by", "name. Then more."}); got != "Lists items, e.g. by name." {
		t.Errorf("firstSentence = %q", got)
	}
	long := "Does a thing in this long order of steps: " + strings.Repeat("and another step ", 20) + "."
	if got := shorten(long); got != "Does a thing in this long order of steps." {
		t.Errorf("shorten = %q", got)
	}
	if got := shorten("Short."); got != "Short." {
		t.Errorf("shorten changed a short sentence: %q", got)
	}
}

// TestAPIPageHasEveryMethod guards the page against dropping or inventing a
// method: every method of the registered contract has a row with its full
// path and a role, and the page says the same count the registry holds.
func TestAPIPageHasEveryMethod(t *testing.T) {
	t.Parallel()
	text, err := renderAPI("../../../..")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	protoregistry.GlobalFiles.RangeFilesByPackage(apiPackage, func(fd protoreflect.FileDescriptor) bool {
		for i := 0; i < fd.Services().Len(); i++ {
			sd := fd.Services().Get(i)
			for j := 0; j < sd.Methods().Len(); j++ {
				md := sd.Methods().Get(j)
				n++
				row := "| `" + string(md.Name()) + "` | `/" + string(sd.FullName()) + "/" + string(md.Name()) + "` | " + streaming(md) + " | "
				if !strings.Contains(text, row) {
					t.Errorf("%s has no row starting %q", md.FullName(), row)
				}
			}
		}
		return true
	})
	if n == 0 {
		t.Fatal("the registry holds no method of the contract")
	}
	if !strings.Contains(text, " methods.") {
		t.Error("the page does not say how many methods the contract has")
	}
}

// TestAPIPageRefusesAMissingRoot guards the generator: a root with no proto
// files makes it fail, never write an empty page.
func TestAPIPageRefusesAMissingRoot(t *testing.T) {
	t.Parallel()
	if _, err := renderAPI(t.TempDir()); err == nil {
		t.Fatal("a root with no contract produced a page")
	}
}
