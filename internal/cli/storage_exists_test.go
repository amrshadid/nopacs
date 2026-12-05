// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
)

// TestStorageExistsOKReadsFirst guards a rerun of a storage's create over a
// directory that already holds files: the server refuses that before it
// reads the name, so --exists-ok reads the storage first and answers it when
// it is the one asked for, and never calls the create.
func TestStorageExistsOKReadsFirst(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	dir := []string{"storage", "create", "lab1", "main", "--type", "dir", "--root", "fast", "--path", "main"}
	r.must(dir...)
	r.fake.FailWith(nopacsv1connect.StorageServiceCreateStorageProcedure, connect.CodeFailedPrecondition, "the directory is not empty")

	same := r.run(append(dir, "--exists-ok")...)
	if same.code != 0 || !strings.Contains(same.stdout, "Path:              main\n") {
		t.Errorf("a rerun over a used directory with --exists-ok: %+v", same)
	}
	other := r.run("storage", "create", "lab1", "main", "--type", "dir", "--root", "fast", "--path", "elsewhere", "--exists-ok")
	if other.code != 8 || !strings.Contains(other.stderr, "already exists with other values: --path") {
		t.Errorf("another path must be exit 8 naming the field: %+v", other)
	}
	if without := r.run(dir...); without.code != 5 || !strings.Contains(without.stderr, "not empty") {
		t.Errorf("without --exists-ok the server's refusal stands: %+v", without)
	}
}
