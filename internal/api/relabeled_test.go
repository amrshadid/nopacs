// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/api/codes"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
)

// downloadError calls the download of path as c, as the server's pattern
// route does (downloadStandIn), and returns the error the handler answered,
// whose message the server writes in the answer's body.
func downloadError(t *testing.T, e *env, c caller, path string) error {
	t.Helper()
	h, err := api.New(api.Config{Access: e.access, Registry: e.registry, Master: e.faulty, NewID: e.newID, Settings: e.known, Keys: e.keys, Now: e.now})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
	segs := strings.Split(path, "/")
	for i, name := range map[int]string{2: "tenant", 4: "patient", 5: "study", 6: "series", 7: "instance"} {
		r.SetPathValue(name, segs[i])
	}
	need, facts := api.DownloadNeed(r)
	facts.Method, facts.RequestID, facts.RemoteAddress = api.DownloadPattern, "dl-relabeled", "127.0.0.1:1"
	d, err := e.access.Check(r.Context(), access.APIKey(c.key), need, facts)
	if err != nil {
		t.Fatal(err)
	}
	return h.Download(api.WithDecision(r.Context(), d), httptest.NewRecorder(), r)
}

// messageOf returns the message an API error or a handler's error carries.
func messageOf(err error) string {
	var ce *connect.Error
	if errors.As(err, &ce) {
		return ce.Message()
	}
	return fault.Message(err)
}

// isNotFound reports whether err is NOT_FOUND, as an API error or as a
// handler's error.
func isNotFound(err error) bool {
	return connect.CodeOf(err) == connect.CodeNotFound || fault.KindOf(err) == fault.NotFound
}

// labelRead is one read that names labels, made as a caller.
type labelRead struct {
	name string
	call func(who caller) error
	// want is what the pointer names for the old labels.
	want string
}

// labelReads returns every read that names labels, asked by the labels p
// and the instance uid.
func labelReads(t *testing.T, c *correctionArchive, p label.Path, uid string) []labelRead {
	ctx := context.Background()
	return []labelRead{
		{"GetPatient", func(who caller) error {
			_, err := c.as(who).catalog.GetPatient(ctx, &v1.GetPatientRequest{Tenant: "lab1", PatientLabel: p.Patient})
			return err
		}, "patient pat-renamed"},
		{"GetStudy", func(who caller) error {
			_, err := c.as(who).catalog.GetStudy(ctx, &v1.GetStudyRequest{Tenant: "lab1", PatientLabel: p.Patient, StudyLabel: p.Study})
			return err
		}, "patient pat-renamed, study " + p.Study},
		{"GetSeries", func(who caller) error {
			_, err := c.as(who).catalog.GetSeries(ctx, &v1.GetSeriesRequest{Tenant: "lab1", PatientLabel: p.Patient, StudyLabel: p.Study, SeriesLabel: p.Series})
			return err
		}, "patient pat-renamed, study " + p.Study + ", series " + p.Series},
		{"ListStudies", func(who caller) error {
			_, err := c.as(who).catalog.ListStudies(ctx, &v1.ListStudiesRequest{Tenant: "lab1", PatientLabel: p.Patient})
			return err
		}, "patient pat-renamed"},
		{"ListSeries", func(who caller) error {
			_, err := c.as(who).catalog.ListSeries(ctx, &v1.ListSeriesRequest{Tenant: "lab1", PatientLabel: p.Patient, StudyLabel: p.Study})
			return err
		}, "patient pat-renamed, study " + p.Study},
		{"GetSeriesMetadata", func(who caller) error {
			_, err := c.as(who).metadata.GetSeriesMetadata(ctx, &v1.GetSeriesMetadataRequest{Tenant: "lab1", PatientLabel: p.Patient, StudyLabel: p.Study, SeriesLabel: p.Series})
			return err
		}, "series " + p.Series},
		{"GetInstanceMetadata", func(who caller) error {
			_, err := c.as(who).metadata.GetInstanceMetadata(ctx, &v1.GetInstanceMetadataRequest{Tenant: "lab1", PatientLabel: p.Patient, StudyLabel: p.Study,
				SeriesLabel: p.Series, InstanceId: uid})
			return err
		}, "series " + p.Series},
		{"ReadFiles", func(who caller) error {
			st, err := c.as(who).data.ReadFiles(ctx, &v1.ReadFilesRequest{Tenant: "lab1", PatientLabel: p.Patient})
			if err != nil {
				return err
			}
			defer func() { _ = st.Close() }()
			_, err = st.Receive()
			return err
		}, "patient pat-renamed"},
		{"download", func(who caller) error { return downloadError(t, c.env, who, downloadPath(p, uid)) },
			"patient pat-renamed, study " + p.Study + ", series " + p.Series},
	}
}

