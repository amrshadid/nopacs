// SPDX-License-Identifier: Apache-2.0

package send

import (
	"bytes"
	"net"
	"os/exec"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/version"
)

// lockedBuffer is a buffer a program writes to while the test reads it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return bytes.Clone(b.buf.Bytes())
}

// TestOutsideStorescpSeesOwnIdentity guards the identity a sender gives in
// its A-ASSOCIATE-RQ (PS3.7 D.3.3.2), read by dcmtk's storescp in debug
// mode: the archive's own implementation class UID and version name, not
// the DICOM library's.
func TestOutsideStorescpSeesOwnIdentity(t *testing.T) {
	storescp := tool(t, "storescp")
	f := newFixture(t)
	out := t.TempDir()
	addr := freePort(t)
	_, port, _ := net.SplitHostPort(addr)
	logged := &lockedBuffer{}
	cmd := exec.Command(storescp, "-d", "-aet", "PEER", "-od", out, port) // #nosec G204 -- a test's own tool and arguments.
	cmd.Stdout, cmd.Stderr = logged, logged
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	deadline := time.Now().Add(toolBound)
	for {
		c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			_ = c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("storescp does not listen on %s", addr)
		}
		time.Sleep(50 * time.Millisecond)
	}
	f.archive("stu-1", seriesFiles{"a", outsideFiles(t)[:1]})
	f.addDIMSE("peer", addr)
	job := f.createJob("peer", "stu-1")
	s := f.start(f.config())
	if j := f.waitJob(s, job.ID, 60*time.Second, ended); j.State != tenant.JobDone {
		t.Fatalf("job %s %+v, want done", j.State, j.Counts)
	}
	said := logged.Bytes()
	uid := regexp.MustCompile(`Their Implementation Class UID:[ \t]+(\S+)`).FindSubmatch(said)
	name := regexp.MustCompile(`Their Implementation Version Name:[ \t]+(\S+)`).FindSubmatch(said)
	if uid == nil || string(uid[1]) != version.ImplementationClassUID || name == nil || string(name[1]) != version.ImplementationVersionName() {
		t.Fatalf("storescp read the class UID %q and version name %q, want %s and %s\n%s", uid, name,
			version.ImplementationClassUID, version.ImplementationVersionName(), said)
	}
	t.Logf("storescp read %s and %s", uid[1], name[1])
}
