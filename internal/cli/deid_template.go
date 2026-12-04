// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/cli/pixeltemplate"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newDeidTemplate builds "deid template".
func (a *app) newDeidTemplate() *cobra.Command {
	return group("template", "Keep the per-device pixel templates a profile's pixel rule fills by",
		`A pixel rule whose action is redact_by_template fills the rectangles of the
tenant's template for the device that made the image: its manufacturer and model
(case does not matter), its size in rows and columns (exactly) and, when the
template names one, its SOP class. An image at risk of burned-in text with no
template is held, with the cause no_pixel_template, never archived unfilled.

The server ships no template: which rectangles hold text is for a site to know
of its own devices. "import" loads a list from a JSON or CSV file, and "create"
one template from flags; "update" changes one in a single step, so its device
is never left without a template; "list" shows what the tenant holds and
"delete" takes one away. A template may name the one station (Station Name) it is for;
one of the image's station is used before one for any station. create, update,
import and delete need the admin role on the tenant and are refused to a
masked key; list needs operator.`,
		a.newTemplateCreate(), a.newTemplateUpdate(), a.newTemplateImport(), a.newTemplateList(), a.newTemplateDelete())
}

// parseRect reads a rectangle of the form x,y,width,height, with the words
// from-right and from-bottom after them, in either order, when x is measured
// from the right edge or y from the bottom.
func parseRect(s string) (*v1.PixelRectangle, error) {
	parts := strings.Split(s, ",")
	if len(parts) < 4 || len(parts) > 6 {
		return nil, fault.New(fault.Invalid, "a rectangle is x,y,width,height, then from-right and from-bottom when they apply")
	}
	var n [4]int32
	for i := range n {
		v, err := strconv.ParseInt(strings.TrimSpace(parts[i]), 10, 32)
		if err != nil {
			return nil, fault.New(fault.Invalid, "a rectangle's x, y, width and height are whole numbers")
		}
		n[i] = int32(v)
	}
	r := &v1.PixelRectangle{X: n[0], Y: n[1], Width: n[2], Height: n[3]}
	for _, w := range parts[4:] {
		switch strings.TrimSpace(w) {
		case "from-right":
			r.FromRight = true
		case "from-bottom":
			r.FromBottom = true
		default:
			return nil, fault.New(fault.Invalid, "after the four numbers a rectangle may say from-right or from-bottom, not "+strconv.Quote(output.Clean(w)))
		}
	}
	return r, nil
}

// templateFlags are the flags of one template, which "create" and "update" take.
type templateFlags struct {
	manufacturer, model, class, station string
	rows, columns                       int32
	rects                               []string
}

// add defines the flags on cmd.
func (f *templateFlags) add(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.manufacturer, "manufacturer", "", "the device's Manufacturer (0008,0070); case is ignored")
	cmd.Flags().StringVar(&f.model, "model", "", "the device's Manufacturer's Model Name (0008,1090); case is ignored")
	cmd.Flags().Int32Var(&f.rows, "rows", 0, "the image's Rows, matched exactly")
	cmd.Flags().Int32Var(&f.columns, "columns", 0, "the image's Columns, matched exactly")
	cmd.Flags().StringVar(&f.class, "sop-class", "", "the SOP Class UID the template is for; without it, any class")
	cmd.Flags().StringVar(&f.station, "station", "", "the Station Name (0008,1010) of the one station the template is for; case is ignored; without it, any station")
	cmd.Flags().StringArrayVar(&f.rects, "rect", nil, "a rectangle to fill, x,y,width,height[,from-right][,from-bottom]; repeat for more")
}

// template returns the template the flags give.
func (f *templateFlags) template() (*v1.PixelTemplate, error) {
	t := &v1.PixelTemplate{Manufacturer: f.manufacturer, Model: f.model, Rows: f.rows, Columns: f.columns, SopClass: f.class, Station: f.station}
	for _, s := range f.rects {
		r, err := parseRect(s)
		if err != nil {
			return nil, err
		}
		t.Rectangles = append(t.Rectangles, r)
	}
	return t, nil
}

