// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
)

// A setting of the form lines (one item per line, such as the destinations
// senders may reach) or list (items separated by commas) holds many items,
// and "setting set" replaces all of them: a person who meant to allow one
// more host drops the others. "setting add" and "setting remove" change one
// item and keep the rest.

// settingItems splits the value of a list or lines setting into its items.
func settingItems(form v1.SettingForm, value string) []string {
	sep := ","
	if form == v1.SettingForm_SETTING_FORM_LINES {
		sep = "\n"
	}
	var items []string
	for _, it := range strings.Split(value, sep) {
		if it = strings.TrimSpace(it); it != "" {
			items = append(items, it)
		}
	}
	return items
}

// settingJoin writes items as the value of a list or lines setting.
func settingJoin(form v1.SettingForm, items []string) string {
	if form == v1.SettingForm_SETTING_FORM_LINES {
		return strings.Join(items, "\n")
	}
	return strings.Join(items, ",")
}

// isItemSetting reports whether a setting holds many items.
func isItemSetting(def *v1.SettingDefinition) bool {
	f := def.GetForm()
	return f == v1.SettingForm_SETTING_FORM_LINES || f == v1.SettingForm_SETTING_FORM_LIST
}

// currentItems reads the items a setting holds where the command acts, and
// its definition, refusing a setting that does not hold items.
func (a *app) currentItems(ctx context.Context, c *client.Client, cmd *cobra.Command, scope *v1.Scope, name string) (*v1.SettingDefinition, []string, error) {
	def := settingDefinition(ctx, c, cmd, scope, name)
	if def == nil {
		return nil, nil, fault.New(fault.NotFound, fmt.Sprintf("no setting named %q is described by the server", output.Clean(name)))
	}
	if !isItemSetting(def) {
		return nil, nil, fault.New(fault.Invalid, fmt.Sprintf("%s holds one value, not a list of items: change it with setting set", output.Clean(name)))
	}
	got, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetSettingResponse, error) {
		return c.Settings.GetSetting(ctx, &v1.GetSettingRequest{Name: name, Scope: scope})
	})
	if err != nil {
		return nil, nil, err
	}
	return def, settingItems(def.GetForm(), got.GetSetting().GetValue()), nil
}

// newSettingItem builds "setting add" or "setting remove": add says whether
// the item is put in the list or taken out.
func (a *app) newSettingItem(add bool) *cobra.Command {
	var tenant string
	verb, short, long, example := "remove", "Take one item out of a list setting", `Take one item out of a setting that holds a list (the destinations senders
may reach, one per line; the import roots) and keep the others, where "setting
set" replaces them all. An item the setting does not hold changes nothing.`,
		`  nopacs setting remove sender.destinations "pacs.lab.example ports=104"`
	if add {
		verb, short, long, example = "add", "Put one item in a list setting", `Put one item in a setting that holds a list (the destinations senders may
reach, one per line; the import roots) and keep the others, where "setting set"
replaces them all. With --tenant it is that tenant's override, which then holds
what applied to the tenant and the item. An item already there changes nothing.`,
			`  nopacs setting add sender.destinations "pacs.lab.example ports=104"`
	}
	cmd := &cobra.Command{
		Use:     verb + " <name> <item> [--tenant NAME]",
		Short:   short,
		Long:    long,
		Example: example,
		Args:    exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			tenant, err := a.defaultTenant(cmd, tenant)
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			scope := optionalScope(tenant)
			def, items, err := a.currentItems(ctx, c, cmd, scope, args[0])
			if err != nil {
				return err
			}
			item := strings.TrimSpace(args[1])
			has := slices.Contains(items, item)
			if has == add {
				if add {
					a.line(output.Clean(args[0]) + " already lists " + output.Clean(item) + "; nothing changed")
				} else {
					a.line(output.Clean(args[0]) + " does not list " + output.Clean(item) + "; nothing changed")
				}
				return nil
			}
			if add {
				items = append(items, item)
			} else {
				items = slices.DeleteFunc(items, func(s string) bool { return s == item })
			}
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.SetSettingResponse, error) {
				return c.Settings.SetSetting(ctx, &v1.SetSettingRequest{Setting: &v1.Setting{Name: args[0], Value: settingJoin(def.GetForm(), items), Scope: scope}})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error { return a.settingDetails(w, res.GetSetting(), def) })
		}),
	}
	cmd.Flags().StringVar(&tenant, "tenant", "", "change this tenant's override (default: the installation's value)")
	addInstallationFlag(cmd)
	return cmd
}

// droppedNote says, on standard error, which items of a list setting a "set"
// replaced and no longer holds, and how to change one item alone.
func (a *app) droppedNote(name string, form v1.SettingForm, before []string, after string) {
	now := settingItems(form, after)
	var dropped []string
	for _, it := range before {
		if !slices.Contains(now, it) && !destinationStillCovered(name, it, now) {
			dropped = append(dropped, it)
		}
	}
	if len(dropped) > 0 {
		a.line("setting set replaced the whole list of " + output.Clean(name) + "; no longer listed: " + output.Clean(strings.Join(dropped, ", ")) +
			" (setting add and setting remove change one item and keep the rest)")
	}
}

// destinationStillCovered says whether a line of a destinations setting that
// is no longer written the same way is still covered by a line that is: the
// same host or range with every port it allowed and every flag it carried
// (a line with no ports covers all of them). A line widened, as
// "host ports=1,2" to "host ports=1,2,3", drops nothing; one narrowed does.
// Any other setting, or a line that does not parse, is not covered.
func destinationStillCovered(name, old string, now []string) bool {
	if name != "sender.destinations" && name != "webhook.destinations" {
		return false
	}
	was, err := settings.ParseDestinations(old)
	if err != nil || len(was) != 1 {
		return false
	}
	for _, line := range now {
		now, err := settings.ParseDestinations(line)
		if err != nil || len(now) != 1 {
			continue
		}
		if destinationCovers(now[0], was[0]) {
			return true
		}
	}
	return false
}

// destinationCovers says whether the line n allows everything the line o
// does: the same host or range, o's flags among n's, o's ports among n's.
func destinationCovers(n, o settings.Destination) bool {
	if n.Host != o.Host || n.Range != o.Range || (o.PrivateAddress && !n.PrivateAddress) || (o.LinkLocal && !n.LinkLocal) {
		return false
	}
	if len(n.Ports) == 0 {
		return true
	}
	if len(o.Ports) == 0 {
		return false
	}
	for _, r := range o.Ports {
		for port := r.Lo; port <= r.Hi; port++ {
			if !n.Ports.Contains(port) {
				return false
			}
		}
	}
	return true
}
