// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/randid"
)

// This file holds the flow that adds and changes a storage: the fields of a
// directory or an S3 bucket, the test the server runs on the storage as it
// would be (write, read, compare, remove) before anything is saved, the save
// and the storage's own screen to land on. The flow itself is the trial flow's.

// The two types of storage, as the first field's words.
const (
	storageDir = "directory"
	storageS3  = "S3 bucket"
)

// storageTypeWords are the types a person adds, in the first field.
var storageTypeWords = []string{storageDir, storageS3}

// The labels of a storage form's fields.
const (
	lblName      = "Name"
	lblCapacity  = "Capacity"
	lblPath      = "Path"
	lblEndpoint  = "Endpoint"
	lblRegion    = "Region"
	lblBucket    = "Bucket"
	lblPrefix    = "Prefix"
	lblPathStyle = "Path style"
	lblAccessKey = "Access key"
	lblSecretKey = "Secret key"
)

// storagePaths are the update-mask path of each field a change may name.
var storagePaths = map[string]string{
	lblCapacity: "capacity_bytes", lblRoot: "directory.root", lblPath: "directory.path",
	lblEndpoint: "s3.endpoint", lblRegion: "s3.region", lblBucket: "s3.bucket", lblPrefix: "s3.prefix",
	lblPathStyle: "s3.path_style", lblAccessKey: "s3.access_key_id", lblSecretKey: "s3.secret_access_key",
}

// storageChoices reads what a storage form offers: the installation's
// directory roots and S3 endpoints.
var storageChoices = choiceWant{dirRoots: true, s3Endpoints: true}

// newCreateStorageFlow reads the installation's directory roots and S3
// endpoints, then opens the flow that adds a storage.
func newCreateStorageFlow(c *ctx, tenant string) tea.Cmd {
	return withChoices(c, tenant, "Add a storage to "+clean(tenant), storageCommand(tenant, "NAME", storageDir, nil, true), storageChoices,
		func(c *ctx, set choiceSet) screen { return openTrial(c, storageSpec(tenant, set, nil)) })
}

// newEditStorageFlow reads the storage as it is now, with its etag, and the
// choices of the form, then opens the flow that changes it: a person who
// opened the change from a stale row still changes what is there now.
func newEditStorageFlow(c *ctx, tenant, name string) tea.Cmd {
	want := storageChoices
	want.storages = true
	return withChoices(c, tenant, "Change storage "+clean(name), storageCommand(tenant, name, "", nil, true), want,
		func(c *ctx, set choiceSet) screen {
			for _, st := range set.storageList {
				if st.GetName() == name {
					return openTrial(c, storageSpec(tenant, set, st))
				}
			}
			return noticeScreen{base: base{c.newID()}, heading: "Change storage " + clean(name),
				lines: []string{"The tenant has no storage with this name now: it was removed."}}
		})
}

// storageCommand is the command that does what the flow does: the storage's
// type, its place, and --test-only while testing. A secret is never in it:
// the command names a file the secret is read from.
func storageCommand(tenant, name, typ string, v map[string]string, testOnly bool) string {
	words := []string{"nopacs storage", "create", clean(tenant), clean(name)}
	arg := func(flag, label string) {
		if x := clean(v[label]); x != "" {
			words = append(words, flag, x)
		}
	}
	switch typ {
	case storageDir:
		words = append(words, "--type dir")
		arg("--root", lblRoot)
		arg("--path", lblPath)
	case storageS3:
		words = append(words, "--type s3")
		arg("--endpoint", lblEndpoint)
		arg("--region", lblRegion)
		arg("--bucket", lblBucket)
		arg("--prefix", lblPrefix)
		if v[lblPathStyle] == "yes" {
			words = append(words, "--path-style")
		}
		arg("--access-key-id", lblAccessKey)
		words = append(words, "--credential-file FILE")
	default:
		words[1] = "update"
	}
	arg("--capacity", lblCapacity)
	if testOnly {
		words = append(words, "--test-only")
	}
	return strings.Join(words, " ")
}

