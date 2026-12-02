package tui

import (
	"context"
	"os"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file holds the forms a new tenant is set up with: the tenant itself,
// a storage (a directory or an S3 bucket) and its test, a storage removed;
// the profile versions are in profile_version.go.

// databaseChoices are where a new tenant's database is, in words.
var databaseChoices = []string{"SQLite: a file the server keeps", "Postgres: address in an environment variable", "Postgres: address in a file"}

// newCreateTenant asks for a new tenant's name and where its database is. A
// Postgres address is a secret: it is never typed here, only named by the
// environment variable or the file that holds it, read by this program and
// sent to the server, never shown.
func newCreateTenant(c *ctx) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "New tenant",
		intro: []string{
			"A tenant is one archive inside the installation: its own catalog, storages, receivers, keys' grants and settings.",
			"With SQLite the server keeps the database as a file in its data directory. For Postgres the database and its login must exist; NoPACs makes only the tables.",
		},
		fields: []formField{
			{label: "Name", hint: "1 to 63 lowercase letters, digits and hyphens, starting with a letter, such as lab1"},
			{label: "Database", choices: databaseChoices},
			{label: "Where", hint: "Postgres only: the variable's name, such as LAB2_DB, or the file's path"},
		},
		verb:    "create",
		pop:     1,
		refusal: true,
		cmd:     "nopacs tenant create NAME [--db-env VAR | --db-file PATH]",
		topic:   topicTenants,
	}
	cl := c.client
	getenv := c.getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		name := f.value(0)
		if name == "" {
			return nil, fault.New(fault.Invalid, "give the tenant a name")
		}
		req := &v1.CreateTenantRequest{Name: name, DatabaseType: v1.DatabaseType_DATABASE_TYPE_SQLITE}
		var dbEnv, dbFile string
		switch where := f.value(2); f.fields[1].sel {
		case 1:
			if where == "" {
				return nil, fault.New(fault.Invalid, "name an environment variable of this program that holds the Postgres address")
			}
			dbEnv = where
		case 2:
			if where == "" {
				return nil, fault.New(fault.Invalid, "name the file that holds the Postgres address")
			}
			dbFile = where
		}
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			// Read here, off the program's loop, with the command line's
			// bound: a file is read to 4 KiB and one byte, and never shown.
			addr, err := output.ReadAddress(getenv, dbEnv, dbFile)
			if err != nil {
				return failMsg{err}
			}
			if addr != "" {
				req.DatabaseType, req.DatabaseAddress = v1.DatabaseType_DATABASE_TYPE_POSTGRES, addr
			}
			res, err := client.Call(ctx, cl, "tenant create", func(ctx context.Context) (*v1.CreateTenantResponse, error) {
				return cl.Tenants.CreateTenant(ctx, req)
			})
			return answer(res, err, func(r *v1.CreateTenantResponse) tea.Msg {
				return actionDoneMsg{note: "tenant " + clean(name) + " is " + output.State(r.GetTenant().GetState()) + "; open it to add a storage and a receiver", seek: name}
			})
		}), nil
	}
	return f
}

// storageKinds are the types of storage a person adds.
var storageKinds = []string{"a directory on the server", "an S3 bucket"}

// newCreateStorageFlow reads the installation's directory roots, then opens the
// form that adds a storage.
func newCreateStorageFlow(c *ctx, tenant string) tea.Cmd {
	return withChoices(c, tenant, "Create a storage in "+clean(tenant), storageAddCommand(tenant), choiceWant{dirRoots: true}, func(c *ctx, set choiceSet) screen {
		return newCreateStorage(c, tenant, set)
	})
}

// storageAddCommand is the command that adds a storage.
func storageAddCommand(tenant string) string {
	return "nopacs storage create " + clean(tenant) + " NAME --type dir --root R --path P   (or --type s3 --endpoint URL --bucket B --access-key-id ID --credential-env VAR)"
}

// newCreateStorage is the first step of adding a storage: its name, its type and
// its capacity; the next asks for what that type needs.
func newCreateStorage(c *ctx, tenant string, set choiceSet) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Create a storage in " + clean(tenant),
		intro: []string{
			"A storage is where archived files are kept. A directory lies under one of the roots the installation names; a bucket is any server that speaks the S3 API. The test (write, read, compare, remove) runs right after.",
		},
		fields: []formField{
			{label: "Name", hint: "such as main"},
			{label: "It is", choices: storageKinds},
			{label: "Capacity", hint: "optional: the most it may hold, such as 2TiB"},
		},
		verb:  "next",
		cmd:   storageAddCommand(tenant),
		topic: topicStorages,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if f.value(0) == "" {
			return nil, fault.New(fault.Invalid, "give the storage a name")
		}
		next := newCreateStorageWhere(c, tenant, set, f.value(0), f.fields[1].sel == 0, f.fields[2])
		return func() tea.Msg { return replaceMsg{s: next} }, nil
	}
	return f
}

