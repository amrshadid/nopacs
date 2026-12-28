// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// childrenPage is how many studies or series "patient show" and "study show"
// list under the thing shown; the rest are one command away.
const childrenPage = 100

// coveringHold reads the active hold that covers a patient or a study, as an
// operator may: the answer is "" for a key that may not list holds, so a reader
// is never told a hold exists, only an operator is. A hold covers a patient
// when it names the patient or the whole tenant, and a study when it also names
// the study or covers its patient.
func coveringHold(ctx context.Context, c *client.Client, cmd *cobra.Command, tenant, patient, study string) string {
	if !mayListHolds(ctx, c, cmd, tenant) {
		return ""
	}
	res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListHoldsResponse, error) {
		return c.Retention.ListHolds(ctx, &v1.ListHoldsRequest{Tenant: tenant, States: []v1.HoldState{v1.HoldState_HOLD_STATE_ACTIVE}, PageSize: maxPageSize})
	})
	if err != nil {
		return ""
	}
	for _, h := range res.GetHolds() {
		t := h.GetTarget()
		covers := t.GetWholeTenant() ||
			(t.GetPatientLabel() == patient && (t.GetStudyLabel() == "" || (study != "" && t.GetStudyLabel() == study)))
		if !covers {
			continue
		}
		text := "yes, hold " + output.Clean(h.GetId())
		if h.GetReason() != "" {
			text += " (" + output.Clean(h.GetReason()) + ")"
		}
		return text
	}
	return "no"
}

// studiesOf reads the first page of a patient's studies; ok is false when they
// could not be read, and more says there are others.
func studiesOf(ctx context.Context, c *client.Client, cmd *cobra.Command, tenant, patient string) (studies []*v1.Study, more, ok bool) {
	res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListStudiesResponse, error) {
		return c.Catalog.ListStudies(ctx, &v1.ListStudiesRequest{Tenant: tenant, PatientLabel: patient, PageSize: childrenPage})
	})
	if err != nil {
		return nil, false, false
	}
	return res.GetStudies(), res.GetNextPageToken() != "", true
}

// seriesOf reads the first page of a study's series.
func seriesOf(ctx context.Context, c *client.Client, cmd *cobra.Command, tenant, patient, study string) (series []*v1.Series, more, ok bool) {
	res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListSeriesResponse, error) {
		return c.Catalog.ListSeries(ctx, &v1.ListSeriesRequest{Tenant: tenant, PatientLabel: patient, StudyLabel: study, PageSize: childrenPage})
	})
	if err != nil {
		return nil, false, false
	}
	return res.GetSeries(), res.GetNextPageToken() != "", true
}

// studiesTable writes a patient's studies under it: what to name next, so a
// person walks patient to study to series by reading.
func (a *app) studiesTable(w io.Writer, tenant, patient string, studies []*v1.Study, more bool) error {
	if len(studies) == 0 {
		return nil
	}
	rows := make([][]string, 0, len(studies))
	for _, s := range studies {
		withheld := s.GetValuesWithheld()
		rows = append(rows, []string{s.GetLabel(), output.Value(withheld, s.GetStudyDate()), output.Value(withheld, strings.Join(s.GetModalities(), ", ")),
			output.Count(s.GetSeriesCount(), s.GetCountsWithheld()), sizeOr(s.GetSizeBytes(), s.GetCountsWithheld())})
	}
	if _, err := fmt.Fprintln(w, "\nStudies (show one: nopacs study show "+word(tenant)+" "+word(patient)+"/STUDY):"); err != nil {
		return err
	}
	if err := output.Table(w, a.style(), []string{"STUDY", "DATE", "MODALITIES", "SERIES", "SIZE"}, rows); err != nil {
		return err
	}
	if more {
		_, err := fmt.Fprintf(w, "more studies: nopacs catalog studies %s %s --all\n", word(tenant), word(patient))
		return err
	}
	return nil
}

// seriesTable writes a study's series under it.
func (a *app) seriesTable(w io.Writer, tenant, patient, study string, series []*v1.Series, more bool) error {
	if len(series) == 0 {
		return nil
	}
	rows := make([][]string, 0, len(series))
	for _, s := range series {
		withheld := s.GetValuesWithheld()
		rows = append(rows, []string{s.GetLabel(), output.Value(withheld, s.GetModality()), output.Value(withheld, s.GetSeriesDescription()),
			output.Count(s.GetInstanceCount(), s.GetCountsWithheld()), sizeOr(s.GetSizeBytes(), s.GetCountsWithheld())})
	}
	if _, err := fmt.Fprintln(w, "\nSeries (show one: nopacs series show "+word(tenant)+" "+word(patient)+"/"+word(study)+"/SERIES):"); err != nil {
		return err
	}
	if err := output.Table(w, a.style(), []string{"SERIES", "MODALITY", "DESCRIPTION", "INSTANCES", "SIZE"}, rows); err != nil {
		return err
	}
	if more {
		_, err := fmt.Fprintf(w, "more series: nopacs catalog series %s %s/%s --all\n", word(tenant), word(patient), word(study))
		return err
	}
	return nil
}

// callerRoles is what the caller may do, from WhoAmI: whether it is the local
// operator, and its role on the installation and, counting an installation
// grant, on one tenant. A read that needs a role the caller lacks is never made,
// so a reader's command never makes a call the server must refuse and record.
type callerRoles struct {
	local            bool
	installation, on v1.Role
}

// rolesOf asks who the caller is; a caller it cannot ask has no role.
func rolesOf(ctx context.Context, c *client.Client, cmd *cobra.Command, tenant string) callerRoles {
	res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.WhoAmIResponse, error) {
		return c.Access.WhoAmI(ctx, &v1.WhoAmIRequest{})
	})
	if err != nil {
		return callerRoles{}
	}
	r := callerRoles{local: res.GetPrincipal().GetLocalOperator() != nil}
	for _, g := range res.GetPrincipal().GetGrants() {
		if g.GetScope().GetInstallation() != nil {
			r.installation = max(r.installation, output.Ladder(g.GetRole()))
			r.on = max(r.on, output.Ladder(g.GetRole()))
		} else if g.GetScope().GetTenant() == tenant {
			r.on = max(r.on, output.Ladder(g.GetRole()))
		}
	}
	return r
}

// atLeast says whether the caller holds role on the tenant.
func (r callerRoles) atLeast(role v1.Role) bool { return r.local || r.on >= role }

// mayListHolds says whether the caller holds the operator role on the tenant,
// which listing holds needs.
func mayListHolds(ctx context.Context, c *client.Client, cmd *cobra.Command, tenant string) bool {
	return rolesOf(ctx, c, cmd, tenant).atLeast(v1.Role_ROLE_OPERATOR)
}
