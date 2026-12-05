// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"unicode/utf8"

	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/tenantkey"
)

// A series' device (tenant.SeriesDevices) is the Manufacturer,
// Manufacturer's Model Name and Station Name its files named as received,
// kept so a pixel re-run can match a template by them after a profile
// removed them from the archived files. The values can name a site (a
// station is often a room or a hospital's own name) and the profile may
// have removed them for that reason, so they are sealed as a study's
// identity is (study_seal.go): AES-256-GCM under a key HKDF makes from the
// tenant's UID key, bound to the series' archived UID, one fixed length
// whatever the values. Nothing of them reaches a log, an event, a record,
// the catalog's own columns or an answer; a pixel re-run opens them only to
// pick a template.

// seriesDeviceVersion starts every sealed device, so a later change of its
// encoding or its cipher is a new version this one never opens as its own.
const seriesDeviceVersion = 1

// The salt and the info of the HKDF (RFC 5869) that makes the key a series'
// device is sealed with from the tenant's UID key: apart from a study
// identity's, so neither seal opens as the other.
const (
	seriesDeviceSalt = "nopacs series device seal salt"
	seriesDeviceInfo = "nopacs series device seal v1 aes-256-gcm"
)

// seriesDevicePlain is the fixed length of a sealed device's plaintext:
// three length-prefixed values of at most tenant.MaxPixelTemplateText bytes
// each, behind the encoding's length, and zeros to fill.
const seriesDevicePlain = 1024

// ErrSeriesDeviceSeal is a sealed series device that does not open: written
// by another key, for another series, or changed since it was written.
var ErrSeriesDeviceSeal = errors.New("a sealed series device does not open")

