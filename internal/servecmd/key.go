// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/amrshadid/nopacs/internal/api/codes"
	"github.com/amrshadid/nopacs/internal/backup"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/installation"
	"github.com/amrshadid/nopacs/internal/keyrotate"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/snapshot"
)

// Key returns the "key" command, whose commands work on the installation key
// file on this machine, with the server stopped.
func Key(opts Options) *cobra.Command {
	opts = opts.withDefaults()
	cmd := &cobra.Command{
		Use:   "key",
		Short: "Rotate the installation key file, or see which version seals what, on this machine",
		Long: `Work on the installation key file (key in the data directory), which seals
every secret the installation keeps, such as storage credentials and the
passwords of databases. Both commands need the server stopped.

This is not a person's or a program's API key: nopacs key rotate replaces
one of those.`,
		Args: cobra.NoArgs,
	}
	cmd.AddCommand(keyStatus(opts), keyRotate(opts))
	return cmd
}

// keyStatus returns "key status".
func keyStatus(opts Options) *cobra.Command {
	var masterEnv string
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show how many secrets each version of the key file seals, per tenant",
		Long: `Open every sealed value of the installation with its key file and print how
many each version of the key seals, in the master database and in each
tenant's. It changes nothing and prints no secret.

The server must be stopped: the command takes the data directory's lock. A
tenant whose database does not answer is named with the reason, and a value
the key file does not open is named by its place; either makes the command
fail after it has printed.

The data directory is --data-dir, or NOPACS_DATA_DIR.`,
		Example: `  nopacs-server key status --data-dir /var/lib/nopacs`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withStopped(cmd, opts, masterEnv, func(ctx context.Context, cfg keyrotate.Config) error {
				rep, err := keyrotate.Status(ctx, cfg)
				if err != nil {
					return err
				}
				if err := printKeyReport(opts.Stdout, rep); err != nil {
					return err
				}
				if n := len(rep.Unopened); n > 0 {
					return fault.New(fault.Precondition, fmt.Sprintf("the key file does not open %d sealed value(s), named above with what to do", n))
				}
				return tenantsLeft(rep, "was not read")
			})
		},
	}
	masterEnvFlag(cmd, &masterEnv)
	return cmd
}

// ExitFinishedEarlier is the status "key rotate" exits with when it only
// finished an earlier rotation: every value it found left under an older
// version is sealed under the newest, and no version was added. A script that
// rotates because the key file may have been seen tells it from 0 (a version
// was added) without reading the output, and runs the command again.
const ExitFinishedEarlier = 11

// exitStatus ends a command that did its work with a status other than 0,
// and prints no error line: what it did is already printed.
type exitStatus struct{ code int }

// Error says which status it is, for a log.
func (e *exitStatus) Error() string { return "exit status " + strconv.Itoa(e.code) }

// rotationJSON is what "key rotate --json" prints.
type rotationJSON struct {
	// AddedVersion says the key file got a new version; FinishedEarlier
	// that the run only finished an earlier rotation and added none.
	AddedVersion    bool `json:"addedVersion"`
	FinishedEarlier bool `json:"finishedEarlier"`
	// Version is the key version that seals now, and Resealed how many
	// values this run sealed again under it.
	Version  uint32 `json:"version"`
	Resealed int64  `json:"resealed"`
	// KeyFile is the key file's path; Older counts the values left under an
	// older version, and TenantsLeft names the tenants whose database could
	// not be read.
	KeyFile     string   `json:"keyFile"`
	Older       int64    `json:"valuesOlder"`
	TenantsLeft []string `json:"tenantsLeft"`
}

// rotationFailed is what "key rotate --json" writes on standard error when
// the rotation fails or leaves a tenant: the error document of the command
// line's --json (nopacs), so a script reads both programs' failures alike.
type rotationFailed struct {
	Error rotationError `json:"error"`
}

// rotationError is the error itself: the line the command writes without
// --json, the exit status, the API code and general reason of its kind.
type rotationError struct {
	Message  string `json:"message"`
	ExitCode int    `json:"exitCode"`
	Code     string `json:"code"`
	Reason   string `json:"reason"`
	Domain   string `json:"domain"`
}

// printRotationFailed writes err as the error document of rotationFailed,
// and returns the status the command exits with, which it carries.
func printRotationFailed(w io.Writer, err error) error {
	code := codes.Code(fault.KindOf(err))
	status := fault.ExitCodeOf(err)
	doc := rotationFailed{Error: rotationError{Message: output.Clean(fault.Message(err)), ExitCode: status, Code: code.String(),
		Reason: codes.General(code), Domain: codes.Domain}}
	b, jerr := json.Marshal(doc)
	if jerr != nil {
		return jerr
	}
	if _, werr := fmt.Fprintf(w, "{\"schemaVersion\":%d,%s\n", output.SchemaVersion, b[1:]); werr != nil {
		return werr
	}
	return &exitStatus{code: status}
}

