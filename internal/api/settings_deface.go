// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// detailDefaceGivesWay names, in the audit entry of a tenant's setting
// deface set to required, the receivers and archive rules whose own off or
// on now gives way to it.
const detailDefaceGivesWay = "deface_gives_way"

// defaceGivesWay lists the receivers ("receiver/<name>") and the archive
// rules of the rule sets they run ("rule/<receiver>/<rule>") of a tenant
// whose defacing names off or on that no admin of the installation set:
// under the tenant's required each now gives way to it
// (tenant.EffectiveDeface). The setting's change answers only the setting,
// so its audit entry carries the list, for whoever set it to see what it
// overrode.
func defaceGivesWay(ctx context.Context, p tenant.Pipeline) (access.DetailList, error) {
	out := access.DetailList{Key: detailDefaceGivesWay, Items: []string{}}
	gives := func(mode tenant.DefaceMode, byInstallation bool) bool {
		return (mode == tenant.DefaceOff || mode == tenant.DefaceOn) && !byInstallation
	}
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		rcvs, next, err := p.ListReceivers(ctx, page)
		if err != nil {
			return out, err
		}
		for _, r := range rcvs {
			if gives(r.Deface, r.DefaceByInstallation) {
				out.Items = append(out.Items, "receiver/"+r.Name)
			}
			for _, a := range r.Routing.Archive {
				if gives(a.Deface, a.DefaceByInstallation) {
					out.Items = append(out.Items, "rule/"+r.Name+"/"+a.Name)
				}
			}
		}
		if next == "" {
			return out, nil
		}
		page.Cursor = next
	}
}
