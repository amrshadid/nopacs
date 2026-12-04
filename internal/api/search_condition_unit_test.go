// SPDX-License-Identifier: Apache-2.0

package api

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// TestASearchThatDoesNotParseNamesTheQueryOnce guards the message a person
// reads for a mistyped condition: it is invalid, says once that it is about
// the query, and keeps the parser's offset, never "query: query:".
func TestASearchThatDoesNotParseNamesTheQueryOnce(t *testing.T) {
	t.Parallel()
	_, err := searchCondition(&v1.SearchRequest{Query: `Modality in (CT, MR)`})
	if fault.KindOf(err) != fault.Invalid {
		t.Fatalf("a condition that does not parse: %v, want invalid", err)
	}
	msg := fault.Message(err)
	if strings.Count(msg, "query:") != 1 || !strings.Contains(msg, "at offset 13") {
		t.Errorf("the message is %q, want one \"query:\" and the offset", msg)
	}
}
