// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestMain makes the database's extensions in public before any test of the
// package makes a schema of its own (testkit.PostgresExtensions says why):
// on a database that lacked pg_trgm, the tests raced to create it and then
// dropped it with the first schema that held it.
func TestMain(m *testing.M) {
	if base := os.Getenv(testkit.PostgresEnv); base != "" {
		if err := makeExtensions(base); err != nil {
			fmt.Fprintln(os.Stderr, "the test database's extensions cannot be made:", err)
			os.Exit(1)
		}
	}
	os.Exit(m.Run())
}

// makeExtensions runs testkit.PostgresExtensions in the database base names.
func makeExtensions(base string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, base)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.Background()) }()
	_, err = conn.Exec(ctx, testkit.PostgresExtensions)
	return err
}
