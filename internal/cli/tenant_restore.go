// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"strconv"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newTenantRestore builds "tenant restore".
func (a *app) newTenantRestore() *cobra.Command {
	var idempotencyKey, dbEnv, dbFile, tenantID string
	var preview, yes bool
	cmd := &cobra.Command{
		Use:   "restore <name> [--tenant-id ID] [--db-env VAR | --db-file PATH] [--preview | --yes]",
		Short: "Bring back a deleted tenant from the database it left",
		Long: `Register again a tenant "nopacs tenant delete" removed, from the database the
removal left where it was, under the id it had. Its catalog, receivers,
senders, settings, keys for de-identification and its own audit log come back
whole, and nothing else of the installation changes: restoring the
installation's backup, the other way back, rolls back every tenant, key and
setting made since.

The server first checks, and shows, what it found: the tenant's id (from the
removal's entry in the installation's log), the database and its schema
version, and each of the tenant's storages and whether it answers. It refuses
while a tenant has that name, when the database is not that tenant of this
installation (its keys must open under this installation's key file), when
the database's schema is not one this server knows, and when a storage does
not answer or its owner record names another installation, tenant or
generation. Each owner record is then taken one generation further, as
"nopacs tenant reclaim" does, so an export made before the removal is
refused at its import; should the registration then fail, the records stay
one generation further, as the database holds them too, which does no harm.

A SQLite tenant's file is in the data directory, so give nothing more. A
Postgres tenant's address was not kept by the removal: give it again with
--db-env or --db-file, as for "nopacs tenant create"; it must name the
database the removal left.

The removal took the keys' grants on the tenant with it: grant the keys again
("nopacs grant set KEY-ID --tenant NAME --role ROLE"). The grants given
before are in the installation's log: "nopacs audit list --method
AccessService/SetGrant" lists those set on their own, and "--method
AccessService/CreateKey" the keys made with a role on the tenant.

The newest removal of the name is taken. When the name was removed more
than once (a tenant made again under it, then removed), --tenant-id picks an
older one: the tenant_id detail of its entry in "nopacs audit list --method
TenantService/DeleteTenant --json".

A copy of the tenant's database older than its removal left is refused: the
removal's entry keeps where the tenant's own audit log stood, and taking back
an older copy would undo the changes made since without a trace.

--preview shows what was found and changes nothing. On a terminal the command
shows the same and asks for the tenant's name to be typed again; --yes skips
the question, and without a terminal --yes is required.`,
		Example: `  nopacs tenant restore lab1 --preview
  nopacs tenant restore lab1 --yes
  nopacs tenant restore lab2 --db-env LAB2_DB --yes
  nopacs tenant restore lab1 --tenant-id ojhsqo2l2c777x422v5cnopazq --preview`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			name := args[0]
			addr, err := a.readAddress(dbEnv, dbFile)
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			restore := func() error {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.RestoreTenantResponse, error) {
					return c.Tenants.RestoreTenant(ctx, &v1.RestoreTenantRequest{Name: name, DatabaseAddress: addr, IdempotencyKey: idempotencyKey, TenantId: tenantID})
				})
				if err != nil {
					return err
				}
				// The response never holds the address, so it is printed whole.
				if err := messageOut(a, res, func(w io.Writer) error { return a.tenantDetails(w, res.GetTenant()) }); err != nil {
					return err
				}
				a.next("grant its keys again (nopacs grant set KEY-ID --tenant " + word(name) + " --role ROLE): the removal took their grants; nopacs tenant status " + word(name) + " shows the tenant's parts.")
				return nil
			}
			prev, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.RestoreTenantResponse, error) {
				return c.Tenants.RestoreTenant(ctx, &v1.RestoreTenantRequest{Name: name, DatabaseAddress: addr, ValidateOnly: true, TenantId: tenantID})
			})
			// Run again with its idempotency key after a lost answer, the
			// tenant is registered already and the preview is refused for the
			// name taken: the restore itself is sent, and the server answers
			// the tenant the first run restored, or the same refusal when the
			// key made nothing.
			if err != nil && !preview && idempotencyKey != "" && fault.KindOf(err) == fault.Conflict {
				return restore()
			}
			if err != nil {
				return err
			}
			show := func(w io.Writer) error { return a.restoreFound(w, name, prev.GetFound()) }
			if preview {
				if err := messageOut(a, prev, show); err != nil {
					return err
				}
				return restoreBlocked(name, prev.GetFound())
			}
			if !yes && !a.opts.json {
				if err := a.write(show); err != nil {
					return err
				}
			}
			// The preview shows what blocks the restore; asking to confirm
			// one that will be refused wastes the question.
			if err := restoreBlocked(name, prev.GetFound()); err != nil {
				return err
			}
			if err := a.confirmTypedNamed(yes, "the name of tenant", name, "restored",
				fmt.Sprintf("register tenant %q again from the database at %s", output.Clean(name), output.Clean(prev.GetFound().GetDataLocation()))); err != nil {
				return err
			}
			return restore()
		}),
	}
	cmd.Flags().StringVar(&dbEnv, "db-env", "", "name of the environment variable that holds the Postgres address of the tenant's database")
	cmd.Flags().StringVar(&dbFile, "db-file", "", "path of a file that holds the Postgres address of the tenant's database")
	cmd.MarkFlagsMutuallyExclusive("db-env", "db-file")
	cmd.Flags().StringVar(&tenantID, "tenant-id", "", "the id of the removal to take back, when the name was removed more than once (the tenant_id detail of its entry)")
	cmd.Flags().BoolVar(&preview, "preview", false, "show what the restore found, and change nothing")
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask for the tenant's name to be typed again")
	cmd.MarkFlagsMutuallyExclusive("preview", "yes")
	addIdempotencyKeyFlag(cmd, &idempotencyKey)
	return cmd
}

