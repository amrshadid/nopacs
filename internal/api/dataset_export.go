// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"context"
	"strconv"
	"strings"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/packaging"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Why a member of a snapshot is not in its package, as left-out.txt says of
// each: what groupLeftOut counts them by.
const (
	leftDeleted  = "deleted since the snapshot"
	leftReplaced = "replaced since the snapshot: "
	leftHidden   = "members of the snapshot that a masked key may not read now are left out, and are not in its list here"
)

// detailDataset is the id of the snapshot a package was made of.
const detailDataset = "dataset"

// datasetSet is what a package of a snapshot is made from: the members whose
// bytes the tenant serves as the snapshot names them, the list of every member
// the caller may read, and what is left out with why.
type datasetSet struct {
	members []packaging.FrozenMember
	list    []byte
	left    []tenant.PackageLeftOut
}

// checkDatasetAsk refuses what a package of a snapshot does not take with it:
// another way to name its set, which would make it no longer the snapshot, or
// a transfer syntax, whose converted bytes are not those the snapshot names.
func checkDatasetAsk(a packageAsk) error {
	if a.dataset == "" {
		return nil
	}
	if len(a.references) > 0 || len(a.exclude) > 0 || a.search != "" {
		return invalid("dataset", "is given alone, with no references, exclude or search: the package is the snapshot's")
	}
	if a.transferSyntax != "" {
		return invalid("transfer_syntax", "is empty with a dataset: converted instances would not be the bytes the snapshot names")
	}
	return nil
}

// datasetSetOf reads the snapshot of id as the caller of d may read it now.
func datasetSetOf(ctx context.Context, d access.Decision, p tenant.Datasets, id string, partBytes int64) (datasetSet, error) {
	var out datasetSet
	if err := tenant.ValidateDatasetID(id); err != nil {
		return out, fieldOf("dataset", err)
	}
	snapshot, err := p.Dataset(ctx, id)
	if err != nil {
		return out, err
	}
	var (
		list  bytes.Buffer
		read  int64
		token string
	)
	for {
		got, next, err := datasetPage(ctx, d, p, id, master.MaxPageLimit, token)
		if err != nil {
			return out, err
		}
		for _, m := range got {
			read++
			list.WriteString(m.Line())
			if m.State == tenant.DatasetCurrent {
				out.members = append(out.members, packaging.FrozenMember{Path: m.Path, UID: m.SOPInstanceUID, SHA256: m.SHA256})
				continue
			}
			reason := leftDeleted
			if m.State == tenant.DatasetSuperseded {
				reason = leftReplaced + "revision " + strconv.Itoa(m.Revision) + " is no longer served, revision " + strconv.Itoa(m.CurrentRevision) + " is, and is not put in its place"
			}
			out.left = append(out.left, tenant.PackageLeftOut{Ref: m.SOPInstanceUID, Reason: reason})
			if len(out.left) >= tenant.MaxPackageLeftOut {
				return out, tenant.Precondition("more of the snapshot's members than a package names as left out, " + strconv.Itoa(tenant.MaxPackageLeftOut) +
					", are no longer served as it names them: ask ResolveDataset for what became of each, and make a snapshot of what is held now")
			}
		}
		if list.Len() > tenant.MaxPackageFileBytes {
			return out, tenant.Precondition("the snapshot's list of members is longer than a package carries: make smaller snapshots to export")
		}
		if next == "" {
			break
		}
		token = next
	}
	if d.Masked() && read < snapshot.Members {
		out.left = append(out.left, tenant.PackageLeftOut{Ref: "dataset " + id, Reason: leftHidden})
	}
	if len(out.members) == 0 {
		return out, tenant.Precondition("the tenant serves none of the snapshot's members as it names them, or none the caller may read: there is nothing to export")
	}
	if out.list = list.Bytes(); partBytes > 0 && int64(len(out.list)) > partBytes/2 {
		return out, invalid("part_bytes", "is 0, or at least "+strconv.Itoa(2*len(out.list))+" for this dataset, whose list of members goes in the first part")
	}
	return out, nil
}

// groupLeftOut returns what the package of the snapshot id leaves out as the
// API answers it: a row for each reason with how many it is of, in the order
// each is first met. left-out.txt names every one; an answer that did would
// pass the size of a message once the package was made, and lose its token.
// How many a masked key may not read is not said: that they are there is all
// such a key is told.
func groupLeftOut(id string, rows []tenant.PackageLeftOut) []tenant.PackageLeftOut {
	var order []string
	counts := map[string]int{}
	for _, r := range rows {
		n, why := 1, r.Reason
		if strings.HasPrefix(why, leftReplaced) {
			why = leftReplaced + "other bytes are served now, and are not put in their place"
		} else if count, rest, ok := strings.Cut(why, " instance(s): "); ok {
			// A series' row, which counts its instances itself.
			if c, err := strconv.Atoi(count); err == nil {
				n, why = c, rest
			}
		}
		if counts[why] == 0 {
			order = append(order, why)
		}
		counts[why] += n
	}
	out := make([]tenant.PackageLeftOut, 0, len(order))
	for _, why := range order {
		reason := strconv.Itoa(counts[why]) + " instance(s): " + why
		if why == leftHidden {
			reason = why
		}
		out = append(out, tenant.PackageLeftOut{Ref: "dataset " + id, Reason: reason})
	}
	return out
}
