// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// readiness is what "tenant status" knows about whether the tenant can take
// data in: the things a receiver depends on, each read with a call the person
// may make themselves. A field the key may not read stays unknown, and the
// checklist then leaves that line out rather than guess.
type readiness struct {
	tenant string
	// status is the tenant's status: its storages and its receivers' health.
	status *v1.TenantStatus
	// receivers are the tenant's receivers, for their ports and profiles; nil
	// when they could not be listed.
	receivers []*v1.Receiver
	// profiles are the tenant's profiles; known says they could be listed.
	profiles      []*v1.ProfileSummary
	profilesKnown bool
	// roots are the names of the directory roots the installation allots, and
	// endpoints the S3 endpoints it lists; rootsKnown says they could be read.
	roots, endpoints []string
	rootsKnown       bool
	// ports are the ports the installation allotted the tenant; portsKnown
	// says the setting could be read.
	ports      []string
	portsKnown bool
	// asReceived is the tenant's setting receiver.allow-as-received, when read.
	asReceived, asReceivedKnown bool
	// search is what the tenant's search can answer now; nil when it could
	// not be read.
	search *v1.ListSearchAttributesResponse
}

// settingValue reads one setting where the command acts and returns its items;
// ok is false when the key may not read it or the server does not know it, so
// the checklist can say nothing about it instead of a wrong thing.
func settingValue(ctx context.Context, c *client.Client, cmd *cobra.Command, scope *v1.Scope, name string) (value string, ok bool) {
	res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetSettingResponse, error) {
		return c.Settings.GetSetting(ctx, &v1.GetSettingRequest{Name: name, Scope: scope})
	})
	if err != nil {
		return "", false
	}
	return res.GetSetting().GetValue(), true
}

// names splits the value of a list or lines setting, and for lines keeps only
// what is before "=": a root's name, never the path of the server's disk.
func names(value string) []string {
	var out []string
	for _, line := range strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == '\n' }) {
		if n, _, _ := strings.Cut(strings.TrimSpace(line), "="); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// readReadiness collects what the checklist is made from. Every read after the
// status is best effort: a key that may not read a setting, or a server that
// is down for one of them, only shortens the checklist.
func (a *app) readReadiness(ctx context.Context, c *client.Client, cmd *cobra.Command, tenant string, st *v1.TenantStatus) *readiness {
	rd := &readiness{tenant: tenant, status: st}
	roles := rolesOf(ctx, c, cmd, tenant)
	if res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListReceiversResponse, error) {
		return c.Receivers.ListReceivers(ctx, &v1.ListReceiversRequest{Tenant: tenant, PageSize: maxPageSize})
	}); err == nil {
		rd.receivers = res.GetReceivers()
	}
	// Listing profiles needs the operator role on the tenant and the
	// installation's settings need the reader role on the installation.
	if roles.atLeast(v1.Role_ROLE_OPERATOR) {
		if res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListProfilesResponse, error) {
			return c.Profiles.ListProfiles(ctx, &v1.ListProfilesRequest{Tenant: tenant, PageSize: maxPageSize})
		}); err == nil {
			rd.profiles, rd.profilesKnown = res.GetProfiles(), true
		}
	}
	install := optionalScope("")
	if roles.local || roles.installation >= v1.Role_ROLE_READER {
		if v, ok := settingValue(ctx, c, cmd, install, "storage.directory-roots"); ok {
			rd.roots, rd.rootsKnown = names(v), true
			if e, ok := settingValue(ctx, c, cmd, install, "storage.s3-endpoints"); ok {
				rd.endpoints = names(e)
			}
		}
	}
	if v, ok := settingValue(ctx, c, cmd, optionalScope(tenant), "receiver.ports"); ok {
		rd.ports, rd.portsKnown = names(v), true
	}
	if v, ok := settingValue(ctx, c, cmd, optionalScope(tenant), "receiver.allow-as-received"); ok {
		rd.asReceived, rd.asReceivedKnown = v == "true", true
	}
	if res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListSearchAttributesResponse, error) {
		return c.Search.ListSearchAttributes(ctx, &v1.ListSearchAttributesRequest{Tenant: tenant})
	}); err == nil {
		rd.search = res
	}
	return rd
}

// searchState words what a tenant's search answers now: ready, or what is
// still being filled for the files archived before it was kept, and is
// refused until the search backfill that fills it ends. After an upgrade
// the server queues the backfill of the instance rows by itself; an
// attribute added later is filled by the backfill its addition asks for.
func searchState(tenant string, res *v1.ListSearchAttributesResponse) string {
	// An attribute's state tells an extra one being filled from one being
	// removed, which is not ready either; the instance rows say only ready.
	building := func(at *v1.SearchAttribute) bool {
		if at.GetState() != "" {
			return at.GetState() == "building"
		}
		return !at.GetReady()
	}
	notReady := func(at *v1.SearchAttribute) bool { return !at.GetReady() }
	var parts []string
	if slices.ContainsFunc(res.GetInstanceAttributes(), notReady) {
		parts = append(parts, "the instance rows are still being built for the instances already archived; a search of instances waits for the backfill")
	}
	var fields []string
	for _, at := range res.GetAttributes() {
		if building(at) {
			fields = append(fields, output.Clean(at.GetField()))
		}
	}
	if len(fields) > 0 {
		parts = append(parts, nounCount(int64(len(fields)), "attribute", "attributes")+" still being filled ("+strings.Join(fields, ", ")+
			"); a search that names one waits for the backfill")
	}
	state := "ready"
	if len(parts) > 0 {
		state = strings.Join(parts, "; ") + " (see nopacs job list " + output.Clean(tenant) + ")"
	}
	// No job works these, so the line stands apart from what one does.
	if line := seriesOwingLine(res); line != "" {
		state += "; " + line
	}
	return state
}