// newTemplateUpdate builds "deid template update".
func (a *app) newTemplateUpdate() *cobra.Command {
	var ifMatch string
	var f templateFlags
	cmd := &cobra.Command{
		Use:     "update <tenant> --manufacturer M --model M --rows N --columns N [--sop-class UID] [--station S] --rect x,y,w,h...",
		Aliases: []string{"set"},
		Short:   "Change one pixel template in a single step",
		Long: `Replace the rectangles of the template of one device, size, SOP class and
station (named as "create" gave them; case does not matter) in a single step: an
image of the device meets the template before the change or after it, never
none, so no image at risk is held while it changes, as it would be between a
delete and a create. A template the tenant does not have exits 4. Needs the admin
role on the tenant; refused to a masked key.`,
		Example: `  nopacs deid template update lab1 --manufacturer "ACME Imaging" --model "Scan One" --rows 480 --columns 640 \
      --rect 0,0,640,48`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			t, err := f.template()
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.UpdatePixelTemplateResponse, error) {
				return c.Deid.UpdatePixelTemplate(ctx, &v1.UpdatePixelTemplateRequest{Etag: ifMatch, Tenant: args[0], Template: t})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "the pixel template of %s %s of tenant %s now fills %s\n", output.Clean(t.GetManufacturer()), output.Clean(t.GetModel()),
					output.Clean(args[0]), rectsText(t.GetRectangles()))
				return err
			})
		}),
	}
	f.add(cmd)
	addIfMatchFlag(cmd, &ifMatch)
	return cmd
}

// newTemplateCreate builds "deid template create".
func (a *app) newTemplateCreate() *cobra.Command {
	var idempotencyKey string
	var existsOk bool
	var f templateFlags
	cmd := &cobra.Command{
		Use:     "create <tenant> --manufacturer M --model M --rows N --columns N --rect x,y,w,h...",
		Aliases: []string{"add"},
		Short:   "Create one pixel template",
		Long: `Add the template of one device and image size: the rectangles filled in every
image of that manufacturer, model and size (and SOP class, when given). Each
--rect is x,y,width,height in pixels from the image's top left corner; add
from-right and from-bottom after the four numbers to measure x from the right
edge and y from the bottom. A template holds 1 to 64 rectangles, each inside the
image. A device, size, SOP class and station the tenant already has a template
for is refused (exit 5): change it with "update"; with --exists-ok, one that
holds these same rectangles answers and exits 0, and one that holds others
exits 8. Needs the admin role on the tenant.`,
		Example: `  nopacs deid template create lab1 --manufacturer "ACME Imaging" --model "Scan One" --rows 480 --columns 640 \
      --rect 0,0,640,40 --rect 10,10,120,20,from-right,from-bottom`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			t, err := f.template()
			if err != nil {
				return err
			}
			if !existsOk {
				return a.addTemplates(ctx, cmd, args[0], []*v1.PixelTemplate{t})
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			// The template is looked for before it is sent: the server refuses
			// a second template of a device as a precondition failure, which
			// --exists-ok never reads as "it exists", so the comparison is made
			// first and a template of other rectangles is refused as a conflict.
			res := &v1.CreatePixelTemplatesResponse{}
			have, err := findTemplate(ctx, c, cmd, args[0], t)
			switch {
			case err == nil:
				if diff := differs(withDefaults(t).ProtoReflect(), have.ProtoReflect(), ""); len(diff) > 0 {
					sort.Strings(diff)
					return fault.New(fault.Conflict, fmt.Sprintf("%s: already exists with other values: %s", what(cmd), strings.Join(diff, ", ")))
				}
			case fault.KindOf(err) == fault.NotFound:
				res, err = call(ctx, c, cmd, func(ctx context.Context) (*v1.CreatePixelTemplatesResponse, error) {
					return c.Deid.CreatePixelTemplates(ctx, &v1.CreatePixelTemplatesRequest{Tenant: args[0], Templates: []*v1.PixelTemplate{t}, IdempotencyKey: idempotencyKey})
				})
				if err != nil {
					return err
				}
			default:
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				if res.GetAdded() == 0 {
					_, err := fmt.Fprintf(w, "tenant %s already has this template\n", output.Clean(args[0]))
					return err
				}
				_, err := fmt.Fprintf(w, "%d pixel templates added to tenant %s\n", res.GetAdded(), output.Clean(args[0]))
				return err
			})
		}),
	}
	f.add(cmd)
	addIdempotencyKeyFlag(cmd, &idempotencyKey)
	addExistsOK(cmd, &existsOk, "")
	return cmd
}