// seriesDeviceAEAD returns the AES-256-GCM cipher a series' device is
// sealed with (NIST SP 800-38D), its key made by HKDF-SHA256 from the
// tenant's UID key.
func seriesDeviceAEAD(uidKey []byte) (cipher.AEAD, error) {
	key, err := tenantkey.Derive(uidKey, seriesDeviceSalt, seriesDeviceInfo)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// seriesDeviceData is the data a seal authenticates beside the device: the
// version and the series' archived UID, so a row moved to another series
// does not open there.
func seriesDeviceData(seriesUID string) []byte {
	return append([]byte{seriesDeviceVersion}, seriesUID...)
}

// deviceFits reports whether v can be kept: text of at most
// tenant.MaxPixelTemplateText bytes with no control character, as a
// template's own value must be (a longer one no template could match).
func deviceFits(v string) bool {
	if len(v) > tenant.MaxPixelTemplateText || !utf8.ValidString(v) {
		return false
	}
	for _, r := range v {
		if r < 0x20 || r == 0x7F {
			return false
		}
	}
	return true
}

// receivedDevice returns the device h names, as received: Manufacturer,
// Manufacturer's Model Name and Station Name, decoded and without padding,
// and false when it names none or a value does not fit (deviceFits).
func receivedDevice(h *header.Header) (engine.Device, bool) {
	if h == nil {
		return engine.Device{}, false
	}
	var d engine.Device
	d.Manufacturer, _ = h.Lookup(tagManufacturer)
	d.Model, _ = h.Lookup(tagModelName)
	d.Station, _ = h.Lookup(tagStationName)
	if d == (engine.Device{}) || !deviceFits(d.Manufacturer) || !deviceFits(d.Model) || !deviceFits(d.Station) {
		return engine.Device{}, false
	}
	return d, true
}

// padDevice returns the plaintext of d's seal: its three values, each
// length-prefixed (an unsigned varint), as one length-prefixed field, then
// zeros to seriesDevicePlain bytes.
func padDevice(d engine.Device) []byte {
	var enc []byte
	for _, v := range []string{d.Manufacturer, d.Model, d.Station} {
		enc = binary.AppendUvarint(enc, uint64(len(v)))
		enc = append(enc, v...)
	}
	out := binary.AppendUvarint(make([]byte, 0, seriesDevicePlain), uint64(len(enc)))
	out = append(out, enc...)
	return append(out, make([]byte, seriesDevicePlain-len(out))...)
}

// unpadDevice reads what padDevice wrote, its filling zeros included.
func unpadDevice(plain []byte) (engine.Device, error) {
	if len(plain) != seriesDevicePlain {
		return engine.Device{}, ErrSeriesDeviceSeal
	}
	enc, rest, ok := readField(plain)
	if !ok {
		return engine.Device{}, ErrSeriesDeviceSeal
	}
	for _, c := range rest {
		if c != 0 {
			return engine.Device{}, ErrSeriesDeviceSeal
		}
	}
	b := []byte(enc)
	var d engine.Device
	for _, v := range []*string{&d.Manufacturer, &d.Model, &d.Station} {
		if *v, b, ok = readField(b); !ok {
			return engine.Device{}, ErrSeriesDeviceSeal
		}
	}
	if len(b) != 0 {
		return engine.Device{}, ErrSeriesDeviceSeal
	}
	return d, nil
}

// errSeriesDeviceLong is a device a value of which does not fit
// (deviceFits).
var errSeriesDeviceLong = errors.New("a series device's value is too long or not text")

// SealSeriesDevice seals d with the tenant's UID key as the device of the
// series of archived UID seriesUID (tenant.SeriesDevices): the version, a
// random nonce, and the padded device encrypted and authenticated with the
// series' UID as associated data, one length whatever the values. A device
// a value of which does not fit (more than tenant.MaxPixelTemplateText
// bytes, or not text) is refused.
func SealSeriesDevice(uidKey []byte, seriesUID string, d engine.Device) ([]byte, error) {
	if !deviceFits(d.Manufacturer) || !deviceFits(d.Model) || !deviceFits(d.Station) {
		return nil, errSeriesDeviceLong
	}
	aead, err := seriesDeviceAEAD(uidKey)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out := append([]byte{seriesDeviceVersion}, nonce...)
	return aead.Seal(out, nonce, padDevice(d), seriesDeviceData(seriesUID)), nil
}

// OpenSeriesDevice opens a series' sealed device (tenant.SeriesDevices)
// with the tenant's UID key, for a pixel re-run to match the series'
// images to a template by; ErrSeriesDeviceSeal for one that does not open.
// The device is read only to pick a template: never logged, recorded or
// answered.
func OpenSeriesDevice(uidKey []byte, seriesUID string, sealed []byte) (engine.Device, error) {
	aead, err := seriesDeviceAEAD(uidKey)
	if err != nil {
		return engine.Device{}, err
	}
	n := aead.NonceSize()
	if len(sealed) < 1+n || sealed[0] != seriesDeviceVersion {
		return engine.Device{}, ErrSeriesDeviceSeal
	}
	plain, err := aead.Open(nil, sealed[1:1+n], sealed[1+n:], seriesDeviceData(seriesUID))
	if err != nil {
		return engine.Device{}, ErrSeriesDeviceSeal
	}
	return unpadDevice(plain)
}

// keepSeriesDevice keeps d as the device of the series of archived UID
// seriesUID, once its files are committed, unless one is kept. It never
// fails the archive the files are already committed by: a device not kept
// is logged, by a fixed phrase, and a pixel re-run of the series reads the
// device its archived header names.
func (p *Pipeline) keepSeriesDevice(ctx context.Context, seriesUID string, d engine.Device) {
	sd, ok := p.store.(tenant.SeriesDevices)
	if !ok {
		return
	}
	if _, found, err := sd.SeriesDevice(ctx, seriesUID); err != nil || found {
		if err != nil {
			p.log.Warn("a series' device could not be read to keep it", "reason", safe(err))
		}
		return
	}
	keys, err := p.deidKeys(ctx)
	if err != nil {
		p.log.Warn("a series' device could not be sealed", "reason", safe(err))
		return
	}
	sealed, err := SealSeriesDevice(keys.UID, seriesUID, d)
	if err != nil {
		p.log.Warn("a series' device could not be sealed", "reason", safe(err))
		return
	}
	if _, err := sd.KeepSeriesDevice(ctx, seriesUID, sealed, p.now()); err != nil {
		p.log.Warn("a series' device could not be kept", "reason", safe(err))
	}
}
