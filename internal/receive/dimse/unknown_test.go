// SPDX-License-Identifier: Apache-2.0

package dimse_test

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/network"
	dicomuid "github.com/amrshadid/go-dicom/uid"

	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/receive/dimse"
	"github.com/amrshadid/nopacs/internal/tenant"
)

const (
	// usImageRetired is Ultrasound Image Storage (Retired), PS3.6 Table A-1.
	usImageRetired = "1.2.840.10008.5.1.4.1.1.6"
	// privateClass is a class under a vendor's root, Siemens CSA Non-Image
	// Storage, and laterClass a UID under the standard's arc of Storage SOP
	// classes that no edition assigns.
	privateClass = "1.3.12.2.1107.5.9.1"
	laterClass   = "1.2.840.10008.5.1.4.1.1.9999.1"
	// gePrivateSyntax is GE's Implicit VR Little Endian with big-endian
	// pixels, which PS3.6 does not hold.
	gePrivateSyntax = "1.2.840.113619.5.2"

	statusUnrecognizedOperation = 0x0211
	statusClassNotSupported     = 0x0122
)

// variantFile returns the path of a public CT image written by pydicom as an
// instance of class in syntax.
func variantFile(t *testing.T, py, class, syntax string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "variant.dcm")
	scu(t, py, &started{host: "-", port: "-"}, "variant", "-", "-", corpusPath("CT_small.dcm"), out, class, syntax)
	return out
}

// readFile reads a file the test made.
func readFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path) // #nosec G304 -- a test's own file.
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestARetiredClassIsStoredByDefault guards the default set: a modality that
// still sends the retired Ultrasound Image Storage is taken by a receiver
// that names no list, and its file reaches the Sink as sent; a receiver with
// a list of its own takes only that list.
func TestARetiredClassIsStoredByDefault(t *testing.T) {
	py := python(t)
	file := variantFile(t, py, usImageRetired, explicitLE)
	sink := &fakeSink{}
	s := listen(t, row(), sink, nil)
	res := scu(t, py, s, "store", "SCANNER", "ARCHIVE", file)
	if len(res.Statuses) != 1 || !isStatus(res.Statuses[0], statusSuccess) || len(sink.whole()) != 1 {
		t.Fatalf("a retired class on a default receiver: %+v, %d kept", res, len(sink.whole()))
	}
	if got := sink.whole()[0]; got.arrival.SOPClassUID != usImageRetired || !bytes.Equal(dataSet(t, got.body), dataSet(t, readFile(t, file))) {
		t.Errorf("the file kept is of class %s, or not the bytes sent", got.arrival.SOPClassUID)
	}
	listed := listen(t, row(func(r *tenant.Receiver) { r.DIMSE.SOPClasses = []string{ctImageStorage} }), &fakeSink{}, nil)
	if res := scu(t, py, listed, "propose", "SCANNER", "ARCHIVE", usImageRetired, explicitLE); len(res.Accepted) != 0 {
		t.Errorf("a receiver that lists its classes negotiated a retired one: %+v", res)
	}
}

