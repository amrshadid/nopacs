// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"cmp"
	"slices"
)

// inTar says whether the file is an entry of a tar, which is reached only by
// reading the archive in its order.
func inTar(f File) bool {
	m, ok := f.src.(*member)
	return ok && m.a.kind != zipArchive
}

// planJobs splits the plan into requests. Files reached by random access (a
// file, a zip entry) are grouped study by study (Requests) and may be sent at
// once. The entries of a tar come back apart, in the order the archive holds
// them, each request a run of consecutive entries of one study within the
// same bounds: sent one at a time, they read the archive once. A study whose
// entries are not side by side in the archive takes several requests.
func planJobs(plan *Plan, maxBytes int64, maxParts int) (atOnce, inOrder []job) {
	type entry struct {
		study, file int
		m           *member
	}
	var tar []entry
	for i, st := range plan.Studies {
		var rest []File
		var at []int
		for j, f := range st.Files {
			if inTar(f) {
				tar = append(tar, entry{study: i, file: j, m: f.src.(*member)})
				continue
			}
			rest, at = append(rest, f), append(at, j)
		}
		for _, idx := range Requests(rest, maxBytes, maxParts) {
			for k := range idx {
				idx[k] = at[idx[k]]
			}
			atOnce = append(atOnce, job{study: i, files: idx})
		}
	}
	slices.SortFunc(tar, func(a, b entry) int {
		return cmp.Or(cmp.Compare(a.m.a.ordinal, b.m.a.ordinal), cmp.Compare(a.m.pos, b.m.pos))
	})
	var bytes int64
	var last *member
	for _, e := range tar {
		n := len(inOrder)
		if n == 0 || inOrder[n-1].study != e.study || last.a != e.m.a ||
			len(inOrder[n-1].files) >= maxParts || bytes+e.m.size > maxBytes {
			inOrder, bytes, last = append(inOrder, job{study: e.study}), 0, e.m
			n++
		}
		inOrder[n-1].files = append(inOrder[n-1].files, e.file)
		bytes += e.m.size
	}
	return atOnce, inOrder
}

// closeArchives lets go of the archives the plan's files are read from.
func closeArchives(plan *Plan) {
	for _, st := range plan.Studies {
		for _, f := range st.Files {
			if m, ok := f.src.(*member); ok {
				m.a.close()
			}
		}
	}
}
