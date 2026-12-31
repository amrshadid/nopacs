// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is the bucket the server's own backups go to: its screen, the
// flow that sets or changes it with the server's test before anything is
// saved, its test as it stands, and its removal.

// backupBucketRef is what the bucket's screen shows: the bucket, nil when
// none is set, and whether it was read.
type backupBucketRef struct {
	bucket *v1.BackupBucket
	read   bool
}

// readBackupBucket asks the server for the backup bucket.
func readBackupBucket(ctx context.Context, cl *client.Client) (*v1.BackupBucket, error) {
	res, err := client.Call(ctx, cl, "backup bucket show", func(ctx context.Context) (*v1.GetBackupBucketResponse, error) {
		return cl.Backups.GetBackupBucket(ctx, &v1.GetBackupBucketRequest{})
	})
	return res.GetBucket(), err
}

// newBackupBucket makes the screen of the backup bucket.
func newBackupBucket(c *ctx) (screen, tea.Cmd) {
	d := detailScreen{base: base{c.newID()}, heading: "Backup bucket", ref: backupBucketRef{}, topic: topicBackup, cmd: "nopacs backup bucket show"}
	d.panels = func(c *ctx, ref any) []panelSpec {
		r, _ := ref.(backupBucketRef)
		return backupBucketPanels(c, r)
	}
	d.refetch = func(c *ctx, owner int, _ any) tea.Cmd {
		cl := c.client
		return c.call(owner, func(ctx context.Context) tea.Msg {
			b, err := readBackupBucket(ctx, cl)
			if err != nil {
				return failMsg{err}
			}
			return detailMsg{ref: backupBucketRef{bucket: b, read: true}}
		})
	}
	d.actions = allowed(c, "", []action{
		{key: "t", help: "test", group: "Test", plain: true, do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return push(newBackupBucketTest(c))
		}},
		{key: "e", help: "change or set", group: "Change", plain: true, do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return newBackupBucketFlow(c)
		}},
		{key: "d", help: "remove", group: "Remove", plain: true, do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return push(newDeleteBackupBucket(c), nil)
		}},
	})
	return fetched(d, nil)
}

// backupBucketPanels say where the backups go and whether a secret is held,
// or, with none set, where they go instead.
func backupBucketPanels(c *ctx, r backupBucketRef) []panelSpec {
	if !r.read {
		return nil
	}
	if r.bucket == nil {
		return []panelSpec{rowsPanel(c, "Where", []pair{{"Bucket", "none is set: the backups go to the directory backup.directory names, or nowhere"}})}
	}
	b := r.bucket
	style, secret := "host name", "not set"
	if b.GetPathStyle() {
		style = "path"
	}
	if b.GetSecretAccessKeySet() {
		secret = "held, sealed; never shown" //nolint:gosec // G101: words for a person, not a credential.
	}
	return []panelSpec{
		rowsPanel(c, "Where", []pair{{"Endpoint", b.GetEndpoint()}, {"Region", b.GetRegion()}, {"Bucket", b.GetBucket()},
			{"Prefix", output.Dash(b.GetPrefix())}, {"Addressing", style}}),
		rowsPanel(c, "Credentials", []pair{{"Access key id", b.GetAccessKeyId()}, {"Secret access key", secret}, {"Changed", whenText(c, b.GetUpdateTime())}}),
	}
}

// newBackupBucketTest makes the screen that tests the bucket as it is set:
// the bucket held, sent back with no secret, is tested with the secret held.
func newBackupBucketTest(c *ctx) (screen, tea.Cmd) {
	return storageTestScreen(c, "Test of the backup bucket", "nopacs backup bucket test", topicBackup,
		func(ctx context.Context, cl *client.Client) (*v1.TestStorageResponse, error) {
			b, err := readBackupBucket(ctx, cl)
			if err != nil {
				return nil, err
			}
			if b == nil {
				return nil, fault.New(fault.NotFound, "no backup bucket is set")
			}
			res, err := setBackupBucket(ctx, cl, "backup bucket test", b, true)
			return res.GetTest(), err
		})
}

// setBackupBucket sends the bucket, only to be tested when validateOnly.
func setBackupBucket(ctx context.Context, cl *client.Client, command string, b *v1.BackupBucket, validateOnly bool) (*v1.SetBackupBucketResponse, error) {
	return client.Call(ctx, cl, command, func(ctx context.Context) (*v1.SetBackupBucketResponse, error) {
		return cl.Backups.SetBackupBucket(ctx, &v1.SetBackupBucketRequest{Bucket: b, ValidateOnly: validateOnly})
	})
}

// newBackupBucketFlow reads the bucket held and the endpoints the
// installation lists, then opens the flow that sets or changes it.
func newBackupBucketFlow(c *ctx) tea.Cmd {
	l := loadScreen{base: base{c.newID()}, heading: "Set the backup bucket", cmd: "nopacs backup bucket set"}
	var held *v1.BackupBucket
	l.build = func(c *ctx, set choiceSet) screen { return openTrial(c, backupBucketSpec(set, held)) }
	cl, want := c.client, choiceWant{s3Endpoints: true, acc: c.acc, loc: c.loc}
	return push(l, c.call(l.id, func(ctx context.Context) tea.Msg {
		b, err := readBackupBucket(ctx, cl)
		if err != nil {
			return failMsg{err}
		}
		set, err := readChoices(ctx, cl, "", want)
		if err != nil {
			return failMsg{err}
		}
		held = b
		return choicesMsg{set: set}
	}))
}

