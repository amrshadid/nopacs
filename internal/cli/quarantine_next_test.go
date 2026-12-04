// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestQuarantineShowSaysWhatToDoNext guards the last lines of "quarantine
// show": a file held for burned-in risk says that the profile needs a pixel
// rule and a template for the device, names the exact commands with the
// record's own id and receiver, never promises that a release works while the
// cause stays, and is wrapped under its label; a decided file says it is
// decided instead of offering a step.
func TestQuarantineShowSaysWhatToDoNext(t *testing.T) {
	r := newArchiveRig(t)
	r.fake.AddQuarantined("lab1", &v1.QuarantinedFile{
		Id: "q-pixels", Reason: v1.QuarantineReason_QUARANTINE_REASON_BURNED_IN_RISK, Details: map[string]string{"cause": "secondary_capture"},
		State: v1.QuarantineState_QUARANTINE_STATE_HELD, Receiver: "scanner1", SizeBytes: 2048, ContentKept: true,
		DeviceManufacturer: "ACME", DeviceModel: "Scan One", QuarantineTime: timestamppb.New(fixedNow),
	}, "")
	r.fake.AddQuarantined("lab1", &v1.QuarantinedFile{
		Id: "q-done", Reason: v1.QuarantineReason_QUARANTINE_REASON_NOT_DICOM, State: v1.QuarantineState_QUARANTINE_STATE_REJECTED,
		RejectReason: "a text file", Receiver: "scanner1", QuarantineTime: timestamppb.New(fixedNow), DecideTime: timestamppb.New(fixedNow),
	}, "")

	res := r.run("quarantine", "show", "lab1", "q-pixels")
	if res.code != 0 {
		t.Fatalf("show failed: %d\n%s", res.code, res.stderr)
	}
	out := res.stdout
	i := strings.Index(out, "Next: ")
	if i < 0 {
		t.Fatalf("no Next line:\n%s", out)
	}
	next := out[i:]
	for _, want := range []string{
		"it is a secondary capture image",
		"`redactByTemplate`",
		"(ACME / Scan One)",
		`nopacs deid template create lab1 --manufacturer "ACME" --model "Scan One" --rows N --columns N --rect x,y,w,h`,
		"nopacs receiver try-profile lab1 scanner1 --profile NAME@VERSION",
		"nopacs quarantine release lab1 q-pixels --profile NAME@VERSION",
		"nopacs receiver update lab1 scanner1 --profile NAME@VERSION",
		"held again under a new record",
		"nopacs quarantine reject lab1 q-pixels",
	} {
		if !strings.Contains(strings.Join(strings.Fields(next), " "), want) {
			t.Errorf("the Next text lacks %q:\n%s", want, next)
		}
	}
	for _, line := range strings.Split(strings.TrimRight(next, "\n"), "\n")[1:] {
		if !strings.HasPrefix(line, "      ") {
			t.Errorf("a continuation line is not indented under the label: %q", line)
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if len(line) > 80 && !strings.HasPrefix(line, "SHA-256") {
			t.Errorf("a line is not wrapped: %q", line)
		}
	}

	done := r.run("quarantine", "show", "lab1", "q-done").stdout
	if !strings.Contains(done, "Next: none: the file was rejected") || strings.Contains(done, "nopacs quarantine release") {
		t.Errorf("a decided file offers a step:\n%s", done)
	}
}
