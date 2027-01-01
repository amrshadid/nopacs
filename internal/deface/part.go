// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"github.com/amrshadid/go-dicom/dataset"
)

// bodyPart is what a Body Part Examined (0018,0015) says of whether a face
// may be in view. The label is typed by a person or comes with a protocol,
// and is often wrong or too narrow, so it only says how much is asked of the
// pixels; where they cannot be asked, it decides alone.
type bodyPart int

// The kinds, from the one that cannot show a face to the one that is a head
// unless proven otherwise.
const (
	// partFaceless cannot show a face: the label suffices.
	partFaceless bodyPart = iota
	// partElsewhere is another part of the trunk or of the arm, whose scan may
	// reach the head: a head is looked for, and where none can be looked for
	// the label stands.
	partElsewhere
	// partSpine is the spine without saying which part of it: as partNear, but
	// most are of the back, so that what looks like a head seen in part is
	// taken for the back (slabOfHead), and a scout is not taken for one of a
	// face (ScoutMayShowFace).
	partSpine
	// partNear is a part whose ordinary scan reaches the head: one image of it
	// may show a face, and where no head can be looked for one is assumed.
	partNear
	// partHead is the head, the neck, or a part this package does not know.
	partHead
)

// headParts are the Body Part Examined values (PS3.16 CID 4031 and the
// codes PS3.16 Annex L gives as strings) that name the head or a part of it,
// and the neck, whose field of view holds the jaw and the chin.
var headParts = map[string]bool{
	"HEAD": true, "BRAIN": true, "SKULL": true, "HEADNECK": true, "FACE": true,
	"ORBIT": true, "EYE": true, "EAR": true, "NOSE": true, "JAW": true, "TMJ": true,
	"IAC": true, "SELLA": true, "SINUS": true, "MAXILLA": true, "MANDIBLE": true,
	"NECK": true,
}

// bodyParts are the other Body Part Examined values of CID 4031 known here.
// A value in neither list (a local word, a language other than English) is
// partHead.
//
// The legs, the hand and the wrist are the only faceless ones. A leg is half
// a body away from the head, and a hand or a wrist is scanned in a field of
// view of its own size, even where it is held above the head. The elbow and
// the rest of the arm are not among them: raised, they lie against the face
// and their scan goes through it. Neither is the hip or the pelvis, the
// label a scan of the whole trunk may carry.
//
// The cervical spine, the spine without saying which, and the whole body are
// scanned with the head, or much of it, in view.
var bodyParts = map[string]bodyPart{
	"KNEE": partFaceless, "ANKLE": partFaceless, "FOOT": partFaceless, "LEG": partFaceless, "THIGH": partFaceless,
	"LOWER EXTREMITY": partFaceless, "HAND": partFaceless, "WRIST": partFaceless,

	"CSPINE": partNear, "SPINE": partSpine, "WHOLEBODY": partNear,

	"CHEST": partElsewhere, "ABDOMEN": partElsewhere, "PELVIS": partElsewhere, "ABDOMENPELVIS": partElsewhere,
	"CHESTABDOMEN": partElsewhere, "CHESTABDPELVIS": partElsewhere, "TSPINE": partElsewhere, "LSPINE": partElsewhere,
	"SSPINE": partElsewhere, "COCCYX": partElsewhere, "HEART": partElsewhere, "BREAST": partElsewhere,
	"LUNG": partElsewhere, "LIVER": partElsewhere, "KIDNEY": partElsewhere, "PROSTATE": partElsewhere,
	"UTERUS": partElsewhere, "HIP": partElsewhere, "SHOULDER": partElsewhere, "ELBOW": partElsewhere,
	"ARM": partElsewhere, "EXTREMITY": partElsewhere, "UPPER EXTREMITY": partElsewhere, "FOREARM": partElsewhere,
	"CLAVICLE": partElsewhere, "SCAPULA": partElsewhere, "STERNUM": partElsewhere, "BLADDER": partElsewhere,
	"PANCREAS": partElsewhere, "SPLEEN": partElsewhere, "STOMACH": partElsewhere, "COLON": partElsewhere,
}

// partOf is the kind of the body part ds names.
func partOf(ds *dataset.Dataset) bodyPart {
	if part, ok := bodyParts[textOf(ds, tagBodyPart)]; ok {
		return part
	}
	return partHead
}

// seriesPart is the kind of the body part a series names: the nearest to the
// face that any of its data sets does. One in which only some name a head, or
// nothing, and others another part, is partNear: not a head by its label, and
// looked at with the same care.
func seriesPart(series []*dataset.Dataset) bodyPart {
	part, all := partFaceless, true
	for _, ds := range series {
		p := partOf(ds)
		part, all = max(part, p), all && p == partHead
	}
	if part == partHead && !all {
		return partNear
	}
	return part
}