// findTemplate reads the tenant's template of the same device, size, SOP
// class and station as t, which is what a template is known by: none is
// not found.
func findTemplate(ctx context.Context, c *client.Client, cmd *cobra.Command, tenantName string, t *v1.PixelTemplate) (*v1.PixelTemplate, error) {
	token := ""
	for {
		page, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListPixelTemplatesResponse, error) {
			return c.Deid.ListPixelTemplates(ctx, &v1.ListPixelTemplatesRequest{Tenant: tenantName, PageSize: maxPageSize, PageToken: token})
		})
		if err != nil {
			return nil, err
		}
		for _, h := range page.GetTemplates() {
			if h.GetManufacturer() == t.GetManufacturer() && h.GetModel() == t.GetModel() && h.GetRows() == t.GetRows() &&
				h.GetColumns() == t.GetColumns() && h.GetSopClass() == t.GetSopClass() && h.GetStation() == t.GetStation() {
				return h, nil
			}
		}
		if token = page.GetNextPageToken(); token == "" {
			return nil, fault.New(fault.NotFound, "the tenant has no template of that device, size, SOP class and station")
		}
	}
}

// addTemplates sends templates and says how many were stored.
func (a *app) addTemplates(ctx context.Context, cmd *cobra.Command, tenantName string, templates []*v1.PixelTemplate) error {
	c, closeClient, err := a.open(cmd)
	if err != nil {
		return err
	}
	defer closeClient()
	res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.CreatePixelTemplatesResponse, error) {
		return c.Deid.CreatePixelTemplates(ctx, &v1.CreatePixelTemplatesRequest{Tenant: tenantName, Templates: templates, IdempotencyKey: flagText(cmd, "idempotency-key")})
	})
	if err != nil {
		return err
	}
	return messageOut(a, res, func(w io.Writer) error {
		_, err := fmt.Fprintf(w, "%d pixel templates added to tenant %s\n", res.GetAdded(), output.Clean(tenantName))
		return err
	})
}

// newTemplateImport builds "deid template import".
func (a *app) newTemplateImport() *cobra.Command {
	var idempotencyKey string
	cmd := &cobra.Command{
		Use:   "import <tenant> FILE",
		Short: "Import pixel templates from a JSON or CSV file",
		Long: `Import a list of pixel templates, all or none, at most 1000 at a time. The file
is JSON when it starts with [ or {, and CSV otherwise.

JSON is a list of templates, or an object with the list as "templates":

  [{"manufacturer": "ACME Imaging", "model": "Scan One", "rows": 480, "columns": 640,
    "sop_class": "", "rectangles": [{"x": 0, "y": 0, "width": 640, "height": 40},
    {"x": 10, "y": 10, "width": 120, "height": 20, "from_right": true, "from_bottom": true}]}]

CSV has a header line and a line for each rectangle; lines that follow one another
with the same manufacturer, model, rows, columns, sop_class and station are one
template. The columns are manufacturer, model, rows, columns, sop_class (empty
for any class), x, y, width, height, and optionally from_right and from_bottom
(true or false) and station (empty for any station); JSON names it "station":

  manufacturer,model,rows,columns,sop_class,x,y,width,height
  ACME Imaging,Scan One,480,640,,0,0,640,40

A line or field that is not what a column holds, or a field JSON does not know,
refuses the whole file naming the line before anything is sent. The server then
refuses a template with a rectangle past its image, two templates of one
device, size and SOP class, or one the tenant has already (exit 5: remove it
first). Needs the admin role on the tenant.`,
		Example: `  nopacs deid template import lab1 templates.json
  nopacs deid template import lab1 templates.csv`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			templates, err := pixeltemplate.ReadFile(args[1])
			if err != nil {
				return err
			}
			return a.addTemplates(ctx, cmd, args[0], templates)
		}),
	}
	addIdempotencyKeyFlag(cmd, &idempotencyKey)
	return cmd
}

