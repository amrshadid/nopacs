// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/amrshadid/nopacs/internal/cli/mcpgate"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// gatewayRotation is "mcp rotate-key"'s JSON document.
type gatewayRotation struct {
	KeyFile  string `json:"keyFile"`
	Version  uint32 `json:"version"`
	Added    bool   `json:"addedVersion"`
	Earlier  bool   `json:"finishedEarlier"`
	Resealed bool   `json:"resealedApprovals"`
}

// newMCPRotateKey builds "nopacs mcp rotate-key".
func (a *app) newMCPRotateKey() *cobra.Command {
	var keyFile string
	cmd := &cobra.Command{
		Use:   "rotate-key [--gateway-key-file FILE]",
		Short: "Add a new version to the HTTPS gateway's key file, which seals its tokens",
		Long: `Add a new key, under the next version, to the key file of "nopacs mcp --listen"
(not a key of the archive), and seal the gateway's table of approvals again
under it. Stop the gateway first: a running gateway holds the keys it loaded,
and the command refuses while one holds the table's lock.

What it means for the assistants signed in: nothing changes for them. The
older versions stay in the file, so the access and refresh tokens and the
client ids issued under them still open until they expire; every token issued
after the gateway starts again is sealed under the new version, which no copy
of the old file holds, and a refresh token moves to it at its next refresh.

A rotation does not answer a key file someone may have seen. No version is
ever retired, so a copy of the old file still opens the tokens issued before
and can make new ones the gateway takes, as long as the approval they name
stands. For that, replace the file instead, which signs every assistant out:
stop the gateway, remove the file and its .approvals beside it, and start the
gateway, which makes a new one.

It can be run again: when a rotation stopped after the file took its new
version, the next run finishes it (it seals the table again), adds no
version, and exits 11, as nopacs-server key rotate does. With --json it
prints keyFile, version, addedVersion, finishedEarlier and
resealedApprovals; a refusal is the error line of --json on standard error,
as for every command.`,
		Example: `  nopacs mcp rotate-key
  nopacs mcp rotate-key --gateway-key-file ~/nopacs/mcp-gateway.key --json`,
		Args: noArgs,
		RunE: a.run(func(_ context.Context, _ *cobra.Command, _ []string) error {
			path, err := a.gatewayKeyPath(keyFile)
			if err != nil {
				return err
			}
			if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
				return fault.New(fault.NotFound, "there is no gateway key file at "+path+": the gateway makes one on its first start (nopacs mcp --listen), "+
					"or name another with --gateway-key-file")
			}
			unlock, err := lockApprovals(approvalsPath(path))
			if err != nil {
				return err
			}
			defer unlock()
			r, err := mcpgate.RotateKeyFile(path, approvalFile{path: approvalsPath(path)})
			if err != nil {
				return err
			}
			doc := gatewayRotation{KeyFile: path, Version: r.Version, Added: r.Added, Earlier: !r.Added, Resealed: r.Resealed}
			version := strconv.FormatUint(uint64(r.Version), 10)
			if a.opts.json {
				if err := a.write(func(w io.Writer) error { return output.JSONValue(w, doc) }); err != nil {
					return err
				}
			} else if r.Added {
				done := "added version " + version + " to " + path
				if r.Resealed {
					done += ", and sealed the table of approvals under it"
				}
				a.line(done + "; tokens issued before still open until they expire. Start the gateway again to issue tokens under it")
			}
			if !r.Added {
				// The status a script reads: what it asked for (a new
				// version) was not made, though the run did its work.
				return &exitCodedError{code: exitFinishedEarlier, err: fault.New(fault.Precondition,
					"finished the earlier rotation of "+path+" to version "+version+" and sealed the table of approvals under it; no version was added: run it again to add one")}
			}
			return nil
		}),
	}
	cmd.Flags().StringVar(&keyFile, "gateway-key-file", "", "path of the gateway's own key file, as given to nopacs mcp --listen (default: "+gatewaySecretName+" beside the contexts file)")
	return cmd
}
