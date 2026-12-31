// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// The "Used by" line of a storage, a profile and a sender says what depends on
// it, so a person sees the relationship before changing or deleting it. It is
// read with calls the person may make themselves (list the receivers, the
// storages, the jobs) and is left out when a read fails, never guessed.

// listedReceivers returns every receiver of a tenant, or false when they could
// not be listed.
func listedReceivers(ctx context.Context, c *client.Client, cmd *cobra.Command, tenant string) ([]*v1.Receiver, bool) {
	res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListReceiversResponse, error) {
		return c.Receivers.ListReceivers(ctx, &v1.ListReceiversRequest{Tenant: tenant, PageSize: maxPageSize})
	})
	if err != nil {
		return nil, false
	}
	return res.GetReceivers(), true
}

// usedByText joins what uses a thing, or says that nothing does yet. unread
// names what could not be read: when something could not, nothing found is not
// "nothing yet", because what was not read may use it.
func usedByText(uses []string, unread ...string) string {
	if len(uses) == 0 {
		if len(unread) > 0 {
			return "none found; not read: " + strings.Join(unread, ", ")
		}
		return "nothing yet"
	}
	return strings.Join(uses, "; ")
}

// activeRuleSets returns the rule set each receiver of the tenant runs now,
// by receiver name. ok is false when one could not be read (the key may not
// read rule sets), so a "Used by" line says it did not read them.
func activeRuleSets(ctx context.Context, c *client.Client, cmd *cobra.Command, tenant string, receivers []*v1.Receiver) (sets map[string]*v1.RuleSet, ok bool) {
	sets = map[string]*v1.RuleSet{}
	for _, r := range receivers {
		if r.GetRuleSetVersion() == 0 {
			continue
		}
		res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetRuleSetResponse, error) {
			return c.Routes.GetRuleSet(ctx, &v1.GetRuleSetRequest{Tenant: tenant, Receiver: r.GetName(), Version: r.GetRuleSetVersion()})
		})
		if err != nil {
			return sets, false
		}
		sets[r.GetName()] = res.GetRuleSet()
	}
	return sets, true
}

// sortedReceivers returns the names of the receivers a map holds, in order.
func sortedReceivers(m map[string]*v1.RuleSet) []string {
	out := make([]string, 0, len(m))
	for n := range m {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// storageUsedBy returns the "Used by" line of a storage: the receivers that
// archive to it and the storages that are its replicas.
func storageUsedBy(ctx context.Context, c *client.Client, cmd *cobra.Command, tenant, name string) []output.Pair {
	receivers, ok := listedReceivers(ctx, c, cmd, tenant)
	if !ok {
		return nil
	}
	var uses, unread []string
	for _, r := range receivers {
		if r.GetStorage() == name {
			uses = append(uses, "receiver "+r.GetName())
		}
	}
	sets, setsOK := activeRuleSets(ctx, c, cmd, tenant, receivers)
	if !setsOK {
		unread = append(unread, "route rules")
	}
	for _, rn := range sortedReceivers(sets) {
		for _, ar := range sets[rn].GetArchiveRules() {
			if ar.GetStorage() == name {
				uses = append(uses, "route of "+rn+" (rule "+ar.GetName()+")")
				break
			}
		}
	}
	if st, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetStatusResponse, error) {
		return c.Monitor.GetStatus(ctx, &v1.GetStatusRequest{Scope: optionalScope(tenant)})
	}); err != nil || len(st.GetTenants()) == 0 {
		unread = append(unread, "its data")
	} else {
		for _, s := range st.GetTenants()[0].GetStorages() {
			if s.GetStorage() == name && s.GetUsedBytes() > 0 {
				uses = append(uses, "its data ("+output.Human(s.GetUsedBytes())+")")
			}
		}
	}
	if res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListStoragesResponse, error) {
		return c.Storages.ListStorages(ctx, &v1.ListStoragesRequest{Tenant: tenant, PageSize: maxPageSize})
	}); err == nil {
		for _, s := range res.GetStorages() {
			if s.GetReplicaOf() == name {
				uses = append(uses, "replica "+s.GetName())
			}
		}
	}
	return []output.Pair{{Label: "Used by", Value: usedByText(uses, unread...)}}
}

