package cli

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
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
of its own devices. "import" loads a list from a JSON or CSV file, and "add"
one template from flags; "list" shows what the tenant holds and "remove" takes
one away. add, import and remove need the admin role on the tenant and are
refused to a masked key; list needs operator.`,
		a.newTemplateAdd(), a.newTemplateImport(), a.newTemplateList(), a.newTemplateRemove())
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

// newTemplateAdd builds "deid template add".
func (a *app) newTemplateAdd() *cobra.Command {
	var manufacturer, model, class string
	var rows, columns int32
	var rects []string
	cmd := &cobra.Command{
		Use:   "add <tenant> --manufacturer M --model M --rows N --columns N --rect x,y,w,h...",
		Short: "Add one pixel template",
		Long: `Add the template of one device and image size: the rectangles filled in every
image of that manufacturer, model and size (and SOP class, when given). Each
--rect is x,y,width,height in pixels from the image's top left corner; add
from-right and from-bottom after the four numbers to measure x from the right
edge and y from the bottom. A template holds 1 to 64 rectangles, each inside the
image. A device, size and SOP class the tenant already has a template for is
refused (exit 5): remove it first. Needs the admin role on the tenant.`,
		Example: `  nopacs deid template add lab1 --manufacturer "ACME Imaging" --model "Scan One" --rows 480 --columns 640 \
      --rect 0,0,640,40 --rect 10,10,120,20,from-right,from-bottom`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			t := &v1.PixelTemplate{Manufacturer: manufacturer, Model: model, Rows: rows, Columns: columns, SopClass: class}
			for _, s := range rects {
				r, err := parseRect(s)
				if err != nil {
					return err
				}
				t.Rectangles = append(t.Rectangles, r)
			}
			return a.addTemplates(ctx, cmd, args[0], []*v1.PixelTemplate{t})
		}),
	}
	cmd.Flags().StringVar(&manufacturer, "manufacturer", "", "the device's Manufacturer (0008,0070); case is ignored")
	cmd.Flags().StringVar(&model, "model", "", "the device's Manufacturer's Model Name (0008,1090); case is ignored")
	cmd.Flags().Int32Var(&rows, "rows", 0, "the image's Rows, matched exactly")
	cmd.Flags().Int32Var(&columns, "columns", 0, "the image's Columns, matched exactly")
	cmd.Flags().StringVar(&class, "sop-class", "", "the SOP Class UID the template is for; without it, any class")
	cmd.Flags().StringArrayVar(&rects, "rect", nil, "a rectangle to fill, x,y,width,height[,from-right][,from-bottom]; repeat for more")
	return cmd
}

// addTemplates sends templates and says how many were stored.
func (a *app) addTemplates(ctx context.Context, cmd *cobra.Command, tenantName string, templates []*v1.PixelTemplate) error {
	c, closeClient, err := a.open(cmd)
	if err != nil {
		return err
	}
	defer closeClient()
	res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.AddPixelTemplatesResponse, error) {
		return c.Deid.AddPixelTemplates(ctx, &v1.AddPixelTemplatesRequest{Tenant: tenantName, Templates: templates})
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
	return &cobra.Command{
		Use:   "import <tenant> FILE",
		Short: "Import pixel templates from a JSON or CSV file",
		Long: `Import a list of pixel templates, all or none, at most 1000 at a time. The file
is JSON when it starts with [ or {, and CSV otherwise.

JSON is a list of templates, or an object with the list as "templates":

  [{"manufacturer": "ACME Imaging", "model": "Scan One", "rows": 480, "columns": 640,
    "sop_class": "", "rectangles": [{"x": 0, "y": 0, "width": 640, "height": 40},
    {"x": 10, "y": 10, "width": 120, "height": 20, "from_right": true, "from_bottom": true}]}]

CSV has a header line and a line for each rectangle; lines that follow one another
with the same manufacturer, model, rows, columns and sop_class are one template.
The columns are manufacturer, model, rows, columns, sop_class (empty for any
class), x, y, width, height, and optionally from_right and from_bottom (true or
false):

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
			items, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]*v1.PixelTemplate, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListPixelTemplatesResponse, error) {
					return c.Deid.ListPixelTemplates(ctx, &v1.ListPixelTemplatesRequest{Tenant: args[0], PageSize: size, PageToken: token})
				})
				if err != nil {
					return nil, "", err
				}
				return res.GetTemplates(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			return listOut(a, "templates", items, more, func() error {
				rows := make([][]string, 0, len(items))
				for _, t := range items {
					class := t.GetSopClass()
					if class == "" {
						class = "any"
					}
					rows = append(rows, []string{output.Clean(t.GetManufacturer()), output.Clean(t.GetModel()),
						strconv.Itoa(int(t.GetRows())) + "x" + strconv.Itoa(int(t.GetColumns())), class, rectsText(t.GetRectangles())})
				}
				return a.write(func(w io.Writer) error {
					return output.Table(w, a.style(), []string{"MANUFACTURER", "MODEL", "ROWSxCOLUMNS", "SOP CLASS", "RECTANGLES"}, rows)
				})
			})
		}),
	}
	l.add(cmd)
	return cmd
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

// newTemplateRemove builds "deid template remove".
func (a *app) newTemplateRemove() *cobra.Command {
	var manufacturer, model, class string
	var rows, columns int32
	cmd := &cobra.Command{
		Use:   "remove <tenant> --manufacturer M --model M --rows N --columns N",
		Short: "Remove one pixel template",
		Long: `Remove the template of one device, size and SOP class, named as "add" gave
them (case of the manufacturer and model does not matter). Images that matched it
and are at risk of burned-in text are held, with the cause no_pixel_template,
from the next file on. Needs the admin role on the tenant; refused to a masked
key.`,
		Example: `  nopacs deid template remove lab1 --manufacturer "ACME Imaging" --model "Scan One" --rows 480 --columns 640`,
		Args:    exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.RemovePixelTemplateResponse, error) {
				return c.Deid.RemovePixelTemplate(ctx, &v1.RemovePixelTemplateRequest{Tenant: args[0], Manufacturer: manufacturer, Model: model,
					Rows: rows, Columns: columns, SopClass: class})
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
	return cmd
}