// restoreFound writes what a restore found as labeled lines, then its
// storages as a table.
func (a *app) restoreFound(w io.Writer, name string, f *v1.TenantRestoreFound) error {
	schema := strconv.Itoa(int(f.GetSchemaVersion()))
	if k := f.GetKnownSchemaVersion(); k > f.GetSchemaVersion() {
		schema += " (upgraded to " + strconv.Itoa(int(k)) + " as the tenant opens)"
	}
	if err := output.Details(w, a.style(), []output.Pair{
		{Label: "Tenant", Value: name},
		{Label: "Tenant id", Value: f.GetTenantId()},
		{Label: "Database", Value: databaseText(f.GetDatabaseType())},
		{Label: "Data at", Value: f.GetDataLocation()},
		{Label: "Schema version", Value: schema},
		{Label: "Removed", Value: a.when(f.GetRemoveTime())},
		{Label: "Older copy", Value: f.GetCopyCheck()},
	}); err != nil {
		return err
	}
	if len(f.GetStorages()) == 0 {
		_, err := fmt.Fprintln(w, "\nThe tenant has no storage.")
		return err
	}
	rows := make([][]string, 0, len(f.GetStorages()))
	for _, s := range f.GetStorages() {
		answers, gen := "no", "-"
		if s.GetAnswers() {
			answers = "yes"
		}
		if s.GetOwnerGeneration() > 0 {
			gen = strconv.FormatInt(s.GetOwnerGeneration(), 10)
		}
		rows = append(rows, []string{s.GetName(), answers, gen, output.Dash(s.GetProblem())})
	}
	if _, err := fmt.Fprintln(w); err != nil {
		return err
	}
	return output.Table(w, a.style(), []string{"STORAGE", "ANSWERS", "OWNER GENERATION", "PROBLEM"}, rows)
}

// restoreBlocked returns the error a restore of the tenant named name would
// meet at its first storage with a problem, nil when none has one:
// Unavailable for a storage that does not answer, Precondition for an owner
// record that names another installation, tenant or generation.
func restoreBlocked(name string, f *v1.TenantRestoreFound) error {
	for _, s := range f.GetStorages() {
		if s.GetProblem() == "" {
			continue
		}
		kind := fault.Precondition
		if !s.GetAnswers() {
			kind = fault.Unavailable
		}
		return fault.New(kind, "the tenant "+output.Clean(name)+" is not restored: "+output.Clean(s.GetProblem()))
	}
	return nil
}
