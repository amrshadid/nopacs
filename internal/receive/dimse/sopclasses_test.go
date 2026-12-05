// SPDX-License-Identifier: Apache-2.0

package dimse

import (
	"slices"
	"testing"

	"github.com/amrshadid/go-dicom/network"
)

// TestADefaultReceiverTakesPatientsImagesOnly guards the default set of
// SOP classes: a receiver with no list of its own negotiates a patient's
// image the library knows (CT Image Storage - For Processing) but neither
// an object of no patient (Hanging Protocol Storage, which holds no Study
// Instance UID to place it by) nor a security screening or nondestructive
// evaluation image (DICOS CT, Eddy Current), although the library lists
// them all as storage classes; a receiver that names one negotiates it.
func TestADefaultReceiverTakesPatientsImagesOnly(t *testing.T) {
	const (
		ctForProcessing = "1.2.840.10008.5.1.4.1.1.2.3"
		hangingProtocol = "1.2.840.10008.5.1.4.38.1"
		dicosCT         = "1.2.840.10008.5.1.4.1.1.501.1"
		eddyCurrent     = "1.2.840.10008.5.1.4.1.1.601.1"
	)
	all := network.AllStorageSOPClassUIDs()
	for _, c := range []string{ctForProcessing, hangingProtocol, dicosCT, eddyCurrent} {
		if !slices.Contains(all, c) {
			t.Fatalf("the library no longer lists %s: the test needs another class", c)
		}
	}
	def := abstractSyntaxes(nil)
	if !slices.Contains(def, ctForProcessing) {
		t.Errorf("the default set lacks CT Image Storage - For Processing")
	}
	for _, c := range []string{hangingProtocol, dicosCT, eddyCurrent} {
		if slices.Contains(def, c) {
			t.Errorf("the default set holds %s", c)
		}
	}
	if own := abstractSyntaxes([]string{hangingProtocol}); !slices.Equal(own, []string{network.VerificationSOPClassUID, hangingProtocol}) {
		t.Errorf("a receiver that names Hanging Protocol Storage negotiates %v", own)
	}
}
