// SPDX-License-Identifier: Apache-2.0

package dimse

import (
	"errors"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/network"
)

// TestReportFailureRecordsNeitherTheUIDNorTheTitle guards the reason a
// report that could not be sent is recorded with: the stage's fixed phrase,
// holding neither the Transaction UID (an original identifier at a receiver
// that de-identifies) nor the requestor's AE title, which the library's own
// text for the same failure holds.
func TestReportFailureRecordsNeitherTheUIDNorTheTitle(t *testing.T) {
	const uid, title = "2.25.987654321", "SECRETMODALITY"
	for _, stage := range []network.StorageCommitmentReportStage{network.StorageCommitmentReportUnreachable,
		network.StorageCommitmentReportNotAssociated, network.StorageCommitmentReportNotSent} {
		cause := errors.New("dial " + title + " 10.9.8.7:104 for " + uid)
		lib := &network.StorageCommitmentReportError{Stage: stage, RequestorAE: title, TransactionUID: uid, Err: cause}
		if !strings.Contains(lib.Error(), uid) && !strings.Contains(lib.Error(), title) {
			t.Fatalf("stage %v: the library's text holds neither, so the test guards nothing: %q", stage, lib.Error())
		}
		got := reportFailure(lib).Error()
		if strings.Contains(got, uid) || strings.Contains(got, title) || strings.Contains(got, "10.9.8.7") || !strings.Contains(got, stage.String()) {
			t.Errorf("stage %v recorded as %q; want the stage's phrase and nothing of the request", stage, got)
		}
	}
	if got := reportFailure(errors.New("dial " + title + " " + uid)).Error(); strings.Contains(got, uid) || strings.Contains(got, title) {
		t.Errorf("an untyped failure recorded as %q", got)
	}
}
