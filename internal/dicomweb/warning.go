// SPDX-License-Identifier: Apache-2.0

package dicomweb

import (
	"net/http"
	"strconv"
	"strings"
)

// The texts of the Warning headers a search or a retrieve answers with
// (PS3.18 10.6.3.2, 8.3.4.4, 10.6.1.2.2, 10.4.3.1).
const (
	// WarnExamined says a search of a name matched fuzzily stopped at the
	// most rows one search reads, so its answer may not be whole, and no
	// offset reaches the rest: unlike WarnMore, asking again does not help.
	WarnExamined = "The search stopped at the most rows one search reads, and results that match may be missing. " +
		"Narrow it: give the family and the given name, a date or a PatientID."
	// WarnMore says more results match than the answer holds. The catalog
	// does not count matches, so the number left is not given.
	WarnMore = "There are additional results that can be requested"
	// WarnCapped says the limit asked for was more than one answer holds.
	WarnCapped = "The limit is more than the server returns at once; at most " + "1000" + " results are returned"
	// WarnMasked says the caller's key is masked and the tenant's mask is
	// on: a series archived as received is not answered, since a result
	// carries its UIDs (PS3.18 10.6.1.2.2), which the mask withholds.
	WarnMasked = "This key is masked: series archived as received are left out of the results. " +
		"The search service shows what the tenant's mask keeps of them; a key that is not masked reads them all."
	// WarnMaskedPixels says the caller's key is masked and a retrieve left
	// out instances whose pixels are not known free of burned-in text, or
	// that may show a face not defaced (PS3.18 10.4.3.1: a partial answer
	// is 206 and holds the instances it can).
	WarnMaskedPixels = "This key is masked: instances whose pixels are not known free of burned-in text, or that may show a face not defaced, are left out. " +
		"Retrieving one of them alone says why; a key that is not masked reads them all."
)

// Warning returns the value of a Warning header with the text (RFC 7234
// 5.5, PS3.18 8.3.4.4): code 299, the request's host as the agent ("-"
// when it has none), the text quoted with its quotes and backslashes
// escaped.
func Warning(r *http.Request, text string) string {
	agent := r.Host
	if agent == "" || strings.ContainsAny(agent, " \"") {
		agent = "-"
	}
	return "299 " + agent + " " + strconv.Quote(text)
}
