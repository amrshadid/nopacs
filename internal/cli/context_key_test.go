// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/cli/client"
)

// TestContextAddReadsTheKeyFromStandardInput guards "context add --key-stdin":
// the key piped in is checked against the server, kept in NAME.key beside the
// contexts file with mode 0600 (the context holds that path, never the key),
// shown nowhere, and left no copy under another name; a key the server
// refuses saves nothing; a key file of that name is not overwritten without
// --replace; and --key-file with --key-stdin is refused.
func TestContextAddReadsTheKeyFromStandardInput(t *testing.T) {
	n := newNetworkRig(t)
	env, file := ctxEnv(t)
	dir := filepath.Dir(file)
	base := []string{"context", "add", "prod", "--server", n.env[client.EnvServer], "--ca-file", n.env[client.EnvCAFile], "--key-stdin"}

	res := typed(env, testKey+"\n", base...)
	if res.code != 0 || !strings.Contains(res.stdout, "key k00000000001") {
		t.Fatalf("add: %+v", res)
	}
	if got := n.fake.AuthorizationHeaders(); len(got) != 1 || got[0] != "Bearer "+testKey {
		t.Errorf("the key was checked with headers %q", got)
	}
	keyPath := filepath.Join(dir, "prod.key")
	if b, err := os.ReadFile(keyPath); err != nil || string(b) != testKey+"\n" {
		t.Errorf("the key file holds %q (%v)", b, err)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(keyPath); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("the key file's mode is %v, %v; want 0600", info.Mode().Perm(), err)
		}
	}
	data, err := os.ReadFile(file)
	if err != nil || strings.Contains(string(data), testKey) || !strings.Contains(string(data), "prod.key") {
		t.Errorf("the contexts file holds %s (%v)", data, err)
	}
	for _, s := range []string{res.stdout, res.stderr} {
		if strings.Contains(s, testKey) {
			t.Errorf("the key was printed: %s", s)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Errorf("the directory holds %d entries, want the contexts file and prod.key: %v", len(entries), entries)
	}

	// A second context gets a key file of its own.
	if second := typed(env, testKey+"\n", "context", "add", "other", "--server", n.env[client.EnvServer], "--ca-file", n.env[client.EnvCAFile], "--key-stdin"); second.code != 0 {
		t.Fatalf("a second context: %+v", second)
	}
	if res := typed(env, testKey+"\n", "context", "add", "prod2", "--server", n.env[client.EnvServer], "--key-stdin", "--key-file", keyPath); res.code != 2 ||
		!strings.Contains(res.stderr, "not both") {
		t.Errorf("--key-file with --key-stdin: %+v", res)
	}
	if err := os.WriteFile(filepath.Join(dir, "third.key"), []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	third := []string{"context", "add", "third", "--server", n.env[client.EnvServer], "--ca-file", n.env[client.EnvCAFile], "--key-stdin"}
	if res := typed(env, testKey+"\n", third...); res.code == 0 || !strings.Contains(res.stderr, "--replace") {
		t.Errorf("a key file in the way: %+v", res)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "third.key")); string(b) != "mine\n" {
		t.Errorf("the file in the way was changed: %q", b)
	}

	// Nothing on standard input, and a key the server refuses.
	if res := typed(env, "\n", "context", "add", "empty", "--server", n.env[client.EnvServer], "--ca-file", n.env[client.EnvCAFile], "--key-stdin"); res.code != 2 ||
		!strings.Contains(res.stderr, "standard input held no key") {
		t.Errorf("empty input: %+v", res)
	}
	if res := typed(env, "wrong-key-text\n", "context", "add", "bad", "--server", n.env[client.EnvServer], "--ca-file", n.env[client.EnvCAFile], "--key-stdin"); res.code == 0 ||
		strings.Contains(res.stdout+res.stderr, "wrong-key-text") {
		t.Errorf("a refused key: %+v", res)
	}
	for _, name := range []string{"bad.key", "empty.key"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			t.Errorf("%s was kept for a context that was not saved", name)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 4 {
		t.Errorf("the directory holds %d entries, want contexts.json, prod.key, other.key and third.key: %v", len(entries), entries)
	}
}
