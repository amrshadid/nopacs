// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strconv"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
)

// This file holds the calls of the pixel template screens. The names given to
// client.Call are the commands' own.

// causeNoTemplate is the cause a file is held with when it may carry
// burned-in text and no template fits its device and size.
const causeNoTemplate = "no_pixel_template"

// templatePageMsg is a page of the tenant's templates. The first page also
// carries where templates are in force: the profile versions that fill by
// template and the receivers whose files they decide.
type templatePageMsg struct {
	page  pageMsg
	first bool
	used  []*v1.PixelTemplateUse
}

// templateRow is a pixel template as the cells of a row.
func templateRow(t *v1.PixelTemplate) row {
	return row{cells: []string{t.GetManufacturer(), t.GetModel(), orWords(t.GetStation(), "any"), templateSizeText(t), orWords(t.GetSopClass(), "any"),
		rectsText(t.GetRectangles())}, ref: t}
}

// templateSizeText is a template's image size as rows by columns.
func templateSizeText(t *v1.PixelTemplate) string {
	return strconv.Itoa(int(t.GetRows())) + "x" + strconv.Itoa(int(t.GetColumns()))
}

// rectsText writes rectangles as "deid template create --rect" takes them,
// joined by spaces.
func rectsText(rs []*v1.PixelRectangle) string {
	out := ""
	for i, r := range rs {
		if i > 0 {
			out += " "
		}
		out += itoa(int64(r.GetX())) + "," + itoa(int64(r.GetY())) + "," + itoa(int64(r.GetWidth())) + "," + itoa(int64(r.GetHeight()))
		if r.GetFromRight() {
			out += ",from-right"
		}
		if r.GetFromBottom() {
			out += ",from-bottom"
		}
	}
	return out
}

// templatesPage asks for one page of a tenant's pixel templates.
func templatesPage(c *ctx, owner, gen int, token, tenant string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "deid template list", func(ctx context.Context) (*v1.ListPixelTemplatesResponse, error) {
			return cl.Deid.ListPixelTemplates(ctx, &v1.ListPixelTemplatesRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.ListPixelTemplatesResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetTemplates()))
			for _, t := range r.GetTemplates() {
				rows = append(rows, templateRow(t))
			}
			return templatePageMsg{page: pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}, first: token == "", used: r.GetUsedBy()}
		})
	})
}

// listTemplates reads every template of the tenant, up to the most a picker
// reads, with where templates are in force.
func listTemplates(ctx context.Context, cl *client.Client, tenant string) ([]*v1.PixelTemplate, []*v1.PixelTemplateUse, error) {
	var out []*v1.PixelTemplate
	var used []*v1.PixelTemplateUse
	_, err := readList(ctx, func(ctx context.Context, token string) (int, string, error) {
		res, err := client.Call(ctx, cl, "deid template list", func(ctx context.Context) (*v1.ListPixelTemplatesResponse, error) {
			return cl.Deid.ListPixelTemplates(ctx, &v1.ListPixelTemplatesRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
		})
		out = append(out, res.GetTemplates()...)
		if token == "" {
			used = res.GetUsedBy()
		}
		return len(res.GetTemplates()), res.GetNextPageToken(), err
	})
	return out, used, err
}

// sameTemplate says whether two templates have one key: the device, the
// station, the size and the SOP class, compared as the server compares them
// for what a person types (case folded, padding removed).
func sameTemplate(a, b *v1.PixelTemplate) bool {
	f := func(s string) string { return foldDevice(s) }
	return f(a.GetManufacturer()) == f(b.GetManufacturer()) && f(a.GetModel()) == f(b.GetModel()) && f(a.GetStation()) == f(b.GetStation()) &&
		a.GetRows() == b.GetRows() && a.GetColumns() == b.GetColumns() && a.GetSopClass() == b.GetSopClass()
}

// createTemplates stores templates all or none, with the flow's idempotency
// key, so a save sent again after a lost answer stores them once.
func createTemplates(ctx context.Context, cl *client.Client, tenant string, ts []*v1.PixelTemplate, idem string) (int32, error) {
	res, err := client.Call(ctx, cl, "deid template create", func(ctx context.Context) (*v1.CreatePixelTemplatesResponse, error) {
		return cl.Deid.CreatePixelTemplates(ctx, &v1.CreatePixelTemplatesRequest{Tenant: tenant, Templates: ts, IdempotencyKey: idem})
	})
	return res.GetAdded(), err
}

// updateTemplate replaces the template of the key in one step, with the etag
// it was read with, so a change made meanwhile is refused and not lost.
func updateTemplate(ctx context.Context, cl *client.Client, tenant string, t *v1.PixelTemplate, etag string) error {
	_, err := client.Call(ctx, cl, "deid template update", func(ctx context.Context) (*v1.UpdatePixelTemplateResponse, error) {
		return cl.Deid.UpdatePixelTemplate(ctx, &v1.UpdatePixelTemplateRequest{Tenant: tenant, Template: t, Etag: etag})
	})
	return err
}

// removeTemplate takes one template away, named by its whole key as it was
// added.
func removeTemplate(c *ctx, owner int, tenant string, t *v1.PixelTemplate) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		_, err := client.Call(ctx, cl, "deid template delete", func(ctx context.Context) (*v1.DeletePixelTemplateResponse, error) {
			return cl.Deid.DeletePixelTemplate(ctx, &v1.DeletePixelTemplateRequest{Tenant: tenant, Manufacturer: t.GetManufacturer(), Model: t.GetModel(),
				Rows: t.GetRows(), Columns: t.GetColumns(), SopClass: t.GetSopClass(), Station: t.GetStation()})
		})
		if err != nil {
			return failMsg{err}
		}
		return actionDoneMsg{note: "the pixel template of " + t.GetManufacturer() + " " + t.GetModel() + " removed from tenant " + tenant}
	})
}

// templateTrial is a template as a trial takes a candidate.
func templateTrial(t *v1.PixelTemplate) *v1.TrialPixelTemplate {
	return &v1.TrialPixelTemplate{Manufacturer: t.GetManufacturer(), Model: t.GetModel(), Rows: t.GetRows(), Columns: t.GetColumns(),
		SopClass: t.GetSopClass(), Rectangles: t.GetRectangles(), Station: t.GetStation()}
}

// deviceFilter is the held files a template for a device covers: held, with
// the cause that says a template is missing, and the device's values, the
// station only when the template names one. A file held for a value of the
// patient found in it keeps no device on its record, so it is never among
// them.
func deviceFilter(tenant string, t *v1.PixelTemplate) *v1.ListQuarantinedFilesRequest {
	return &v1.ListQuarantinedFilesRequest{Tenant: tenant, State: v1.QuarantineState_QUARANTINE_STATE_HELD, Cause: causeNoTemplate,
		DeviceManufacturer: t.GetManufacturer(), DeviceModel: t.GetModel(), DeviceStation: t.GetStation()}
}

// heldOfDevice reads the held files of the template's device: their ids, up
// to one page, and whether more are held.
func heldOfDevice(ctx context.Context, cl *client.Client, tenant string, t *v1.PixelTemplate) (ids []string, more bool, err error) {
	req := deviceFilter(tenant, t)
	req.PageSize = pageSize
	res, err := client.Call(ctx, cl, "quarantine list", func(ctx context.Context) (*v1.ListQuarantinedFilesResponse, error) {
		return cl.Quarantine.ListQuarantinedFiles(ctx, req)
	})
	for _, f := range res.GetFiles() {
		ids = append(ids, f.GetId())
	}
	return ids, res.GetNextPageToken() != "", err
}
