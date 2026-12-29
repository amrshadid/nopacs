// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// splitRef reads "<patient>/<study>/<series>" style references: between lo and
// hi non-empty parts separated by "/". A label never holds a slash (the label
// rule), so the split is unambiguous.
func splitRef(arg string, lo, hi int, shape string) ([]string, error) {
	parts := strings.Split(arg, "/")
	if len(parts) < lo || len(parts) > hi {
		return nil, fault.New(fault.Invalid, fmt.Sprintf("%q is not %s", output.Clean(arg), shape))
	}
	for _, p := range parts {
		if p == "" {
			return nil, fault.New(fault.Invalid, fmt.Sprintf("%q is not %s: a part is empty", output.Clean(arg), shape))
		}
	}
	return parts, nil
}

// refID returns arg when it is the stable id of a row of one of levels (a
// kind prefix, pat_, stu_ or ser_, and 16 characters of a-z and 2-7, as
// "show" prints them), which a command takes wherever it takes labels; ""
// otherwise. A text of that shape is always an id: the label rule refuses
// it as a label (label.IDShaped), wherever a label is made or given.
func refID(arg string, levels ...string) string {
	level, ok := tenant.CatalogIDLevel(arg)
	if !ok || !slices.Contains(levels, level) {
		return ""
	}
	return arg
}

// newSeries builds the series noun.
func (a *app) newSeries() *cobra.Command {
	return group("series", "Show a series of the archive and its DICOM headers, and make download links for it",
		`A series is one DICOM series of a study of one patient, as the catalog
holds it. Name it as <patient>/<study>/<series> after the tenant.`, a.newSeriesShow(), a.newLink())
}

// seriesDetails lists a series' catalog row as labeled values.
func (a *app) seriesDetails(s *v1.Series) []output.Pair {
	pairs := []output.Pair{
		{Label: "Patient", Value: s.GetPatientLabel()},
		{Label: "Study", Value: s.GetStudyLabel()},
		{Label: "Series", Value: s.GetLabel()},
	}
	// The archive's ids are for a script that keeps them; a person names
	// things by their labels, so the ids wait for --verbose.
	pairs = append(pairs, a.verboseOnly("ID", s.GetId())...)
	pairs = append(pairs, a.verboseOnly("Study id (archive)", s.GetStudyId())...)
	pairs = append(pairs, a.verboseOnly("Patient id (archive)", s.GetPatientId())...)
	pairs = append(pairs, []output.Pair{
		{Label: "Series UID", Value: output.Value(s.GetValuesWithheld(), s.GetSeriesInstanceUid())},
		{Label: "Modality", Value: output.Value(s.GetValuesWithheld(), s.GetModality())},
		{Label: "Series number", Value: seriesNumber(s)},
		{Label: "Description", Value: output.Value(s.GetValuesWithheld(), s.GetSeriesDescription())},
	}...)
	pairs = append(pairs, acquisitionPairs(s)...)
	return append(append(pairs, []output.Pair{
		{Label: "Instances", Value: output.Count(s.GetInstanceCount(), s.GetCountsWithheld())},
		{Label: "Size", Value: sizeOr(s.GetSizeBytes(), s.GetCountsWithheld())},
		{Label: "Storage", Value: output.Dash(s.GetStorage())},
		{Label: "Manifest SHA-256", Value: output.Dash(s.GetManifestSha256())},
		{Label: "Receiver", Value: output.Dash(s.GetReceiver())},
		{Label: "Archived", Value: a.when(s.GetArchiveTime())},
		{Label: "Updated", Value: a.when(s.GetUpdateTime())},
	}...), defacingPairs(s.GetDefacing())...)
}

