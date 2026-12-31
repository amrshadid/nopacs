// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestBackupBucketIsTestedThenSaved guards the backup bucket's screens: with
// none set the screen says so; the bucket is tested by the server before it
// is saved; its secret is on no screen; its own test sends no secret; and it
// is removed only once the word is typed.
func TestBackupBucketIsTestedThenSaved(t *testing.T) {
	r := newRig(t, 120, 40, nil)
	r.key("/")
	r.typeText("backup bucket")
	r.key("enter")
	r.expect("Backup bucket", "none is set", "$ nopacs backup bucket show")
	r.chooseAction("e")
	r.expect("Set the backup bucket", "another account")
	r.put(lblEndpoint, "https://s3.example.org")
	r.put(lblRegion, "eu-central-1")
	r.put(lblBucket, "copies")
	r.put(lblPrefix, "site-a/")
	r.put(lblAccessKey, "AKIAEXAMPLE")
	r.put(lblSecretKey, "very-secret-words")
	r.refuse("very-secret-words")
	r.submit()
	r.expect("Every step passed; nothing is saved yet.", "> Add")
	var req v1.SetBackupBucketRequest
	lastRequest(t, r, "SetBackupBucket", &req)
	if !req.GetValidateOnly() || r.calls("SetBackupBucket") != 1 {
		t.Fatalf("the test sent %d SetBackupBucket, validate_only %v", r.calls("SetBackupBucket"), req.GetValidateOnly())
	}
	r.key("enter")
	lastRequest(t, r, "SetBackupBucket", &req)
	if b := req.GetBucket(); req.GetValidateOnly() || b.GetBucket() != "copies" || b.GetPrefix() != "site-a/" || b.GetSecretAccessKey() != "very-secret-words" {
		t.Fatalf("the save sent %v", &req)
	}
	r.expect("copies", "site-a/", "never shown")
	r.refuse("very-secret-words")
	r.chooseAction("t")
	r.expect("Test of the backup bucket", "passed")
	lastRequest(t, r, "SetBackupBucket", &req)
	if !req.GetValidateOnly() || req.GetBucket().GetSecretAccessKey() != "" {
		t.Errorf("the test of the bucket held sent %v", &req)
	}
	r.key("esc")
	r.chooseAction("d")
	r.expect("Stop using the backup bucket", "Nothing in the bucket is deleted")
	r.key("enter")
	if n := r.calls("DeleteBackupBucket"); n != 0 {
		t.Fatalf("the bucket was removed with nothing typed")
	}
	r.typeText("bucket")
	r.key("enter")
	if n := r.calls("DeleteBackupBucket"); n != 1 {
		t.Fatalf("DeleteBackupBucket was called %d times, want once:\n%s", n, r.screen())
	}
	r.expect("none is set")
}
