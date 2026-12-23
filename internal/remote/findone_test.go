// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// dcmqrscpPort is the port the outside check's dcmqrscp listens on.
const dcmqrscpPort = 11451

// TestFindOneStudyAgainstDcmqrscp guards a node's test query (the C-FIND
// that matches nothing) against dcmtk's dcmqrscp holding one public study,
// an SCP that checks the hierarchy of each information model: on Study
// Root and on Patient Root alike the node answers success. A STUDY query
// without a Patient ID on Patient Root, which dcmqrscp refuses with C000
// ("No UID Key found at level 0"), would fail the second.
// It needs dcmtk (NOPACS_DCMTK, docs/develop/testing.md).
func TestFindOneStudyAgainstDcmqrscp(t *testing.T) {
	dir := os.Getenv("NOPACS_DCMTK")
	if dir == "" {
		testkit.NoDcmtk(t, "NOPACS_DCMTK names no dcmtk; the outside check is skipped")
	}
	bin := filepath.Join(dir, "dcmqrscp")
	if _, err := os.Stat(bin); err != nil { // #nosec G703 -- the test's own tool, from its environment.
		t.Skipf("no dcmqrscp in %s", dir)
	}
	work := t.TempDir()
	store := filepath.Join(work, "db")
	if err := os.Mkdir(store, 0o700); err != nil {
		t.Fatal(err)
	}
	// One public study in its database, so its hierarchy is walked: an
	// empty database answers any query, refused or not, with no match.
	file := filepath.Join(work, "CT_small.dcm")
	body, err := os.ReadFile(filepath.Join("..", "receive", "testdata", "CT_small.dcm"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, body, 0o600); err != nil { // #nosec G703 -- a file in the test's own temporary directory.
		t.Fatal(err)
	}
	if out, err := exec.Command(filepath.Join(dir, "dcmqridx"), store, file).CombinedOutput(); err != nil { // #nosec G204 G702 -- the test's own tool, from its environment, and files.
		t.Fatalf("dcmqridx: %v: %s", err, out)
	}
	cfg := filepath.Join(work, "dcmqrscp.cfg")
	text := fmt.Sprintf("NetworkTCPPort = %d\nMaxPDUSize = 16384\nMaxAssociations = 4\n"+
		"HostTable BEGIN\nHostTable END\nVendorTable BEGIN\nVendorTable END\n"+
		"AETable BEGIN\nPEER %s RW (10, 64mb) ANY\nAETable END\n", dcmqrscpPort, store)
	if err := os.WriteFile(cfg, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-c", cfg) // #nosec G204 G702 -- the test's own tool, from its environment.
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() })
	addr := "127.0.0.1:" + strconv.Itoa(dcmqrscpPort)
	deadline := time.Now().Add(10 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			_ = c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("dcmqrscp did not listen: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, m := range []tenant.NodeModel{tenant.NodeStudyRoot, tenant.NodePatientRoot} {
		n := tenant.Node{Name: "peer", Type: tenant.NodeDIMSE, Receiver: "scanner",
			DIMSE: tenant.DIMSENode{Host: "127.0.0.1", Port: dcmqrscpPort, CalledAETitle: "PEER", CallingAETitle: "NOPACS", Model: m}}.Normalize()
		n.ConnectTimeout, n.ResponseTimeout = 5*time.Second, 5*time.Second
		c, err := New(Config{Node: n, Dial: func(ctx context.Context) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
		}})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err = c.FindOneStudy(ctx)
		cancel()
		if err != nil {
			t.Errorf("model %s: the test query failed against dcmqrscp: %v", m, err)
		}
	}
}
