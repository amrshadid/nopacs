// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"time"
)

// LowerCreated keeps a commit's series, study and patient created at the
// earliest held time of the instances beneath them, after the commit added
// instances held at at: a row's created time only moves down, to at when
// it is earlier. Commits of one study may land out of the order of their
// held times (each takes its held time from the caller's clock before its
// transaction), so the first row made is not always the earliest; a
// rebuild derives each row's created time from the rows beneath it (a
// series' from its first instance, a study's from its earliest series, a
// patient's from its earliest study), and the catalog in use must be the
// one a rebuild makes. A study's modalities carry its created time, so
// they move with it. A driver calls it in the commit's transaction after
// the commit's rows were locked (series, study, the study's modalities,
// patient), and in that order, so it takes no lock out of the order every
// commit keeps.
func (k Sending) LowerCreated(ctx context.Context, tx SendingTx, at time.Time, seriesID, studyID, patientID int64) error {
	t := k.D.Time(at)
	for _, q := range []struct {
		sql string
		id  int64
	}{
		{`UPDATE series SET created = ? WHERE id = ? AND created > ?`, seriesID},
		{`UPDATE studies SET created = ? WHERE id = ? AND created > ?`, studyID},
		{`UPDATE study_modalities SET created = ? WHERE study_id = ? AND created > ?`, studyID},
		{`UPDATE patients SET created = ? WHERE id = ? AND created > ?`, patientID},
	} {
		if _, err := tx.Exec(ctx, q.sql, t, q.id, t); err != nil {
			return err
		}
	}
	return nil
}