// profileUsedBy returns the "Used by" line of a profile: the receivers that run
// one of its versions, and a note where a receiver runs a version that is not
// the latest. shown is the version the page shows.
func profileUsedBy(ctx context.Context, c *client.Client, cmd *cobra.Command, tenant, name string) []output.Pair {
	receivers, ok := listedReceivers(ctx, c, cmd, tenant)
	if !ok {
		return nil
	}
	latest := int32(0)
	if res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListProfilesResponse, error) {
		return c.Profiles.ListProfiles(ctx, &v1.ListProfilesRequest{Tenant: tenant, PageSize: maxPageSize})
	}); err == nil {
		for _, p := range res.GetProfiles() {
			if p.GetName() == name {
				latest = p.GetLatestVersion()
			}
		}
	}
	var uses, old []string
	for _, r := range receivers {
		if p := r.GetProfile(); p != nil && p.GetName() == name {
			uses = append(uses, "receiver "+r.GetName()+" ("+name+"@"+strconv.Itoa(int(p.GetVersion()))+")")
			if latest > 0 && p.GetVersion() < latest {
				old = append(old, "receiver "+r.GetName()+" runs "+name+"@"+strconv.Itoa(int(p.GetVersion()))+"; latest is "+strconv.Itoa(int(latest)))
			}
		}
	}
	var unread []string
	sets, setsOK := activeRuleSets(ctx, c, cmd, tenant, receivers)
	if !setsOK {
		unread = append(unread, "route rules")
	}
	for _, rn := range sortedReceivers(sets) {
		rs := sets[rn]
		for _, ar := range rs.GetArchiveRules() {
			if ar.GetProfile().GetName() == name {
				uses = append(uses, "route of "+rn+" (rule "+ar.GetName()+", "+name+"@"+strconv.Itoa(int(ar.GetProfile().GetVersion()))+")")
			}
		}
		for _, fr := range rs.GetForwardRules() {
			if fr.GetDestinationProfile().GetName() == name {
				uses = append(uses, "route of "+rn+" (forward rule "+fr.GetName()+")")
			}
		}
	}
	pairs := []output.Pair{{Label: "Used by", Value: usedByText(uses, unread...)}}
	if latest > 0 {
		pairs = append(pairs, output.Pair{Label: "Latest version", Value: strconv.Itoa(int(latest))})
	}
	if len(old) > 0 {
		pairs = append(pairs, output.Pair{Label: "Not the latest", Value: strings.Join(old, "; ")})
	}
	return pairs
}

// senderUsedBy returns the "Used by" line of a sender: the receivers that
// forward to it and the jobs in progress that send to it.
func senderUsedBy(ctx context.Context, c *client.Client, cmd *cobra.Command, tenant, name string) []output.Pair {
	receivers, ok := listedReceivers(ctx, c, cmd, tenant)
	if !ok {
		return nil
	}
	var uses, unread []string
	for _, r := range receivers {
		if slices.Contains(r.GetForwardTo(), name) {
			uses = append(uses, "receiver "+r.GetName()+" (forward-to)")
		}
	}
	sets, setsOK := activeRuleSets(ctx, c, cmd, tenant, receivers)
	if !setsOK {
		unread = append(unread, "route rules")
	}
	for _, rn := range sortedReceivers(sets) {
		for _, fr := range sets[rn].GetForwardRules() {
			if slices.Contains(fr.GetSenders(), name) {
				uses = append(uses, "route of "+rn+" (forward rule "+fr.GetName()+")")
				break
			}
		}
	}
	if res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListJobsResponse, error) {
		return c.Jobs.ListJobs(ctx, &v1.ListJobsRequest{Tenant: tenant, Sender: name, InProgress: true, PageSize: maxPageSize})
	}); err == nil && len(res.GetJobs()) > 0 {
		uses = append(uses, nounCount(int64(len(res.GetJobs())), "job in progress", "jobs in progress"))
	}
	return []output.Pair{{Label: "Used by", Value: usedByText(uses, unread...)}}
}

