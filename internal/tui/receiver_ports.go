// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strconv"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/core/settings"
)

// maxPortChoices bounds how many free ports a form lists: an allotment may be
// a range of thousands, and a list of that length helps no one.
const maxPortChoices = 50

// portChoice is what a form knows of the ports a tenant's DICOM receivers may
// use: whether the setting could be read, how it is written, the allotted
// ports that no receiver of the tenant holds, and those that receivers hold and
// another may share (sharedPorts).
type portChoice struct {
	read     bool
	allotted string
	free     []int
	// more says the free ports were cut at maxPortChoices.
	more bool
	// ranges are the allotted ports, and receivers the tenant's, whose
	// ports among them may be shared.
	ranges    settings.Ports
	receivers []*v1.Receiver
}

// readPorts reads receiver.ports for the tenant and takes from it the ports
// the tenant's receivers hold. A caller who may not read the setting gets none
// read, and types a port; the server decides either way.
func readPorts(ctx context.Context, cl *client.Client, tenant string, receivers []*v1.Receiver) portChoice {
	res, err := client.Call(ctx, cl, "setting get", func(ctx context.Context) (*v1.GetSettingResponse, error) {
		return cl.Settings.GetSetting(ctx, &v1.GetSettingRequest{Name: settings.ReceiverPorts, Scope: tenantScope(tenant)})
	})
	if err != nil {
		return portChoice{}
	}
	allotted, err := settings.ParsePorts(res.GetSetting().GetValue())
	if err != nil {
		return portChoice{}
	}
	held := map[int]bool{}
	for _, r := range receivers {
		if p := r.GetDimse().GetPort(); p != 0 {
			held[int(p)] = true
		}
	}
	pc := portChoice{read: true, allotted: allotted.String(), ranges: allotted, receivers: receivers}
	for _, rg := range allotted {
		for p := rg.Lo; p <= rg.Hi; p++ {
			if held[p] {
				continue
			}
			if len(pc.free) == maxPortChoices {
				pc.more = true
				return pc
			}
			pc.free = append(pc.free, p)
		}
	}
	return pc
}

// noFreePortWords say that no port is free to give a DICOM receiver and where
// that is changed: the installation's admin allots ports with the setting
// receiver.ports.
func noFreePortWords(tenant string, pc portChoice) string {
	why := "the installation has allotted this tenant no port"
	if pc.allotted != "" {
		why = "every port allotted to this tenant (" + pc.allotted + ") is held by a receiver of another address or with TLS, which this form cannot share"
	}
	return why + ", so a DICOM receiver cannot be added yet: an admin of the installation allots more with the setting receiver.ports " +
		"(on the settings screen, or nopacs setting add receiver.ports PORT --tenant " + shellArg(tenant) + ")"
}

// portField is the picker of the port a DICOM receiver listens on: the free
// allotted ports, the first one picked, then those it may share with other
// receivers, a port typed that is none of them checked as a port. d is the
// receiver as it is when it is changed, whose own port is offered and picked;
// nil for one being added. Where the setting could not be read it is a text
// field. With no port for a receiver being added the field says so.
func portField(tenant string, pc portChoice, d *v1.DimseReceiver) formField {
	current := d.GetPort()
	if !pc.read {
		hint := "empty: the server picks one of the tenant's allotted ports"
		if current != 0 {
			return filled(lblPort, "one of the tenant's allotted ports", strconv.Itoa(int(current)))
		}
		return formField{label: lblPort, hint: hint}
	}
	var items []pickItem
	if current != 0 {
		items = append(items, pickItem{word: strconv.Itoa(int(current)), desc: "its port now"})
	}
	for _, p := range pc.free {
		if p != int(current) {
			items = append(items, pickItem{word: strconv.Itoa(p), desc: "allotted to the tenant and free"})
		}
	}
	items = append(items, sharedPorts(pc, d)...)
	if len(items) == 0 {
		return emptyChoice(lblPort, noFreePortWords(tenant, pc))
	}
	hint := "a free port allotted to the tenant, or one shared with receivers of other AE titles; type another allotted port to use it"
	if pc.more {
		hint = "the first free ports allotted to the tenant are listed; type another allotted port to use it"
	}
	f := pickerField(lblPort, hint, "port", items, strconv.Itoa(int(current)))
	if current == 0 {
		f.sel = 0
	}
	f.pick.typed = func(text string) error {
		_, err := parsePort(text)
		return err
	}
	return f
}