// newCreateStorageWhere is the second step of adding a storage: for a directory
// its root and path, for a bucket its endpoint, bucket, prefix and keys. The
// name and the kind chosen in the first step are fixed here, in the heading,
// since the fields that follow are the kind's: a storage of another kind or
// name is added from the first step again. The secret access key is drawn as
// stars and leaves the program only in the request. The storage's test opens
// after.
func newCreateStorageWhere(c *ctx, tenant string, set choiceSet, name string, dir bool, capacity formField) screen {
	fields := []formField{capacity}
	kind := storageKinds[1]
	if dir {
		kind = storageKinds[0]
		fields = append(fields,
			choiceOr("Root", set.dirRoots, 0, "the name of a root in storage.directory-roots"),
			formField{label: "Path", hint: "optional: the folder under the root, such as lab1/main"})
	} else {
		fields = append(fields,
			formField{label: "Endpoint", hint: "such as https://s3.example.org"},
			formField{label: "Region", hint: "optional, such as us-east-1"},
			formField{label: "Bucket", hint: "its name"},
			formField{label: "Prefix", hint: "optional, such as lab1/"},
			formField{label: "Path style", choices: []string{"no", "yes"}, hint: "yes for a server that needs the bucket in the path"},
			formField{label: "Access key", hint: "the access key id"},
			formField{label: "Secret key", hint: "the secret access key; drawn as stars, kept sealed on the server", hidden: true})
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Add " + kind + " " + clean(name),
		intro:   []string{"Where the storage is. The test right after writes, reads, compares and removes a small object there. The name and the kind are those of the first step; esc and a again to change them."},
		fields:  fields,
		focus:   1,
		verb:    "add",
		refusal: true,
		cmd:     storageAddCommand(tenant),
		topic:   topicStorages,
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		st, err := storageFromForm(f, name, dir)
		if err != nil {
			return nil, err
		}
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "storage create", func(ctx context.Context) (*v1.CreateStorageResponse, error) {
				return cl.Storages.CreateStorage(ctx, &v1.CreateStorageRequest{Tenant: tenant, Storage: st})
			})
			return answer(res, err, func(r *v1.CreateStorageResponse) tea.Msg { return storageAddedMsg{name: r.GetStorage().GetName()} })
		}), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(storageAddedMsg)
		if !ok {
			return f, nil, false
		}
		ts, cmd := newStorageTest(c, tenant, m.name)
		return f, func() tea.Msg {
			return backMsg{n: 1, reload: true, seek: m.name, note: "storage " + clean(m.name) + " added; its test runs now", then: push(ts, cmd)}
		}, true
	}
	return f
}

// storageAddedMsg is the answer of a storage added.
type storageAddedMsg struct{ name string }

// storageFromForm builds the storage the add form describes, named name, a
// directory when dir and a bucket otherwise.
func storageFromForm(f formScreen, name string, dir bool) (*v1.Storage, error) {
	st := &v1.Storage{Name: name}
	if st.Name == "" {
		return nil, fault.New(fault.Invalid, "give the storage a name")
	}
	if c := f.valueOf("Capacity"); c != "" {
		n, err := settings.ParseSize(c)
		if err != nil {
			return nil, fault.New(fault.Invalid, "the capacity is a size such as 2TiB: "+err.Error())
		}
		st.CapacityBytes = n
	}
	if dir {
		if f.valueOf("Root") == "" {
			return nil, fault.New(fault.Invalid, "a directory storage needs the root it lies under")
		}
		st.Type = &v1.Storage_Directory{Directory: &v1.DirectoryStorage{Root: f.valueOf("Root"), Path: f.valueOf("Path")}}
		return st, nil
	}
	s3 := &v1.S3Storage{Endpoint: f.valueOf("Endpoint"), Region: f.valueOf("Region"), Bucket: f.valueOf("Bucket"), Prefix: f.valueOf("Prefix"),
		PathStyle: f.valueOf("Path style") == "yes", AccessKeyId: f.valueOf("Access key"), SecretAccessKey: f.valueOf("Secret key")}
	if s3.Endpoint == "" || s3.Bucket == "" || s3.AccessKeyId == "" || s3.SecretAccessKey == "" {
		return nil, fault.New(fault.Invalid, "a bucket needs its endpoint, its name and both keys")
	}
	st.Type = &v1.Storage_S3{S3: s3}
	return st, nil
}

