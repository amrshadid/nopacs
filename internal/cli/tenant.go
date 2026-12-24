// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// when writes a timestamp in the zone times are shown in, with its offset.
func (a *app) when(ts *timestamppb.Timestamp) string {
	return output.Time(ts, a.env.Location)
}

// whenOr is when with a word for an absent time, such as "never".
func (a *app) whenOr(ts *timestamppb.Timestamp, absent string) string {
	if ts == nil {
		return absent
	}
	return a.when(ts)
}

// newTenant builds the tenant noun.
func (a *app) newTenant() *cobra.Command {
	return group("tenant", "Create, list, show, watch, delete, restore and hand off tenants",
		`A tenant is an independent archive inside an installation, with its own
database. These commands need the admin role on the installation, except list
and show, which need the reader role, and status and watch, which need the
reader role on the tenant. A deleted tenant comes back by restore while the
database it left is there. A tenant moves to another installation by export
there and import here; reclaim is the local operator's, and import is a
command of nopacs-server, run on the machine that holds the data directory.`,
		a.newTenantCreate(), a.newTenantList(), a.newTenantShow(), a.newTenantStatus(), a.newWatch(), a.newTenantDelete(),
		a.newTenantRestore(), a.newTenantExport(), a.newTenantReclaim(), moved("import", "nopacs-server tenant import"))
}

// tenantDetails writes one tenant as labeled lines.
func (a *app) tenantDetails(w io.Writer, t *v1.Tenant) error {
	pairs := []output.Pair{
		{Label: "Name", Value: t.GetName()},
		{Label: "Database", Value: databaseText(t.GetDatabaseType())},
		{Label: "State", Value: stateText(t.GetState())},
	}
	if t.GetStateReason() != "" {
		pairs = append(pairs, output.Pair{Label: "Reason", Value: t.GetStateReason()})
	}
	if t.GetStateTime() != nil {
		// When the server's current view of the state began; absent while
		// the server holds no view of the tenant yet.
		pairs = append(pairs, output.Pair{Label: "Since", Value: a.when(t.GetStateTime())})
	}
	pairs = append(pairs, output.Pair{Label: "Created", Value: a.when(t.GetCreateTime())})
	return output.Details(w, a.style(), append(pairs, quotaPairs(t.GetQuota())...))
}

// quotaPairs returns the labeled lines of a tenant's storage quota: its use
// against its bounds, what its purges will give back, and its warning;
// none when the server sent no quota.
func quotaPairs(q *v1.TenantQuota) []output.Pair {
	if q == nil {
		return nil
	}
	pairs := []output.Pair{{Label: "Quota", Value: output.Quota(q)}}
	if purge := output.QuotaPurge(q); purge != "" {
		pairs = append(pairs, output.Pair{Label: "To purge", Value: purge})
	}
	if warn := output.QuotaWarning(q); warn != "" {
		pairs = append(pairs, output.Pair{Label: "Warning", Value: warn})
	}
	return pairs
}

// newTenantCreate builds "tenant create".
func (a *app) newTenantCreate() *cobra.Command {
	var idempotencyKey string
	var existsOk bool
	var dbEnv, dbFile string
	cmd := &cobra.Command{
		Use:   "create <name> [--db-env VAR | --db-file PATH]",
		Short: "Create a tenant",
		Long: `Create a tenant and make its tables in its database.

With neither --db-env nor --db-file the tenant is a SQLite database, a file the
server places in its data directory. For a Postgres tenant, name the
environment variable or the file that holds the database's address (a
connection URI with its login and password). The address is a secret, so it is
never an argument: it is read from the variable or the file, sent to the server
over the connection, and never printed. The database and its login must exist
before this command runs; nopacs makes only the tables.

A tenant's name is 1 to 63 lowercase letters, digits and hyphens, starting with
a letter. It is used in paths on the server, so nothing else is accepted.

A tenant is never created over data that is already there. When its database
location already holds a tenant's database (the file a deleted tenant of the
same name left, or a Postgres schema another tenant or the master uses), or its
incoming area or TLS directory holds files a deleted tenant left, the command is
refused (exit 5, reason TENANT_DATA_LEFT) and names the place. A deleted tenant
itself comes back with "nopacs tenant restore"; to use its name for a new
tenant instead, move its data aside first. A database another tenant or the
master uses is left alone: give the new tenant a database or schema of its own.`,
		Example: `  nopacs tenant create lab1
  export LAB2_DB="$(cat /etc/nopacs/lab2.dsn)"
  nopacs tenant create lab2 --db-env LAB2_DB
  nopacs tenant create lab3 --db-file /etc/nopacs/lab3.dsn`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			req := &v1.CreateTenantRequest{IdempotencyKey: idempotencyKey, Name: args[0], DatabaseType: v1.DatabaseType_DATABASE_TYPE_SQLITE}
			addr, err := a.readAddress(dbEnv, dbFile)
			if err != nil {
				return err
			}
			if addr != "" {
				req.DatabaseType = v1.DatabaseType_DATABASE_TYPE_POSTGRES
				req.DatabaseAddress = addr
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.CreateTenantResponse, error) {
				return c.Tenants.CreateTenant(ctx, req)
			})
			res, err = existsOK(ctx, cmd, res, err, existsOk, req, func(ctx context.Context) (*v1.CreateTenantResponse, *v1.Tenant, error) {
				got, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetTenantResponse, error) {
					return c.Tenants.GetTenant(ctx, &v1.GetTenantRequest{Name: args[0]})
				})
				return &v1.CreateTenantResponse{Tenant: got.GetTenant()}, got.GetTenant(), err
			})
			if err != nil {
				return err
			}
			// The response never holds the address, so it is safe to print
			// whole; the request, which does, is not printed.
			if err := messageOut(a, res, func(w io.Writer) error { return a.tenantDetails(w, res.GetTenant()) }); err != nil {
				return err
			}
			a.next(nextAfterTenant(res.GetTenant().GetName()))
			return nil
		}),
	}
	setFieldFlags(cmd, "", fieldFlags{"database_address": {"db-env", "db-file"}})
	cmd.Flags().StringVar(&dbEnv, "db-env", "", "name of the environment variable that holds the Postgres address of the tenant's database")
	cmd.Flags().StringVar(&dbFile, "db-file", "", "path of a file that holds the Postgres address of the tenant's database")
	cmd.MarkFlagsMutuallyExclusive("db-env", "db-file")
	addIdempotencyKeyFlag(cmd, &idempotencyKey)
	addExistsOK(cmd, &existsOk, "the database address")
	return cmd
}

