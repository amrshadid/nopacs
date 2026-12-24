// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	connect "connectrpc.com/connect/v2"
)

// DownloadHeader is the request header by which a download of the command
// line says a read is one of its own: its value is the download's id. The
// read's audit entry carries it as the detail "download", so the reads of
// one download are found together and told from a person's own (PS3.15
// A.5.3.6: an instances-accessed entry says why the instances were read). It
// changes no check and no answer; a value that is not an id is ignored, never
// refused, so a caller that sends something else loses only the mark.
const DownloadHeader = "Nopacs-Download"

// detailDownload is the detail of an entry of a read made by a download: the
// download's id.
const detailDownload = "download"

// maxDownloadID is the longest download id the audit entry keeps.
const maxDownloadID = 64

// downloadMark returns the download id h carries, "" when it carries none or
// the value is not an id: 1 to 64 of A-Z, a-z, 0-9, ".", "_" and "-", so an
// entry never holds text a caller chose beyond that.
func downloadMark(h headerReader) string {
	id := h.Get(DownloadHeader)
	if id == "" || len(id) > maxDownloadID {
		return ""
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-' {
			continue
		}
		return ""
	}
	return id
}

// markDownload adds the download's id to details when h carries one.
func markDownload(details map[string]string, h headerReader) map[string]string {
	if id := downloadMark(h); id != "" {
		details[detailDownload] = id
	}
	return details
}

// headerReader is the reading side of a request's headers, which an HTTP
// request and a call of the Connect server both have.
type headerReader interface{ Get(key string) string }

// noHeader is the headers of a request that has none.
type noHeader struct{}

// Get returns no value.
func (noHeader) Get(string) string { return "" }

// downloadMarkOf is the headers of the call a handler serves.
func downloadMarkOf(ctx context.Context) headerReader {
	if info, ok := connect.CallInfoForServerContext(ctx); ok {
		return info.RequestHeader()
	}
	return noHeader{}
}
