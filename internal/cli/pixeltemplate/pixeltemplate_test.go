// SPDX-License-Identifier: Apache-2.0

package pixeltemplate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/fault"
)

// write makes a file with content in a directory of its own.
func write(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestReadFileReadsJSONAndCSVAlike guards the two forms of an import: the same
// device and rectangles read from a JSON list, from a JSON object and from a CSV
// whose consecutive lines of one device are one template.
func TestReadFileReadsJSONAndCSVAlike(t *testing.T) {
	rects := `[{"x":0,"y":0,"width":640,"height":40},{"x":10,"y":10,"width":120,"height":20,"from_right":true,"from_bottom":true}]`
	tpl := `{"manufacturer":"ACME","model":"One","rows":480,"columns":640,"rectangles":` + rects + `}`
	csv := "manufacturer,model,rows,columns,sop_class,x,y,width,height,from_right,from_bottom\n" +
		"ACME,One,480,640,,0,0,640,40,,\nACME,One,480,640,,10,10,120,20,true,true\n"
	for name, content := range map[string]string{"list.json": "[" + tpl + "]", "object.json": `{"templates":[` + tpl + `]}`, "t.csv": csv} {
		got, err := ReadFile(write(t, name, content))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(got) != 1 || got[0].GetManufacturer() != "ACME" || got[0].GetRows() != 480 || len(got[0].GetRectangles()) != 2 ||
			!got[0].GetRectangles()[1].GetFromRight() || !got[0].GetRectangles()[1].GetFromBottom() {
			t.Errorf("%s read as %v", name, got)
		}
	}
}

// TestReadFileRefusesWhatIsNotATemplateList guards the refusals made before
// anything is sent: a field JSON does not know, an empty list, a CSV whose
// header or numbers are wrong (named by line, never quoting a value), and a file
// that is not there.
func TestReadFileRefusesWhatIsNotATemplateList(t *testing.T) {
	for name, c := range map[string]struct{ content, want string }{
		"unknown.json": {`[{"manufacturer":"A","modell":"x"}]`, "is not a JSON list of templates"},
		"empty.json":   {`[]`, "holds no template"},
		"header.csv":   {"make,model,rows,columns,sop_class,x,y,width,height\n", "column 1 of the first line is not manufacturer"},
		"number.csv":   {"manufacturer,model,rows,columns,sop_class,x,y,width,height\nA,B,480,640,,0,0,wide,40\n", "line 2: width is not a whole number"},
	} {
		_, err := ReadFile(write(t, name, c.content))
		if err == nil || fault.KindOf(err) != fault.Invalid || !strings.Contains(fault.Message(err), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	if _, err := ReadFile(filepath.Join(t.TempDir(), "absent.json")); err == nil || !strings.Contains(fault.Message(err), "cannot read") {
		t.Errorf("a file that is not there: %v", err)
	}
}
