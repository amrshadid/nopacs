// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// peerSet is a tenant with a DICOM receiver, a DICOM sender and a DICOM node,
// each holding an AE title, and a DICOMweb sender that holds none.
func peerSet() choiceSet {
	return choiceSet{
		dimseReceivers: []receiverChoice{{name: "scanner1", aet: "NOPACS"}},
		senderList: []*v1.Sender{
			{Name: "pacs1", Type: &v1.Sender_Dimse{Dimse: &v1.DimseSender{Host: "pacs1.example.org", Port: 104, CalledAeTitle: "PACS1"}}},
			{Name: "web1", Type: &v1.Sender_Stow{Stow: &v1.StowSender{Url: "https://pacs.example.org/dicom-web"}}},
		},
		nodeList: []*v1.Node{
			{Name: "pacs-lab", Type: &v1.Node_Dimse{Dimse: &v1.DimseNode{Host: "pacs2.example.org", Port: 11112, CalledAeTitle: "PACS2"}}},
			{Name: "pacs-twin", Type: &v1.Node_Dimse{Dimse: &v1.DimseNode{Host: "pacs3.example.org", Port: 11112, CalledAeTitle: "PACS1"}}},
		},
	}
}

// aeField is the field with a label of a form's fields.
func aeField(t *testing.T, fields []formField, label string) formField {
	t.Helper()
	f := formScreen{fields: fields}
	i := f.index(label)
	if i < 0 {
		t.Fatalf("no field %q", label)
	}
	return fields[i]
}

// TestPeerAETItemsOfferEachTitleOnceWithWhoHoldsIt guards the titles offered
// for a peer: those of the tenant's DICOM senders and nodes, a title two of
// them hold once with both named, and nothing for a DICOMweb sender.
func TestPeerAETItemsOfferEachTitleOnceWithWhoHoldsIt(t *testing.T) {
	items := peerAETItems(peerSet())
	if len(items) != 2 || items[0].word != "PACS1" || items[1].word != "PACS2" {
		t.Fatalf("the titles offered are %v, want PACS1 and PACS2 once each", items)
	}
	if want := "AE title of sender pacs1, node pacs-twin"; items[0].desc != want {
		t.Errorf("PACS1 is described %q, want %q", items[0].desc, want)
	}
}

// TestEveryAETitleFieldOfNodesAndSendersOffersKnownTitles guards the pickers of
// the AE title fields that had none: a node's own title and a sender's, in the
// add and the change forms, offer the titles of the tenant's other peers, and
// the title this server calls with offers the receivers'. Each still takes a
// title typed, which is checked before anything is sent.
func TestEveryAETitleFieldOfNodesAndSendersOffersKnownTitles(t *testing.T) {
	set := peerSet()
	sender := set.senderList[0]
	flow := &senderFlow{tenant: "lab1", set: set}
	for _, c := range []struct {
		name         string
		fields       []formField
		label        string
		wantInChoice string
	}{
		{"add a node, its title", nodeFields(set, nil, false), lblSCalled, "PACS2"},
		{"add a node, ours", nodeFields(set, nil, false), lblSCalling, "NOPACS"},
		{"change a sender, its title", senderEditFields(sender, set), lblSCalled, "PACS2"},
		{"change a sender, ours", senderEditFields(sender, set), lblSCalling, "NOPACS"},
		{"add a sender, its title", flow.addFields(senderDimse), lblSCalled, "PACS1"},
		{"add a sender, ours", flow.addFields(senderDimse), lblSCalling, "NOPACS"},
	} {
		t.Run(c.name, func(t *testing.T) {
			fld := aeField(t, c.fields, c.label)
			if fld.pick == nil || !slices.Contains(fld.choices, c.wantInChoice) {
				t.Fatalf("the field offers %v (a picker: %v), want %q among them", fld.choices, fld.pick != nil, c.wantInChoice)
			}
			if fld.pick.typed == nil || fld.pick.typed("not\\valid") == nil || fld.pick.typed("PACS9") != nil {
				t.Errorf("a title typed into the picker is not checked as an AE title")
			}
		})
	}
	bare := nodeFields(choiceSet{}, nil, false)
	if fld := aeField(t, bare, lblSCalled); fld.pick != nil || fld.kind != kindAE {
		t.Errorf("with no title to offer the field is plain text of kind AE: %+v", fld)
	}
}