// newTemplateList builds "deid template list".
func (a *app) newTemplateList() *cobra.Command {
	var l listFlags
	cmd := &cobra.Command{
		Use:     "list <tenant>",
		Short:   "List a tenant's pixel templates",
		Long:    `List a tenant's pixel templates in order of manufacturer, model, rows, columns and SOP class, each with its rectangles. Needs the operator role on the tenant.`,
		Example: `  nopacs deid template list lab1`,
		Args:    exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := l.check(); err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			var uses []*v1.PixelTemplateUse
			items, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]*v1.PixelTemplate, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListPixelTemplatesResponse, error) {
					return c.Deid.ListPixelTemplates(ctx, &v1.ListPixelTemplatesRequest{Tenant: args[0], PageSize: size, PageToken: token})
				})
				if err != nil {
					return nil, "", err
				}
				uses = res.GetUsedBy()
				return res.GetTemplates(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			return listOut(a, "templates", items, more, func() error {
				// The station column only when a template names one, so a
				// tenant that keeps none reads as before.
				stations := false
				for _, t := range items {
					stations = stations || t.GetStation() != ""
				}
				rows := make([][]string, 0, len(items))
				for _, t := range items {
					class := t.GetSopClass()
					if class == "" {
						class = "any"
					}
					row := []string{output.Clean(t.GetManufacturer()), output.Clean(t.GetModel()),
						strconv.Itoa(int(t.GetRows())) + "x" + strconv.Itoa(int(t.GetColumns())), class}
					if stations {
						row = append(row, output.Dash(output.Clean(t.GetStation())))
					}
					rows = append(rows, append(row, rectsText(t.GetRectangles())))
				}
				head := []string{"MANUFACTURER", "MODEL", "ROWSxCOLUMNS", "SOP CLASS"}
				if stations {
					head = append(head, "STATION")
				}
				head = append(head, "RECTANGLES")
				return a.write(func(w io.Writer) error {
					if err := output.Table(w, a.style(), head, rows); err != nil {
						return err
					}
					_, err := fmt.Fprintln(w, templateUsesText(uses))
					return err
				})
			})
		}),
	}
	l.add(cmd)
	return cmd
}

// templateUsesText words where the templates are in force: each profile
// version that fills by template and the receivers it decides for.
func templateUsesText(uses []*v1.PixelTemplateUse) string {
	if len(uses) == 0 {
		return "In force: no receiver runs a profile that fills images by template, so no template is in use."
	}
	parts := make([]string, 0, len(uses))
	for _, u := range uses {
		parts = append(parts, fmt.Sprintf("%s@%d on %s", output.Clean(u.GetProfile().GetName()), u.GetProfile().GetVersion(),
			output.Clean(strings.Join(u.GetReceivers(), ", "))))
	}
	return "In force: " + strings.Join(parts, "; ")
}

// rectsText writes rectangles as --rect takes them, joined by spaces.
func rectsText(rs []*v1.PixelRectangle) string {
	parts := make([]string, 0, len(rs))
	for _, r := range rs {
		s := fmt.Sprintf("%d,%d,%d,%d", r.GetX(), r.GetY(), r.GetWidth(), r.GetHeight())
		if r.GetFromRight() {
			s += ",from-right"
		}
		if r.GetFromBottom() {
			s += ",from-bottom"
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, " ")
}

// newTemplateDelete builds "deid template delete".
func (a *app) newTemplateDelete() *cobra.Command {
	var manufacturer, model, class, station string
	var rows, columns int32
	cmd := &cobra.Command{
		Use:     "delete <tenant> --manufacturer M --model M --rows N --columns N",
		Aliases: []string{"remove"},
		Short:   "Delete one pixel template",
		Long: `Delete the template of one device, size and SOP class, named as "add" gave
them (case of the manufacturer and model does not matter). Images that matched it
and are at risk of burned-in text are held, with the cause no_pixel_template,
from the next file on. Needs the admin role on the tenant; refused to a masked
key.`,
		Example: `  nopacs deid template delete lab1 --manufacturer "ACME Imaging" --model "Scan One" --rows 480 --columns 640`,
		Args:    exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.DeletePixelTemplateResponse, error) {
				return c.Deid.DeletePixelTemplate(ctx, &v1.DeletePixelTemplateRequest{Tenant: args[0], Manufacturer: manufacturer, Model: model,
					Rows: rows, Columns: columns, SopClass: class, Station: station})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "the pixel template of %s %s removed from tenant %s\n", output.Clean(manufacturer), output.Clean(model), output.Clean(args[0]))
				return err
			})
		}),
	}
	cmd.Flags().StringVar(&manufacturer, "manufacturer", "", "the template's manufacturer")
	cmd.Flags().StringVar(&model, "model", "", "the template's model")
	cmd.Flags().Int32Var(&rows, "rows", 0, "the template's rows")
	cmd.Flags().Int32Var(&columns, "columns", 0, "the template's columns")
	cmd.Flags().StringVar(&class, "sop-class", "", "the template's SOP class; without it, the template for any class")
	cmd.Flags().StringVar(&station, "station", "", "the template's station; without it, the template for any station")
	return cmd
}
