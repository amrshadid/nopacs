// SPDX-License-Identifier: Apache-2.0

package output

import (
	"os"

	"github.com/amrshadid/nopacs/internal/fault"
)

// OpenRegular opens a file a person named for reading and refuses anything but
// a regular file. A named pipe is the case that matters: opening one for
// reading waits for a writer that may never come, which would hang the program
// that asked, so the path is checked before it is opened, and the open file
// again, since the path may have been replaced in between.
func OpenRegular(path string) (*os.File, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "cannot read "+Clean(path))
	}
	if !info.Mode().IsRegular() {
		return nil, fault.New(fault.Invalid, Clean(path)+" is not a regular file")
	}
	f, err := os.Open(path) // #nosec G304 -- the person names the file to read.
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "cannot read "+Clean(path))
	}
	if info, err = f.Stat(); err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fault.New(fault.Invalid, Clean(path)+" is not a regular file")
	}
	return f, nil
}