// backupBucketSpec is the trial spec of the backup bucket: its first setting
// when held is nil, else its change.
func backupBucketSpec(set choiceSet, held *v1.BackupBucket) trialSpec {
	s3 := &v1.S3Storage{Endpoint: held.GetEndpoint(), Region: held.GetRegion(), Bucket: held.GetBucket(), Prefix: held.GetPrefix(),
		PathStyle: held.GetPathStyle(), AccessKeyId: held.GetAccessKeyId()}
	spec := trialSpec{
		heading: "Set the backup bucket", noun: "backup bucket", topic: topicBackup, change: held != nil,
		purpose: "The server's own backups go to this bucket, in place of a directory. Choose one in another account or at another site than the storages, that keeps versions or locks its objects, with credentials for this prefix alone. Never keep the installation key file in it.",
		fieldsFor: func(_ *ctx, _ string, prev map[string]string) []formField {
			return withValues(s3Fields(set, s3), prev)
		},
		cmdOf: func(v trialValues, testOnly bool) string {
			words := []string{"nopacs backup bucket set"}
			for _, l := range v.changed {
				switch l {
				case lblSecretKey:
					words = append(words, "--credential-file FILE")
				case lblPathStyle:
					words = append(words, storageFlags[l]+"="+map[string]string{"yes": "true", "no": "false"}[v.get(l)])
				default:
					words = append(words, storageFlags[l], shellArg(clean(v.get(l))))
				}
			}
			if testOnly {
				words = append(words, "--test-only")
			}
			return strings.Join(words, " ")
		},
		test: func(ctx context.Context, cl *client.Client, v trialValues) (trialResult, error) {
			b, err := backupBucketFromValues(v, held)
			if err != nil {
				return trialResult{}, err
			}
			res, err := setBackupBucket(ctx, cl, "backup bucket set", b, true)
			if err != nil {
				return trialResult{}, err
			}
			return storageSteps(res.GetTest()), nil
		},
		save: func(ctx context.Context, cl *client.Client, v trialValues, _, _ string) (string, error) {
			b, err := backupBucketFromValues(v, held)
			if err != nil {
				return "", err
			}
			res, err := setBackupBucket(ctx, cl, "backup bucket set", b, false)
			return res.GetBucket().GetBucket(), err
		},
		land: func(c *ctx, _ string) tea.Cmd { return push(newBackupBucket(c)) },
		undo: func(string) string {
			if held == nil {
				return "nopacs backup bucket delete"
			}
			return "nopacs backup bucket set with the values it had"
		},
	}
	return spec
}

// backupBucketFromValues is the bucket a form's values describe. A new
// endpoint or access key comes with its secret, as the server requires, so a
// form that would be refused is refused here with the reason.
func backupBucketFromValues(v trialValues, held *v1.BackupBucket) (*v1.BackupBucket, error) {
	b := &v1.BackupBucket{}
	if held != nil {
		b = proto.CloneOf(held)
	}
	b.Endpoint, b.Region, b.Bucket, b.Prefix = v.get(lblEndpoint), v.get(lblRegion), v.get(lblBucket), v.get(lblPrefix)
	b.PathStyle, b.AccessKeyId, b.SecretAccessKey = v.get(lblPathStyle) == "yes", v.get(lblAccessKey), v.get(lblSecretKey)
	if b.Endpoint == "" || b.Region == "" || b.Bucket == "" || b.AccessKeyId == "" || (held == nil && b.SecretAccessKey == "") {
		return nil, fault.New(fault.Invalid, "a bucket needs its endpoint, its region, its name and both keys")
	}
	if b.SecretAccessKey == "" && (slices.Contains(v.changed, lblEndpoint) || slices.Contains(v.changed, lblAccessKey)) {
		return nil, fault.New(fault.Invalid, "a new endpoint or access key comes with its secret key: credentials given for one store are never kept for another")
	}
	return b, nil
}

// backupBucketWord is the word typed to confirm the bucket's removal.
const backupBucketWord = "bucket"

// newDeleteBackupBucket asks for a word typed, then removes the bucket from
// the configuration.
func newDeleteBackupBucket(c *ctx) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Stop using the backup bucket",
		intro: []string{
			"This removes the bucket and its sealed credential from the configuration. Nothing in the bucket is deleted: the backups there stay, and still restore with the installation key file. The server refuses while backup.interval schedules backups into it.",
		},
		fields:   []formField{{label: "Type the word", hint: backupBucketWord}},
		want:     backupBucketWord,
		confirms: true,
		verb:     "remove",
		pop:      1,
		refusal:  true,
		cmd:      "nopacs backup bucket delete --yes",
		topic:    topicBackup,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		cl := c.client
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "backup bucket delete", func(ctx context.Context) (*v1.DeleteBackupBucketResponse, error) {
				return cl.Backups.DeleteBackupBucket(ctx, &v1.DeleteBackupBucketRequest{})
			})
			return answer(res, err, func(*v1.DeleteBackupBucketResponse) tea.Msg {
				return actionDoneMsg{note: "the backup bucket is no longer used; undo: nopacs backup bucket set with the settings it had"}
			})
		}), nil
	}
	return f
}
