// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"strconv"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/dicomweb"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/packaging"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// MaskedPixelsReason is why a masked key's package leaves an instance out:
// its pixels are not known free of burned-in text, or it may show a face
// not defaced (maskedPixelFault).
const MaskedPixelsReason = "a masked key is given only pixels known free of burned-in text and of a face not defaced; these are not, and retrieving one of them alone says why"

// refuseMaskedLinks returns the refusal of a masked key's links to the
// instances ins of the series at path, whose Series Instance UID is
// seriesUID, when the pixels of one are not known clean: a link hands out
// the file, and an answer of links has no way to say one is left out, so
// the whole answer is refused with the first such instance's reason. The
// download a link makes is judged again (downloadAnswer). Nil for a key
// that is not masked.
func (c *core) refuseMaskedLinks(ctx context.Context, d access.Decision, p tenant.Pipeline, st tenant.Store, tenantName, seriesUID string,
	path label.Path, ins []tenant.SeriesInstance) error {
	g := c.pixelGateFor(d, st)
	if g == nil || len(ins) == 0 {
		return nil
	}
	release, err := c.reads.Take(ownerOf(d))
	if err != nil {
		return err
	}
	defer release()
	stores := c.newReadStores(p, tenantName)
	defer stores.Close()
	for _, in := range ins {
		if err := g.denied(ctx, stores.Source(checkedread.InstanceObject(in, seriesUID, path)).Store(), in); err != nil {
			return err
		}
	}
	return nil
}

// leaveOutMaskedPixels removes from res, for a masked key, every instance
// whose pixels are not known clean (pixelGate.stored), and names them in
// its list of what was left out, by series, with MaskedPixelsReason: a
// package says what it leaves out, as it does of what was archived as
// received. A set left with no instance is refused with the first one's
// reason. The bytes a package serves are those its plan named, checked
// against their checksums, and a masked key's package is judged again when
// it is fetched (judgeMaskedPackage). Nil and nothing removed for a key
// that is not masked.
//
// It reads the header of every instance planned, up to
// tenant.MaxPackageMembers of them, each within receiver.header-limit with
// its bulk data skipped. Those reads are bounded as the plan is: within the
// key's place among the reads, within a place among the plans being made (at
// most maxPlansPerCaller for one caller and maxPlansAtOnce in all), and
// ended with the request's context when the caller goes.
func (c *core) leaveOutMaskedPixels(ctx context.Context, d access.Decision, p tenant.Pipeline, st tenant.Store, tenantName string, res *packaging.Resolved) error {
	g := c.pixelGateFor(d, st)
	if g == nil || len(res.Items) == 0 {
		return nil
	}
	release, err := c.reads.Take(ownerOf(d))
	if err != nil {
		return err
	}
	defer release()
	stores := c.newReadStores(p, tenantName)
	defer stores.Close()
	var (
		first *dicomweb.Error
		order []label.Path
	)
	counts := map[label.Path]int{}
	kept := make([]packaging.Item, 0, len(res.Items))
	for _, it := range res.Items {
		perr, err := g.stored(ctx, stores.Source(checkedread.InstanceObject(it.Instance, "", it.Path)).Store(), it.Instance)
		if err != nil {
			return err
		}
		if perr == nil {
			kept = append(kept, it)
			continue
		}
		if first == nil {
			first = perr
		}
		if counts[it.Path] == 0 {
			order = append(order, it.Path)
		}
		counts[it.Path]++
		res.Bytes -= it.Instance.Length
	}
	if first == nil {
		return nil
	}
	if len(kept) == 0 {
		return fault.New(fault.Denied, first.Message)
	}
	res.Items = kept
	for _, path := range order {
		if len(res.LeftOut) >= tenant.MaxPackageLeftOut {
			break
		}
		res.LeftOut = append(res.LeftOut, tenant.PackageLeftOut{Ref: path.Patient + "/" + path.Study + "/" + path.Series,
			Reason: strconv.Itoa(counts[path]) + " instance(s): " + MaskedPixelsReason})
	}
	return nil
}