// acquisitionPairs lists what the series' files say of how it was made, a
// line only for each value the answer holds: a withheld value is said by the
// lines above it.
func acquisitionPairs(s *v1.Series) []output.Pair {
	var out []output.Pair
	text := func(label, v string) {
		if v != "" {
			out = append(out, output.Pair{Label: label, Value: output.Clean(v)})
		}
	}
	number := func(label string, v *float64, unit string) {
		if v != nil {
			out = append(out, output.Pair{Label: label, Value: strconv.FormatFloat(*v, 'g', -1, 64) + " " + unit})
		}
	}
	text("Protocol", s.GetProtocolName())
	text("Body part", s.GetBodyPartExamined())
	text("Manufacturer", s.GetManufacturer())
	text("Image type", strings.Join(s.GetImageType(), `\`))
	number("Field strength", s.MagneticFieldStrength, "T")
	number("Slice thickness", s.SliceThickness, "mm")
	number("Repetition time", s.RepetitionTime, "ms")
	number("Echo time", s.EchoTime, "ms")
	return out
}

// instanceJSON is one instance of "series show --metadata --json": its DICOM
// JSON is an object, not a string holding JSON.
type instanceJSON struct {
	InstanceID        string `json:"instanceId"`
	SOPInstanceUID    string `json:"sopInstanceUid"`
	TransferSyntaxUID string `json:"transferSyntaxUid"`
	JSONTooLarge      bool   `json:"jsonTooLarge"`
	BulkDataOmitted   bool   `json:"bulkDataOmitted"`
	// Profile is the profile version that de-identified the instance,
	// "name@version"; left out for one archived as received.
	Profile   string          `json:"profile,omitempty"`
	DicomJSON json.RawMessage `json:"dicomJson"`
}

// profileOf writes the profile version an instance names as
// "name@version", or "" for none.
func profileOf(in *v1.InstanceMetadata) string {
	p := in.GetProfile()
	if p == nil {
		return ""
	}
	return p.GetName() + "@" + strconv.Itoa(int(p.GetVersion()))
}

// seriesJSON is the document of "series show --json".
type seriesJSON struct {
	Series         json.RawMessage `json:"series"`
	ManifestSHA256 string          `json:"manifestSha256,omitempty"`
	Instances      []instanceJSON  `json:"instances,omitempty"`
}

// newSeriesShow builds "series show".
func (a *app) newSeriesShow() *cobra.Command {
	var metadata bool
	var instance string
	cmd := &cobra.Command{
		Use:   "show <tenant> <patient>/<study>/<series> [--metadata] [--instance ID]",
		Short: "Show a series' catalog row, and its instances' DICOM headers on request",
		Long: `Show the catalog's row of one series: its series, modality, counts, size,
storage and the SHA-256 of its manifest.

--metadata also shows the header of every instance of the series, a page at a
time, as a table of each attribute's keyword, tag, VR and value, with the
transfer syntax by name (a sequence shows how many items it has; --json has
the whole header in the DICOM JSON model, PS3.18 Annex F, with bulk data
referred to by URI). --instance ID shows the header of that one instance alone (the id as
"catalog series" and "dataset download" name it), with or without --metadata. An
instance whose header is longer than 1 MiB, or whose file is in the deflated
transfer syntax, is marked as such. With --json each header is a JSON object
under "dicomJson". Headers hold what the sender sent, identifying data
included.`,
		Example: `  nopacs series show lab1 pat-3f9a/stu-81c2/ser-07d4
  nopacs series show lab1 pat-3f9a/stu-81c2/ser-07d4 --metadata --json
  nopacs series show lab1 pat-3f9a/stu-81c2/ser-07d4 --instance i-5b1e2c`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			id := refID(args[1], "series")
			ref := []string{"", "", ""}
			if id == "" {
				var err error
				if ref, err = splitRef(args[1], 3, 3, "a series: use <patient>/<study>/<series>, or its id"); err != nil {
					return err
				}
			}
			if cmd.Flags().Changed("instance") {
				if instance == "" {
					return fault.New(fault.Invalid, "--instance names an instance's id; it cannot be empty")
				}
				metadata = true
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetSeriesResponse, error) {
				return c.Catalog.GetSeries(ctx, &v1.GetSeriesRequest{Tenant: args[0], PatientLabel: ref[0], StudyLabel: ref[1], SeriesLabel: ref[2], Id: id})
			})
			if err != nil {
				return err
			}
			// A series named by its id is read on by the labels it has now.
			ref = []string{res.GetSeries().GetPatientLabel(), res.GetSeries().GetStudyLabel(), res.GetSeries().GetLabel()}
			readPages := func(each func(*v1.GetSeriesMetadataResponse) error) error {
				if instance != "" {
					// One instance's header is one call, answered in the
					// shape of a page so both paths write it alike.
					one, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetInstanceMetadataResponse, error) {
						return c.Metadata.GetInstanceMetadata(ctx, &v1.GetInstanceMetadataRequest{
							Tenant: args[0], PatientLabel: ref[0], StudyLabel: ref[1], SeriesLabel: ref[2], InstanceId: instance,
						})
					})
					if err != nil {
						return err
					}
					return each(&v1.GetSeriesMetadataResponse{Instances: []*v1.InstanceMetadata{one.GetInstance()}, ManifestSha256: res.GetSeries().GetManifestSha256()})
				}
				token := ""
				for {
					page, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetSeriesMetadataResponse, error) {
						return c.Metadata.GetSeriesMetadata(ctx, &v1.GetSeriesMetadataRequest{
							Tenant: args[0], PatientLabel: ref[0], StudyLabel: ref[1], SeriesLabel: ref[2], PageSize: 100, PageToken: token,
						})
					})
					if err != nil {
						return err
					}
					if err := each(page); err != nil {
						return err
					}
					if page.GetNextPageToken() == "" {
						return nil
					}
					if page.GetNextPageToken() == token {
						return fault.New(fault.Internal, "the server answered the same page token twice")
					}
					token = page.GetNextPageToken()
				}
			}
			if a.opts.json {
				doc := seriesJSON{}
				opts := protojson.MarshalOptions{EmitUnpopulated: true}
				if doc.Series, err = opts.Marshal(res.GetSeries()); err != nil {
					return fault.Wrap(fault.Internal, err, "encoding the series as JSON")
				}
				if metadata {
					doc.Instances = []instanceJSON{}
					if err := readPages(func(p *v1.GetSeriesMetadataResponse) error {
						doc.ManifestSHA256 = p.GetManifestSha256()
						for _, in := range p.GetInstances() {
							ij := instanceJSON{
								InstanceID: in.GetInstanceId(), SOPInstanceUID: in.GetSopInstanceUid(), TransferSyntaxUID: in.GetTransferSyntaxUid(),
								JSONTooLarge: in.GetJsonTooLarge(), BulkDataOmitted: in.GetBulkDataOmitted(), Profile: profileOf(in), DicomJSON: json.RawMessage("null"),
							}
							if in.GetDicomJson() != "" {
								ij.DicomJSON = json.RawMessage(in.GetDicomJson())
							}
							doc.Instances = append(doc.Instances, ij)
						}
						return nil
					}); err != nil {
						return err
					}
				}
				return a.write(func(w io.Writer) error { return output.JSONValue(w, doc) })
			}
			if err := a.write(func(w io.Writer) error { return output.Details(w, a.style(), a.seriesDetails(res.GetSeries())) }); err != nil {
				return err
			}
			if !metadata {
				return nil
			}
			return readPages(func(p *v1.GetSeriesMetadataResponse) error {
				return a.write(func(w io.Writer) error {
					for _, in := range p.GetInstances() {
						made := ""
						if p := profileOf(in); p != "" {
							made = ", de-identified by " + output.Clean(p)
						}
						if _, err := fmt.Fprintf(w, "\nInstance %s (transfer syntax %s%s)\n", output.Clean(in.GetInstanceId()), output.Clean(transferSyntaxName(in.GetTransferSyntaxUid())), made); err != nil {
							return err
						}
						if in.GetJsonTooLarge() {
							if _, err := fmt.Fprintln(w, "(header not shown: longer than 1 MiB)"); err != nil {
								return err
							}
							continue
						}
						if rows, err := headerRows(in.GetDicomJson()); err != nil {
							// Not the DICOM JSON model: shown as the server sent it.
							if _, err := fmt.Fprintln(w, output.Clean(in.GetDicomJson())); err != nil {
								return err
							}
						} else if len(rows) == 0 {
							if _, err := fmt.Fprintln(w, "(the header holds no attributes)"); err != nil {
								return err
							}
						} else if err := output.Table(w, a.style(), []string{"NAME", "KEYWORD", "TAG", "VR", "VALUE"}, rows); err != nil {
							return err
						}
						if in.GetBulkDataOmitted() {
							if _, err := fmt.Fprintln(w, "(bulk data left out: the file is in the deflated transfer syntax; download the file)"); err != nil {
								return err
							}
						}
					}
					return nil
				})
			})
		}),
	}
	cmd.Flags().BoolVar(&metadata, "metadata", false, "also show the DICOM header of every instance of the series, as a table of keyword, tag, VR and value (--json has the DICOM JSON)")
	cmd.Flags().StringVar(&instance, "instance", "", "show the DICOM header of this one instance of the series, by its id")
	return cmd
}
