package cli

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// addTestOnly registers --test-only on an add or a change of what, which
// sends the request with validate_only: the server makes every check the
// change makes and the connection test, and saves nothing.
func addTestOnly(cmd *cobra.Command, b *bool, test string) {
	cmd.Flags().BoolVar(b, "test-only", false, "check everything the change checks and "+test+", and save nothing; exits 1 when a step fails")
}

// testOnlyFailed returns the error that makes a command exit 1 after a test
// whose steps it printed did not pass, or nil when it passed.
func testOnlyFailed(passed bool, what string) error {
	if passed {
		return nil
	}
	return fault.New(fault.Internal, what+" failed its test; nothing was saved")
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
		if err := a.storageDetails(w, st); err != nil {
			return err
		}
		return a.storageTestTable(w, test)
	}); err != nil {
		return err
	}
	return testOnlyFailed(test.GetPassed(), what)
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
	return testOnlyFailed(test.GetDelivered(), what)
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
		{Label: "Webhook id", Value: res.GetWebhookId()},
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
