// SPDX-License-Identifier: Apache-2.0

package dimse_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/qr"
	"github.com/amrshadid/nopacs/internal/receive/dimse"
)

// TestARetrieveOutcomeIsReadByItsKind guards how the library's report of a
// retrieve's sub-operation is read: a status as the peer gave it, and each
// reason there is none told apart by the library's own errors, wrapped as
// the library wraps them, never by their text; any other error a failed
// send.
func TestARetrieveOutcomeIsReadByItsKind(t *testing.T) {
	for _, c := range []struct {
		in   network.RetrieveOutcome
		want qr.Outcome
	}{
		{network.RetrieveOutcome{Status: 0xB000, TransferSyntaxUID: network.ExplicitVRLittleEndianUID},
			qr.Outcome{NotSent: qr.Answered, Status: 0xB000, TransferSyntaxUID: network.ExplicitVRLittleEndianUID}},
		{network.RetrieveOutcome{Err: fmt.Errorf("%w: for a class in a syntax", network.ErrRetrieveNoContext)}, qr.Outcome{NotSent: qr.NoContext}},
		{network.RetrieveOutcome{Err: fmt.Errorf("re-encoding: %w", dataset.ErrUndecodedSyntax)}, qr.Outcome{NotSent: qr.Undecodable}},
		{network.RetrieveOutcome{Err: fmt.Errorf("re-encoding: %w", network.ErrStoreStreamTooLarge)}, qr.Outcome{NotSent: qr.TooLarge}},
		{network.RetrieveOutcome{Err: network.ErrRetrieveDestinationUnavailable}, qr.Outcome{NotSent: qr.DestinationUnreachable}},
		{network.RetrieveOutcome{Err: network.ErrRetrieveCanceled}, qr.Outcome{NotSent: qr.Canceled}},
		{network.RetrieveOutcome{Err: network.ErrRetrieveAssociationEnded}, qr.Outcome{NotSent: qr.RequestorGone}},
		{network.RetrieveOutcome{Err: errors.New("no C-STORE-RSP: connection reset"), TransferSyntaxUID: network.ExplicitVRLittleEndianUID},
			qr.Outcome{NotSent: qr.SendFailed, TransferSyntaxUID: network.ExplicitVRLittleEndianUID}},
	} {
		if got := dimse.OutcomeOf(c.in); got != c.want {
			t.Errorf("%+v read as %+v, want %+v", c.in, got, c.want)
		}
	}
}

// TestAnInstanceIsSentAsStoredOnItsOwnContext guards what a C-GET's open is
// told of an instance: sent as stored only when the requestor accepted a
// context of exactly its class and stored syntax, decoded when it accepted
// the class in another; without the association's details, as stored.
func TestAnInstanceIsSentAsStoredOnItsOwnContext(t *testing.T) {
	const mr, j2k = "1.2.840.10008.5.1.4.1.1.4", "1.2.840.10008.1.2.4.90"
	only := func(syntax string) context.Context {
		return network.ContextWithAssociationInfo(t.Context(), &network.AssociationInfo{AcceptedContexts: map[byte]*network.PresentationContext{
			1: {ID: 1, AbstractSyntax: mr, TransferSyntax: syntax}}})
	}
	if !dimse.AcceptedAsStored(only(j2k), mr, j2k) {
		t.Error("an instance on a context of its stored syntax is taken as one to decode")
	}
	if dimse.AcceptedAsStored(only(network.ExplicitVRLittleEndianUID), mr, j2k) {
		t.Error("an instance the requestor takes only uncompressed is taken as sent as stored")
	}
	if !dimse.AcceptedAsStored(t.Context(), mr, j2k) {
		t.Error("without the association's details an instance is not taken as sent as stored")
	}
}
