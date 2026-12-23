// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"net/http"

	connect "connectrpc.com/connect/v2"
)

// DownloadHeader is the request header by which a download tells the server
// that a read is one of its own: its value is the download's id. The server
// records it as a detail of the read's audit entry, so the reads of one
// download are found together and told apart from a person's reads
// (PS3.15 A.5.3.6: an instances-accessed entry says why the instances were
// read). It changes no check and no answer.
const DownloadHeader = "Nopacs-Download"

// downloadKey marks a context whose reads carry DownloadHeader.
type downloadKey struct{}

// WithDownload returns ctx whose reads, the stream of files and the plain
// HTTP and DICOMweb retrieves of one instance, carry id as DownloadHeader.
// An empty id marks nothing.
func WithDownload(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, downloadKey{}, id)
}

// downloadOf is the id WithDownload set on ctx, or "".
func downloadOf(ctx context.Context) string {
	id, _ := ctx.Value(downloadKey{}).(string)
	return id
}

// markHTTP sets DownloadHeader on a plain HTTP request made under ctx.
func markHTTP(ctx context.Context, h http.Header) {
	if id := downloadOf(ctx); id != "" {
		h.Set(DownloadHeader, id)
	}
}

// downloadMark sends DownloadHeader on a call whose context WithDownload
// marked.
func downloadMark(next connect.ClientFunc) connect.ClientFunc {
	return func(ctx context.Context, spec connect.Spec) (connect.ClientStream, error) {
		if id := downloadOf(ctx); id != "" {
			if info, ok := connect.CallInfoForClientContext(ctx); ok {
				info.RequestHeader().Set(DownloadHeader, id)
			}
		}
		return next(ctx, spec)
	}
}

// ValidDownloadID says whether id is one the server records: 1 to 64 letters,
// digits, dots, underscores and hyphens. The server ignores any other, so a
// download that names one would carry no mark at all.
func ValidDownloadID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return true
}