// TestUnknownClassesAreTakenOnlyWhereAsked guards the choice of taking
// classes the standard does not hold: refused at negotiation by default;
// taken, private and of a later edition, by a receiver that says so, the
// bytes as sent, beside its own list of classes or a Query/Retrieve block;
// never a class the registry knows is for something else, nor one it knows
// that the receiver does not take; and a C-FIND on such a context is an
// unrecognized operation (0211H, PS3.7 C.5.8).
func TestUnknownClassesAreTakenOnlyWhereAsked(t *testing.T) {
	py := python(t)
	closed := listen(t, row(), &fakeSink{}, nil)
	for _, class := range []string{privateClass, laterClass} {
		if res := scu(t, py, closed, "propose", "SCANNER", "ARCHIVE", class, explicitLE); len(res.Accepted) != 0 {
			t.Errorf("%s was negotiated by a receiver that does not take unknown classes", class)
		}
	}
	file := variantFile(t, py, privateClass, explicitLE)
	for name, mod := range map[string]func(*tenant.Receiver){
		"default list": func(*tenant.Receiver) {},
		"own list":     func(r *tenant.Receiver) { r.DIMSE.SOPClasses = []string{ctImageStorage} },
		"query block": func(r *tenant.Receiver) {
			r.DIMSE.QueryRetrieve = &tenant.QueryRetrieve{Find: true, StudyRoot: true, Callers: tenant.QRCallers([]tenant.CallerRule{{CallingAETitle: "VIEWER", AddressRange: "127.0.0.0/8"}})}
		},
	} {
		t.Run(name, func(t *testing.T) {
			sink := &fakeSink{}
			s := listen(t, row(mod, func(r *tenant.Receiver) { r.DIMSE.AcceptUnknownClasses = true }), sink, nil)
			res := scu(t, py, s, "store", "SCANNER", "ARCHIVE", file)
			if len(res.Statuses) != 1 || !isStatus(res.Statuses[0], statusSuccess) || len(sink.whole()) != 1 {
				t.Fatalf("a private class: %+v, %d kept", res, len(sink.whole()))
			}
			if !bytes.Equal(dataSet(t, sink.whole()[0].body), dataSet(t, readFile(t, file))) {
				t.Error("the file kept is not the bytes sent")
			}
			if res := scu(t, py, s, "propose", "SCANNER", "ARCHIVE", laterClass, explicitLE); len(res.Accepted) != 1 {
				t.Errorf("a storage class of a later edition was refused: %+v", res)
			}
			// Hanging Protocol Storage, an object of no patient; Unified
			// Procedure Step - Push; and Study Root - FIND.
			for _, class := range []string{"1.2.840.10008.5.1.4.38.1", "1.2.840.10008.5.1.4.34.6.1", network.StudyRootQueryRetrieveFind} {
				if res := scu(t, py, s, "propose", "SCANNER", "ARCHIVE", class, explicitLE); len(res.Accepted) != 0 {
					t.Errorf("the known class %s was negotiated as an unknown one", class)
				}
			}
			if res := scu(t, py, s, "find", "SCANNER", "ARCHIVE", privateClass); len(res.Statuses) != 1 ||
				!isStatus(res.Statuses[0], statusUnrecognizedOperation) {
				t.Errorf("a C-FIND on a context for storing only: %+v, want 0211", res)
			}
		})
	}
}

// TestACallerThatOnlyQueriesStoresNoUnknownClass guards that taking unknown
// classes widens nobody's rights: a caller the Query/Retrieve block admits
// and the receiver's callers do not negotiates no unknown class, and a store
// of one on its association would be refused as not authorized.
func TestACallerThatOnlyQueriesStoresNoUnknownClass(t *testing.T) {
	py := python(t)
	s := listen(t, row(func(r *tenant.Receiver) {
		r.DIMSE.AcceptUnknownClasses, r.DIMSE.AcceptUnknownSyntaxes = true, true
		r.DIMSE.QueryRetrieve = &tenant.QueryRetrieve{Find: true, StudyRoot: true, Callers: tenant.QRCallers([]tenant.CallerRule{{CallingAETitle: "VIEWER", AddressRange: "127.0.0.0/8"}})}
	}), &fakeSink{}, nil)
	// The scanner's proposal comes first, so the class is one the listener
	// has accepted before.
	if res := scu(t, py, s, "propose", "SCANNER", "ARCHIVE", privateClass, explicitLE); len(res.Accepted) != 1 {
		t.Fatalf("the scanner: %+v", res)
	}
	if res := scu(t, py, s, "propose", "VIEWER", "ARCHIVE", privateClass, explicitLE); len(res.Accepted) != 0 {
		t.Errorf("a caller that only queries negotiated an unknown class: %+v", res)
	}
	info := &network.AssociationInfo{CallingAE: "VIEWER", CalledAE: "ARCHIVE", RemoteAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 5}}
	if st, ok := dimse.StoreAllowed(s.l, info, &network.CStoreRequest{AffectedSOPClass: privateClass}, gePrivateSyntax); ok || st != network.StatusRefusedNotAuthorized {
		t.Errorf("a store by a caller that only queries: %04X, %v", st, ok)
	}
}

