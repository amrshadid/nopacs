// SPDX-License-Identifier: Apache-2.0

package auditexport

import (
	"context"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/auditmsg"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/newfile"
	"github.com/amrshadid/nopacs/internal/fault"
)

// Format names the file format of an export.
type Format string

// The formats an export is written in.
const (
	// FormatJSONL is the sealed entries and checkpoints as JSON lines, the
	// evidence a person keeps and checks without the server.
	FormatJSONL Format = "jsonl"
	// FormatDICOM is each entry that has one as an AuditMessage of PS3.15
	// A.5, for a system that reads DICOM audit messages.
	FormatDICOM Format = "dicom"
)

// ParseFormat returns the format a flag names, or an Invalid error.
func ParseFormat(s string) (Format, error) {
	switch Format(s) {
	case FormatJSONL, FormatDICOM:
		return Format(s), nil
	}
	return "", fault.New(fault.Invalid, "--format is jsonl or dicom")
}

// apiResolver gives the converter what an exported entry does not hold, from
// calls the exporting key may or may not be allowed: a study's UID by its
// labels, and a key's holder by its id. An answer, and a refusal, is kept, so
// each is asked once.
type apiResolver struct {
	ctx     context.Context
	c       *client.Client
	studies map[string]string
	holders map[string]string
}

func newResolver(ctx context.Context, c *client.Client) *apiResolver {
	return &apiResolver{ctx: ctx, c: c, studies: map[string]string{}, holders: map[string]string{}}
}

// StudyUID reads the study from the catalog; an installation's log names no
// tenant and cannot be resolved.
func (r *apiResolver) StudyUID(tenant, patient, study string) (string, bool) {
	if tenant == "" {
		return "", false
	}
	k := tenant + "\x00" + patient + "\x00" + study
	uid, seen := r.studies[k]
	if !seen {
		res, err := client.Call(r.ctx, r.c, "catalog get-study", func(ctx context.Context) (*v1.GetStudyResponse, error) {
			return r.c.Catalog.GetStudy(ctx, &v1.GetStudyRequest{Tenant: tenant, PatientLabel: patient, StudyLabel: study})
		})
		if err == nil {
			uid = res.GetStudy().GetStudyInstanceUid()
		}
		r.studies[k] = uid
	}
	return uid, uid != ""
}

// KeyHolder reads the key.
func (r *apiResolver) KeyHolder(keyID string) (string, bool) {
	h, seen := r.holders[keyID]
	if !seen {
		res, err := client.Call(r.ctx, r.c, "access get-key", func(ctx context.Context) (*v1.GetKeyResponse, error) {
			return r.c.Access.GetKey(ctx, &v1.GetKeyRequest{Id: keyID})
		})
		if err == nil {
			h = res.GetKey().GetHolder()
		}
		r.holders[keyID] = h
	}
	return h, h != ""
}

// dicomStream converts an export as it streams: an entry waits for the
// checkpoint that covers it, which follows the last entry it covers (at most
// one seal batch later), so each message carries the digest of the checkpoint
// that seals it. emit is given each message with its entry's seq.
func dicomStream(ctx context.Context, c *client.Client, req *v1.ExportAuditRequest, emit func(seq int64, msg []byte) error) (Summary, error) {
	var conv *auditmsg.Converter
	var pending []*v1.SealedAuditEntry
	var messages int64
	resolver := newResolver(ctx, c)
	flush := func(digest string) error {
		for _, p := range pending {
			out, ok, err := conv.Convert(p.GetEntry(), p.GetSeq(), digest)
			if err != nil {
				return fault.Wrap(fault.Internal, err, "converting the export: "+err.Error())
			}
			if !ok {
				continue
			}
			if err := emit(p.GetSeq(), out); err != nil {
				return err
			}
			messages++
		}
		pending = pending[:0]
		return nil
	}
	sum, err := receive(ctx, c, req, func(m *v1.ExportAuditResponse, s *Summary) error {
		switch k := m.GetKind().(type) {
		case *v1.ExportAuditResponse_Header:
			conv = auditmsg.New(auditmsg.Options{InstallationID: s.InstallationID, Resolver: resolver})
		case *v1.ExportAuditResponse_Entry:
			pending = append(pending, k.Entry)
		case *v1.ExportAuditResponse_Checkpoint:
			return flush(hex.EncodeToString(k.Checkpoint.GetDigest()))
		}
		return nil
	}, func(*Summary) error { return flush("") })
	if conv != nil {
		cs := conv.Summary()
		sum.Format, sum.Messages, sum.Mapped, sum.Unmapped = string(FormatDICOM), messages, cs.Mapped, cs.Unmapped
		sum.StudyFallbacks, sum.HolderFallbacks = cs.StudyFallbacks, cs.HolderFallbacks
	}
	return sum, err
}

