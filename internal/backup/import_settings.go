// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// installationDecides reports whether a tenant's value of the setting name
// is the installation's to give, never the tenant's: one an admin sets on
// the installation only (settings.SetByInstallation: the ports a tenant's
// receivers may use, its share of the server's work), or one with no tenant
// value at all (settings.InstallationOnly: the storage roots, the
// destinations senders and webhooks may reach). known says whether this
// version knows the setting at all.
func installationDecides(table *settings.Table, name string) (decides, known bool) {
	def, ok := table.Lookup(name)
	if !ok {
		return false, false
	}
	k := def.Kind()
	return k == settings.SetByInstallation || k == settings.InstallationOnly, true
}

// dropInstallationSettings removes, from a tenant loaded from another
// installation's export, each override of a setting this installation
// decides (installationDecides) and each of a setting this version does
// not know, each with its audit entry in the tenant's log, and returns
// their names in order. A setting not known here may be one a later
// version of the exporting installation added: kept, it would take effect
// unseen the day this installation is upgraded to a version that knows it. Those values were the exporting
// installation's allotment (a port of its own network, a share of its
// processors), which this installation's admin never gave: kept, a tenant
// imported would listen on a port, or reach a destination, nobody here
// allowed. The setting's value never enters the entry, only its name: a
// Secret setting's value is not to be kept in the log.
func dropInstallationSettings(ctx context.Context, st tenant.Store, tenantName, from string, now time.Time) ([]string, error) {
	table := settings.MustBuiltin()
	var names []string
	unknown := map[string]bool{}
	page := master.Page{Limit: 1000}
	for {
		list, next, err := st.ListSettings(ctx, page)
		if err != nil {
			return names, err
		}
		for _, s := range list {
			decides, known := installationDecides(table, s.Name)
			if decides || !known {
				names = append(names, s.Name)
				unknown[s.Name] = !known
			}
		}
		if next == "" {
			break
		}
		page.Cursor = next
	}
	for _, name := range names {
		why := "this installation's admin decides it"
		if unknown[name] {
			why = "this installation's version does not know it"
		}
		e := master.AuditEntry{ID: randid.ID(), Time: now, LocalUser: importUser, Method: ImportMethod, TenantName: tenantName,
			Object: name, Outcome: master.OutcomeDone,
			Reason: "the tenant's value of " + name + ", set by installation " + from + ", is dropped: " + why}
		e = e.WithDetails("from_installation", from)
		if _, err := st.UnsetSetting(ctx, name, e, nil); err != nil {
			return names, err
		}
	}
	return names, nil
}

// droppedDetail returns the names of the settings an import dropped, joined
// by commas, as the import's audit entry keeps them: cut, on a name's
// boundary, to fit master.MaxAuditDetailValueLength, with how many more
// were dropped, so an export holding many settings never stops the import
// at its last step. Each dropped setting has an entry of its own in the
// tenant's log, by name.
func droppedDetail(names []string) string {
	all := strings.Join(names, ",")
	if len(all) <= master.MaxAuditDetailValueLength {
		return all
	}
	for n := len(names) - 1; n >= 0; n-- {
		s := strings.Join(names[:n], ",")
		more := "+" + strconv.Itoa(len(names)-n) + " more"
		if n > 0 {
			more = "," + more
		}
		if len(s)+len(more) <= master.MaxAuditDetailValueLength {
			return s + more
		}
	}
	return ""
}
