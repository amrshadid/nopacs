// SPDX-License-Identifier: Apache-2.0

// Package auditexport writes an audit log's export: the messages of the
// API's ExportAudit, one line of protobuf JSON each, as a file a person keeps
// outside the server and checks with hashlib and openssl alone. The command
// line and the interactive program both write it here, so the format of the
// file cannot drift between them.
package auditexport

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"

	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/newfile"
	"github.com/amrshadid/nopacs/internal/fault"
)

// Summary is what an export carried. Its JSON names are those "audit export
// --json" writes.
type Summary struct {
	File           string `json:"file"`
	InstallationID string `json:"installationId"`
	Log            string `json:"log"`
	Tenant         string `json:"tenant"`
	FromSeq        int64  `json:"fromSeq"`
	ToSeq          int64  `json:"toSeq"`
	Entries        int64  `json:"entries"`
	Checkpoints    int64  `json:"checkpoints"`
	Pruned         int64  `json:"prunedCheckpoints"`
	LastDigest     string `json:"lastDigest"`

	// The fields below are set by an export in DICOM's audit message format
	// (DICOM, DICOMFile) and left out of the JSON otherwise.

	// Format is "dicom" for such an export.
	Format string `json:"format,omitempty"`
	// Split is the directory that holds one file for each message, when the
	// export was split.
	Split string `json:"split,omitempty"`
	// Messages is how many AuditMessages were written.
	Messages int64 `json:"messages,omitempty"`
	// Mapped counts the entries that became a message, by method.
	Mapped map[string]int `json:"mapped,omitempty"`
	// Unmapped counts the entries that have no DICOM message, by method.
	Unmapped map[string]int `json:"unmapped,omitempty"`
	// StudyFallbacks counts the messages whose study is named by its label
	// because its Study Instance UID could not be read.
	StudyFallbacks int `json:"studyFallbacks,omitempty"`
	// HolderFallbacks counts the messages whose key is named by its id only
	// because its holder could not be read.
	HolderFallbacks int `json:"holderFallbacks,omitempty"`
}

// lineOptions writes each message of an export: the contract's JSON names,
// fields at their default left out, which the format allows.
var lineOptions = protojson.MarshalOptions{}

// Line returns one message of an export as one line of JSON.
func Line(m *v1.ExportAuditResponse) ([]byte, error) {
	raw, err := lineOptions.Marshal(m)
	if err != nil {
		return nil, err
	}
	// protojson varies its white space from build to build; compacting
	// makes every line the same, and one line.
	var out bytes.Buffer
	if err := json.Compact(&out, raw); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

// Stream streams an export to w, a line a message, and returns what it
// carried. The stream has no deadline of its own, as a download has none: a
// long log takes as long as it takes, and canceling ctx ends it. A stream
// that ends before its header is an error, so a cut export is never taken for
// a whole one.
func Stream(ctx context.Context, c *client.Client, req *v1.ExportAuditRequest, w io.Writer) (Summary, error) {
	return receive(ctx, c, req, func(m *v1.ExportAuditResponse, _ *Summary) error {
		line, err := Line(m)
		if err != nil {
			return fault.Wrap(fault.Internal, err, "writing the export: "+err.Error())
		}
		if _, err := w.Write(line); err != nil {
			return fault.Wrap(fault.Internal, err, "writing the export: "+err.Error())
		}
		return nil
	}, nil)
}

// receive reads an export's stream, counting what it carries into the
// summary, and hands each message to each, after it is counted. A stream that
// ends before its header is an error. done, when not nil, runs once the
// stream ended whole, with the summary, before receive returns it.
func receive(ctx context.Context, c *client.Client, req *v1.ExportAuditRequest,
	each func(*v1.ExportAuditResponse, *Summary) error, done func(*Summary) error) (Summary, error) {
	var sum Summary
	st, err := c.AuditSeal.ExportAudit(ctx, req)
	if err != nil {
		return sum, c.StreamError(ctx, "audit export", err)
	}
	defer func() { _ = st.Close() }()
	header := false
	for {
		m, err := st.Receive()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return sum, c.StreamError(ctx, "audit export", err)
		}
		switch k := m.GetKind().(type) {
		case *v1.ExportAuditResponse_Header:
			header = true
			sum.InstallationID, sum.Log, sum.FromSeq = k.Header.GetInstallationId(), k.Header.GetLog(), k.Header.GetFromSeq()
		case *v1.ExportAuditResponse_Entry:
			sum.Entries++
		case *v1.ExportAuditResponse_Checkpoint:
			sum.Checkpoints++
			if k.Checkpoint.GetPruned() {
				sum.Pruned++
			}
			sum.ToSeq, sum.LastDigest = k.Checkpoint.GetToSeq(), hex.EncodeToString(k.Checkpoint.GetDigest())
		}
		if err := each(m, &sum); err != nil {
			return sum, err
		}
	}
	if !header {
		return sum, fault.New(fault.Internal, "audit export: the server ended the export without its header")
	}
	if done != nil {
		if err := done(&sum); err != nil {
			return sum, err
		}
	}
	return sum, nil
}

// ToFile writes an export to the file out, never replacing one (newfile):
// the file is named out only once the stream ended whole.
func ToFile(ctx context.Context, c *client.Client, req *v1.ExportAuditRequest, out string) (Summary, error) {
	var sum Summary
	err := newfile.Write(out, "export", func(w io.Writer) error {
		var err error
		sum, err = Stream(ctx, c, req, w)
		return err
	})
	if err != nil {
		return sum, err
	}
	sum.File = out
	return sum, nil
}
