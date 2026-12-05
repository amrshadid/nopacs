// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"io"

	"github.com/amrshadid/nopacs/internal/cli/newfile"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// checkKeyOut refuses an --out a new key could not be saved to, before the
// key is made: with --json, whose document would carry the secret anyway, and,
// unless replace, a name where something is already. "> file" is no way to
// save a key over the file a command reads its key from: the shell empties
// the file before the command reads it, and the key it held is lost.
func (a *app) checkKeyOut(out string, replace bool) error {
	switch {
	case out == "":
		return nil
	case a.opts.json:
		return fault.New(fault.Invalid, "--out writes the key alone to a file; --json writes the whole answer, the key in it, to standard output: use one")
	case replace:
		return nil
	}
	return newfile.Absent(out, "key")
}

// saveKey writes secret, alone on its line, to a new file out that only its
// owner can read (on Windows too). With replace, a file at out is replaced
// only once the new one is whole, by a rename, so it is never left empty or
// cut: a key rotated into the file it was read from. A key that cannot be
// saved is printed on standard output instead, since the server cannot show
// it again.
func (a *app) saveKey(secret, out string, replace bool) error {
	err := writeKeyFile(secret, out, replace)
	if err == nil {
		_, _ = fmt.Fprintf(a.env.Stderr, "nopacs: the key is saved in %s, readable only by you\n", output.Clean(out))
		return nil
	}
	if werr := a.write(func(w io.Writer) error {
		_, err := fmt.Fprintln(w, secret)
		return err
	}); werr != nil {
		return err
	}
	return fault.Wrap(fault.KindOf(err), err, fault.Message(err)+"; the key is printed on standard output instead: store it now, it cannot be shown again")
}

// writeKeyFile is saveKey's writing, done by the one writer the interactive
// program shares.
func writeKeyFile(secret, out string, replace bool) error {
	return newfile.WriteKey(secret, out, replace)
}
