// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"slices"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// An uploader (master.RoleUploader) is a key that can only upload. The
// requirement table lets it through only to store over STOW-RS, to read the
// stow receivers that list it and to read the receptions its own requests
// made (access.Requirement.OrUploader); this file holds what those handlers
// answer it: only what is its own, and of that only what tells it what
// became of its files, so an uploader's key that leaks opens nothing of the
// archive.

// maxUploaderReceiverPages bounds the pages of a tenant's receivers read to
// find those that list an uploader's key: each page is master.MaxPageLimit
// receivers, far more than a tenant has.
const maxUploaderReceiverPages = 10

// uploaderLine returns the ids an uploader's requests were made under: its
// key's and those of the keys it was rotated from (master.RotationLine), so
// what a key's requests made stays its successor's after a rotation.
func (c *core) uploaderLine(ctx context.Context, d access.Decision) ([]string, error) {
	return master.RotationLine(ctx, c.master, d.Principal().KeyID())
}

// inLine reports whether any of ids is one of line.
func inLine(ids, line []string) bool {
	return slices.ContainsFunc(ids, func(id string) bool { return slices.Contains(line, id) })
}

// lineOnly returns the ids of ids that are of line, in their order.
func lineOnly(ids, line []string) []string {
	var out []string
	for _, id := range ids {
		if slices.Contains(line, id) {
			out = append(out, id)
		}
	}
	return out
}

// uploaderOwns reports whether an uploader whose line is line brought files
// to r: a request made with one of its keys is among r's (Reception.KeyIDs).
func uploaderOwns(r tenant.Reception, line []string) bool { return inLine(r.KeyIDs, line) }

// uploaderReception returns a reception as an uploader is told it
// (reception.proto, Reception): what became of its files, never where they
// were filed, what other arrivals of the study there were, or who else
// uploaded.
func uploaderReception(m *v1.Reception, line []string) *v1.Reception {
	return &v1.Reception{
		Id: m.GetId(), Receiver: m.GetReceiver(), StudyInstanceUid: m.GetStudyInstanceUid(),
		Step: m.GetStep(), Counts: m.GetCounts(), Failure: m.GetFailure(),
		StartTime: m.GetStartTime(), LastFileTime: m.GetLastFileTime(), StepTime: m.GetStepTime(), EndTime: m.GetEndTime(),
		FilesJoined: m.GetFilesJoined(), KeyIds: lineOnly(m.GetKeyIds(), line),
	}
}

// listsLine reports whether r is a stow receiver that lists a key of line
// (tenant.STOWReceiver.Accepts), the receivers an uploader stores through.
func listsLine(r tenant.Receiver, line []string) bool {
	return r.Type == tenant.ReceiverSTOW && slices.ContainsFunc(line, r.STOW.Accepts)
}

// uploaderReceiver returns a receiver as an uploader is told it
// (receiver.proto, Receiver): what it needs to store through it and follow
// what it stored, never where files go or how they are named, and of the
// profile only whether there is one.
func uploaderReceiver(m *v1.Receiver, line []string) *v1.Receiver {
	out := &v1.Receiver{
		Name: m.GetName(), Enabled: m.GetEnabled(), Health: m.GetHealth(),
		QuietPeriod: m.GetQuietPeriod(), MaxFileBytes: m.GetMaxFileBytes(), AcceptGivenLabels: m.GetAcceptGivenLabels(),
	}
	if s := m.GetStow(); s != nil {
		out.Type = &v1.Receiver_Stow{Stow: &v1.StowReceiver{KeyIds: lineOnly(s.GetKeyIds(), line), MaxRequestBytes: s.GetMaxRequestBytes()}}
	}
	switch m.GetDeidentification().(type) {
	case *v1.Receiver_AsReceived:
		out.Deidentification = &v1.Receiver_AsReceived{AsReceived: m.GetAsReceived()}
	case *v1.Receiver_Profile:
		out.Deidentification = &v1.Receiver_Profile{Profile: &v1.ProfileVersionRef{}}
	}
	return out
}

// uploaderReceivers returns the receivers of the tenant that list a key of
// line, read whole (at most maxUploaderReceiverPages pages): a key id is
// listed by at most one stow receiver of a tenant, so they are few.
func uploaderReceivers(ctx context.Context, p tenant.Pipeline, line []string) ([]tenant.Receiver, error) {
	var out []tenant.Receiver
	cursor := ""
	for range maxUploaderReceiverPages {
		items, next, err := p.ListReceivers(ctx, master.Page{Cursor: cursor, Limit: master.MaxPageLimit})
		if err != nil {
			return nil, err
		}
		for _, r := range items {
			if listsLine(r, line) {
				out = append(out, r)
			}
		}
		if next == "" {
			break
		}
		cursor = next
	}
	return out, nil
}
