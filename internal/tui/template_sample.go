// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/header"
)

// This file reads what a sample says about the device that made it: the
// three elements a pixel template is keyed by, the image's size and its SOP
// class. Only those are read from the sample, in memory, and never kept past
// the flow; the pixels are never read at all.

// The elements a template is keyed by, and the size the engine matches it on.
const (
	tagDeviceManufacturer naming.Tag = 0x00080070
	tagDeviceModel        naming.Tag = 0x00081090
	tagDeviceStation      naming.Tag = 0x00081010
	jsonRows                         = "00280010"
	jsonColumns                      = "00280011"
)

// The places a sample may come from, as the guided add words them.
const (
	startFile     = "a file on this machine"
	startHeld     = "a held file"
	startArchived = "an archived instance"
	startList     = "a file of templates"
	startScratch  = "nothing: type the device"
)

// foldDevice is a device value as the server compares one: padding removed
// and case folded.
func foldDevice(s string) string {
	return strings.ToLower(strings.Trim(strings.TrimRight(s, " \x00"), " "))
}

// deviceSample is what a sample says of its device and size, and how the
// screens name the sample. note says what could not be read, for a sample
// whose record keeps no device or whose size needs a profile to read.
type deviceSample struct {
	what                            string
	manufacturer, model, station    string
	sopClass                        string
	rows, columns                   int32
	note                            string
	source, value                   string
	record                          *v1.QuarantinedFile
	holdsDevice, knowsSize, fromHdr bool
}

// deviceFromHeader reads the device, class and size out of a header read in
// memory.
func deviceFromHeader(h *header.Header) deviceSample {
	d := deviceSample{fromHdr: true}
	d.manufacturer, _ = h.Lookup(tagDeviceManufacturer)
	d.model, _ = h.Lookup(tagDeviceModel)
	d.station, _ = h.Lookup(tagDeviceStation)
	d.sopClass, _ = h.UID(header.SOPClassUID)
	d.holdsDevice = d.manufacturer != "" || d.model != ""
	if raw, err := h.DICOMJSON(); err == nil {
		var m map[string]struct {
			Value []json.Number `json:"Value"`
		}
		if json.Unmarshal(raw, &m) == nil {
			d.rows, d.columns = jsonSide(m[jsonRows].Value), jsonSide(m[jsonColumns].Value)
		}
	}
	d.knowsSize = d.rows > 0 && d.columns > 0
	if !d.holdsDevice {
		d.note = "the file names no manufacturer or model"
	}
	return d
}

// jsonSide is the first value of a size element, or 0 when it is missing or
// outside 1 to 65535.
func jsonSide(v []json.Number) int32 {
	if len(v) == 0 {
		return 0
	}
	n, err := v[0].Int64()
	if err != nil || n < 1 || n > maxTemplateSide {
		return 0
	}
	return int32(n) //nolint:gosec // G115: bounded above.
}

// readLocalDevice reads a file on this machine as a sample: its header only,
// within the header's own bound; the file's pixels are never read.
func readLocalDevice(path string) (deviceSample, error) {
	f, err := output.OpenRegular(path)
	if err != nil {
		return deviceSample{}, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return deviceSample{}, fault.Wrap(fault.Invalid, err, "cannot read "+clean(path))
	}
	h, err := header.Read(f, info.Size())
	if err != nil {
		return deviceSample{}, fault.New(fault.Invalid, clean(path)+" is not a DICOM file this program can read")
	}
	d := deviceFromHeader(h)
	d.what, d.source, d.value = "file "+path, startFile, path
	return d, nil
}

// readArchivedDevice reads an archived instance into memory, as a trial does,
// and its header as a local file's.
func readArchivedDevice(ctx context.Context, cl *client.Client, tenant, path string) (deviceSample, error) {
	file, err := readArchived(ctx, cl, tenant, path)
	if err != nil {
		return deviceSample{}, err
	}
	h, err := header.Read(bytes.NewReader(file.GetContent()), int64(len(file.GetContent())))
	if err != nil {
		return deviceSample{}, fault.New(fault.Invalid, "the instance "+clean(path)+" is not a DICOM file this program can read")
	}
	d := deviceFromHeader(h)
	d.what, d.source, d.value = "instance "+path, startArchived, path
	if !d.holdsDevice {
		d.note = "the archived instance names no device: de-identification may have removed it"
	}
	return d, nil
}

// readHeldDevice reads a held file's record: its device as the server kept
// it when the file was held, and its class. The image's size is not on the
// record; a profile that fills by template reads it from the file when one is
// given, and the person types it when not. A record that keeps no device
// (a file held for a value of the patient found in it, or a masked key) says
// so, and is never guessed.
func readHeldDevice(ctx context.Context, cl *client.Client, tenant, id string, trial *profile.Ref) (deviceSample, error) {
	res, err := client.Call(ctx, cl, "quarantine show", func(ctx context.Context) (*v1.GetQuarantinedFileResponse, error) {
		return cl.Quarantine.GetQuarantinedFile(ctx, &v1.GetQuarantinedFileRequest{Tenant: tenant, Id: id})
	})
	if err != nil {
		return deviceSample{}, err
	}
	f := res.GetFile()
	d := deviceSample{what: "held file " + id, source: startHeld, value: id, record: f, manufacturer: f.GetDeviceManufacturer(),
		model: f.GetDeviceModel(), station: f.GetDeviceStation(), sopClass: f.GetSopClassUid()}
	d.holdsDevice = d.manufacturer != "" || d.model != ""
	if !d.holdsDevice {
		d.note = "the record of this file keeps no device (a file held for a value of the patient found in it keeps none): type the device"
	}
	if trial != nil {
		if rows, cols, err := readHeldSize(ctx, cl, tenant, id, *trial); err == nil {
			d.rows, d.columns, d.knowsSize = rows, cols, rows > 0 && cols > 0
		}
	}
	if !d.knowsSize {
		d.note = strings.TrimSpace(d.note + " The image's size is not on the record: type it, or pick a profile that fills by template to read it.")
	}
	return d, nil
}

// readHeldSize reads the size of a held file's image the way a trial answers
// it: Rows and Columns are the device's and the image's, never a patient's,
// so they come without values being asked for.
func readHeldSize(ctx context.Context, cl *client.Client, tenant, id string, ref profile.Ref) (rows, columns int32, err error) {
	res, err := client.Call(ctx, cl, "profile try", func(ctx context.Context) (*v1.TryProfileResponse, error) {
		return cl.Profiles.TryProfile(ctx, &v1.TryProfileRequest{Tenant: tenant, Profile: trialProfileOf(ref), QuarantineRecords: []string{id}})
	})
	if err != nil || len(res.GetResults()) == 0 {
		return 0, 0, err
	}
	p := res.GetResults()[0].GetPixels()
	return p.GetRows(), p.GetColumns(), nil
}