// receiverUsedBy returns the "Used by" line of a receiver: the nodes that pull
// studies in through it. A node list that
// cannot be read is said so, not shown as empty.
func receiverUsedBy(ctx context.Context, c *client.Client, cmd *cobra.Command, tenant, name string) []output.Pair {
	var uses, unread []string
	if res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListNodesResponse, error) {
		return c.Nodes.ListNodes(ctx, &v1.ListNodesRequest{Tenant: tenant, PageSize: maxPageSize})
	}); err != nil {
		unread = append(unread, "nodes")
	} else {
		for _, n := range res.GetNodes() {
			if n.GetReceiver() == name {
				uses = append(uses, "node "+n.GetName())
			}
		}
	}
	return []output.Pair{{Label: "Used by", Value: usedByText(uses, unread...)}}
}

// portSharers returns the line of a DICOM receiver that names the receivers of
// the tenant that share its port, read for it; none when none does, or when
// they cannot be read.
func portSharers(ctx context.Context, c *client.Client, cmd *cobra.Command, tenant string, r *v1.Receiver) []output.Pair {
	if r.GetDimse() == nil {
		return nil
	}
	all, _, err := fetchPages(ctx, listFlags{all: true}, func(ctx context.Context, size int32, token string) ([]*v1.Receiver, string, error) {
		res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListReceiversResponse, error) {
			return c.Receivers.ListReceivers(ctx, &v1.ListReceiversRequest{Tenant: tenant, PageSize: size, PageToken: token})
		})
		return res.GetReceivers(), res.GetNextPageToken(), err
	})
	if err != nil {
		return nil
	}
	if with := output.PortSharers(r, all); with != "" {
		return []output.Pair{{Label: "Shares port with", Value: with}}
	}
	return nil
}

// refusedText words the caller a receiver turned away most recently, the
// service it was refused, and the command that would admit it: to the
// receiver's callers when it was refused storage, to the Query/Retrieve or
// worklist block's when it was refused one of those. Each update replaces
// that whole list (or block), so the line says to repeat what it has. The
// caller's address is a single host: /32, or /128 for an IPv6 one.
func (a *app) refusedText(tenant, receiver string, rc *v1.RefusedCaller) string {
	title := output.Clean(rc.GetCallingAeTitle())
	if title == "" {
		title = "(no title)"
	}
	host := output.Clean(rc.GetAddress())
	times := nounCount(rc.GetCount(), "time", "times")
	text := title + " from " + host + ", " + times + ", last " + a.when(rc.GetLastTime())
	if rc.GetTotal() > rc.GetCount() {
		text += " (" + strconv.FormatInt(rc.GetTotal(), 10) + " refused since the server started)"
	}
	cidr := host + "/32"
	if ip, err := netip.ParseAddr(rc.GetAddress()); err == nil && ip.Is6() {
		cidr = host + "/128"
	}
	caller := "@" + cidr
	if rc.GetCallingAeTitle() != "" {
		caller = output.Clean(rc.GetCallingAeTitle()) + "@" + cidr
	}
	update := "; to admit it: nopacs receiver update " + word(tenant) + " " + word(receiver) + " "
	switch rc.GetService() {
	case "query_retrieve":
		// A title the Query/Retrieve block names, from where its rule does
		// not reach: that block's callers would admit it.
		return "refused query/retrieve: " + text + update + "--qr-caller " + shellQuote(caller) +
			" (any --qr-* flag sets the whole block: repeat its callers and the services it answers)"
	case "worklist":
		return "refused worklist: " + text + update + "--wl-caller " + shellQuote(caller) +
			" (any --wl-* flag sets the whole block: repeat its callers and the services it answers)"
	}
	flag := "--allow-from " + shellQuote(cidr)
	if rc.GetCallingAeTitle() != "" {
		flag = "--allow-aet-from " + shellQuote(caller)
	}
	prefix := ""
	if rc.GetService() == "storage" {
		prefix = "refused storage: "
	}
	return prefix + text + update + flag +
		" (the list is replaced whole: repeat the callers the receiver already admits)"
}
