// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"slices"
	"strconv"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/prepared"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// detailLabeled is the audit detail of how many studies a retrieve gave
// labels.
const detailLabeled = "labeled"

// labelsPlace names the entry i of a retrieve's labels, or a field of it: what
// a refusal says of it.
func labelsPlace(i int, field string) string {
	if field != "" {
		field = "." + field
	}
	return "labels[" + strconv.Itoa(i) + "]" + field
}

// checkRetrieveLabels refuses labels that cannot be given to any retrieve
// through the receiver rcv, by what the request and the receiver say, before
// the node is asked anything.
func checkRetrieveLabels(d access.Decision, rcv tenant.Receiver, labels []*v1.StudyLabels) error {
	if len(labels) == 0 {
		return nil
	}
	// The check refused a masked key this method first; it holds here even if
	// that rule moves.
	if err := d.RefuseOriginals(); err != nil {
		return err
	}
	given := make([]tenant.GivenLabels, len(labels))
	for i, l := range labels {
		given[i] = tenant.GivenLabels{StudyUID: l.GetStudyInstanceUid(), Patient: l.GetPatientLabel(), Study: l.GetStudyLabel()}
	}
	if err := tenant.CheckGivenLabels(given, labelsPlace); err != nil {
		return err
	}
	if !rcv.AcceptGivenLabels {
		return precondition("the node's receiver " + rcv.Name + " does not archive files under given labels (accept_given_labels): " +
			"turn it on for the receiver, or pull the studies without labels")
	}
	return nil
}

// retrieveLabels returns the labels of a retrieve of the studies studyUIDs, checked
// by checkRetrieveLabels, as the store takes them: each study's UID as its
// digests under the tenant's uidKey, so nothing kept ties an original UID to a
// label.
func (c *core) retrieveLabels(ctx context.Context, d access.Decision, p tenant.Pipeline, uidKey []byte, labels []*v1.StudyLabels, studyUIDs []string) ([]tenant.RetrieveLabels, error) {
	if len(labels) == 0 {
		return nil, nil
	}
	for i, l := range labels {
		if !slices.Contains(studyUIDs, l.GetStudyInstanceUid()) {
			return nil, invalid(labelsPlace(i, tenant.GivenLabelsUID), "is a study the request does not ask for")
		}
	}
	now := c.now().UTC().Truncate(time.Microsecond)
	expires, most, err := c.preparedLimits(ctx, p, nil, now)
	if err != nil {
		return nil, err
	}
	// The job's entry alone claims the request's idempotency key: a claim is
	// taken once.
	unclaimed := d.WithClientRequestID("")
	out := make([]tenant.RetrieveLabels, len(labels))
	for i, l := range labels {
		u, err := prepared.UID(uidKey, l.GetStudyInstanceUid())
		if err != nil {
			return nil, fieldOf(labelsPlace(i, tenant.GivenLabelsUID), err)
		}
		id := tenant.NewStudyID()
		out[i] = tenant.RetrieveLabels{Study: tenant.NewPreparedStudy{ID: id, NewPatientID: tenant.NewPatientID(), PatientLabel: l.GetPatientLabel(),
			Label: l.GetStudyLabel(), UID: u, UIDGiven: true, Source: tenant.PreparedByRetrieve, KeyID: callerKeyID(d), Expires: expires, MaxWaiting: most,
			MaxUnderPatient: tenant.MaxStudiesUnderPatient, Now: now},
			Audit: unclaimed.Entry(master.OutcomeDone, "", access.Facts{Object: id})}
	}
	return out, nil
}

// mintedUID returns the function that makes again the UID the server made for a
// prepared study of the tenant, whose UID key is given, and refuses while the
// reception pipeline holds a file of that UID the database does not show yet.
// The key is opened before
// the transaction that calls it, which must not read the database another way,
// and is the caller's to clear.
func (c *core) mintedUID(tenantName string, uidKey []byte) tenant.MintedUID {
	return func(id string) (tenant.PreparedUID, error) {
		uid, err := prepared.UID(uidKey, prepared.Mint(uidKey, id))
		if err != nil {
			return tenant.PreparedUID{}, err
		}
		at, err := c.incoming.MintedFiles(tenantName, uid)
		if err == nil {
			err = at.Refusal()
		}
		if err != nil {
			return tenant.PreparedUID{}, err
		}
		return uid, nil
	}
}
