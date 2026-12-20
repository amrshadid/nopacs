// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/cli/download"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// planJSON is a download's plan as JSON: the document of "dataset download
// --plan", the "plan" line of --progress json, and the plan field of the
// result. Its fields keep their names and meaning; a field may be added.
type planJSON struct {
	Patients int64 `json:"patients"`
	Studies  int64 `json:"studies"`
	Series   int64 `json:"series"`
	// Files and Bytes are every file of the set.
	Files int64 `json:"files"`
	Bytes int64 `json:"bytes"`
	// Whole are the files of the set already whole in the directory, which
	// are not fetched again.
	Whole planCount `json:"whole"`
	// Excluded are the files the references name that an exclusion took out.
	Excluded planCount `json:"excluded"`
	// UnmatchedExclusions are the exclusions that took nothing out.
	UnmatchedExclusions []string `json:"unmatchedExclusions"`
	// FrozenAt is when a search's set was frozen, with the files of it the
	// archive no longer holds and those that changed since; absent for a set
	// chosen by references.
	FrozenAt string `json:"frozenAt,omitempty"`
	Removed  int64  `json:"removed,omitempty"`
	Changed  int64  `json:"changed,omitempty"`
}

// planCount is a number of files and their bytes.
type planCount struct {
	Files int64 `json:"files"`
	Bytes int64 `json:"bytes"`
}

// planDoc is the JSON of a plan.
func planDoc(p download.Plan) planJSON {
	unmatched := p.Unmatched
	if unmatched == nil {
		unmatched = []string{}
	}
	return planJSON{Patients: p.Patients, Studies: p.Studies, Series: p.Series, Files: p.Files, Bytes: p.Bytes,
		Whole: planCount{p.WholeFiles, p.WholeBytes}, Excluded: planCount{p.ExcludedFiles, p.ExcludedBytes}, UnmatchedExclusions: unmatched, Removed: p.RemovedFiles, Changed: p.ChangedFiles, FrozenAt: frozenAt(p)}
}

// frozenAt is when the plan's set was frozen, or empty for a set that was not.
func frozenAt(p download.Plan) string {
	if !p.Frozen {
		return ""
	}
	return p.FrozenAt.UTC().Format(time.RFC3339)
}

// fileCountText is a number of files with their size, such as "12 files (3.0 MiB)".
func fileCountText(n, bytes int64) string {
	word := "files"
	if n == 1 {
		word = "file"
	}
	return fmt.Sprintf("%d %s (%s)", n, word, output.Human(bytes))
}

// nounCount is n with the word for one or for many.
func nounCount(n int64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// planLine is the plan in one line, shown on standard error before the bytes.
func planLine(p download.Plan) string {
	text := fmt.Sprintf("plan: %s, %s, %d series, %s", nounCount(p.Patients, "patient", "patients"), nounCount(p.Studies, "study", "studies"), p.Series, fileCountText(p.Files, p.Bytes))
	if p.Frozen {
		text = fmt.Sprintf("frozen at %s: %s; a file archived after this is not in the set", p.FrozenAt.UTC().Format(time.RFC3339), strings.TrimPrefix(text, "plan: "))
	}
	if p.ExcludedFiles > 0 {
		text += "; " + fileCountText(p.ExcludedFiles, p.ExcludedBytes) + " excluded"
	}
	if p.WholeFiles > 0 {
		text += "; " + fileCountText(p.WholeFiles, p.WholeBytes) + " already whole"
	}
	return text
}

// unmatchedLine says that an exclusion took nothing out, which is most often
// a mistyped label.
func unmatchedLine(w io.Writer, ref string) {
	_, _ = fmt.Fprintf(w, "nopacs: the exclusion %s took nothing out of the set\n", output.Clean(ref))
}

// planPairs is the plan as labeled values, the text of --plan.
func planPairs(tenant, dir string, p download.Plan) []output.Pair {
	pairs := []output.Pair{
		{Label: "Tenant", Value: tenant},
		{Label: "Patients", Value: fmt.Sprint(p.Patients)},
		{Label: "Studies", Value: fmt.Sprint(p.Studies)},
		{Label: "Series", Value: fmt.Sprint(p.Series)},
		{Label: "Files", Value: fileCountText(p.Files, p.Bytes)},
		{Label: "Excluded", Value: fileCountText(p.ExcludedFiles, p.ExcludedBytes)},
		{Label: "Already whole", Value: fileCountText(p.WholeFiles, p.WholeBytes) + " in " + dir},
		{Label: "To fetch", Value: fileCountText(p.Files-p.WholeFiles, p.Bytes-p.WholeBytes)},
	}
	if p.Frozen {
		pairs = append(pairs, output.Pair{Label: "Frozen", Value: p.FrozenAt.UTC().Format(time.RFC3339) + "; a file archived after this is not in the set"})
	}
	if len(p.Unmatched) > 0 {
		pairs = append(pairs, output.Pair{Label: "Took nothing out", Value: strings.Join(p.Unmatched, ", ")})
	}
	return pairs
}

// downloadPlanJSON is the document of "dataset download --plan --json".
type downloadPlanJSON struct {
	Tenant    string `json:"tenant"`
	Directory string `json:"directory"`
	planJSON
}

// writePlan writes the plan as the result of --plan.
func (a *app) writePlan(tenant, dir string, p download.Plan) error {
	return a.write(func(w io.Writer) error {
		if a.opts.json {
			return output.JSONValue(w, downloadPlanJSON{Tenant: tenant, Directory: dir, planJSON: planDoc(p)})
		}
		return output.Details(w, a.style(), planPairs(tenant, dir, p))
	})
}
