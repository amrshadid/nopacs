// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"errors"
	"runtime"
)

// The settings of transcoding: the re-encoding of an instance for a peer
// that does not take the syntax it is stored in, on every send path, on a
// C-MOVE or C-GET and on a DICOMweb read.
const (
	// TranscodeMaxBytes is the largest instance that is decoded or
	// re-encoded for a peer (ParseTranscodeMaxBytes), measured as the larger
	// of its stored bytes and its pixels decoded (Rows x Columns x Samples
	// per Pixel x Bits Allocated x Number of Frames): the DICOM library
	// reads such an instance whole into memory, where an instance sent as
	// stored streams. A larger one fails alone, listed with why, and is
	// never sent as stored in its place. Installation-only: the memory is
	// the server's, which tenants share.
	TranscodeMaxBytes = "transcode.max-bytes"
	// TranscodeMaxConcurrent is the most instances the server holds decoded
	// at once, for every send, retrieve and read together
	// (ParseTranscodeMaxConcurrent); a transcode waits for a place and
	// never takes memory past it. Empty is the number of CPUs of the
	// server, at least 1. Installation-only, as transcode.max-bytes.
	TranscodeMaxConcurrent = "transcode.max-concurrent"
)

// The bounds and default of transcode.max-bytes and of
// transcode.max-concurrent.
const (
	// MinTranscodeMaxBytes is the smallest transcode.max-bytes: below it an
	// ordinary CT slice could not be sent decoded.
	MinTranscodeMaxBytes = 1 << 20
	// MaxTranscodeMaxBytes is the largest, as deid.pixel-limit's: past it
	// one instance would pass any memory a server has.
	MaxTranscodeMaxBytes = 64 << 30
	// DefaultTranscodeMaxBytes is the built-in value, 1 GiB.
	DefaultTranscodeMaxBytes = 1 << 30
	// MaxTranscodeMaxConcurrent bounds transcode.max-concurrent.
	MaxTranscodeMaxConcurrent = 1024
)

// ParseTranscodeMaxBytes reads transcode.max-bytes: a size (ParseSize) from
// MinTranscodeMaxBytes to MaxTranscodeMaxBytes.
func ParseTranscodeMaxBytes(v string) (int64, error) {
	n, err := ParseSize(v)
	if err != nil {
		return 0, err
	}
	if n < MinTranscodeMaxBytes || n > MaxTranscodeMaxBytes {
		return 0, errors.New("is a size from 1MiB to 64GiB")
	}
	return n, nil
}

// ParseTranscodeMaxConcurrent reads transcode.max-concurrent: empty for the
// number of CPUs (at least 1), or a whole number from 1 to
// MaxTranscodeMaxConcurrent.
func ParseTranscodeMaxConcurrent(v string) (int, error) {
	if v == "" {
		return max(runtime.NumCPU(), 1), nil
	}
	n, err := parseWhole(v, MaxTranscodeMaxConcurrent)
	if err != nil {
		return 0, errors.New(`is "" for the number of CPUs, or a whole number from 1 to 1024`)
	}
	return n, nil
}

// transcodeDefinitions are the settings of transcoding.
func transcodeDefinitions() []Definition {
	return []Definition{{
		// 1 GiB, as deid.pixel-limit: a 2,000-frame 512 by 512 CT of 16
		// bits decoded, while a few transcodes at once
		// (transcode.max-concurrent) stay within an ordinary server's
		// memory; an installation that serves larger instances raises it
		// without a new release.
		Name:     TranscodeMaxBytes,
		Default:  "1GiB",
		Validate: func(v string) error { _, err := ParseTranscodeMaxBytes(v); return err },
	}, {
		// One for each CPU: a decode keeps a core busy, and more at once
		// only holds more memory for no more speed.
		Name:     TranscodeMaxConcurrent,
		Default:  "",
		Validate: func(v string) error { _, err := ParseTranscodeMaxConcurrent(v); return err },
	}}
}
