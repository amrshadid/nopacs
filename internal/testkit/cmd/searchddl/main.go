// SPDX-License-Identifier: Apache-2.0

// Command searchddl prints the statements that make a tenant's search
// tables for one database, "postgres" or "sqlite": the text the tenant
// schema's search migration holds, written from the registry of searchable
// attributes so the two cannot differ. With "order" after the database it
// prints the text of the order migration instead (search.OrderDDL), with
// "instance" the text of the instance search migration (search.InstanceDDL).
// It is a program for making those files, not part of any binary.
package main

import (
	"fmt"
	"os"

	"github.com/amrshadid/nopacs/internal/search"
)

func main() {
	args := os.Args[1:]
	var which string
	if len(args) == 2 && (args[1] == "order" || args[1] == "instance") {
		which, args = args[1], args[:1]
	}
	var d search.Dialect
	switch {
	case len(args) == 1 && args[0] == "postgres":
		d = search.Postgres
	case len(args) == 1 && args[0] == "sqlite":
		d = search.SQLite
	default:
		fmt.Fprintln(os.Stderr, "usage: searchddl postgres|sqlite [order|instance]")
		os.Exit(2)
	}
	switch which {
	case "order":
		fmt.Print(search.OrderDDL(d))
	case "instance":
		fmt.Print(search.InstanceDDL(d))
	default:
		fmt.Print(search.DDL(d))
	}
}
