// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/settings"
)

// readList follows a list's pages until it ends or choiceMost entries are
// read, and says whether it stopped short of the end.
func readList(ctx context.Context, page func(ctx context.Context, token string) (n int, next string, err error)) (cut bool, err error) {
	token, total := "", 0
	for {
		n, next, err := page(ctx, token)
		if err != nil {
			return false, err
		}
		total += n
		if next == "" {
			return false, nil
		}
		if total >= choiceMost {
			return true, nil
		}
		token = next
	}
}

// readMoreChoices reads the kinds of choiceWant that pickers offer beyond the
// lists of readChoices.
func readMoreChoices(ctx context.Context, cl *client.Client, tenant string, want choiceWant, set *choiceSet) error {
	if want.ports {
		set.ports = readPorts(ctx, cl, tenant, set.receiverList)
	}
	if want.tenantsFor != v1.Role_ROLE_UNSPECIFIED {
		items, cut, err := readTenantPicks(ctx, cl, want.acc, want.tenantsFor)
		if err != nil {
			return err
		}
		set.picks[pickTenant], set.cut[pickTenant] = items, cut
	}
	if want.allKeys {
		// Only an admin on the installation may list every key; any other
		// caller is offered none and types an id, and the server decides.
		var items []pickItem
		cut, err := readList(ctx, func(ctx context.Context, token string) (int, string, error) {
			res, err := client.Call(ctx, cl, "key list", func(ctx context.Context) (*v1.ListKeysResponse, error) {
				return cl.Access.ListKeys(ctx, &v1.ListKeysRequest{PageSize: pageSize, PageToken: token})
			})
			for _, k := range res.GetKeys() {
				if k.GetRevokeTime() == nil {
					items = append(items, keyPick(k, want.loc))
				}
			}
			return len(res.GetKeys()), res.GetNextPageToken(), err
		})
		if err == nil {
			set.picks[pickKey], set.cut[pickKey] = items, cut
		}
	}
	if want.settingDefs {
		scope := installationScope()
		if tenant != "" {
			scope = tenantScope(tenant)
		}
		res, err := client.Call(ctx, cl, "setting list", func(ctx context.Context) (*v1.ListSettingDefinitionsResponse, error) {
			return cl.Settings.ListSettingDefinitions(ctx, &v1.ListSettingDefinitionsRequest{Scope: scope})
		})
		if err != nil {
			return err
		}
		set.defs = res.GetDefinitions()
		for _, d := range set.defs {
			set.picks[pickSetting] = append(set.picks[pickSetting], pickItem{word: d.GetName(), desc: output.SettingForm(d) + "; " + d.GetMeaning()})
		}
	}
	if want.s3Endpoints {
		// Only an admin on the installation reads the setting; any other
		// caller types the endpoint, and the server decides either way.
		res, err := client.Call(ctx, cl, "setting get", func(ctx context.Context) (*v1.GetSettingResponse, error) {
			return cl.Settings.GetSetting(ctx, &v1.GetSettingRequest{Name: settings.StorageS3Endpoints, Scope: installationScope()})
		})
		if err == nil {
			if list, perr := settings.ParseS3Endpoints(res.GetSetting().GetValue()); perr == nil {
				for _, e := range list {
					desc := "listed by the installation"
					if e.PrivateAddress {
						desc += "; may be at a private address: the bucket is addressed in the path"
					}
					set.endpoints = append(set.endpoints, pickItem{word: e.URL, desc: desc})
				}
			}
		}
	}
	reads := []struct {
		on   bool
		kind pickKind
		read func(ctx context.Context, token string) ([]pickItem, int, string, error)
	}{
		{want.ruleSets, pickRuleSet, func(ctx context.Context, token string) ([]pickItem, int, string, error) {
			res, err := client.Call(ctx, cl, "rule set list", func(ctx context.Context) (*v1.ListRuleSetsResponse, error) {
				return cl.Routes.ListRuleSets(ctx, &v1.ListRuleSetsRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
			})
			var out []pickItem
			for _, rs := range res.GetRuleSets() {
				out = append(out, ruleSetPick(rs, true))
			}
			return out, len(res.GetRuleSets()), res.GetNextPageToken(), err
		}},
		{want.retentionRules, pickRetentionRule, func(ctx context.Context, token string) ([]pickItem, int, string, error) {
			res, err := client.Call(ctx, cl, "retention list", func(ctx context.Context) (*v1.ListRetentionRulesResponse, error) {
				return cl.Retention.ListRetentionRules(ctx, &v1.ListRetentionRulesRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
			})
			var out []pickItem
			for _, r := range res.GetRules() {
				out = append(out, pickItem{word: r.GetName(), desc: output.RetentionAction(r.GetAction()) + ", " + output.Count(r.GetStudiesDue(), r.GetCountsWithheld()) + " due"})
			}
			return out, len(res.GetRules()), res.GetNextPageToken(), err
		}},
		{want.holds, pickHold, func(ctx context.Context, token string) ([]pickItem, int, string, error) {
			res, err := client.Call(ctx, cl, "hold list", func(ctx context.Context) (*v1.ListHoldsResponse, error) {
				return cl.Retention.ListHolds(ctx, &v1.ListHoldsRequest{Tenant: tenant, States: []v1.HoldState{v1.HoldState_HOLD_STATE_ACTIVE}, PageSize: pageSize, PageToken: token})
			})
			var out []pickItem
			for _, h := range res.GetHolds() {
				out = append(out, pickItem{word: h.GetId(), desc: output.HoldTarget(h.GetTarget()) + ": " + h.GetReason()})
			}
			return out, len(res.GetHolds()), res.GetNextPageToken(), err
		}},
		{want.webhooks, pickWebhook, func(ctx context.Context, token string) ([]pickItem, int, string, error) {
			res, err := client.Call(ctx, cl, "webhook list", func(ctx context.Context) (*v1.ListWebhooksResponse, error) {
				return cl.Webhooks.ListWebhooks(ctx, &v1.ListWebhooksRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
			})
			var out []pickItem
			for _, w := range res.GetWebhooks() {
				set.webhookList = append(set.webhookList, w)
				out = append(out, pickItem{word: w.GetName(), desc: enumText(w.GetState().String(), "WEBHOOK_STATE_") + ", " + itoa(int64(len(w.GetEventTypes()))) + " event types"})
			}
			return out, len(res.GetWebhooks()), res.GetNextPageToken(), err
		}},
		{want.heldFiles != nil, pickHeldFile, func(ctx context.Context, token string) ([]pickItem, int, string, error) {
			h := want.heldFiles
			res, err := client.Call(ctx, cl, "quarantine list", func(ctx context.Context) (*v1.ListQuarantinedFilesResponse, error) {
				return cl.Quarantine.ListQuarantinedFiles(ctx, &v1.ListQuarantinedFilesRequest{
					Tenant: tenant, State: v1.QuarantineState_QUARANTINE_STATE_HELD, Cause: h.cause,
					DeviceManufacturer: h.manufacturer, DeviceModel: h.model, DeviceStation: h.station, PageSize: pageSize, PageToken: token,
				})
			})
			var out []pickItem
			for _, q := range res.GetFiles() {
				out = append(out, pickItem{word: q.GetId(), desc: output.QuarantineReason(q.GetReason()) + ", from " + q.GetReceiver() + ", " + listDate(q.GetQuarantineTime(), want.loc, "-")})
			}
			return out, len(res.GetFiles()), res.GetNextPageToken(), err
		}},
	}
	for _, r := range reads {
		if !r.on {
			continue
		}
		var items []pickItem
		cut, err := readList(ctx, func(ctx context.Context, token string) (int, string, error) {
			got, n, next, err := r.read(ctx, token)
			items = append(items, got...)
			return n, next, err
		})
		if err != nil {
			return err
		}
		set.picks[r.kind], set.cut[r.kind] = items, cut
	}
	return nil
}

// readTenantPicks reads the tenants on which the caller holds at least role,
// as access.go reads the caller's grants: every tenant for a caller who holds
// the role on the installation, else only those its grants name, without a
// call.
func readTenantPicks(ctx context.Context, cl *client.Client, acc *access, role v1.Role) ([]pickItem, bool, error) {
	if !acc.onInstallation(role) {
		var items []pickItem
		for name, r := range acc.tenants {
			if r >= role {
				items = append(items, pickItem{word: name, desc: "your role: " + output.Role(r)})
			}
		}
		slices.SortFunc(items, func(a, b pickItem) int { return strings.Compare(a.word, b.word) })
		return items, false, nil
	}
	var items []pickItem
	cut, err := readList(ctx, func(ctx context.Context, token string) (int, string, error) {
		res, err := client.Call(ctx, cl, "tenant list", func(ctx context.Context) (*v1.ListTenantsResponse, error) {
			return cl.Tenants.ListTenants(ctx, &v1.ListTenantsRequest{PageSize: pageSize, PageToken: token})
		})
		for _, t := range res.GetTenants() {
			items = append(items, pickItem{word: t.GetName(), desc: enumText(t.GetState().String(), "TENANT_STATE_") + ", " + enumText(t.GetDatabaseType().String(), "DATABASE_TYPE_")})
		}
		return len(res.GetTenants()), res.GetNextPageToken(), err
	})
	return items, cut, err
}

// profileVersionsOf is the read of a dependent picker of a profile's
// versions, the profile's name being the parent's value: newest first, each
// with its note.
func profileVersionsOf(tenant string) func(ctx context.Context, cl *client.Client, profile string) ([]pickItem, bool, error) {
	return func(ctx context.Context, cl *client.Client, profile string) ([]pickItem, bool, error) {
		var items []pickItem
		cut, err := readList(ctx, func(ctx context.Context, token string) (int, string, error) {
			res, err := client.Call(ctx, cl, "profile versions", func(ctx context.Context) (*v1.ListProfileVersionsResponse, error) {
				return cl.Profiles.ListProfileVersions(ctx, &v1.ListProfileVersionsRequest{Tenant: tenant, Name: profile, PageSize: pageSize, PageToken: token})
			})
			for _, v := range res.GetVersions() {
				items = append(items, pickItem{word: strconv.Itoa(int(v.GetVersion())), desc: v.GetNote()})
			}
			return len(res.GetVersions()), res.GetNextPageToken(), err
		})
		slices.SortStableFunc(items, func(a, b pickItem) int {
			x, _ := strconv.Atoi(a.word)
			y, _ := strconv.Atoi(b.word)
			return y - x
		})
		return items, cut, err
	}
}

// ruleSetsOf is the read of a dependent picker of a receiver's rule set
// versions, the receiver's name being the parent's value.
func ruleSetsOf(tenant string) func(ctx context.Context, cl *client.Client, receiver string) ([]pickItem, bool, error) {
	return func(ctx context.Context, cl *client.Client, receiver string) ([]pickItem, bool, error) {
		var items []pickItem
		cut, err := readList(ctx, func(ctx context.Context, token string) (int, string, error) {
			res, err := client.Call(ctx, cl, "rule set list", func(ctx context.Context) (*v1.ListRuleSetsResponse, error) {
				return cl.Routes.ListRuleSets(ctx, &v1.ListRuleSetsRequest{Tenant: tenant, Receiver: receiver, PageSize: pageSize, PageToken: token})
			})
			for _, rs := range res.GetRuleSets() {
				items = append(items, ruleSetPick(rs, false))
			}
			return len(res.GetRuleSets()), res.GetNextPageToken(), err
		})
		return items, cut, err
	}
}

// ruleSetPick is a rule set as a picker offers it: by version, with the
// receiver's name before it when the list holds every receiver's.
func ruleSetPick(rs *v1.RuleSet, withReceiver bool) pickItem {
	word := strconv.Itoa(int(rs.GetVersion()))
	if withReceiver {
		word = rs.GetReceiver() + "@" + word
	}
	desc := itoa(int64(len(rs.GetArchiveRules()))) + " archive rules"
	if rs.GetActive() {
		desc = "active, " + desc
	}
	if rs.GetComment() != "" {
		desc += ": " + rs.GetComment()
	}
	return pickItem{word: word, desc: desc}
}

// maxKeyPrefix is the longest id prefix the server reads keys by.
const maxKeyPrefix = 12

// keyIDPrefixOK says whether text can be sent as a key id prefix: at most
// maxKeyPrefix of letters, digits, underscore and hyphen. Anything else (a
// holder's name with a space) matches no id, and the server would refuse it.
func keyIDPrefixOK(text string) bool {
	if text == "" || len(text) > maxKeyPrefix {
		return false
	}
	for _, r := range text {
		if r != '_' && r != '-' && (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
			return false
		}
	}
	return true
}

// keyNarrow makes the narrowing of a key picker whose list was cut: it asks
// the server for the keys whose id starts with what was typed (the server
// reads only those), and adds the keys of the cut list whose holder holds the
// text, since the server's prefix reads ids only. A text that cannot be an id
// prefix is answered from the list alone, without a call.
func keyNarrow(all []pickItem, loc *time.Location) func(ctx context.Context, cl *client.Client, prefix string) ([]pickItem, bool, error) {
	return func(ctx context.Context, cl *client.Client, prefix string) ([]pickItem, bool, error) {
		var out []pickItem
		seen := map[string]bool{}
		cut := false
		if keyIDPrefixOK(prefix) {
			var err error
			cut, err = readList(ctx, func(ctx context.Context, token string) (int, string, error) {
				res, err := client.Call(ctx, cl, "key list", func(ctx context.Context) (*v1.ListKeysResponse, error) {
					return cl.Access.ListKeys(ctx, &v1.ListKeysRequest{PageSize: pageSize, PageToken: token, IdPrefix: prefix})
				})
				for _, k := range res.GetKeys() {
					if k.GetRevokeTime() == nil && !seen[k.GetId()] {
						seen[k.GetId()] = true
						out = append(out, keyPick(k, loc))
					}
				}
				return len(res.GetKeys()), res.GetNextPageToken(), err
			})
			if err != nil {
				return nil, false, err
			}
		}
		low := strings.ToLower(prefix)
		for _, it := range all {
			if !seen[it.word] && strings.Contains(strings.ToLower(it.desc), low) {
				seen[it.word] = true
				out = append(out, it)
			}
		}
		return out, cut, nil
	}
}

// keyPick is a key as a picker offers it: its id, its holder and when it
// expires, and whether it is masked or suspended, which tell two keys of one
// holder apart.
func keyPick(k *v1.Key, loc *time.Location) pickItem {
	desc := k.GetHolder()
	if k.GetExpireTime() != nil {
		desc += ", expires " + listDate(k.GetExpireTime(), loc, "-")
	}
	if k.GetMasked() {
		desc += ", masked"
	}
	if k.GetSuspended() {
		desc += ", suspended"
	}
	return pickItem{word: k.GetId(), desc: desc}
}

// storagePick is a storage as a picker offers it: its kind, its tier and
// whether it is a replica.
func storagePick(st *v1.Storage) pickItem {
	desc := "directory " + st.GetDirectory().GetRoot() + "/" + st.GetDirectory().GetPath()
	if s3 := st.GetS3(); s3 != nil {
		desc = "S3 bucket " + s3.GetBucket()
	}
	desc += ", " + output.StorageTier(st.GetTier())
	if r := st.GetReplicaOf(); r != "" {
		desc += ", replica of " + r
	}
	return pickItem{word: st.GetName(), desc: desc}
}

// receiverPick is a receiver as a picker offers it: its type and, for a
// DIMSE receiver, its AE title and port.
func receiverPick(r *v1.Receiver) pickItem {
	desc := "receiver"
	switch {
	case r.GetDimse() != nil:
		desc = "DIMSE, AE " + r.GetDimse().GetAeTitle() + " port " + itoa(int64(r.GetDimse().GetPort()))
	case r.GetStow() != nil:
		desc = "DICOMweb"
	case r.GetImporter() != nil:
		desc = "import from " + r.GetImporter().GetRoot()
	case r.GetJob() != nil:
		desc = "job"
	}
	if !r.GetEnabled() {
		desc += ", disabled"
	}
	return pickItem{word: r.GetName(), desc: desc}
}

// senderPick is a sender as a picker offers it: DIMSE with its peer's AE
// title, host and port, or DICOMweb, and a word when it also takes instances
// archived as received, which a person sending to it should know.
func senderPick(s *v1.Sender) pickItem {
	desc := "DICOMweb"
	if d := s.GetDimse(); d != nil {
		desc = "DIMSE to " + d.GetCalledAeTitle() + " at " + d.GetHost() + ":" + itoa(int64(d.GetPort()))
	}
	if s.GetAllowIdentified() {
		desc += ", allows identified"
	}
	return pickItem{word: s.GetName(), desc: desc}
}

// nodePick is a node as a picker offers it: DIMSE with its AE title, host and
// port, or DICOMweb.
func nodePick(n *v1.Node) pickItem {
	if d := n.GetDimse(); d != nil {
		return pickItem{word: n.GetName(), desc: "DIMSE, " + d.GetCalledAeTitle() + " at " + d.GetHost() + ":" + itoa(int64(d.GetPort()))}
	}
	return pickItem{word: n.GetName(), desc: "DICOMweb"}
}

// enumText is an enum's name as a lowercase word: TENANT_STATE_READY is
// "ready".
func enumText(name, prefix string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimPrefix(name, prefix)), "_", " ")
}

// peerAETItems are the called AE titles of the tenant's DIMSE senders and
// nodes, each once with the ones that use it, as a picker offers them for the
// AE title of a peer: a peer a tenant sends to or asks often answers to a title
// another sender or node of the tenant already holds.
func peerAETItems(set choiceSet) []pickItem {
	var items []pickItem
	add := func(aet, who string) {
		if aet == "" {
			return
		}
		if i := slices.IndexFunc(items, func(it pickItem) bool { return it.word == aet }); i >= 0 {
			items[i].desc += ", " + who
			return
		}
		items = append(items, pickItem{word: aet, desc: "AE title of " + who})
	}
	for _, s := range set.senderList {
		add(s.GetDimse().GetCalledAeTitle(), "sender "+s.GetName())
	}
	for _, n := range set.nodeList {
		add(n.GetDimse().GetCalledAeTitle(), "node "+n.GetName())
	}
	return items
}