// newStorageTest makes the screen that tests a storage: it writes a small
// object, reads it back, compares and removes it, and says which step failed
// and why. A failed step is a result, not an error.
func newStorageTest(c *ctx, tenant, name string) (screen, tea.Cmd) {
	d := detailScreen{base: base{c.newID()}, heading: "Test of storage " + clean(name), ref: (*v1.TestStorageResponse)(nil), loading: true}
	d.topic = topicStorages
	d.cmd = "nopacs storage test " + clean(tenant) + " " + clean(name)
	d.panels = func(c *ctx, ref any) []panelSpec {
		res, _ := ref.(*v1.TestStorageResponse)
		if res == nil {
			return nil
		}
		verdict := "passed: the server can write, read and remove there"
		if !res.GetPassed() {
			verdict = "failed: see the step that failed; the storage is kept, fix it and r tests again"
		}
		ps := []pair{{"Outcome", verdict}}
		for _, r := range res.GetResults() {
			v := output.StorageTestOutcome(r.GetOutcome())
			if r.GetDuration() != nil {
				v += ", " + durationWords(r.GetDuration())
			}
			if r.GetFault() != v1.StorageFault_STORAGE_FAULT_UNSPECIFIED {
				v += ": " + output.StorageFault(r.GetFault())
			}
			ps = append(ps, pair{upperFirst(output.StorageTestStep(r.GetStep())), v})
		}
		return []panelSpec{rowsPanel(c, "Test", ps)}
	}
	cl := c.client
	d.refetch = func(c *ctx, owner int, _ any) tea.Cmd {
		return c.call(owner, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "storage test", func(ctx context.Context) (*v1.TestStorageResponse, error) {
				return cl.Storages.TestStorage(ctx, &v1.TestStorageRequest{Tenant: tenant, Name: name})
			})
			return answer(res, err, func(r *v1.TestStorageResponse) tea.Msg { return detailMsg{ref: r} })
		})
	}
	d.actions = []action{{key: "r", help: "test again", group: "Check", do: func(c *ctx, self screen, _ any) tea.Cmd {
		id := self.sid()
		return func() tea.Msg { return deliverMsg{to: id, msg: reloadMsg{}} }
	}}}
	return d, d.refetch(c, d.id, nil)
}

// newDeleteStorage asks for the storage's name typed, then removes it; the
// server refuses one that holds archived files or that a receiver, a route or
// a replica names.
func newDeleteStorage(c *ctx, tenant, name string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Delete storage " + clean(name),
		intro: []string{
			"This removes the storage's configuration and its sealed credential; no file is deleted from it. The server refuses a storage that holds archived files, or that a receiver, a route or a replica names.",
		},
		fields:   []formField{{label: "Type the name", hint: name}},
		want:     name,
		confirms: true,
		verb:     "remove",
		pop:      1,
		refusal:  true,
		cmd:      "nopacs storage delete " + clean(tenant) + " " + clean(name) + " --yes",
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "storage delete", func(ctx context.Context) (*v1.DeleteStorageResponse, error) {
				return cl.Storages.DeleteStorage(ctx, &v1.DeleteStorageRequest{Tenant: tenant, Name: name})
			})
			return answer(res, err, func(*v1.DeleteStorageResponse) tea.Msg {
				return actionDoneMsg{note: "storage " + clean(name) + " removed"}
			})
		}), nil
	}
	return f
}

// storageActions are the keys of the storages list: add, test and remove, each
// an admin's on the tenant. Adding decides where archived bytes are written,
// which the server refuses a masked key, so it is not offered to one.
func storageActions(c *ctx, tenant string) []action {
	return allowed(c, tenant, []action{
		{key: "a", help: "add", need: v1.Role_ROLE_ADMIN, plain: true, do: func(c *ctx, _ screen, _ any) tea.Cmd { return newCreateStorageFlow(c, tenant) }},
		{key: "t", help: "test", needsRow: true, need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			sr, _ := ref.(storageRef)
			s, cmd := newStorageTest(c, tenant, sr.storage.GetName())
			return push(s, cmd)
		}},
		{key: "d", help: "remove", needsRow: true, need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			sr, _ := ref.(storageRef)
			return push(newDeleteStorage(c, tenant, sr.storage.GetName()), nil)
		}},
	})
}
