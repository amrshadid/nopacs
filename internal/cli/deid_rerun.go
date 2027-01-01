// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newDeidRerun builds "deid rerun".
func (a *app) newDeidRerun() *cobra.Command {
	var profileRef, reason string
	var preview, pixels, wait bool
	cmd := &cobra.Command{
		Use:   "rerun <tenant> [<patient>[/<study>[/<series>]]] (--profile <name>[@<version>] [--preview] | --pixels) --reason TEXT [--wait]",
		Short: "Run a newer profile version over archived data, a new revision of each file it changes",
		Long: `Run a newer profile version over data already archived de-identified. The
archived file is the only original there is, and what the version that made it
decided is already done in it, so only what the newer version decides otherwise,
and only where it lets through less, is done: an element it removes, empties,
replaces by a constant, generalizes or cleans. Each file that changes becomes a
new revision, as "correction edit" makes one: the superseded revision is kept
until the purge, "correction undo" gives it back before then, and the check
after runs over each new revision. A file the check holds is not written. A file
the newer version changes nothing in is skipped.

Name the version that archived the files to take out what an earlier nopacs let
through under the same rules. Run it before a newer version that dropped a rule: a
file that still holds something its own version takes out and the newer one leaves
is refused to the newer (deid_failed/rerun_run_own_version_first) until then. A
re-run goes over every file in its scope, whichever version archived it, so an
older version run over a whole tenant also takes out what a newer one rightly
kept: name the patient, study or series that holds the files "job failures" lists,
and use --preview first.

Some archived values cannot be told from one received: a shifted date, a lookup
code, a value made from hashes by a template, a hash that is a word of letters, a
Patient ID the patient's label holds, an overlay whose description is kept. Each is
left as archived and its file counted under "undecidable" in the job's tallies, by
kind, with what it means under them ("job show"); most such values are the
archive's own. Where one may have been received, run a version that removes or
empties the element.

Refused, with a fixed detail ("job failures" lists each): a version that lets
through more than the one that made the file (loosens_lower_layer: it would need
the original, which de-identified data does not keep); an element the newer
version would shift or look up that the older one left, or would hash or remap
when the older one did not keep it as received (deid_failed/rerun_needs_original;
a value kept as received is hashed or remapped under the tenant's keys). A
version with pixel rules, or one that clears an overlay embedded in the pixels
which the older version kept, changes an image as a reception under it would,
over pixels archived as received, its pixel rules stacked over the tenant's base;
when it has a pixel rule, even one that changes nothing, it is refused for an image
whose older version has pixel rules too or whose record says one filled it
(deid_failed/rerun_pixel_rules), whose series was defaced or which a correction
rewrote (deid_failed/rerun_pixels_not_original), whose pixel rule reads an element
the older version changed (deid_failed/rerun_pixel_conditions), or whose fill would
write it uncompressed (deid_failed/rerun_catalog_element). A new revision keeps the
defacing record of a defaced image and the Clean Pixel Data record of an image
filled at reception; a defaced image whose series names no defacing method is
refused (deid_failed/rerun_defacing_record).
Also refused: a file a hold covers (held_by_hold); a file another
correction not ended holds (held_by_correction): a relabel or an edit keeps its
target until it is purged, so a re-run straight after one rewrites none of its
files and ends partial; purge it ("correction purge", or wait for its grace
period to end) and run the re-run again. An instance archived as received passes
with a note: a profile run over it is a reception's work.

--preview writes nothing and counts what would change by element and action, with
no value, in the job's tallies ("job show").

--pixels, in place of --profile, blanks the archived images again by the
tenant's pixel templates as they are now ("deid template"), for images archived
before a template for their device was added or changed. Each image is judged
under the version it records: when that version fills its pixels by template and
a template fits the image's header as archived, the template's rectangles are
filled with black in every frame, in the transfer syntax the image is stored in,
and the image becomes a new revision. A lossless image stays lossless, even a
JPEG 2000 one stored under its lossy syntax. An image already black there is left
as it is; one no template fits is left as it is and listed by "job failures"
with the detail pixels_no_template. An image stored in JPEG XL lossy or a video
syntax, which no coder here writes, is kept as it is and listed by "job failures" with
the detail pixels_kept/<transfer syntax>. A template is matched by the
manufacturer and model the archived header still holds, so an image whose
version removed them fits none.

The version is fixed when the job
is made (NAME alone is the latest). The job is a deid job: "job watch", "job
pause", "job cancel" and "job retry" work on it, and it goes on after a
restart. It needs the admin role on the tenant, never a masked key; --reason is
recorded in the audit log.` + deidLong,
		Example: `  nopacs deid rerun lab1 --profile research@5 --reason "the site now removes KVP" --preview --wait
  nopacs deid rerun lab1 pat-0017 --profile research@5 --reason "the site now removes KVP" --wait
  nopacs deid rerun lab1 --pixels --reason "the ultrasound template now covers the date line" --wait`,
		Args: rangeArgs(1, 2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if pixels {
				if profileRef != "" || preview {
					return fault.New(fault.Invalid, "--pixels blanks each image under the version it records: give no --profile and no --preview")
				}
				if reason == "" {
					return fault.New(fault.Invalid, "say why with --reason")
				}
				dj := &v1.DeidJob{Mode: v1.DeidJobMode_DEID_JOB_MODE_RERUN_PIXELS, Reason: reason}
				var err error
				if dj.PatientLabel, dj.StudyLabel, dj.SeriesLabel, err = parseTarget(args[1:]); err != nil {
					return err
				}
				dj.Id = targetID(args[1:])
				return a.createDeidJob(ctx, cmd, args[0], dj, wait)
			}
			if profileRef == "" {
				return fault.New(fault.Invalid, "name the profile version to run with --profile, such as research@5")
			}
			if reason == "" && !preview {
				return fault.New(fault.Invalid, "say why with --reason")
			}
			ref, err := parseVersionArg(profileRef)
			if err != nil {
				return err
			}
			dj := &v1.DeidJob{Mode: v1.DeidJobMode_DEID_JOB_MODE_RERUN, Profile: ref.Name, ProfileVersion: ref.Version, Reason: reason}
			if preview {
				dj.Mode, dj.Reason = v1.DeidJobMode_DEID_JOB_MODE_RERUN_PREVIEW, ""
			}
			if dj.PatientLabel, dj.StudyLabel, dj.SeriesLabel, err = parseTarget(args[1:]); err != nil {
				return err
			}
			dj.Id = targetID(args[1:])
			return a.createDeidJob(ctx, cmd, args[0], dj, wait)
		}),
	}
	cmd.Flags().StringVar(&profileRef, "profile", "", "the profile version to run, <name>[@<version>]")
	cmd.Flags().StringVar(&reason, "reason", "", "why the profile is re-run; required unless --preview")
	cmd.Flags().BoolVar(&preview, "preview", false, "count what would change, by element and action, and write nothing")
	cmd.Flags().BoolVar(&pixels, "pixels", false, "blank the archived images again by the tenant's pixel templates as they are now, in place of --profile")
	cmd.Flags().BoolVar(&wait, "wait", false, `follow the job until it ends, as "job watch" does, with its exit codes`)
	return cmd
}