// keyRotate returns "key rotate".
func keyRotate(opts Options) *cobra.Command {
	var (
		masterEnv string
		asJSON    bool
	)
	cmd := &cobra.Command{
		Use:   "rotate",
		Short: "Add a new version to the installation key file and seal every secret again under it",
		Long: `Give the installation key file a new version of the key, and seal every secret
the installation keeps again under it: in the master database and in each
tenant's.

The server must be stopped: the command takes the data directory's lock. It
first opens every sealed value, and changes nothing if one does not open.
Then it writes the new key file beside the old one and renames it into place,
and then seals the values again, each database in one transaction. If it is
stopped half way the installation still starts; run it again, and it seals
what is left under the newest version without adding another (stopped at its
very end, with nothing left, it adds one more, which does no harm). A tenant whose database does not
answer is named and left as it is: its secrets open as before, and the next
run seals them again.

The file keeps every earlier version, and no command removes one: audit
checkpoints, the records on the storages and backups name the version that
made them, and must verify and open for good. So copy the new key file to its
safe place after a rotation; the copy made before it does not open what is
sealed from now on.

It also adds no version when it finds values left under an older one after a
restore of an older backup, or of a tenant an earlier rotation left: it seals
those, and says so. If you rotate because someone may have seen the key file,
run it again then, since the newest version was in that file too.

What a rotation does not do:
  - It protects what is sealed from now on. Whoever had the old key file and a
    copy of a database, or a backup, reads every secret in that copy. Answer
    that by changing the credentials themselves; the command ends with the
    list.
  - It does not make the old versions worthless. A record one signed must
    verify for good, so whoever had the old file can still sign one, where
    they can also write to the storage or the database.
  - It does not change a tenant's own naming, UID and date secrets, so labels,
    remapped UIDs and shifted dates stay the same.
  - It does not seal old backups again: one opens with any key file that holds
    the version it was made under.

What ends with a rotation, since an old key file could make one: download
links, the codes of key requests not yet decided (the person asks again), the
page tokens of ordered searches, and the confirmation of every preview not yet
confirmed: a delete, a batch of deletes, an edit, a move, a merge of patients, a
decision on many quarantined files, a disposal, a recall and a switch to a
replica. Each is previewed again.

If a value does not open, the command prints its tenant and place, and what to
do about it with the server started.

It exits 0 when it added a version, and 11 when it only finished an earlier
rotation and added none: run it again then if you rotate because someone may
have seen the key file. With --json it prints one JSON document of what it did
instead of the text (schemaVersion, addedVersion, finishedEarlier, version,
resealed, keyFile, valuesOlder, tenantsLeft), with the same exit status, as
nopacs's --json names its fields; a rotation that fails, or leaves a tenant,
writes its error as one JSON line on standard error instead of the line, in
the shape nopacs --json gives its errors (schemaVersion, then error with
message, exitCode, code, reason and domain).

The data directory is --data-dir, or NOPACS_DATA_DIR.`,
		Example: `  nopacs-server key rotate --data-dir /var/lib/nopacs
  nopacs-server key rotate --data-dir /var/lib/nopacs --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			err := withStopped(cmd, opts, masterEnv, func(ctx context.Context, cfg keyrotate.Config) error {
				res, err := keyrotate.Rotate(ctx, cfg)
				if err != nil {
					if len(res.After.Unopened) > 0 && !asJSON {
						if perr := printKeyReport(opts.Stdout, res.After); perr != nil {
							return perr
						}
					}
					return err
				}
				if asJSON {
					err = printRotationJSON(opts.Stdout, cfg.KeyFile, res)
				} else {
					err = printRotation(opts.Stdout, cfg.KeyFile, res)
				}
				if err != nil {
					return err
				}
				if err := tenantsLeft(res.After, "was left under an older version; bring its database back and run key rotate again"); err != nil {
					return err
				}
				if !res.Added {
					return &exitStatus{code: ExitFinishedEarlier}
				}
				return nil
			})
			if _, done := errors.AsType[*exitStatus](err); err != nil && asJSON && !done {
				return printRotationFailed(opts.Stderr, err)
			}
			return err
		},
	}
	masterEnvFlag(cmd, &masterEnv)
	cmd.Flags().BoolVar(&asJSON, "json", false, "print one JSON document of what the rotation did instead of the text, for a script")
	return cmd
}

// printRotationJSON prints what a rotation did as one JSON document.
func printRotationJSON(w io.Writer, keyFile string, res keyrotate.Result) error {
	left := res.After.Left()
	if left == nil {
		left = []string{}
	}
	return output.JSONValue(w, rotationJSON{AddedVersion: res.Added, FinishedEarlier: !res.Added, Version: res.Version, Resealed: res.Resealed,
		KeyFile: keyFile, Older: res.After.Older(), TenantsLeft: left})
}

// masterEnvFlag adds --master-env to cmd.
func masterEnvFlag(cmd *cobra.Command, v *string) {
	cmd.Flags().StringVar(v, "master-env", "", "the name of an environment variable holding the master database's address, when it is not SQLite in the data directory")
}

// withStopped calls fn with the installation in the data directory cmd
// names, its server kept from starting by the directory's lock, once the
// master is known to be the installation's and of this version's schema.
func withStopped(cmd *cobra.Command, opts Options, masterEnv string, fn func(context.Context, keyrotate.Config) error) error {
	ctx := cmd.Context()
	dir, err := dataDir(cmd, opts.Getenv)
	if err != nil {
		return err
	}
	if err := checkMade(dir, masterEnv); err != nil {
		return err
	}
	lock, err := installation.TakeLock(dir)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	// Again under the lock, as a backup looks: a restore interrupted since
	// the first look left databases loaded part way.
	if err := backup.CheckNotInterrupted(dir); err != nil {
		return err
	}
	keyFile := filepath.Join(dir, KeyFileName)
	keys, err := secret.LoadKeyFile(keyFile)
	if err != nil {
		return err
	}
	address, _, err := masterAddress(dir, masterEnv, opts.Getenv)
	if err != nil {
		return err
	}
	m, err := driver.OpenMaster(ctx, address)
	if err != nil {
		return err
	}
	defer func() { _ = m.Close() }()
	if err := checkNotEmpty(ctx, m); err != nil {
		return err
	}
	if sm, ok := m.(snapshot.Database); ok {
		if err := sm.CheckSchema(ctx); err != nil {
			return err
		}
	}
	if err := checkIdentity(ctx, m, dir); err != nil {
		return err
	}
	if err := checkKeyFile(ctx, m, dir, keys); err != nil {
		return err
	}
	id, err := installation.ReadInstallationID(dir)
	if err != nil {
		return err
	}
	return fn(ctx, keyrotate.Config{DataDir: dir, KeyFile: keyFile, InstallationID: id, Master: m})
}

// tenantsLeft returns an Unavailable error naming the tenants of rep whose
// database could not be read, nil for none: what is left of them is done by
// running the command again.
func tenantsLeft(rep keyrotate.Report, what string) error {
	left := rep.Left()
	if len(left) == 0 {
		return nil
	}
	return fault.New(fault.Unavailable, "tenant "+strings.Join(left, ", ")+" "+what)
}

// printKeyReport prints which version seals how many values of each
// database, the values that do not open, and what to do about them, a line
// each.
func printKeyReport(w io.Writer, rep keyrotate.Report) error {
	var b strings.Builder
	versions := make([]string, len(rep.Versions))
	for i, v := range rep.Versions {
		versions[i] = fmt.Sprint(v)
	}
	fmt.Fprintf(&b, "The key file holds version %s; version %d seals.\n\nSealed values by key version:\n", strings.Join(versions, ", "), rep.SealVersion())
	for _, d := range rep.Databases {
		name := "the installation"
		if d.Tenant != "" {
			name = "tenant " + d.Tenant
		}
		fmt.Fprintf(&b, "  %s  %s\n", output.Clean(name), output.Clean(d.Text()))
	}
	for _, name := range rep.Unopened {
		fmt.Fprintf(&b, "  does not open: %s\n", output.Clean(name))
	}
	if steps := rep.WhatToDo(); len(steps) > 0 {
		b.WriteString("\nWhat to do:\n")
		for _, s := range steps {
			fmt.Fprintf(&b, "  %s\n", output.Clean(s))
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// credentialsToChange is what the end of a rotation, and the documentation,
// tell a person to change when the old key file may have been seen: every
// kind of credential the installation seals.
const credentialsToChange = //nolint:gosec // G101: a list for a person to read, not a credential.
`If someone may have had the old key file together with a copy of a database or
a backup, the rotation does not help against that copy. Change these where
they are issued, then give the archive the new ones:
  - the password of each Postgres database, the master's and the tenants'
  - the secret access key of each S3 storage
  - the credential of each sender and each node
  - the secret of each webhook, and the credential of each FHIR server
A tenant's naming, UID and date secrets cannot be changed: treat its labels,
remapped UIDs and shifted dates as reversible by whoever has that copy.
`

// printRotation prints what a rotation did, what each version seals after
// it, and what is left for a person to do.
func printRotation(w io.Writer, keyFile string, res keyrotate.Result) error {
	what := fmt.Sprintf("Added version %d to the key file %s.", res.Version, keyFile)
	if !res.Added {
		what = fmt.Sprintf("Finished the rotation to version %d, which the key file %s already held; no version was added.\n"+
			"New download links are signed with version %d. If someone may have seen the key file as it was,\n"+
			"run key rotate again now: it adds version %d, which that file does not hold.", res.Version, keyFile, res.Version, res.Version+1)
	}
	if _, err := fmt.Fprintf(w, "%s\nSealed %d values again under it.\n\n", what, res.Resealed); err != nil {
		return err
	}
	if err := printKeyReport(w, res.After); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "\nCopy the key file to its safe place now: the copy made before does not open\nwhat is sealed from now on. The earlier versions stay in it.\n\n%s", credentialsToChange)
	return err
}
