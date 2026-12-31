// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// backupBucketFieldFlags are the flags a field of the backup bucket comes
// from, so a refusal names the flag to change.
var backupBucketFieldFlags = fieldFlags{
	"endpoint": {"endpoint"}, "region": {"region"}, "bucket": {"bucket"}, "prefix": {"prefix"}, "path_style": {"path-style"},
	"access_key_id": {"access-key-id"}, "secret_access_key": {"credential-env", "credential-file"}, //nolint:gosec // G101: flag names, not a credential.
}

// newBackupBucket builds "backup bucket".
func (a *app) newBackupBucket() *cobra.Command {
	return group("bucket", "The S3 bucket the server's backups go to",
		`The server's own backups go to one place: a directory on its disks (the
setting backup.directory) or a bucket of an S3 object store, set here.
Everything else is the same for both: the schedule, "nopacs backup run",
"nopacs backup runs" and the setting backup.keep.

Choose a bucket in another account, or at another site, than the storages',
that keeps versions or locks its objects, with credentials that reach the
prefix of the backups alone. Never keep the installation key file in it: a
backup opens with that file, and cannot be opened without it.`,
		a.newBackupBucketShow(), a.newBackupBucketSet(), a.newBackupBucketTest(), a.newBackupBucketDelete())
}

// heldBackupBucket asks for the backup bucket, nil when none is set.
func heldBackupBucket(ctx context.Context, c *client.Client, cmd *cobra.Command) (*v1.GetBackupBucketResponse, error) {
	return call(ctx, c, cmd, func(ctx context.Context) (*v1.GetBackupBucketResponse, error) {
		return c.Backups.GetBackupBucket(ctx, &v1.GetBackupBucketRequest{})
	})
}

// newBackupBucketShow builds "backup bucket show".
func (a *app) newBackupBucketShow() *cobra.Command {
	return &cobra.Command{
		Use:   "show",
		Short: "Show the bucket the server's backups go to",
		Long: `Show the bucket the server's backups go to: its endpoint, name and prefix, and
whether a secret access key is held for it, never the secret. With none set,
the backups go to the directory the setting backup.directory names, or nowhere.
Needs the admin role on the installation.`,
		Example: `  nopacs backup bucket show
  nopacs backup bucket show --json`,
		Args: noArgs,
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := heldBackupBucket(ctx, c, cmd)
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				if res.GetBucket() == nil {
					_, err := fmt.Fprintln(w, `no backup bucket is set; "nopacs backup bucket set" sets one`)
					return err
				}
				return a.backupBucketDetails(w, res.GetBucket())
			})
		}),
	}
}