// bare reports whether err is a not found that names nothing of the
// relabel id or of its new label.
func bare(err error, id string) bool {
	msg := messageOf(err)
	return isNotFound(err) && !strings.Contains(msg, "RELABELED") && !strings.Contains(msg, id) && !strings.Contains(msg, "pat-renamed")
}

// TestOldLabelsPointToTheNewOnes guards the answer to a lookup by labels a
// relabel moved: after a patient's relabel, the old label asked by an
// operator of the tenant (who may read its corrections) of every read that
// names labels (GetPatient, GetStudy, GetSeries, ListStudies, ListSeries,
// GetSeriesMetadata, GetInstanceMetadata, ReadFiles and the plain download)
// is NOT_FOUND with the reason RELABELED, the relabel's id and the labels
// the data has now, and the new labels answer. A reader asking the same is
// answered a bare not found on every path, the same answer as for a label
// never relabeled, so a relabel that took an identifying label out of use
// is not undone for readers. A label no relabel moved, an instance missing
// from a series the tenant holds, and the same old label asked of another
// tenant are bare not founds for an operator too.
func TestOldLabelsPointToTheNewOnes(t *testing.T) {
	t.Parallel()
	c := newCorrectionArchive(t)
	var old label.Path
	var instance string
	for _, p := range c.a.seriesList(t) {
		if p.Patient == c.patient {
			old, instance = p, c.a.held(t, p)[0].SOPInstanceUID
		}
	}
	res := mustCall[*v1.RelabelResponse](t, "relabel", relabelCall(patientTarget(c.patient), "pat-renamed")(c.as(c.lab1Admin)))
	id := res.GetCorrection().GetId()
	c.waitCorrection(t, id, func(cor *v1.Correction) bool { return cor.GetState() == v1.CorrectionState_CORRECTION_STATE_COMMITTED })
	now := label.Path{Patient: "pat-renamed", Study: old.Study, Series: old.Series}

	for _, r := range labelReads(t, c, old, instance) {
		err := r.call(c.lab1Operator)
		msg := messageOf(err)
		if !isNotFound(err) || !strings.HasPrefix(msg, "RELABELED: ") || !strings.Contains(msg, "the relabel "+id) || !strings.Contains(msg, r.want) {
			t.Errorf("%s by the old label, as an operator, answered %v, want NOT_FOUND RELABELED naming %s and %q", r.name, err, id, r.want)
		}
		// The reason travels as an ErrorInfo detail too, with the relabel's
		// id and the label at the depth asked (the plain download's body
		// carries no details).
		var ce *connect.Error
		if r.name != "download" {
			if !errors.As(err, &ce) {
				t.Fatalf("%s answered %v, not an API error", r.name, err)
			}
			ri, ok := codes.ReasonOfError(ce)
			if want := r.want[strings.LastIndexByte(r.want, ' ')+1:]; !ok || ri.Reason != "RELABELED" || ri.Metadata["correction"] != id || ri.Metadata["to_label"] != want {
				t.Errorf("%s by the old label: error info %+v %v, want RELABELED, %s, %s", r.name, ri, ok, id, want)
			}
		}
		if err := r.call(c.lab1Reader); !bare(err, id) {
			t.Errorf("%s by the old label, as a reader, answered %v, want a bare not found", r.name, err)
		}
	}
	for _, r := range labelReads(t, c, now, instance) {
		if err := r.call(c.lab1Reader); err != nil {
			t.Errorf("%s by the new labels: %v", r.name, err)
		}
	}
	ctx := context.Background()
	never := label.Path{Patient: "pat-never"}
	_, neverErr := c.as(c.lab1Reader).catalog.GetPatient(ctx, &v1.GetPatientRequest{Tenant: "lab1", PatientLabel: never.Patient})
	_, oldErr := c.as(c.lab1Reader).catalog.GetPatient(ctx, &v1.GetPatientRequest{Tenant: "lab1", PatientLabel: old.Patient})
	if !isNotFound(neverErr) || messageOf(oldErr) != messageOf(neverErr) {
		t.Errorf("a reader's answer for the old label (%v) differs from that for a label never relabeled (%v)", oldErr, neverErr)
	}

	others := []struct {
		name string
		err  error
	}{
		{"a label no relabel moved", func() error {
			_, err := c.as(c.lab1Operator).catalog.GetPatient(ctx, &v1.GetPatientRequest{Tenant: "lab1", PatientLabel: never.Patient})
			return err
		}()},
		{"an instance missing from a series held", downloadError(t, c.env, c.lab1Operator, downloadPath(now, "2.25.1"))},
		{"the old label in another tenant", func() error {
			_, err := c.as(c.lab2Admin).catalog.GetPatient(ctx, &v1.GetPatientRequest{Tenant: "lab2", PatientLabel: old.Patient})
			return err
		}()},
	}
	for _, o := range others {
		if !bare(o.err, id) {
			t.Errorf("%s answered %v, want a bare not found", o.name, o.err)
		}
	}
}
