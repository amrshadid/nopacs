// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"slices"
	"testing"

	"github.com/amrshadid/go-dicom/network"
)

// TestAGetProposesTheStoredSyntaxes guards the contexts a C-GET proposes:
// for a node that did not say its study's classes, the common image classes
// each in the compressed syntaxes archives hold, every one alone, beside an
// uncompressed context, so an instance stored compressed comes in its own
// syntax (a node that holds to PS3.4 C.4.3 never transcodes for the
// requestor); for a study's classes, each uncompressed and in each stored
// syntax; the retrieve class first; within the 128 contexts an association
// holds; and the SCP role proposed for every storage class.
func TestAGetProposesTheStoredSyntaxes(t *testing.T) {
	alone := func(items []network.PresentationContextItem, class, syntax string) bool {
		return slices.ContainsFunc(items, func(c network.PresentationContextItem) bool {
			return c.AbstractSyntax == class && slices.Equal(c.TransferSyntaxes, []string{syntax})
		})
	}
	for name, classes := range map[string][]string{"unknown classes": nil, "the study's classes": {network.MRImageStorageUID}} {
		items, roles := getContexts(classes)
		if len(items) == 0 || len(items) > maxContexts || items[0].AbstractSyntax != network.StudyRootQueryRetrieveGet {
			t.Fatalf("%s: %d contexts, the first %+v", name, len(items), items[0])
		}
		for _, syntax := range []string{network.JPEG2000LosslessUID, network.RLELosslessUID, network.JPEGLosslessSV1UID} {
			if !alone(items, network.MRImageStorageUID, syntax) {
				t.Errorf("%s: MR is not proposed in %s alone", name, syntax)
			}
		}
		if !slices.ContainsFunc(items, func(c network.PresentationContextItem) bool {
			return c.AbstractSyntax == network.MRImageStorageUID && slices.Contains(c.TransferSyntaxes, network.ExplicitVRLittleEndianUID)
		}) {
			t.Errorf("%s: MR is not proposed uncompressed", name)
		}
		for _, c := range items[1:] {
			if !slices.ContainsFunc(roles, func(r network.SCPSCURoleSelection) bool { return r.SOPClassUID == c.AbstractSyntax && r.SCPRole }) {
				t.Errorf("%s: no SCP role proposed for %s", name, c.AbstractSyntax)
			}
		}
	}
}
