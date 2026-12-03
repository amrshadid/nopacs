package tui

import (
	"go/ast"
	"go/token"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// thingWords are the words that, in a field's label, say the field names a
// thing that exists: such a field must be a picker of the things the server
// lists, never text a person has to know.
var thingWords = []string{
	"tenant", "tenants", "key", "keys", "scope", "role", "roles", "storage", "storages", "primary", "replica",
	"receiver", "receivers", "route", "routes", "sender", "senders", "node", "nodes", "profile", "profiles",
	"version", "rule", "rules", "hold", "holds", "webhook", "webhooks", "target", "targets", "patient",
	"patients", "study", "studies", "series", "instance", "instances", "quarantined", "setting", "settings",
}

// fixedWordLists are the expressions a choice field may take its words from
// and still be an inline choice: a few words fixed in the program, not a list
// of things read from the server.
var fixedWordLists = map[string]bool{"roleChoices": true, "grantRoles": true, "keyRoles": true}

// pickerMakers are the functions that make a picker field.
var pickerMakers = map[string]bool{"pickerField": true, "catalogField": true, "nodePickField": true}

// notThingPhrases are phrases in a label that use a thing's word for
// something else: an S3 access key, a TLS private key, a count per request,
// the UIDs of a remote archive's studies, which no list of ours holds.
var notThingPhrases = []string{"access key", "secret key", "private key", "instances per request", "study uids"}

// notThingLabels are labels, by "function/label", that hold a thing's word
// and name no thing, each with what the field takes.
var notThingLabels = map[string]string{
	"newDryRunForm/Studies":      "how many of the latest studies a dry run reads, a count",
	"newStepFields/Patient name": "the patient's name as the order writes it, a value of the order that no list holds",
	"newStepFields/Patient ID":   "the patient's ID as the order writes it, a value of the order that no list holds",
}

// freeTextGaps are today's form fields whose label names a thing and that
// are not yet pickers, by "function/label", each with the area that removes
// it. A field converted to a picker must leave this list: an entry that
// matches no field fails the test, so the list only shrinks.
var freeTextGaps = map[string]string{
	"newAttachReplica/Primary":    "replicas: storage pickers",
	"newAttachReplica/Storage":    "replicas: storage pickers",
	"newRetryReception/Receiver":  "receptions: receiver picker",
	"newExplainForm/Instance":     "rule sets: catalog picker",
	"newRecallForm/Storage":       "recall: storage picker",
	"newRecallForm/Target":        "recall: catalog picker",
	"newRepairForm/From replica":  "repair: replica picker",
	"newScrubForm/Storage":        "scrub: storage picker",
	"newRebuildForm/From storage": "rebuild: storage picker",
}

// TestNoFreeTextNamesAThing guards the rule that a field naming something
// that exists is picked, not typed: every form field of the package whose
// label names a thing (a tenant, a key, a storage, a profile, a target...)
// must be a picker, an inline choice of a few fixed words, or a field with
// nothing to choose; a confirmation's typed word and the name of a new thing
// are allowed by their labels.
func TestNoFreeTextNamesAThing(t *testing.T) {
	consts, makers := sourceFacts(t)
	found := map[string]bool{}
	var bad []string
	fields := 0
	for _, f := range parsedSource(t) {
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			for _, fld := range formFieldsIn(fd, consts, makers) {
				fields++
				key := funcName(fd) + "/" + fld.label
				if !namesAThing(fld.label) || fld.allowed || notThingLabels[key] != "" {
					continue
				}
				found[key] = true
				if _, gap := freeTextGaps[key]; !gap {
					bad = append(bad, key+" ("+fld.why+")")
				}
			}
		}
	}
	if fields < 100 {
		t.Fatalf("only %d form fields found; the parser did not read them", fields)
	}
	sort.Strings(bad)
	for _, b := range bad {
		t.Errorf("%s names a thing and is not a picker: make it pickerField or catalogField over the server's list", b)
	}
	for key, why := range freeTextGaps {
		if !found[key] {
			t.Errorf("%s (%s) is in freeTextGaps but no such field names a thing any more: remove it from the list", key, why)
		}
	}
}

// formFieldInfo is one form field found in the source: its label, whether it
// passes the rule, and what it is when it does not.
type formFieldInfo struct {
	label   string
	allowed bool
	why     string
}

