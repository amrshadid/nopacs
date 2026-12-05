// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// addTestOnly registers --test-only on an add or a change of what, which
// sends the request with validate_only: the server makes every check the
// change makes and the connection test, and saves nothing.
func addTestOnly(cmd *cobra.Command, b *bool, test string, refusal bool) {
	// A receiver's checks are made without listening and reach no peer, so
	// none of its failed steps is an unreachable one.
	exit := "exits 9 when the peer cannot be reached, 1 when another step fails"
	if refusal {
		// The answer names the fault of a failed step, so a destination the
		// installation does not allow is told from a failed handshake.
		exit = "exits 9 when the peer cannot be reached, 5 when the installation does not allow its address, 1 when another step fails"
	}
	if strings.Contains(test, "listening") {
		exit = "exits 1 when a step fails"
	}
	cmd.Flags().BoolVar(b, "test-only", false, "check everything the change checks and "+test+", and save nothing; "+exit)
}

// unsaved returns a copy of a resource a --test-only answer describes with
// the fields only a saved resource has cleared (its creation and update times
// and its etag), so the table prints "-" for them: nothing was made, and a time
// or an etag there would read as if something had been.
func unsaved[M proto.Message](m M) M {
	c := proto.Clone(m)
	r := c.ProtoReflect()
	for _, name := range []protoreflect.Name{"create_time", "update_time", "etag"} {
		if fd := r.Descriptor().Fields().ByName(name); fd != nil {
			r.Clear(fd)
		}
	}
	return c.(M)
}

// testCause is why a test did not pass, as far as the command's exit code
// tells it.
type testCause int

const (
	// causeFailed is any other failed step: the peer answered wrongly.
	causeFailed testCause = iota
	// causeUnreachable is a peer that took no connection: it refused it or
	// did not answer in time. A retry may mend it.
	causeUnreachable
	// causeRefused is a destination the installation's rules do not allow:
	// nothing was sent, and only a change of the destination or of the
	// setting mends it.
	causeRefused
)

// unreachableCause is causeUnreachable when unreachable, else causeFailed.
func unreachableCause(unreachable bool) testCause {
	if unreachable {
		return causeUnreachable
	}
	return causeFailed
}

// refusedCause is causeRefused when the installation's rules refused the
// destination, else unreachableCause: a refusal sent nothing, so it is
// never also a peer that did not answer.
func refusedCause(refused, unreachable bool) testCause {
	if refused {
		return causeRefused
	}
	return unreachableCause(unreachable)
}

// testOnlyFailed returns the error that ends a command after a test whose
// steps it printed did not pass, or nil when it passed: see testFailure for
// the exit codes.
func testOnlyFailed(passed bool, cause testCause, what string) error {
	if passed {
		return nil
	}
	return testFailure(cause, what+" failed its test; nothing was saved")
}

// testFailure returns the error of a failed test: unavailable (exit 9) when
// the peer could not be reached, a precondition (exit 5) when the
// installation's rules do not allow the destination, as every command that
// is refused for that reason exits, and a plain failure (exit 1) otherwise.
func testFailure(cause testCause, message string) error {
	switch cause {
	case causeUnreachable:
		return fault.New(fault.Unavailable, message)
	case causeRefused:
		return fault.New(fault.Precondition, message)
	}
	return fault.New(fault.Internal, message)
}

// senderCause classifies a failed sender test from its failed steps' faults:
// a peer that took no connection (the peer refused it, or did not answer in
// time) first, then a destination the installation does not allow.
func senderCause(res *v1.TestSenderResponse) testCause {
	cause := causeFailed
	for _, r := range res.GetResults() {
		if r.GetOutcome() != v1.SenderTestOutcome_SENDER_TEST_OUTCOME_FAILED {
			continue
		}
		switch r.GetFault() {
		case v1.SenderFault_SENDER_FAULT_UNREACHABLE, v1.SenderFault_SENDER_FAULT_CONNECTION_REFUSED:
			return causeUnreachable
		case v1.SenderFault_SENDER_FAULT_ADDRESS_NOT_ALLOWED:
			cause = causeRefused
		}
	}
	return cause
}

// storageCause classifies a failed storage test: a storage that could not be
// reached, then an address the installation does not allow.
func storageCause(res *v1.TestStorageResponse) testCause {
	cause := causeFailed
	for _, r := range res.GetResults() {
		if r.GetOutcome() != v1.StorageTestOutcome_STORAGE_TEST_OUTCOME_FAILED {
			continue
		}
		switch r.GetFault() {
		case v1.StorageFault_STORAGE_FAULT_UNREACHABLE:
			return causeUnreachable
		case v1.StorageFault_STORAGE_FAULT_ADDRESS_NOT_ALLOWED:
			cause = causeRefused
		}
	}
	return cause
}

// testOnlyHeader writes the line that says nothing was saved.
func testOnlyHeader(w io.Writer, what string) error {
	_, err := fmt.Fprintf(w, "test only: %s was checked and tested, and nothing was saved\n", what)
	return err
}

