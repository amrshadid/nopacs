// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
	"unicode/utf8"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/prepared"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The request headers a STOW-RS request into one study gives the labels in
// that its files are archived under: each value the percent-encoded (RFC 3986
// 2.1) UTF-8 of one label, since a field value is US-ASCII (RFC 9110 5.5).
// STOW-RS has no place of its own for a label (PS3.18 10.5.1).
const (
	PatientLabelHeader = "Nopacs-Patient-Label"
	StudyLabelHeader   = "Nopacs-Study-Label"
)

// LabelsHeader is the response header of a STOW-RS request whose labels were
// taken for the files it stores, always LabelsAccepted and never a label. A
// server that does not know the request's headers, or a proxy that drops them,
// leaves it out, and only by that can a client tell that its files go under
// labels it did not give (RFC 9110 5.1: an unknown field is ignored).
const (
	LabelsHeader   = "Nopacs-Labels"
	LabelsAccepted = "accepted"
)

const (
	// messageMaskedKeyGivesLabels refuses labels sent with a masked key: they
	// go with the original Study Instance UID the path names, and the answer
	// would tell whether the tenant knows it.
	messageMaskedKeyGivesLabels = "a masked key does not give labels with its files; prepare the study without a Study Instance UID instead"
	// messageReceiverTakesNoLabels refuses labels at a receiver that is not
	// set to take them. The files are not kept: archived under the naming
	// rule's labels, they would be where the sender did not put them.
	messageReceiverTakesNoLabels = "the receiver does not archive files under given labels (accept_given_labels), so no file of the request was kept: " +
		"turn it on for the receiver, or send the files without the labels"
	// messageUploaderLabels is the one answer of a key that can only upload for
	// every refusal that depends on what the tenant holds: such a key reads
	// nothing of the archive. The tenant's log keeps the real one.
	messageUploaderLabels = "the files cannot be archived under the labels given with them, so no file of the request was kept: " +
		"send other labels or none, or ask a person of the archive"
)

// givenLabels are the labels a request's headers give; the zero value is a
// request that gives none.
type givenLabels struct{ patient, study string }

// any reports whether the request gives labels.
func (g givenLabels) any() bool { return g != givenLabels{} }

// labelHeader reads one label of the level from the header name, empty when
// the request does not have it. An error names the header and never repeats
// its value, which may be a name of the patient given by mistake.
func labelHeader(h http.Header, name, level string) (string, error) {
	values := h.Values(name)
	if len(values) == 0 {
		return "", nil
	}
	if len(values) > 1 {
		return "", invalid(name, "is given more than once")
	}
	for i := range len(values[0]) {
		if values[0][i] >= utf8.RuneSelf {
			return "", invalid(name, "holds a byte that is not US-ASCII; percent-encode the label's UTF-8 (RFC 3986 2.1)")
		}
	}
	s, err := url.PathUnescape(values[0])
	if err != nil || !utf8.ValidString(s) {
		return "", invalid(name, "is not percent-encoded UTF-8 (RFC 3986 2.1)")
	}
	return s, fieldOf(name, tenant.ValidateLabel(level, s))
}

// headerLabels reads the labels a STOW-RS request into the study gives, "" for the
// service's root. They name one study, so only a request into one takes them.
func headerLabels(h http.Header, studyUID string) (givenLabels, error) {
	var g givenLabels
	var err error
	if g.patient, err = labelHeader(h, PatientLabelHeader, "patient"); err != nil {
		return givenLabels{}, err
	}
	if g.study, err = labelHeader(h, StudyLabelHeader, "study"); err != nil {
		return givenLabels{}, err
	}
	switch {
	case !g.any():
		return g, nil
	case g.patient == "":
		return givenLabels{}, invalid(StudyLabelHeader, "is given without "+PatientLabelHeader+": a study's label is one of its patient's")
	case studyUID == "":
		return givenLabels{}, invalid(PatientLabelHeader, "is taken only by a request into one study, .../dicom-web/studies/<Study Instance UID>")
	}
	return g, nil
}

