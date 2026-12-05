// SPDX-License-Identifier: Apache-2.0

// Package backupfile writes a backup streamed by the server to a file the
// way an archive that cannot be made again must be written: beside the name,
// readable by its owner alone, given its name only when the server's summary
// has come and describes exactly the bytes written, and never over a file.
package backupfile

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/newfile"
	"github.com/amrshadid/nopacs/internal/fault"
)

// ToFile asks the server for a backup and writes it to out, never replacing a
// file. The stream has no deadline of its own: a large installation takes as
// long as it takes, and the caller's context cancels. A stream that ends
// before its summary, or whose summary does not describe the bytes written,
// leaves no file.
func ToFile(ctx context.Context, c *client.Client, out string) (*v1.BackupSummary, error) {
	var sum *v1.BackupSummary
	err := newfile.Write(out, "backup", func(w io.Writer) error {
		var err error
		sum, err = stream(ctx, c, w)
		return err
	})
	if err != nil {
		return nil, err
	}
	return sum, nil
}

// stream writes the backup's bytes to w and returns the summary once the size
// and SHA-256 of what was written are the summary's.
func stream(ctx context.Context, c *client.Client, w io.Writer) (*v1.BackupSummary, error) {
	st, err := c.Backups.CreateBackup(ctx, &v1.CreateBackupRequest{})
	if err != nil {
		return nil, c.StreamError(ctx, "backup create", err)
	}
	defer func() { _ = st.Close() }()
	written := counted{h: sha256.New()}
	dst := io.MultiWriter(w, &written)
	var sum *v1.BackupSummary
	for {
		m, err := st.Receive()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, c.StreamError(ctx, "backup create", err)
		}
		switch k := m.GetKind().(type) {
		case *v1.CreateBackupResponse_Data:
			if sum != nil {
				return nil, fault.New(fault.Internal, "the server sent bytes after the backup's summary")
			}
			if _, err := dst.Write(k.Data); err != nil {
				return nil, fault.Wrap(fault.Internal, err, "writing the backup: "+err.Error())
			}
		case *v1.CreateBackupResponse_Summary:
			sum = k.Summary
		}
	}
	if sum == nil {
		return nil, fault.New(fault.Unavailable, "the backup ended before its summary; nothing was kept: run it again")
	}
	if sum.GetSizeBytes() != written.n || !bytes.Equal(sum.GetSha256(), written.h.Sum(nil)) {
		return nil, fault.New(fault.Internal, fmt.Sprintf("the backup written (%d bytes) is not the one the server's summary describes (%d bytes); nothing was kept",
			written.n, sum.GetSizeBytes()))
	}
	return sum, nil
}

// counted counts and digests what is written to it.
type counted struct {
	n int64
	h hash.Hash
}

// Write implements io.Writer.
func (c *counted) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	c.h.Write(p)
	return len(p), nil
}
