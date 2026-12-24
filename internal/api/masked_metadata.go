// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/fault"
)

// A header answered as DICOM JSON gives a short binary value inline
// (PS3.18 F.2.7, InlineBinary), and two such values are pictures of their
// own: Overlay Data (60xx,3000), a plane drawn over the image that can hold
// text (PS3.3 C.9.2), and the Pixel Data of the Icon Image Sequence
// (0088,0200), a small copy of the image (PS3.3 C.7.6.1.1.6). A masked key
// is given an instance's pixels only when they are known clean, and never an
// overlay as stored, so its headers leave both out: the element is not in
// the answer, as a value the key may not read is not, rather than written
// empty, which would say the instance holds none, or as a BulkDataURI,
// which would send the key to a route that refuses it. Leaving them out
// needs no read of the file and holds for every instance, judged or not.

// tagIconImageSequence is Icon Image Sequence (0088,0200).
var tagIconImageSequence = tag.New(0x0088, 0x0200)

// pictureMember reports whether key, a member of a DICOM JSON data set (a
// tag in eight hexadecimal digits), names a value a masked key's header
// leaves out: Overlay Data of an overlay group or the Icon Image Sequence.
func pictureMember(key string) bool {
	if len(key) != 8 {
		return false
	}
	v, err := strconv.ParseUint(key, 16, 32)
	if err != nil {
		return false
	}
	t := tag.Tag(v)
	return t == tagIconImageSequence || isOverlayData(t)
}

// answerable reports whether the member key of an instance's data set may be
// in the request's answer: every member for a key that is not masked, all
// but the pictures (pictureMember) for one that is.
func (x *webRequest) answerable(key string) bool {
	return !x.d.Masked() || !pictureMember(key)
}

// errPictureMembers is a data set whose members cannot be read to leave its
// pictures out: it is not answered to a masked key.
var errPictureMembers = errors.New("api: an instance's DICOM JSON cannot be read to leave out its overlays and icon")

// withoutPictures returns the DICOM JSON data set js, an object, without
// the members a masked key's header leaves out (pictureMember), at its top
// and in the items of its sequences, as encoding/json writes an object:
// members in the order of their names, which is the order every data set
// here is written in. A data set that holds none is returned as it is; one
// that cannot be read, or nests deeper than maxPictureDepth, is an error,
// never answered whole.
func withoutPictures(js []byte) ([]byte, error) {
	if !bytes.Contains(js, []byte(`"6`)) && !bytes.Contains(js, []byte(`"00880200"`)) {
		return js, nil
	}
	out, changed, err := stripPictures(js, 0)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, errors.Join(errPictureMembers, err), "the instance's header cannot be answered to a masked key")
	}
	if !changed {
		return js, nil
	}
	return out, nil
}

// errPictureDepth is a data set nested past maxPictureDepth.
var errPictureDepth = errors.New("api: a data set nests too deep")

// stripPictures returns the data set js, depth levels down, without its
// pictures, and whether anything was left out.
func stripPictures(js []byte, depth int) ([]byte, bool, error) {
	if depth > maxPictureDepth {
		return nil, false, errPictureDepth
	}
	var set map[string]json.RawMessage
	if err := json.Unmarshal(js, &set); err != nil {
		return nil, false, err
	}
	changed := false
	for key, raw := range set {
		if pictureMember(key) {
			delete(set, key)
			changed = true
			continue
		}
		el, ok, err := strippedSequence(raw, depth)
		if err != nil {
			return nil, false, err
		}
		if ok {
			set[key], changed = el, true
		}
	}
	if !changed {
		return js, false, nil
	}
	out, err := json.Marshal(set)
	return out, true, err
}

// strippedSequence returns the element raw with the pictures left out of
// its items, and true, when it is a sequence that held one; false for any
// other element.
func strippedSequence(raw json.RawMessage, depth int) (json.RawMessage, bool, error) {
	var el struct {
		VR    string            `json:"vr"`
		Value []json.RawMessage `json:"Value"`
	}
	if !bytes.Contains(raw, []byte(`"SQ"`)) || json.Unmarshal(raw, &el) != nil || el.VR != "SQ" {
		return nil, false, nil
	}
	changed := false
	for i, item := range el.Value {
		out, c, err := stripPictures(item, depth+1)
		if err != nil {
			return nil, false, err
		}
		if c {
			el.Value[i], changed = out, true
		}
	}
	if !changed {
		return nil, false, nil
	}
	out, err := json.Marshal(map[string]any{"vr": el.VR, "Value": el.Value})
	return out, true, err
}