// newTenantList builds "tenant list".
func (a *app) newTenantList() *cobra.Command {
	var l listFlags
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the tenants this caller may see",
		Long: `List tenants ordered by name: every tenant for a reader or more on the
installation and for the local operator, otherwise only the tenants the key
holds a grant on. A tenant whose database is down is listed with its state and
the reason.`,
		Example: `  nopacs tenant list
  nopacs tenant list --all --json`,
		Args: exactArgs(0),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			if err := l.check(); err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			tenants, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]*v1.Tenant, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListTenantsResponse, error) {
					return c.Tenants.ListTenants(ctx, &v1.ListTenantsRequest{PageSize: size, PageToken: token})
				})
				if err != nil {
					return nil, "", err
				}
				return res.GetTenants(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			return listOut(a, "tenants", tenants, more, func() error {
				withReason := false
				for _, t := range tenants {
					withReason = withReason || t.GetStateReason() != ""
				}
				header := []string{"NAME", "DATABASE", "STATE", "CREATED"}
				if withReason {
					header = append(header, "REASON")
				}
				rows := make([][]string, 0, len(tenants))
				for _, t := range tenants {
					row := []string{t.GetName(), databaseText(t.GetDatabaseType()), stateText(t.GetState()), a.when(t.GetCreateTime())}
					if withReason {
						row = append(row, output.Dash(t.GetStateReason()))
					}
					rows = append(rows, row)
				}
				return a.write(func(w io.Writer) error { return output.Table(w, a.style(), header, rows) })
			})
		}),
	}
	l.add(cmd)
	return cmd
}

// newTenantShow builds "tenant show".
func (a *app) newTenantShow() *cobra.Command {
	return &cobra.Command{
		Use:   "show <name>",
		Short: "Show one tenant, whatever its state",
		Long: `Show one tenant from the master database: its database type, its state and,
when it is not ready, why. It answers even when the tenant's own database is
down. When that database answers, it also shows what the tenant holds against
its storage quota (quota.bytes, quota.instances) and where that stands.`,
		Example: `  nopacs tenant show lab1`,
		Args:    exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetTenantResponse, error) {
				return c.Tenants.GetTenant(ctx, &v1.GetTenantRequest{Name: args[0]})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error { return a.tenantDetails(w, res.GetTenant()) })
		}),
	}
}

// newTenantDelete builds "tenant delete".
func (a *app) newTenantDelete() *cobra.Command {
	var cf confirmFlags
	cmd := &cobra.Command{
		Use:     "delete <name> [--yes | --dry-run]",
		Aliases: []string{"remove"},
		Short:   "Unregister a tenant (its data is left where it is)",
		Long: `Unregister a tenant. This removes the tenant's registration and the keys'
grants on it, and nothing else: its SQLite file or its Postgres tables stay
where they are, and the command says where; its incoming area and TLS files
stay in the data directory; and every file on its storages stays where it is.
No command erases a deleted tenant's data today: erase it by hand, with the
storage's own tools (remove the storage's directory, or the objects under its
bucket's prefix), the database file or schema, and the tenant's directories
under incoming/ and tls/, once you are sure it is not wanted back.

While its database is there, "nopacs tenant restore" brings the tenant back,
whole and under the id it had; its keys' grants must be given again. Creating
a tenant of the same name does not bring it back, and is refused while its
data, its incoming area's files or its TLS files are there, so a new tenant
never takes them over. Move them aside to keep them and use the name again.

On a terminal the command asks for the tenant's name to be typed again; --yes
skips the question, and without a terminal --yes is required (exit 2
otherwise, nothing sent). --dry-run says what it would do and sends nothing.`,
		Example: `  nopacs tenant delete lab1 --dry-run
  nopacs tenant delete lab1 --yes`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if ok, err := a.gate(cf, "the name of tenant", args[0], "removed",
				fmt.Sprintf("unregister tenant %q and remove its keys' grants; its database and its storages' files stay where they are", output.Clean(args[0]))); !ok {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			// The name is sent twice, as the contract requires, so a name
			// that was altered on the way refuses instead of removing
			// another tenant.
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.DeleteTenantResponse, error) {
				return c.Tenants.DeleteTenant(ctx, &v1.DeleteTenantRequest{Name: args[0], ConfirmName: args[0]})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				if err := output.Details(w, a.style(), []output.Pair{
					{Label: "Tenant", Value: args[0] + " unregistered; no data was deleted"},
					{Label: "Database", Value: databaseText(res.GetDatabaseType())},
					{Label: "Data left at", Value: res.GetDataLocation()},
				}); err != nil {
					return err
				}
				a.next("nopacs tenant restore " + word(args[0]) + " brings it back while its database is there; its keys' grants are gone and are given again after.")
				return nil
			})
		}),
	}
	cf.add(cmd)
	return cmd
}
