// SPDX-License-Identifier: Apache-2.0

// Command searchddl prints the statements that make a tenant's search
// tables for one database, "postgres" or "sqlite": the text the tenant
// schema's search migration holds, written from the registry of searchable
// attributes so the two cannot differ. With "order" after the database it
// prints the text of the order migration instead (search.OrderDDL). It is a
// program for making those files, not part of any binary.
package main

import (
	"fmt"
	"os"

	"github.com/amrshadid/nopacs/internal/search"
)

func main() {
	args := os.Args[1:]
	order := len(args) == 2 && args[1] == "order"
	if order {
		args = args[:1]
	}
	var d search.Dialect
	switch {
	case len(args) == 1 && args[0] == "postgres":
		d = search.Postgres
	case len(args) == 1 && args[0] == "sqlite":
		d = search.SQLite
	default:
		fmt.Fprintln(os.Stderr, "usage: searchddl postgres|sqlite [order]")
		os.Exit(2)
	}
	if order {
		fmt.Print(search.OrderDDL(d))
		return
	}
	fmt.Print(search.DDL(d))
}
