// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/dicomweb"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/transcode"
)

// How an instance is answered to a retrieve of instances (PS3.18 10.4.1.1.1,
// 8.7.3.5): as it is stored when the request accepts its transfer syntax,
// converted without loss into the first syntax the request names that a
// coder reaches, or left out.
type answerKind int

const (
	// answerStored sends the stored bytes, streamed and checked.
	answerStored answerKind = iota
	// answerConverted decodes and re-encodes the instance whole.
	answerConverted
	// answerLeft leaves the instance out: no syntax the request names can
	// be made of it without loss.
	answerLeft
	// answerTooLarge leaves the instance out because it passes
	// transcode.max-bytes.
	answerTooLarge
)

const (
	// messageTooLargeToTranscode answers a retrieve whose every instance is
	// past transcode.max-bytes: the content is too large to convert (413).
	messageTooLargeToTranscode = "the instances are stored in a transfer syntax the request does not accept, and each is larger than the server converts (transcode.max-bytes)"
	// messageLossyNotWritten answers a retrieve that names only syntaxes
	// which lose detail, or which no coder writes: an instance is never
	// re-encoded lossily on a retrieve of instances.
	messageLossyNotWritten = "the instances are stored in a transfer syntax the request does not accept, and none of the syntaxes it names can be made of them without loss"
)

// answerOf decides how the instance held, stored in ts, is answered to want:
// kept as it is stored, converted into the returned syntax, or left out
// (too large when its stored bytes or its pixels decoded pass maxBytes).
// What the catalog's line records of the pixels is used, so nothing is read
// to decide.
func answerOf(want dicomweb.InstanceWant, ts string, length, decoded, maxBytes int64) (answerKind, string) {
	if want.Accepts(ts) {
		return answerStored, ts
	}
	reachable := ""
	for _, s := range want.Syntaxes {
		if transcode.CanCode(ts, transcode.Info{}, s) {
			reachable = s
			break
		}
	}
	switch {
	case reachable == "":
		return answerLeft, ""
	case max(length, decoded) > maxBytes:
		return answerTooLarge, ""
	}
	return answerConverted, reachable
}

// answerFor is answerOf for the instance row of a request, with the line
// the catalog keeps of it.
func (x *webRequest) answerFor(ctx context.Context, sl *seriesLines, row instanceRow, want dicomweb.InstanceWant) (answerKind, string, string, error) {
	ts, err := syntaxOf(ctx, sl, row.held)
	if err != nil {
		return 0, "", "", err
	}
	if want.Accepts(ts) {
		return answerStored, ts, ts, nil
	}
	line, err := sl.line(ctx, row.held.SOPInstanceUID)
	if err != nil {
		return 0, "", "", err
	}
	maxBytes, _ := x.c.reads.DecodeBounds()
	kind, target := answerOf(want, ts, row.held.Length, line.DecodedBytes(), maxBytes)
	return kind, target, ts, nil
}

// decodeWait bounds the wait of a DICOMweb read for a place among the
// server's transcodes, as a C-GET's instance and a sender wait: a client is
// sent nothing while it waits, and is told to come back rather than held.
const decodeWait = 30 * time.Second

// errNoDecodePlace is a read that found no place among the server's
// transcodes within decodeWait: before the answer begins it is answered
// 503 with Retry-After (RFC 9110 15.6.4, 10.2.3); once it has begun, the
// instance is left out.
var errNoDecodePlace = &dicomweb.Error{Status: http.StatusServiceUnavailable, RetryAfter: decodeWait,
	Message: "too many instances are being converted; try again later"}

// takeDecode waits up to decodeWait for a place among the server's
// transcodes and returns the function that gives it back; errNoDecodePlace
// when none came free, ctx's error when the request ended first.
func (x *webRequest) takeDecode(ctx context.Context) (func(), error) {
	wait := decodeWait
	if x.c.seams.decodeWait > 0 {
		wait = x.c.seams.decodeWait
	}
	wctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	give, err := x.c.reads.TakeDecode(wctx)
	switch {
	case err == nil:
		return give, nil
	case ctx.Err() != nil:
		return nil, context.Cause(ctx)
	}
	return nil, errNoDecodePlace
}

// leftOut reports whether err, met converting one instance of a retrieve
// of several, leaves only that instance out (PS3.18 10.4.3.1): what its
// header says (a lossy flag, its pixels decoded past transcode.max-bytes)
// refuses its conversion, or no place among the transcodes came free.
func leftOut(err error) bool {
	var perr *dicomweb.Error
	if !errors.As(err, &perr) {
		return false
	}
	switch perr.Status {
	case http.StatusNotAcceptable, http.StatusRequestEntityTooLarge, http.StatusServiceUnavailable:
		return true
	}
	return false
}

// convertedInstance reads the instance held whole, waits for a place among
// the server's transcodes (takeDecode), and returns its Part 10 file
// converted without loss into target and the function that gives the place
// back. The bytes are checked against the instance's SHA-256 as they are
// read. An instance whose pixels decoded pass transcode.max-bytes, or that
// cannot be converted, is the refusal the protocol names (413, 406); the
// lossy compression flag in the header is looked at here, since the line
// may not carry it.
func (x *webRequest) convertedInstance(ctx context.Context, sl *seriesLines, row instanceRow, ts, target string) ([]byte, func(), error) {
	maxBytes, _ := x.c.reads.DecodeBounds()
	give, err := x.takeDecode(ctx)
	if err != nil {
		return nil, nil, err
	}
	var buf bytes.Buffer
	buf.Grow(int(min(row.held.Length, maxBytes)))
	sum := row.held.ArchivedSHA256
	_, err = x.copyRange(ctx, sl, row.held, row.held.Offset, row.held.Length, &sum, func() (io.Writer, error) { return &buf, nil })
	if err != nil {
		give()
		return nil, nil, instanceFailure(err, pathOf(row.series))
	}
	info, err := transcode.Inspect(buf.Bytes())
	switch {
	case err != nil:
		give()
		return nil, nil, &dicomweb.Error{Status: http.StatusNotAcceptable, Message: messageLossyNotWritten}
	case info.Decoded > maxBytes:
		give()
		return nil, nil, &dicomweb.Error{Status: http.StatusRequestEntityTooLarge, Message: messageTooLargeToTranscode}
	case !transcode.CanCode(ts, info, target):
		give()
		return nil, nil, &dicomweb.Error{Status: http.StatusNotAcceptable, Message: messageLossyNotWritten}
	}
	conv, _, err := transcode.ConvertFile(buf.Bytes(), target)
	if err != nil {
		give()
		if errors.Is(err, transcode.ErrNotConvertible) {
			return nil, nil, &dicomweb.Error{Status: http.StatusNotAcceptable, Message: messageLossyNotWritten}
		}
		return nil, nil, fault.New(fault.Internal, "the instance could not be converted")
	}
	return conv, give, nil
}

// transcodedDetail is the audit detail that lists the syntaxes instances
// were converted into, with how many, as "1.2.840.10008.1.2.1=3".
func transcodedDetail(counts map[string]int) string {
	keys := slices.Sorted(maps.Keys(counts))
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + "=" + strconv.Itoa(counts[k])
	}
	return strings.Join(parts, ",")
}
