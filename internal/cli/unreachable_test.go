// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestUnreachablePeersExitNine guards one exit code for one kind of failure:
// a sender test, a node echo and a webhook test whose peer could not be
// reached (it refused the connection, or did not answer in time) exit 9,
// unavailable, as every command that fails for that reason does, and say in
// their own words which of the two it was; a peer that answered wrongly
// still exits 1, and a destination the installation's rules do not allow
// exits 5 (a state that forbids the change), not 9.
func TestUnreachablePeersExitNine(t *testing.T) {
	r := newArchiveRig(t)
	r.must("sender", "add", "lab1", "pacs", "--type", "dimse", "--host", "pacs.lab.example", "--port", "104", "--called-aet", "ORTHANC", "--calling-aet", "NOPACS")

	connect := func(fault v1.SenderFault, detail string) {
		r.fake.SetSenderTest("lab1", "pacs", []*v1.SenderTestResult{
			{Step: v1.SenderTestStep_SENDER_TEST_STEP_RESOLVE, Outcome: v1.SenderTestOutcome_SENDER_TEST_OUTCOME_PASSED, Duration: durationpb.New(2e6)},
			{Step: v1.SenderTestStep_SENDER_TEST_STEP_CONNECT, Outcome: v1.SenderTestOutcome_SENDER_TEST_OUTCOME_FAILED, Duration: durationpb.New(2e6),
				Fault: fault, Detail: detail},
		})
	}
	refused := "the peer refused the connection: nothing accepts connections at that address and port"
	connect(v1.SenderFault_SENDER_FAULT_CONNECTION_REFUSED, refused)
	res := r.run("sender", "test", "lab1", "pacs")
	if res.code != 9 || !strings.Contains(res.stdout, "connection refused") || !strings.Contains(res.stderr, "failed its test: "+refused) {
		t.Errorf("a sender test of a peer that refuses: %+v, want exit 9 saying refused", res)
	}
	connect(v1.SenderFault_SENDER_FAULT_UNREACHABLE, "the peer could not be reached in time")
	res = r.run("sender", "test", "lab1", "pacs")
	if res.code != 9 || !strings.Contains(res.stdout, "unreachable") || !strings.Contains(res.stderr, "could not be reached in time") ||
		strings.Contains(res.stderr, "refused") {
		t.Errorf("a sender test of a peer that does not answer: %+v, want exit 9 saying so", res)
	}
	connect(v1.SenderFault_SENDER_FAULT_WRONG_ANSWER, "the peer answered what the protocol does not allow")
	if res := r.run("sender", "test", "lab1", "pacs"); res.code != 1 {
		t.Errorf("a sender test of a peer that answers wrongly: %+v, want exit 1", res)
	}

	// A destination the installation's rules do not allow is a precondition,
	// not a peer that could not be reached; a failed TLS handshake is a
	// failed test.
	connect(v1.SenderFault_SENDER_FAULT_ADDRESS_NOT_ALLOWED, "the host resolves to no address sender.destinations allows")
	res = r.run("sender", "test", "lab1", "pacs")
	if res.code != 5 || !strings.Contains(res.stderr, "failed its test: the host resolves to no address sender.destinations allows") {
		t.Errorf("a sender test of a destination the installation does not allow: %+v, want exit 5 saying why", res)
	}
	connect(v1.SenderFault_SENDER_FAULT_TLS_FAILED, "the peer's certificate does not verify")
	if res := r.run("sender", "test", "lab1", "pacs"); res.code != 1 {
		t.Errorf("a sender test whose TLS handshake failed: %+v, want exit 1", res)
	}

	r.fake.FailStorageTestWith("lab1", "main", v1.StorageTestStep_STORAGE_TEST_STEP_WRITE, v1.StorageFault_STORAGE_FAULT_ADDRESS_NOT_ALLOWED)
	if res := r.run("storage", "test", "lab1", "main"); res.code != 5 {
		t.Errorf("a storage test of an address the installation does not allow: %+v, want exit 5", res)
	}
	r.fake.FailStorageTestWith("lab1", "main", v1.StorageTestStep_STORAGE_TEST_STEP_WRITE, v1.StorageFault_STORAGE_FAULT_UNREACHABLE)
	if res := r.run("storage", "test", "lab1", "main"); res.code != 9 {
		t.Errorf("a storage test of a storage that does not answer: %+v, want exit 9", res)
	}
	r.fake.FailStorageTestWith("lab1", "main", v1.StorageTestStep_STORAGE_TEST_STEP_WRITE, v1.StorageFault_STORAGE_FAULT_WRONG_ANSWER)
	if res := r.run("storage", "test", "lab1", "main"); res.code != 1 {
		t.Errorf("a storage test of a storage that answers wrongly: %+v, want exit 1", res)
	}

	r.must("node", "create", "lab1", "far", "--host", "pacs.lab.example", "--port", "104", "--called-aet", "ORTHANC", "--calling-aet", "NOPACS", "--receiver", "scanner")
	r.fake.SetNodeEcho("lab1", "far", &v1.EchoNodeResponse{Phrase: "the peer refused the connection: nothing accepts connections at that address and port",
		Unreachable: true, Elapsed: durationpb.New(1e6)})
	res = r.run("node", "echo", "lab1", "far")
	if res.code != 9 || !strings.Contains(res.stdout, "refused the connection") || !strings.Contains(res.stderr, "did not answer: the peer refused the connection") {
		t.Errorf("a node echo of a peer that refuses: %+v, want exit 9 saying refused", res)
	}
	r.fake.SetNodeEcho("lab1", "far", &v1.EchoNodeResponse{Phrase: "the node did not answer C-ECHO with success", Elapsed: durationpb.New(1e6)})
	if res := r.run("node", "echo", "lab1", "far"); res.code != 1 {
		t.Errorf("a node echo that answered with a failure: %+v, want exit 1", res)
	}

	r.must("webhook", "create", "lab1", "gone", "https://hooks.lab.example/closed")
	res = r.run("webhook", "test", "lab1", "gone")
	if res.code != 9 || !strings.Contains(res.stdout, "refused the connection") {
		t.Errorf("a webhook test of an endpoint that refuses: %+v, want exit 9 saying refused", res)
	}
	r.must("webhook", "create", "lab1", "quiet", "https://hooks.lab.example/silent")
	res = r.run("webhook", "test", "lab1", "quiet")
	if res.code != 9 || !strings.Contains(res.stdout, "could not be reached in time") || strings.Contains(res.stdout, "refused") {
		t.Errorf("a webhook test of an endpoint that does not answer: %+v, want exit 9 saying so", res)
	}

	// A webhook add or change tried first, at a destination the
	// installation's rules do not allow, exits 5 like the sender test, not 1.
	res = r.run("webhook", "create", "lab1", "barred", "https://hooks.lab.example/forbidden", "--test-only")
	if res.code != 5 || !strings.Contains(res.stdout, "webhook.destinations allows") {
		t.Errorf("a webhook test-only of a destination the installation does not allow: %+v, want exit 5 saying why", res)
	}
}
