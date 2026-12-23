// SPDX-License-Identifier: Apache-2.0

package send

import (
	"context"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// statusDuplicate is Duplicate SOP Instance (PS3.7 Annex C, 0111H): the
// peer answers that it already holds an instance of that SOP Instance UID.
const statusDuplicate = 0x0111

// heldByPeer reports whether a peer's status says it holds an instance of
// that SOP Instance UID already. What it holds is judged by judgeHeld.
func heldByPeer(status uint16) bool { return status == statusDuplicate }

// duplicateResult is what a Duplicate SOP Instance answer (PS3.7 Annex C,
// 0111H) to a send that carried revision rev of the instance counts as;
// corrected says a correction ever replaced the instance's bytes
// (tenant.EverCorrected). A send is at least once: after a crash, or an
// answer lost, an instance the peer took is sent again, and a peer that
// answers the repeat Duplicate holds it, so a send of the first revision of
// an instance never corrected is counted sent with a warning, not refused,
// and the job does not end partial for an instance that reached its peer.
// A corrected instance kept its SOP Instance UID with other bytes (a
// correction that removed a value): the copy the peer kept may be another
// revision, still holding what the correction removed, so its send is
// refused, whatever its revision. That holds for revision 1 too: an edit
// undone puts the first revision's file back, and a peer that took the
// edited copy holds that one. A send of revision 0, which no stored file
// has, is refused. judgeRepeat turns a refusal back into a warning when
// the job's record says this revision already went to the peer.
func duplicateResult(rev int, corrected bool) result {
	if rev > 0 && rev < tenant.MinReplacedRevision && !corrected {
		r := warned(statusDuplicate)
		r.detail = detailHeldByPeer
		return r
	}
	return refused(tenant.FailurePeerRefused, statusDuplicate, detailHeldEarlier)
}

// judgeDuplicate returns res, a send's result, with a Duplicate SOP
// Instance answer judged by the revision rev the send carried and whether
// the instance was ever corrected (duplicateResult); any other result is
// returned as it is.
func judgeDuplicate(res result, rev int, corrected bool) result {
	if res.status != statusDuplicate || res.kind != resultWarned {
		return res
	}
	judged := duplicateResult(rev, corrected)
	judged.sopClass, judged.syntax, judged.transcodedTo = res.sopClass, res.syntax, res.transcodedTo
	return judged
}

// judgeHeld returns res, the result of a send of revision rev of the
// instance uid, with a Duplicate SOP Instance answer judged whole: by the
// revision and the instance's corrections (judgeDuplicate), then by the
// job's record of what it sent (judgeRepeat). Whether the instance was
// ever corrected is read only for a first revision, the one case it
// decides.
func (u *unitRun) judgeHeld(res result, uid string, rev int) result {
	if res.status != statusDuplicate || res.kind != resultWarned {
		return res
	}
	corrected := rev < 1 || rev >= tenant.MinReplacedRevision || u.everCorrected(uid)
	return u.judgeRepeat(judgeDuplicate(res, rev, corrected), uid, rev)
}

// everCorrected reports whether a correction ever replaced the bytes of
// the instance uid, read through the tenant port once per instance and
// unit (readCorrected). A state that cannot be read counts as corrected,
// the answer that refuses rather than counts held a copy the peer may
// hold of another revision.
func (u *unitRun) everCorrected(uid string) bool {
	if c, ok := u.corrected[uid]; ok {
		return c
	}
	u.readCorrected([]string{uid})
	return u.corrected[uid]
}

// readCorrected reads whether each of uids not read yet was ever corrected,
// in reads of at most tenant.MaxCorrectedProbe, and keeps the answers for
// the unit's life. A read that fails is logged once, and each instance it
// asked for is kept as corrected (fail-closed), so a later answer for it
// waits on no second read.
func (u *unitRun) readCorrected(uids []string) {
	if u.corrected == nil {
		u.corrected = map[string]bool{}
	}
	var ask []string
	for _, id := range uids {
		if _, ok := u.corrected[id]; !ok {
			ask = append(ask, id)
		}
	}
	if len(ask) == 0 {
		return
	}
	failClosed := func() {
		for _, id := range ask {
			u.corrected[id] = true
		}
	}
	for len(ask) > 0 {
		n := min(len(ask), tenant.MaxCorrectedProbe)
		ctx, cancel := context.WithTimeout(context.WithoutCancel(u.ctx), opTimeout)
		got, err := u.p.EverCorrected(ctx, ask[:n])
		cancel()
		if err != nil {
			u.log.Warn("sender: whether an instance was ever corrected could not be read; a Duplicate answer is refused",
				"reason", fault.Message(err))
			failClosed()
			return
		}
		for _, id := range ask[:n] {
			u.corrected[id] = got[id] != ""
		}
		ask = ask[n:]
	}
}