// DICOM streams an export to w as AuditMessages of PS3.15 A.5, one XML
// message a line with no declaration, for each entry that has one.
func DICOM(ctx context.Context, c *client.Client, req *v1.ExportAuditRequest, w io.Writer) (Summary, error) {
	return dicomStream(ctx, c, req, func(_ int64, msg []byte) error {
		if _, err := w.Write(append(msg, '\n')); err != nil {
			return fault.Wrap(fault.Internal, err, "writing the export: "+err.Error())
		}
		return nil
	})
}

// DICOMFile writes the messages to the file out, never replacing one
// (newfile).
func DICOMFile(ctx context.Context, c *client.Client, req *v1.ExportAuditRequest, out string) (Summary, error) {
	var sum Summary
	err := newfile.Write(out, "export", func(w io.Writer) error {
		var err error
		sum, err = DICOM(ctx, c, req, w)
		return err
	})
	if err != nil {
		return sum, err
	}
	sum.File = out
	return sum, nil
}

// DICOMSplit writes each message to a file of its own in dir, named for its
// entry's seq, each a whole XML document with its declaration. The directory
// is made when it is not there; one that holds anything is refused, and no
// file is ever replaced.
func DICOMSplit(ctx context.Context, c *client.Client, req *v1.ExportAuditRequest, dir string) (Summary, error) {
	if err := prepareSplit(dir); err != nil {
		return Summary{}, err
	}
	sum, err := dicomStream(ctx, c, req, func(seq int64, msg []byte) error {
		return writeMessage(filepath.Join(dir, fmt.Sprintf("%010d.xml", seq)), msg)
	})
	sum.Split = dir
	return sum, err
}

// prepareSplit makes dir, or accepts one that is empty.
func prepareSplit(dir string) error {
	if err := os.Mkdir(dir, 0o700); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrExist) {
		return fault.Wrap(fault.Invalid, err, "--split: "+err.Error())
	}
	names, err := os.ReadDir(dir)
	switch {
	case err != nil:
		return fault.Wrap(fault.Invalid, err, "--split: "+err.Error())
	case len(names) > 0:
		return fault.New(fault.Invalid, "--split: the directory "+dir+" is not empty; an export never replaces a file")
	}
	return nil
}

// writeMessage writes one message as a document, to a new file readable by its
// owner alone.
func writeMessage(path string, msg []byte) (err error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: the name is the split directory and a seq.
	if err != nil {
		return fault.Wrap(fault.Internal, err, "writing the export: "+err.Error())
	}
	defer func() {
		if cerr := f.Close(); err == nil && cerr != nil {
			err = fault.Wrap(fault.Internal, cerr, "writing the export: "+cerr.Error())
		}
	}()
	if _, err := io.WriteString(f, xml.Header); err != nil {
		return fault.Wrap(fault.Internal, err, "writing the export: "+err.Error())
	}
	if _, err := f.Write(append(msg, '\n')); err != nil {
		return fault.Wrap(fault.Internal, err, "writing the export: "+err.Error())
	}
	return nil
}