// newBackupBucketSet builds "backup bucket set".
func (a *app) newBackupBucketSet() *cobra.Command {
	var f storageFlags
	cmd := &cobra.Command{
		Use:   "set [--endpoint URL] [--region R] [--bucket B] [--prefix P] [--access-key-id ID (--credential-env VAR | --credential-file PATH)]",
		Short: "Set or change the bucket the server's backups go to",
		Long: `Set the bucket the server's backups go to, or change the one set: a flag left
out keeps the value held. The first time, --endpoint, --region, --bucket,
--access-key-id and the secret access key are needed.

The endpoint is one the setting storage.s3-endpoints lists. The bucket must
exist, and it and the prefix must lie apart from every tenant's storages. A
directory and a bucket are never both set: set backup.interval to 0 and remove
backup.directory first, then set the bucket and the interval again. Backups made
before in another place stay there; the server no longer counts or removes
them.

The secret access key never comes from the command line, where other users of
this machine and the shell's history could see it: it is read from the
environment variable named by --credential-env or from the private file named
by --credential-file, and held encrypted by the server, which never shows it.
A change of --endpoint or --access-key-id comes with its secret: credentials
given for one store are never sent to another.

--test-only writes, reads back and removes one small object in the bucket and
saves nothing. The change itself tests nothing. Needs the admin role on the
installation.`,
		Example: `  nopacs backup bucket set --endpoint https://s3.eu-central-1.amazonaws.com --region eu-central-1 \
      --bucket nopacs-backups --prefix site-a/ --access-key-id AKIAEXAMPLE --credential-file /etc/nopacs/backup.s3 --test-only
  nopacs backup bucket set --prefix site-b/
  nopacs backup bucket set --access-key-id AKIANEW --credential-env BACKUP_S3_SECRET`,
		Args: noArgs,
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			if !f.given(cmd, "endpoint", "region", "bucket", "prefix", "path-style", "access-key-id", "credential-env", "credential-file") {
				return fault.New(fault.Invalid, `nothing to change: give at least one flag, such as --prefix; "nopacs backup bucket test" tests the bucket held`)
			}
			if f.given(cmd, "access-key-id") != (f.credEnv != "" || f.credFile != "") {
				return fault.New(fault.Invalid, "--access-key-id and its secret access key (--credential-env or --credential-file) change together: give both")
			}
			cred, err := a.readCredential(f.credEnv, f.credFile)
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			held, err := heldBackupBucket(ctx, c, cmd)
			if err != nil {
				return err
			}
			b := &v1.BackupBucket{}
			if held.GetBucket() != nil {
				b = proto.CloneOf(held.GetBucket())
			}
			for flag, set := range map[string]func(){
				"endpoint":      func() { b.Endpoint = f.endpoint },
				"region":        func() { b.Region = f.region },
				"bucket":        func() { b.Bucket = f.bucket },
				"prefix":        func() { b.Prefix = f.prefix },
				"path-style":    func() { b.PathStyle = f.pathStyle },
				"access-key-id": func() { b.AccessKeyId = f.accessKeyID },
			} {
				if cmd.Flags().Changed(flag) {
					set()
				}
			}
			b.SecretAccessKey = cred
			// The request holds the secret; only the response, which never
			// does, is printed.
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.SetBackupBucketResponse, error) {
				return c.Backups.SetBackupBucket(ctx, &v1.SetBackupBucketRequest{Bucket: b, ValidateOnly: f.testOnly})
			})
			if err != nil {
				return err
			}
			if f.testOnly {
				return a.backupBucketTestOut(res, true)
			}
			return messageOut(a, res, func(w io.Writer) error { return a.backupBucketDetails(w, res.GetBucket()) })
		}),
	}
	fl := cmd.Flags()
	setFieldFlags(cmd, "bucket", backupBucketFieldFlags)
	fl.StringVar(&f.endpoint, "endpoint", "", "the store's base URL, one the setting storage.s3-endpoints lists")
	fl.StringVar(&f.region, "region", "", "the region the bucket is in, such as eu-central-1")
	fl.StringVar(&f.bucket, "bucket", "", "the bucket's name; it must exist, the server never makes one")
	fl.StringVar(&f.prefix, "prefix", "", "the prefix every backup's key begins with, ending in \"/\", such as site-a/; empty for the whole bucket")
	fl.BoolVar(&f.pathStyle, "path-style", false, "address the bucket in the URL's path rather than its host name; most stores other than AWS need it")
	fl.StringVar(&f.accessKeyID, "access-key-id", "", "the access key id of the credentials the server uses (it is not a secret)")
	fl.StringVar(&f.credEnv, "credential-env", "", "name of the environment variable that holds the secret access key that goes with --access-key-id")
	fl.StringVar(&f.credFile, "credential-file", "", "path of a file, readable only by you, that holds the secret access key that goes with --access-key-id")
	cmd.MarkFlagsMutuallyExclusive("credential-env", "credential-file")
	addTestOnly(cmd, &f.testOnly, "run the write, read, compare and remove test on the bucket as it would be", true)
	return cmd
}