// storageTestOnlyOut prints the answer of an add or a change asked with
// --test-only: the storage as it would be and its test's steps, and exits 1
// when a step failed.
func (a *app) storageTestOnlyOut(res proto.Message, st *v1.Storage, test *v1.TestStorageResponse, tenantName string) error {
	what := fmt.Sprintf("storage %s of tenant %s", output.Clean(st.GetName()), output.Clean(tenantName))
	if err := messageOut(a, res, func(w io.Writer) error {
		if err := testOnlyHeader(w, what); err != nil {
			return err
		}
		if err := a.storageDetails(w, unsaved(st)); err != nil {
			return err
		}
		return a.storageTestTable(w, test)
	}); err != nil {
		return err
	}
	return testOnlyFailed(test.GetPassed(), storageCause(test), what)
}

// webhookTestOnlyOut prints the answer of an add or a change asked with
// --test-only: the webhook as it would be and what its test delivery was
// answered, and exits 1 when it was not delivered.
func (a *app) webhookTestOnlyOut(res proto.Message, hook *v1.Webhook, test *v1.TestWebhookResponse, scope string) error {
	what := fmt.Sprintf("webhook %s of %s", output.Clean(hook.GetName()), output.Clean(scope))
	if err := messageOut(a, res, func(w io.Writer) error {
		if err := testOnlyHeader(w, what); err != nil {
			return err
		}
		return a.webhookTestDetails(w, test)
	}); err != nil {
		return err
	}
	return testOnlyFailed(test.GetDelivered(), refusedCause(test.GetDestinationRefused(), test.GetUnreachable()), what)
}

// took writes a step's duration, or "-" for a step that did not run.
func took(d interface{ AsDuration() time.Duration }, set bool) string {
	if !set {
		return "-"
	}
	return d.AsDuration().Round(time.Millisecond).String()
}

// storageTestTable writes a storage test's steps.
func (a *app) storageTestTable(w io.Writer, res *v1.TestStorageResponse) error {
	rows := make([][]string, 0, len(res.GetResults()))
	for _, r := range res.GetResults() {
		rows = append(rows, []string{output.StorageTestStep(r.GetStep()), output.StorageTestOutcome(r.GetOutcome()), took(r.GetDuration(), r.GetDuration() != nil),
			output.StorageFault(r.GetFault())})
	}
	return output.Table(w, a.style(), []string{"STEP", "OUTCOME", "TOOK", "FAULT"}, rows)
}

// senderTestTable writes a sender test's steps and its summary.
func (a *app) senderTestTable(w io.Writer, res *v1.TestSenderResponse, dimse bool) error {
	rows := make([][]string, 0, len(res.GetResults()))
	for _, r := range res.GetResults() {
		rows = append(rows, []string{output.SenderTestStep(r.GetStep()), output.SenderTestOutcome(r.GetOutcome()), took(r.GetDuration(), r.GetDuration() != nil),
			output.SenderFault(r.GetFault()), output.Dash(r.GetDetail())})
	}
	if err := output.Table(w, a.style(), []string{"STEP", "OUTCOME", "TOOK", "FAULT", "DETAIL"}, rows); err != nil {
		return err
	}
	_, err := fmt.Fprintln(w, output.Clean(output.SenderTestSummary(res.GetResults(), dimse)))
	return err
}

// nodeTestTable writes a node's try: its echo and its C-FIND for one study.
func (a *app) nodeTestTable(w io.Writer, res *v1.NodeTest) error {
	rows := make([][]string, 0, len(res.GetResults()))
	for _, r := range res.GetResults() {
		rows = append(rows, []string{strings.ToLower(strings.TrimPrefix(r.GetStep().String(), "NODE_TEST_STEP_")),
			strings.ToLower(strings.TrimPrefix(r.GetOutcome().String(), "NODE_TEST_OUTCOME_")), took(r.GetElapsed(), r.GetElapsed() != nil),
			output.Dash(output.Clean(r.GetPhrase()))})
	}
	return output.Table(w, a.style(), []string{"STEP", "OUTCOME", "TOOK", "WHY"}, rows)
}

// webhookTestDetails writes what a test delivery was answered.
func (a *app) webhookTestDetails(w io.Writer, res *v1.TestWebhookResponse) error {
	code := "no answer"
	if res.GetCode() != 0 {
		code = "HTTP " + strconv.Itoa(int(res.GetCode()))
	}
	return output.Details(w, a.style(), []output.Pair{
		{Label: "Delivered", Value: yesNo(res.GetDelivered())},
		{Label: "Answer", Value: code + ", " + output.Clean(res.GetPhrase())},
		{Label: "Took", Value: res.GetDuration().AsDuration().Round(time.Millisecond).String()},
		{Label: "Event id", Value: res.GetWebhookId()},
	})
}

// receiverChecksTable writes a receiver's checks made without listening.
func (a *app) receiverChecksTable(w io.Writer, res *v1.ReceiverChecks) error {
	rows := make([][]string, 0, len(res.GetResults()))
	for _, r := range res.GetResults() {
		rows = append(rows, []string{strings.ToLower(strings.TrimPrefix(r.GetStep().String(), "RECEIVER_CHECK_STEP_")),
			strings.ToLower(strings.TrimPrefix(r.GetOutcome().String(), "RECEIVER_CHECK_OUTCOME_")), output.Dash(output.Clean(r.GetDetail()))})
	}
	return output.Table(w, a.style(), []string{"CHECK", "OUTCOME", "DETAIL"}, rows)
}