// storageSpec is the trial spec of a storage: an add when st is nil, else the
// change of st.
func storageSpec(tenant string, set choiceSet, st *v1.Storage) trialSpec {
	fresh := st == nil
	typ := storageDir
	name := st.GetName()
	if st.GetS3() != nil {
		typ = storageS3
	}
	spec := trialSpec{
		heading: "Add a storage to " + clean(tenant), noun: "storage", topic: topicStorages,
		purpose: "A storage is where the archive's bytes live: a directory or an S3 bucket. Receivers write to it.",
		fieldsFor: func(_ *ctx, typ string, prev map[string]string) []formField {
			return withValues(storageFields(set, typ, st), prev)
		},
		cmdOf: func(v trialValues, testOnly bool) string {
			if st == nil {
				return storageCommand(tenant, orWords(v.get(lblName), "NAME"), v.typ, v.vals, testOnly)
			}
			words := []string{"nopacs storage update", clean(tenant), clean(name)}
			for _, l := range v.changed {
				if l == lblSecretKey {
					words = append(words, "--credential-file FILE")
				} else if flag := storageFlags[l]; flag != "" && l != lblPathStyle {
					words = append(words, flag, clean(v.get(l)))
				} else if flag != "" {
					words = append(words, flag+"="+map[string]string{"yes": "true", "no": "false"}[v.get(l)])
				}
			}
			if testOnly {
				words = append(words, "--test-only")
			} else if st.GetEtag() != "" {
				words = append(words, "--if-match", st.GetEtag())
			}
			return strings.Join(words, " ")
		},
		test: func(ctx context.Context, cl *client.Client, v trialValues) (trialResult, error) {
			next, paths, err := storageFromValues(v, st)
			if err != nil {
				return trialResult{}, err
			}
			var test *v1.TestStorageResponse
			if st == nil {
				res, err := client.Call(ctx, cl, "storage create", func(ctx context.Context) (*v1.CreateStorageResponse, error) {
					return cl.Storages.CreateStorage(ctx, &v1.CreateStorageRequest{Tenant: tenant, Storage: next, ValidateOnly: true})
				})
				if err != nil {
					return trialResult{}, err
				}
				test = res.GetTest()
			} else {
				res, err := client.Call(ctx, cl, "storage update", func(ctx context.Context) (*v1.UpdateStorageResponse, error) {
					return cl.Storages.UpdateStorage(ctx, &v1.UpdateStorageRequest{Tenant: tenant, Storage: next, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths}, ValidateOnly: true})
				})
				if err != nil {
					return trialResult{}, err
				}
				test = res.GetTest()
			}
			return storageSteps(test), nil
		},
		save: func(ctx context.Context, cl *client.Client, v trialValues, etag, idemKey string) (string, error) {
			next, paths, err := storageFromValues(v, st)
			if err != nil {
				return "", err
			}
			if st == nil {
				res, err := client.Call(ctx, cl, "storage create", func(ctx context.Context) (*v1.CreateStorageResponse, error) {
					return cl.Storages.CreateStorage(ctx, &v1.CreateStorageRequest{Tenant: tenant, Storage: next, IdempotencyKey: idemKey})
				})
				return res.GetStorage().GetName(), err
			}
			_, err = client.Call(ctx, cl, "storage update", func(ctx context.Context) (*v1.UpdateStorageResponse, error) {
				return cl.Storages.UpdateStorage(ctx, &v1.UpdateStorageRequest{Tenant: tenant, Storage: next, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths}, Etag: etag})
			})
			return name, err
		},
		land: func(c *ctx, ref string) tea.Cmd { return landStorage(c, tenant, ref) },
		undo: func(ref string) string {
			if fresh {
				return "nopacs storage delete " + clean(tenant) + " " + clean(ref) + ", while it holds nothing"
			}
			return "nopacs storage update " + clean(tenant) + " " + clean(ref) + " with the values it had"
		},
	}
	if st != nil {
		spec.heading, spec.change, spec.typ, spec.etag = "Change storage "+clean(name), true, typ, st.GetEtag()
		spec.reread = func(c *ctx) tea.Cmd { return newEditStorageFlow(c, tenant, name) }
	} else {
		spec.types = storageTypeWords
	}
	return spec
}

// storageFlags are the flag of each field on the command line.
var storageFlags = map[string]string{
	lblCapacity: "--capacity", lblRoot: "--root", lblPath: "--path", lblEndpoint: "--endpoint", lblRegion: "--region",
	lblBucket: "--bucket", lblPrefix: "--prefix", lblPathStyle: "--path-style", lblAccessKey: "--access-key-id",
}

// storageFields are the fields of one type of storage, filled from st when it
// is a change. The name of an existing storage is not a field: it is fixed.
func storageFields(set choiceSet, typ string, st *v1.Storage) []formField {
	var fs []formField
	if st == nil {
		fs = append(fs, formField{label: lblName, hint: "1 to 63 lowercase letters, digits and hyphens, such as main"})
	}
	text := func(label, hint, value string) formField {
		return formField{label: label, hint: hint, in: field{}.set(value)}
	}
	if typ == storageDir {
		d := st.GetDirectory()
		roots := make([]pickItem, len(set.dirRoots))
		for i, r := range set.dirRoots {
			roots[i] = pickItem{word: r, desc: "a directory root of the installation"}
		}
		fs = append(fs, pickerField(lblRoot, "a root the installation names (storage.directory-roots)", "root", roots, d.GetRoot()),
			text(lblPath, "optional: the folder under the root, such as lab1/main", d.GetPath()))
	} else {
		fs = append(fs, s3Fields(set, st.GetS3())...)
	}
	capacity := ""
	if st.GetCapacityBytes() > 0 {
		capacity = settings.FormatSize(st.GetCapacityBytes())
	}
	return append(fs, text(lblCapacity, "optional: the most it may hold, such as 2TiB", capacity))
}

