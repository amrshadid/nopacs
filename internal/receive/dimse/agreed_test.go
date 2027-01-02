// SPDX-License-Identifier: Apache-2.0

package dimse_test

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestWhatAQueryAgreesTo guards SOP Class Extended Negotiation (PS3.4
// C.5.1.1): a C-FIND's requestor is answered 1 for relational queries,
// combined date and time matching, fuzzy names and empty value matching, 0
// for the rest, in as many bytes as it proposed; a retrieve agrees to
// nothing; and a receiver that answers no C-FIND answers no proposal.
func TestWhatAQueryAgreesTo(t *testing.T) {
	block := func(find bool) func(*tenant.Receiver) {
		return func(r *tenant.Receiver) {
			r.DIMSE.QueryRetrieve = &tenant.QueryRetrieve{Find: find, Move: true, StudyRoot: true,
				Callers: tenant.QRCallers([]tenant.CallerRule{{CallingAETitle: "VIEWER", AddressRange: "127.0.0.0/8"}})}
		}
	}
	all := network.QueryExtendedNegotiation{RelationalQueries: true, CombinedDateTime: true, FuzzyNames: true, TimezoneAdjustment: true,
		EnhancedConversion: true, EmptyValueMatching: true, MultipleValueMatching: true}.Encode()
	for _, c := range []struct {
		name, class string
		find        bool
		proposed    []byte
		want        []byte
	}{
		{"everything", network.StudyRootQueryRetrieveFind, true, all, []byte{1, 1, 1, 0, 0, 1, 0}},
		{"one byte", network.StudyRootQueryRetrieveFind, true, []byte{1}, []byte{1}},
		{"fuzzy names alone", network.StudyRootQueryRetrieveFind, true, []byte{0, 0, 1}, []byte{0, 0, 1}},
		{"a move", network.StudyRootQueryRetrieveMove, true, []byte{1, 1}, []byte{0, 0}},
		{"a move of a receiver with no C-FIND", network.StudyRootQueryRetrieveMove, false, []byte{1, 1}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := listen(t, row(block(c.find)), &fakeSink{}, nil)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			scu := network.NewSCU(network.SCUConfig{CallingAE: "VIEWER", CalledAE: "ARCHIVE", Logger: slog.New(slog.DiscardHandler),
				ExtendedNegotiation: &network.ExtendedNegotiation{
					SOPClassExtended: []network.SOPClassExtendedNegotiation{{SOPClassUID: c.class, ServiceData: c.proposed}}},
				DialFunc: func(ctx context.Context) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(s.host, s.port))
				}})
			if err := scu.Associate(ctx, []network.PresentationContextItem{{ID: 1, AbstractSyntax: c.class,
				TransferSyntaxes: []string{network.ImplicitVRLittleEndianUID}}}); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = scu.Abort(ctx) }()
			if got, _ := scu.Association().AgreedSOPClassExtended(c.class); !bytes.Equal(got, c.want) {
				t.Errorf("proposed % x, agreed % x, want % x", c.proposed, got, c.want)
			}
		})
	}
}