// labelReceiver returns the row of the receiver called name, which takes given
// labels, or why the caller or the receiver takes none, by what each is and
// before anything the tenant holds of patients is read. The row is read now,
// as the pipeline reads it for the files: the running endpoint keeps the one it
// was started with, and is not restarted for a change of this setting.
func labelReceiver(ctx context.Context, d access.Decision, p tenant.Pipeline, name string) (tenant.Receiver, error) {
	if d.Masked() {
		return tenant.Receiver{}, fault.New(fault.Denied, messageMaskedKeyGivesLabels)
	}
	rcv, err := p.Receiver(ctx, name)
	if err != nil {
		return tenant.Receiver{}, err
	}
	if !rcv.AcceptGivenLabels {
		// Aborted is answered 409, as PS3.18 10.5.3 answers a request none of
		// whose instances was stored.
		return tenant.Receiver{}, fault.New(fault.Aborted, messageReceiverTakesNoLabels)
	}
	return rcv, nil
}

// giveLabels sets the labels g aside for the study of the UID, as a prepared
// study: the one way files come under labels a caller gave. It is called
// before the first part the pipeline could keep is handed to it, so the record
// is committed before a file is kept, and what is then done with it (the search of the labels for what a
// receiver removes, the comparison of the patient, the holds) is what is done
// for every prepared study when its files are identified.
func (c *core) giveLabels(ctx context.Context, d access.Decision, p tenant.Pipeline, tenantName string, rcv tenant.Receiver, studyUID string, g givenLabels) error {
	now := c.now().UTC().Truncate(time.Microsecond)
	expires, most, err := c.preparedLimits(ctx, p, nil, now)
	if err != nil {
		return err
	}
	key, err := c.reg.UIDKey(ctx, tenantName)
	if err != nil {
		return err
	}
	defer clear(key)
	u, err := prepared.UID(key, studyUID)
	if err != nil {
		return err
	}
	n := tenant.NewPreparedStudy{ID: tenant.NewStudyID(), NewPatientID: tenant.NewPatientID(), PatientLabel: g.patient, Label: g.study, UID: u, UIDGiven: true,
		Source: tenant.PreparedByUpload, KeyID: callerKeyID(d), Expires: expires, MaxWaiting: most, MaxUnderPatient: tenant.MaxStudiesUnderPatient, Now: now}
	role := master.RoleWriter
	if d.Uploader() {
		// An uploader is no writer (master.Role.Meets).
		role = master.RoleUploader
		if n.MakerKeys, err = c.uploaderLine(ctx, d); err != nil {
			return err
		}
		n.MaxOfMaker = tenant.MaxStudiesOfUploader
	}
	minted := func(id string) (tenant.PreparedUID, error) { return prepared.UID(key, prepared.Mint(key, id)) }
	return p.GiveStudyLabels(ctx, n, rcv.Deidentifies(), minted, changeEntry(d, access.Facts{Object: n.ID}), c.roleGuard(d, role))
}

// failGivenLabels records and answers a request whose labels were refused.
// What the tenant holds that is in the way is answered 409 (PS3.18 10.5.3),
// and to an uploader in one fixed text.
func (c *core) failGivenLabels(d access.Decision, st tenant.Store, facts access.Facts, err error) error {
	kind := fault.KindOf(err)
	reason, _ := access.RefusedAtChange(err)
	ref, _ := d.Tenant()
	if kind != fault.Conflict && kind != fault.Precondition || reason != "" || c.writable(ref.Name) != nil {
		return c.failWith(d, st, facts, err)
	}
	if d.Uploader() {
		outcome, reason := outcomeOf(err)
		c.record(d, st, outcome, reason, facts)
		return c.toAPI(d, fault.New(fault.Aborted, messageUploaderLabels))
	}
	if kind == fault.Precondition {
		err = fault.Wrap(fault.Aborted, err, fault.Message(err))
	}
	return c.failWith(d, st, facts, err)
}

// beforeParts returns what a STOW-RS request does before its first part that
// could be kept, nil for one that gives no labels (stow.Request.Before). It
// says in the answer's header h that the labels were taken.
func (c *core) beforeParts(h http.Header, d access.Decision, p tenant.Pipeline, tenantName string, rcv tenant.Receiver, studyUID string, g givenLabels) func(context.Context) error {
	if !g.any() {
		return nil
	}
	return func(ctx context.Context) error {
		if err := c.giveLabels(ctx, d, p, tenantName, rcv, studyUID, g); err != nil {
			return err
		}
		h.Set(LabelsHeader, LabelsAccepted)
		return nil
	}
}