// s3Fields are the fields that say where a bucket is and which credentials
// reach it, filled from s3 when it is a change.
func s3Fields(set choiceSet, s3 *v1.S3Storage) []formField {
	text := func(label, hint, value string) formField {
		return formField{label: label, hint: hint, in: field{}.set(value)}
	}
	endpoint := text(lblEndpoint, "such as https://s3.example.org", s3.GetEndpoint())
	if len(set.endpoints) > 0 {
		endpoint = pickerField(lblEndpoint, "one the installation lists (storage.s3-endpoints)", "endpoint", set.endpoints, s3.GetEndpoint())
	}
	style := 0
	if s3.GetPathStyle() {
		style = 1
	}
	return []formField{endpoint, text(lblRegion, "optional, such as us-east-1", s3.GetRegion()), text(lblBucket, "its name", s3.GetBucket()),
		text(lblPrefix, "optional, such as lab1/", s3.GetPrefix()),
		formField{label: lblPathStyle, choices: []string{"no", "yes"}, sel: style, hint: "yes for a store that needs the bucket in the path"},
		text(lblAccessKey, "the access key id", s3.GetAccessKeyId()),
		formField{label: lblSecretKey, hidden: true, hint: "drawn as stars, kept sealed on the server; the command line reads it from a file"}}
}

// storageFromValues is the storage a form's values describe and, for a change,
// the update-mask paths of what the person changed. A secret key changes with
// the access key, and a new endpoint or access key comes with its secret, as
// the server requires, so a form that would be refused is refused here with
// the reason.
func storageFromValues(v trialValues, st *v1.Storage) (*v1.Storage, []string, error) {
	out := &v1.Storage{Name: st.GetName()}
	if st == nil {
		out.Name = v.get(lblName)
		if out.Name == "" {
			return nil, nil, fault.New(fault.Invalid, "give the storage a name")
		}
	}
	if c := v.get(lblCapacity); c != "" {
		n, err := settings.ParseSize(c)
		if err != nil {
			return nil, nil, fault.New(fault.Invalid, "the capacity is a size such as 2TiB: "+err.Error())
		}
		out.CapacityBytes = n
	}
	if v.typ == storageDir {
		if v.get(lblRoot) == "" {
			return nil, nil, fault.New(fault.Invalid, "a directory storage needs the root it lies under")
		}
		out.Type = &v1.Storage_Directory{Directory: &v1.DirectoryStorage{Root: v.get(lblRoot), Path: v.get(lblPath)}}
	} else {
		s3 := &v1.S3Storage{Endpoint: v.get(lblEndpoint), Region: v.get(lblRegion), Bucket: v.get(lblBucket), Prefix: v.get(lblPrefix),
			PathStyle: v.get(lblPathStyle) == "yes", AccessKeyId: v.get(lblAccessKey), SecretAccessKey: v.get(lblSecretKey)}
		if st == nil && (s3.Endpoint == "" || s3.Bucket == "" || s3.AccessKeyId == "" || s3.SecretAccessKey == "") {
			return nil, nil, fault.New(fault.Invalid, "a bucket needs its endpoint, its name and both keys")
		}
		out.Type = &v1.Storage_S3{S3: s3}
	}
	if st == nil {
		return out, nil, nil
	}
	var paths []string
	for _, l := range v.changed {
		if p, ok := storagePaths[l]; ok && l != lblSecretKey && l != lblAccessKey {
			paths = append(paths, p)
		}
	}
	secret, access := slices.Contains(v.changed, lblSecretKey), slices.Contains(v.changed, lblAccessKey)
	switch {
	case secret:
		paths = append(paths, "s3.access_key_id", "s3.secret_access_key")
	case access:
		return nil, nil, fault.New(fault.Invalid, "a new access key comes with its secret key: type the secret key too")
	case slices.Contains(paths, "s3.endpoint"):
		return nil, nil, fault.New(fault.Invalid, "a new endpoint comes with the access key and its secret key: credentials given for one store are never kept for another")
	}
	if len(paths) == 0 {
		return nil, nil, fault.New(fault.Invalid, "nothing changed: change a value, or esc")
	}
	return out, paths, nil
}