// TestStoreAllowedHoldsAClassToTheReceiversSet guards the check of a store
// on an association that negotiated more than the receiver stores (a C-GET
// block's storage classes and syntaxes): a class or syntax is kept only when
// the receiver's own set holds it, or it is unknown and the receiver takes
// unknown ones.
func TestStoreAllowedHoldsAClassToTheReceiversSet(t *testing.T) {
	info := &network.AssociationInfo{CallingAE: "SCANNER", CalledAE: "ARCHIVE", RemoteAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 5}}
	const hangingProtocol = "1.2.840.10008.5.1.4.38.1"
	for _, c := range []struct {
		name                   string
		unknownClass, unknownS bool
		class, syntax          string
		ok                     bool
		status                 uint16
	}{
		{"a retired class", false, false, usImageRetired, explicitLE, true, 0},
		{"a class left out of the default", false, false, hangingProtocol, explicitLE, false, statusClassNotSupported},
		{"the same where unknown ones are taken", true, true, hangingProtocol, explicitLE, false, statusClassNotSupported},
		{"a private class refused", false, true, privateClass, explicitLE, false, statusClassNotSupported},
		{"a private class taken", true, false, privateClass, explicitLE, true, 0},
		{"a private syntax refused", true, false, ctImageStorage, gePrivateSyntax, false, network.StatusUnableToProcess},
		{"a private syntax taken", false, true, ctImageStorage, gePrivateSyntax, true, 0},
	} {
		l, err := dimse.New(dimse.Config{Sink: &fakeSink{}, Receiver: row(func(r *tenant.Receiver) {
			r.DIMSE.AcceptUnknownClasses, r.DIMSE.AcceptUnknownSyntaxes = c.unknownClass, c.unknownS
			r.DIMSE.QueryRetrieve = &tenant.QueryRetrieve{Get: true, StudyRoot: true, Callers: tenant.QRCallers([]tenant.CallerRule{{CallingAETitle: "SCANNER", AddressRange: "127.0.0.0/8"}})}
		})})
		if err != nil {
			t.Fatal(err)
		}
		st, ok := dimse.StoreAllowed(l, info, &network.CStoreRequest{AffectedSOPClass: c.class}, c.syntax)
		if ok != c.ok || (!ok && st != c.status) {
			t.Errorf("%s: %04X, %v, want %04X, %v", c.name, st, ok, c.status, c.ok)
		}
	}
}

// TestUnknownSyntaxesAreTakenOnlyWhereAsked guards the same choice for
// transfer syntaxes: a vendor's private syntax is refused by default
// (transfer-syntaxes-not-supported, PS3.8 9.3.3.2) and taken by a receiver
// that says so, its bytes kept as sent under that syntax; a UID the registry
// knows as something else is never one.
func TestUnknownSyntaxesAreTakenOnlyWhereAsked(t *testing.T) {
	py := python(t)
	file := variantFile(t, py, ctImageStorage, gePrivateSyntax)
	closed := listen(t, row(), &fakeSink{}, nil)
	if res := scu(t, py, closed, "propose", "SCANNER", "ARCHIVE", ctImageStorage, gePrivateSyntax); len(res.Accepted) != 0 {
		t.Errorf("a private syntax was negotiated by a receiver that does not take them: %+v", res)
	}
	sink := &fakeSink{}
	s := listen(t, row(func(r *tenant.Receiver) { r.DIMSE.AcceptUnknownSyntaxes = true }), sink, nil)
	res := scu(t, py, s, "store", "SCANNER", "ARCHIVE", file)
	if len(res.Statuses) != 1 || !isStatus(res.Statuses[0], statusSuccess) || len(sink.whole()) != 1 {
		t.Fatalf("a private syntax: %+v, %d kept", res, len(sink.whole()))
	}
	got := sink.whole()[0]
	if got.arrival.TransferSyntaxUID != gePrivateSyntax || !bytes.Equal(dataSet(t, got.body), dataSet(t, readFile(t, file))) {
		t.Errorf("the file kept is in %s, or not the bytes sent", got.arrival.TransferSyntaxUID)
	}
	if res := scu(t, py, s, "propose", "SCANNER", "ARCHIVE", ctImageStorage, network.VerificationSOPClassUID); len(res.Accepted) != 0 {
		t.Errorf("a SOP class was taken for a transfer syntax: %+v", res)
	}
}