// newBackupBucketTest builds "backup bucket test".
func (a *app) newBackupBucketTest() *cobra.Command {
	return &cobra.Command{
		Use:   "test",
		Short: "Write, read back, compare and remove one test object in the backup bucket",
		Long: `Test the bucket the server's backups go to, as it is set now: the server
writes one small object of random bytes, reads it back, compares it, removes
it, and reports each step. It touches no backup.

A bucket that fails a step is a result, not an error: the table says which step
failed and why, and the command exits 9 when the store could not be reached and
1 otherwise. Needs the admin role on the installation.`,
		Example: `  nopacs backup bucket test`,
		Args:    noArgs,
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			held, err := heldBackupBucket(ctx, c, cmd)
			if err != nil {
				return err
			}
			if held.GetBucket() == nil {
				return fault.New(fault.NotFound, `no backup bucket is set; "nopacs backup bucket set" sets one`)
			}
			// The bucket held, sent back with no secret, is tested with the
			// secret held.
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.SetBackupBucketResponse, error) {
				return c.Backups.SetBackupBucket(ctx, &v1.SetBackupBucketRequest{Bucket: held.GetBucket(), ValidateOnly: true})
			})
			if err != nil {
				return err
			}
			return a.backupBucketTestOut(res, false)
		}),
	}
}

// newBackupBucketDelete builds "backup bucket delete".
func (a *app) newBackupBucketDelete() *cobra.Command {
	var cf confirmFlags
	cmd := &cobra.Command{
		Use:     "delete [--yes | --dry-run]",
		Aliases: []string{"remove"},
		Short:   "Stop using the backup bucket (nothing in it is deleted)",
		Long: `Remove the backup bucket from the installation's configuration, with the
credentials held for it. Nothing in the bucket is deleted: the backups there
stay, and still restore with the installation key file. It is refused while
backup.interval schedules backups into it: set that to 0 first.

On a terminal the command asks for the word bucket to be typed; --yes skips the
question, and without a terminal --yes is required (exit 2 otherwise, nothing
sent). --dry-run says what it would do and sends nothing. Needs the admin role
on the installation.`,
		Example: `  nopacs backup bucket delete --dry-run
  nopacs backup bucket delete --yes`,
		Args: noArgs,
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			if ok, err := a.gate(cf, "the word", "bucket", "removed",
				"remove the backup bucket and its credentials from the configuration; nothing in the bucket is deleted"); !ok {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.DeleteBackupBucketResponse, error) {
				return c.Backups.DeleteBackupBucket(ctx, &v1.DeleteBackupBucketRequest{})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				_, err := fmt.Fprintln(w, "the backup bucket is removed from the configuration; nothing in it was deleted")
				return err
			})
		}),
	}
	cf.add(cmd)
	return cmd
}

// backupBucketTestOut prints a test of the backup bucket, with the bucket as
// it would be when it is one not saved, and exits 1 when a step failed.
func (a *app) backupBucketTestOut(res *v1.SetBackupBucketResponse, unsaved bool) error {
	const what = "the backup bucket"
	test := res.GetTest()
	if err := messageOut(a, res, func(w io.Writer) error {
		if unsaved {
			if err := testOnlyHeader(w, what); err != nil {
				return err
			}
			if err := a.backupBucketDetails(w, res.GetBucket()); err != nil {
				return err
			}
		}
		return a.storageTestTable(w, test)
	}); err != nil {
		return err
	}
	if !unsaved && !test.GetPassed() {
		return testFailure(storageCause(test), what+" failed its test")
	}
	return testOnlyFailed(test.GetPassed(), storageCause(test), what)
}

// backupBucketDetails lists the backup bucket as labeled values. A bucket
// only tested has no times.
func (a *app) backupBucketDetails(w io.Writer, b *v1.BackupBucket) error {
	held, style := "not set", "host name"
	if b.GetSecretAccessKeySet() {
		held = "set"
	}
	if b.GetPathStyle() {
		style = "path"
	}
	return output.Details(w, a.style(), []output.Pair{
		{Label: "Endpoint", Value: output.Clean(b.GetEndpoint())},
		{Label: "Region", Value: output.Clean(b.GetRegion())},
		{Label: "Bucket", Value: output.Clean(b.GetBucket())},
		{Label: "Prefix", Value: output.Dash(output.Clean(b.GetPrefix()))},
		{Label: "Addressing", Value: style},
		{Label: "Access key id", Value: output.Clean(b.GetAccessKeyId())},
		{Label: "Secret access key", Value: held},
		{Label: "Created", Value: a.whenOr(b.GetCreateTime(), "-")},
		{Label: "Updated", Value: a.whenOr(b.GetUpdateTime(), "-")},
	})
}