// storageStepWords say what each step of a storage's test did, for a step
// that passed.
var storageStepWords = map[v1.StorageTestStep]string{
	v1.StorageTestStep_STORAGE_TEST_STEP_WRITE:   "wrote a small test object",
	v1.StorageTestStep_STORAGE_TEST_STEP_READ:    "read it back",
	v1.StorageTestStep_STORAGE_TEST_STEP_COMPARE: "it equals what was written",
	v1.StorageTestStep_STORAGE_TEST_STEP_REMOVE:  "removed it",
}

// storageSteps is the server's test of a storage as the steps panel draws it:
// each step with how it ended, the fault of a failed one in the server's
// words, and the time it took. A failed removal says the test object may still
// be there, so a person looks for it.
func storageSteps(res *v1.TestStorageResponse) trialResult {
	var out trialResult
	for _, r := range res.GetResults() {
		step := trialStep{name: output.StorageTestStep(r.GetStep()), took: r.GetDuration().AsDuration()}
		switch r.GetOutcome() {
		case v1.StorageTestOutcome_STORAGE_TEST_OUTCOME_PASSED:
			step.outcome, step.phrase = stepPassed, storageStepWords[r.GetStep()]
		case v1.StorageTestOutcome_STORAGE_TEST_OUTCOME_FAILED:
			step.outcome, step.phrase = stepFailed, "failed"
			if f := r.GetFault(); f != v1.StorageFault_STORAGE_FAULT_UNSPECIFIED {
				step.phrase += ": " + output.StorageFault(f)
			}
			if r.GetStep() == v1.StorageTestStep_STORAGE_TEST_STEP_REMOVE {
				out.warnings = append(out.warnings, "the removal failed: the test object may still be on the storage")
			}
		default:
			step.outcome, step.phrase = stepSkipped, "not reached"
		}
		out.steps = append(out.steps, step)
	}
	return out
}

// openTrial opens the trial flow of a spec as the screen that replaces the
// loader which read its choices.
func openTrial(c *ctx, spec trialSpec) screen {
	fl := trialFlow{spec: spec}
	if !spec.change {
		fl.idemKey = randid.Base32(10)
	}
	f := fl.form(c)
	fl.initial = formValues(f)
	return fl.bind(f)
}

// withValues puts the values of prev, by label, into the fields that have
// them, so a change of type keeps what still applies.
func withValues(fields []formField, prev map[string]string) []formField {
	out := slices.Clone(fields)
	for i := range out {
		if v, ok := prev[out[i].label]; ok {
			setFieldValue(&out[i], v)
		}
	}
	return out
}

// setFieldValue puts a value into a field: the text of a text field, the word
// of a choice or a picker when it is among them, the words marked of a set.
func setFieldValue(fld *formField, v string) {
	switch {
	case fld.multi:
		want := commaList(v)
		fld.picked = make([]bool, len(fld.choices))
		for i, w := range fld.choices {
			fld.picked[i] = slices.Contains(want, w)
		}
	case fld.pick != nil || len(fld.choices) > 0:
		i := slices.Index(fld.choices, v)
		if i < 0 && v != "" && fld.pick != nil && fld.pick.typed != nil {
			// A picker that takes a typed word keeps the one typed before,
			// as picking it would have.
			fld.choices = append(slices.Clone(fld.choices), v)
			fld.descs = append(slices.Clone(fld.descs), "typed")
			i = len(fld.choices) - 1
		}
		if i >= 0 {
			fld.sel = i
		}
	default:
		fld.in = fld.in.set(v)
	}
}

// noticeScreen is a screen of a few lines and one way out, for what a flow
// found instead of its form.
type noticeScreen struct {
	base
	heading string
	lines   []string
}

// title is the heading.
func (n noticeScreen) title(*ctx) string { return n.heading }

// helpTopic is empty: the notice explains itself.
func (noticeScreen) helpTopic() topic { return "" }

// editing is false.
func (noticeScreen) editing() bool { return false }

// keys lists the one key.
func (noticeScreen) keys() []keyHelp { return []keyHelp{{"esc", "back"}} }

// update leaves on esc or enter.
func (n noticeScreen) update(_ *ctx, msg tea.Msg) (screen, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok && (k.String() == "esc" || k.String() == "enter") {
		return n, back(true, "")
	}
	return n, nil
}

// view draws the lines.
func (n noticeScreen) view(c *ctx) []string {
	var out []string
	for _, l := range n.lines {
		out = append(out, wrap(clean(l), c.w)...)
	}
	return out
}