// TestRetrieveCallersNegotiateRetiredClasses guards that what a default
// receiver stores can be sent back: a caller admitted for C-GET may
// negotiate the retired Storage SOP classes too.
func TestRetrieveCallersNegotiateRetiredClasses(t *testing.T) {
	d := row(func(r *tenant.Receiver) {
		r.DIMSE.QueryRetrieve = &tenant.QueryRetrieve{Get: true, StudyRoot: true, Callers: tenant.QRCallers([]tenant.CallerRule{{CallingAETitle: "VIEWER", AddressRange: "127.0.0.0/8"}})}
	})
	l, err := dimse.New(dimse.Config{Sink: &fakeSink{}, Receiver: d})
	if err != nil {
		t.Fatal(err)
	}
	supported, _ := dimse.ListenSyntaxes(d.DIMSE)
	allowed := dimse.Narrow(l, &network.AssociationRequest{CallingAE: "VIEWER", CalledAE: "ARCHIVE", RemoteAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 5}})
	for _, class := range network.RetiredStorageSOPClassUIDs() {
		if !slices.Contains(supported, class) || !slices.Contains(allowed, class) {
			t.Errorf("the retired class %s cannot be retrieved", class)
		}
	}
}

// TestSeenClassesAreBounded guards the listener's memory against a caller
// that proposes new private classes without end: the oldest are forgotten,
// the newest never.
func TestSeenClassesAreBounded(t *testing.T) {
	list, bound := dimse.SeenClasses(3*dimse.MaxSeenClasses, func(i int) string { return fmt.Sprintf("1.2.3.%d", i) })
	if bound != dimse.MaxSeenClasses || len(list) != bound {
		t.Fatalf("%d classes are remembered, %d in the set, want %d", len(list), bound, dimse.MaxSeenClasses)
	}
	if !slices.Contains(list, fmt.Sprintf("1.2.3.%d", 3*dimse.MaxSeenClasses-1)) || slices.Contains(list, "1.2.3.0") {
		t.Error("the newest class is forgotten, or the oldest kept")
	}
}

// TestDcmtkStoresARetiredClass guards the default set with dcmtk's
// storescu, which proposes the retired class of the file: it is stored. (A
// private class dcmtk refuses to send, so pynetdicom alone shows those.)
func TestDcmtkStoresARetiredClass(t *testing.T) {
	storescu, py := tool(t, "storescu"), python(t)
	sink := &fakeSink{}
	s := listen(t, row(), sink, nil)
	out, err := command(t, storescu, "--required", "-aet", "SCANNER", "-aec", "ARCHIVE", s.host, s.port,
		variantFile(t, py, usImageRetired, explicitLE)).CombinedOutput()
	if err != nil || len(sink.whole()) != 1 {
		t.Errorf("%d kept, want 1: %v\n%s", len(sink.whole()), err, out)
	}
}

// TestUnknownClassesAreTheLibrarys guards that a class is unknown to the
// receiver when it is one the library would take as storage without knowing
// it, so the two never part over a UID: every class of the registry, and
// private, later, malformed and empty ones. A UID of one component is left
// out: the library takes it, the receiver does not (PS3.5 9.1).
func TestUnknownClassesAreTheLibrarys(t *testing.T) {
	classes := []string{privateClass, laterClass, gePrivateSyntax, "1.2.840.10008.5.1.4.1.1", "1.2.840.10008.5.1.4.1.1.", "1.2.840.10008.9",
		"1.2.03", "1..2", "2.25.1", "", "1.2.x", "9.1", strings.Repeat("1.", 32) + "1"}
	for _, info := range dicomuid.AllUIDInfos() {
		classes = append(classes, info.UID)
	}
	for _, c := range classes {
		want := dicomuid.GetUIDInfo(c) == nil && network.AcceptStorageLike(c, network.RoleProposal{}) == network.AcceptAsStorage
		if got := receive.UnknownStorageClass(c); got != want {
			t.Errorf("%q is unknown: %v, the library %v", c, got, want)
		}
	}
}