// upReceiver returns the first receiver that accepts data now, from the
// status' health, with its details from the receivers listed when they are.
//
// A DIMSE receiver that admits no caller is up and refuses every association,
// so it is not ready; closedReceiver names the first of those.
func (rd *readiness) upReceiver() (name, where string, ok bool) {
	for _, s := range rd.status.GetReceivers() {
		if s.GetHealth().GetState() != v1.ReceiverState_RECEIVER_STATE_UP {
			continue
		}
		where = ""
		closed := false
		for _, r := range rd.receivers {
			switch {
			case r.GetName() != s.GetReceiver():
			case r.GetDimse() != nil && !admitsCallers(r.GetDimse()):
				closed = true
			case r.GetDimse() != nil:
				where = " on port " + strconv.Itoa(int(r.GetDimse().GetPort())) + ", AE " + r.GetDimse().GetAeTitle()
			case r.GetStow() != nil:
				where = " by STOW-RS"
			}
		}
		if closed {
			continue
		}
		return s.GetReceiver(), where, true
	}
	return "", "", false
}

// closedReceiver returns the first DIMSE receiver that is up and admits no
// caller, or "".
func (rd *readiness) closedReceiver() string {
	for _, s := range rd.status.GetReceivers() {
		if s.GetHealth().GetState() != v1.ReceiverState_RECEIVER_STATE_UP {
			continue
		}
		for _, r := range rd.receivers {
			if r.GetName() == s.GetReceiver() && r.GetDimse() != nil && !admitsCallers(r.GetDimse()) {
				return r.GetName()
			}
		}
	}
	return ""
}

// checklist returns the steps a tenant needs before a receiver takes data, one
// row each: what, whether the tenant has it, and either what it has or the
// command that makes it. It leaves out a step it could not read.
func (rd *readiness) checklist() [][]string {
	t := word(rd.tenant)
	var rows [][]string
	row := func(what string, have bool, detail string) { rows = append(rows, []string{what, yesNo(have), detail}) }

	storages := rd.status.GetStorages()
	rootName := "NAME"
	if len(rd.roots) > 0 {
		rootName = rd.roots[0]
	}
	if len(storages) == 0 && rd.rootsKnown {
		if len(rd.roots) == 0 && len(rd.endpoints) == 0 {
			row("a place for storages", false, "an admin of the installation: nopacs setting add storage.directory-roots NAME=/path")
		} else {
			row("a place for storages", true, "roots "+orNone(rd.roots, "none")+"; S3 endpoints "+orNone(rd.endpoints, "none"))
		}
	}
	storageName := "main"
	if len(storages) == 0 {
		row("a storage", false, "nopacs storage create "+t+" main --type dir --root "+word(rootName))
	} else {
		storageName = storages[0].GetStorage()
		row("a storage", true, strings.Join(storageNames(storages), ", "))
	}
	profileRef := "NAME@1"
	if rd.profilesKnown {
		switch {
		case len(rd.profiles) > 0:
			p := rd.profiles[0]
			profileRef = word(p.GetName()) + "@" + strconv.Itoa(int(p.GetLatestVersion()))
			row("a profile", true, profileRef)
		case rd.asReceivedKnown && rd.asReceived:
			row("a profile", true, "not needed: this tenant allows archiving as received")
		default:
			row("a profile", false, "nopacs profile create "+t+" basic --base annex-e/basic:2026d")
			profileRef = "basic@1"
		}
	}
	if rd.portsKnown {
		if len(rd.ports) == 0 {
			row("a port for receivers", false, "an admin of the installation: nopacs setting add receiver.ports 11112 --tenant "+t)
		} else {
			row("a port for receivers", true, strings.Join(rd.ports, ", "))
		}
	}
	switch {
	case len(rd.status.GetReceivers()) == 0:
		row("a receiver that is up", false, "nopacs receiver create "+t+" scanner1 --storage "+word(storageName)+" --profile "+profileRef+" --aet NOPACS --allow-aet-from SCANNER@10.0.0.0/24 --enabled")
	default:
		name, _, up := rd.upReceiver()
		if up {
			row("a receiver that is up", true, name)
			break
		}
		if closed := rd.closedReceiver(); closed != "" {
			row("a receiver that admits callers", false, closed+" is up and admits nobody; nopacs receiver update "+t+" "+word(closed)+" --allow-aet TITLE")
			break
		}
		first := rd.status.GetReceivers()[0]
		row("a receiver that is up", false, first.GetReceiver()+" is "+output.ReceiverHealth(first.GetHealth())+"; nopacs receiver show "+t+" "+word(first.GetReceiver()))
	}
	return rows
}

// storageNames lists the names of the storages a status holds.
func storageNames(storages []*v1.StorageStatus) []string {
	out := make([]string, len(storages))
	for i, s := range storages {
		out[i] = s.GetStorage()
	}
	return out
}

// readyText writes the answer to "can this tenant receive data": one line when
// it can, and when it cannot the checklist of what a receiver depends on, each
// missing step with the command that makes it.
func (a *app) readyText(w io.Writer, rd *readiness) error {
	if name, where, ok := rd.upReceiver(); ok {
		_, err := fmt.Fprintf(w, "Ready to receive: yes (%s%s)\n\n", output.Clean(name), output.Clean(where))
		return err
	}
	if _, err := fmt.Fprintln(w, "Ready to receive: no"); err != nil {
		return err
	}
	if err := output.Table(w, a.style(), []string{"NEEDED", "HAVE IT", "WHAT IT IS, OR HOW TO MAKE IT"}, rd.checklist()); err != nil {
		return err
	}
	_, err := fmt.Fprintln(w)
	return err
}
