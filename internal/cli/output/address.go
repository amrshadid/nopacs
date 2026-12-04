// SPDX-License-Identifier: Apache-2.0

package output

import (
	"io"
	"os"
	"strings"

	"github.com/amrshadid/nopacs/internal/fault"
)

// MaxAddressFile is the contract's limit on a database address, 4 KiB. The
// file is read one byte past it, so a longer one is refused, not cut.
const MaxAddressFile = 4096

// ReadAddress reads a tenant's database address from the environment variable
// named by dbEnv (looked up with getenv, which the caller gives, so this
// package never reads the environment on its own) or from the file named by
// dbFile, and from nowhere else; with neither it returns "". The messages name
// the variable or the file and never show any of the address, which holds a
// password. The command line and the interactive program both read it here,
// so their bounds and words cannot drift apart.
func ReadAddress(getenv func(string) string, dbEnv, dbFile string) (string, error) {
	switch {
	case dbEnv != "":
		v := strings.TrimSpace(getenv(dbEnv))
		if v == "" {
			return "", fault.New(fault.Invalid, "--db-env names "+dbEnv+", which is not set or is empty")
		}
		if len(v) > MaxAddressFile {
			return "", fault.New(fault.Invalid, dbEnv+" holds an address longer than 4 KiB")
		}
		return v, nil
	case dbFile != "":
		f, err := os.Open(dbFile) // #nosec G304 -- the path is the person's own --db-file
		if err != nil {
			return "", fault.Wrap(fault.Invalid, err, "cannot read --db-file "+dbFile)
		}
		defer func() { _ = f.Close() }()
		b, err := io.ReadAll(io.LimitReader(f, MaxAddressFile+1))
		if err != nil {
			return "", fault.Wrap(fault.Invalid, err, "cannot read --db-file "+dbFile)
		}
		if len(b) > MaxAddressFile {
			return "", fault.New(fault.Invalid, dbFile+" holds an address longer than 4 KiB")
		}
		v := strings.TrimSpace(string(b))
		if v == "" {
			return "", fault.New(fault.Invalid, "--db-file "+dbFile+" is empty")
		}
		return v, nil
	}
	return "", nil
}