// formFieldsIn finds the form fields a function makes: composite literals of
// formField (written out or elided inside a []formField), and calls of the
// functions and local closures that make one, the label being their first
// argument.
func formFieldsIn(fd *ast.FuncDecl, consts map[string]string, pkg map[string]bool) []formFieldInfo {
	makers := fieldMakers(fd, pkg)
	var out []formFieldInfo
	label := func(e ast.Expr) (string, bool) {
		switch v := e.(type) {
		case *ast.BasicLit:
			if v.Kind == token.STRING {
				s, err := strconv.Unquote(v.Value)
				return s, err == nil
			}
		case *ast.Ident:
			s, ok := consts[v.Name]
			return s, ok
		}
		return "", false
	}
	literal := func(cl *ast.CompositeLit) {
		info := formFieldInfo{why: "text"}
		hasLabel := false
		for _, el := range cl.Elts {
			kv, ok := el.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			k, _ := kv.Key.(*ast.Ident)
			if k == nil {
				continue
			}
			switch k.Name {
			case "label":
				info.label, hasLabel = label(kv.Value)
			case "pick":
				info.allowed = true
			case "empty":
				info.allowed = true
			case "choices":
				info.why = "a choice of words read from the server"
				info.allowed = info.allowed || fixedWords(kv.Value)
			case "multi":
				info.why = "a multi-select of words read from the server"
			}
		}
		if hasLabel {
			out = append(out, info)
		}
	}
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.CompositeLit:
			if isIdent(v.Type, "formField") {
				literal(v)
			}
			if at, ok := v.Type.(*ast.ArrayType); ok && isIdent(at.Elt, "formField") {
				for _, el := range v.Elts {
					if inner, ok := el.(*ast.CompositeLit); ok && inner.Type == nil {
						literal(inner)
					}
				}
			}
		case *ast.CallExpr:
			id, ok := v.Fun.(*ast.Ident)
			if !ok || len(v.Args) == 0 || !makers[id.Name] && !pickerMakers[id.Name] && id.Name != "emptyChoice" {
				return true
			}
			if l, ok := label(v.Args[0]); ok {
				info := formFieldInfo{label: l, why: "made by " + id.Name}
				info.allowed = pickerMakers[id.Name] || id.Name == "emptyChoice"
				out = append(out, info)
			}
		}
		return true
	})
	return out
}

// fieldMakers are the names that make a form field within a function: the
// package's functions that return one, and the function's own closures that
// do.
func fieldMakers(fd *ast.FuncDecl, pkg map[string]bool) map[string]bool {
	out := maps.Clone(pkg)
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok {
			return true
		}
		for i, rhs := range as.Rhs {
			if fl, ok := rhs.(*ast.FuncLit); ok && returnsFormField(fl.Type) && i < len(as.Lhs) {
				if id, ok := as.Lhs[i].(*ast.Ident); ok {
					out[id.Name] = true
				}
			}
		}
		return true
	})
	return out
}

// returnsFormField says a function type returns one formField.
func returnsFormField(ft *ast.FuncType) bool {
	return ft.Results != nil && len(ft.Results.List) == 1 && isIdent(ft.Results.List[0].Type, "formField")
}

// isIdent says an expression is the identifier name.
func isIdent(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name
}

// fixedWords says a choice's words are fixed in the program: a literal list
// of at most five words, or one of fixedWordLists.
func fixedWords(e ast.Expr) bool {
	switch v := e.(type) {
	case *ast.CompositeLit:
		return len(v.Elts) <= 5
	case *ast.Ident:
		return fixedWordLists[v.Name]
	case *ast.CallExpr:
		if id, ok := v.Fun.(*ast.Ident); ok {
			return fixedWordLists[id.Name]
		}
	case *ast.SliceExpr:
		return fixedWords(v.X)
	}
	return false
}

// namesAThing says a label names a thing that exists. A confirmation's label
// ("Type the key id") asks for a word to be typed again, and a label for the
// name of a new thing ("New patient label") names nothing that exists yet.
func namesAThing(label string) bool {
	l := strings.ToLower(label)
	if strings.HasPrefix(l, "type ") || strings.HasPrefix(l, "new ") {
		return false
	}
	for _, p := range notThingPhrases {
		l = strings.ReplaceAll(l, p, " ")
	}
	for w := range strings.FieldsFuncSeq(l, func(r rune) bool { return r < 'a' || r > 'z' }) {
		if slices.Contains(thingWords, w) {
			return true
		}
	}
	return false
}

// funcName is a function's name, with its receiver's type for a method.
func funcName(fd *ast.FuncDecl) string {
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return fd.Name.Name
	}
	switch rt := fd.Recv.List[0].Type.(type) {
	case *ast.Ident:
		return rt.Name + "." + fd.Name.Name
	case *ast.StarExpr:
		if id, ok := rt.X.(*ast.Ident); ok {
			return id.Name + "." + fd.Name.Name
		}
	}
	return fd.Name.Name
}

// sourceFacts are the package's string constants by name, so a label held in
// a constant (lblGrantKey) is read as its text, and the package's functions
// that make a form field of free text or of choices read from the server.
func sourceFacts(t *testing.T) (consts map[string]string, makers map[string]bool) {
	t.Helper()
	out, makers := map[string]string{}, map[string]bool{}
	for _, f := range parsedSource(t) {
		for _, d := range f.Decls {
			switch v := d.(type) {
			case *ast.FuncDecl:
				if v.Recv == nil && returnsFormField(v.Type) {
					makers[v.Name.Name] = true
				}
			case *ast.GenDecl:
				if v.Tok != token.CONST {
					continue
				}
				for _, sp := range v.Specs {
					vs := sp.(*ast.ValueSpec)
					for i, n := range vs.Names {
						if i < len(vs.Values) {
							if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
								if s, err := strconv.Unquote(lit.Value); err == nil {
									out[n.Name] = s
								}
							}
						}
					}
				}
			}
		}
	}
	// The functions that make a picker are not makers of free text.
	for name := range pickerMakers {
		delete(makers, name)
	}
	delete(makers, "emptyChoice")
	return out, makers
}
