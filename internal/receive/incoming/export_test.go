// SPDX-License-Identifier: Apache-2.0

package incoming

import "os"

// SetHook sets the function a landing calls at each durable step, for a
// test that stops the process there.
func SetHook(a *Area, h func(point string)) { a.hook = h }

// RecordSteps replaces the durable calls of a landing with ones that append
// their name to log before doing the real call.
func RecordSteps(a *Area, log *[]string) {
	real := realSteps()
	a.steps = steps{
		syncFile: func(f *os.File) error { *log = append(*log, "sync-file"); return real.syncFile(f) },
		rename: func(r *os.Root, from, to string) error {
			*log = append(*log, "rename")
			return real.rename(r, from, to)
		},
		syncNew: func(r *os.Root, name string) error { *log = append(*log, "sync-new"); return real.syncNew(r, name) },
		syncDir: func(r *os.Root, dir string) error { *log = append(*log, "sync-dir"); return real.syncDir(r, dir) },
	}
}

// FailStep makes the durable call of a landing named step (sync-file,
// rename, sync-new or sync-dir) fail with err after doing the real call, as
// a disk that reports an error after the write does.
func FailStep(a *Area, step string, err error) {
	real := realSteps()
	a.steps = steps{
		syncFile: func(f *os.File) error {
			if rerr := real.syncFile(f); rerr != nil || step != "sync-file" {
				return rerr
			}
			return err
		},
		rename: func(r *os.Root, from, to string) error {
			if rerr := real.rename(r, from, to); rerr != nil || step != "rename" {
				return rerr
			}
			return err
		},
		syncNew: func(r *os.Root, name string) error {
			if rerr := real.syncNew(r, name); rerr != nil || step != "sync-new" {
				return rerr
			}
			return err
		},
		syncDir: func(r *os.Root, dir string) error {
			if rerr := real.syncDir(r, dir); rerr != nil || step != "sync-dir" {
				return rerr
			}
			return err
		},
	}
}
