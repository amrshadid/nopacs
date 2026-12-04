// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// quarantineFilter holds the flags that select quarantined files, the ones
// "quarantine list" takes and "quarantine release --all" and "quarantine
// reject --all" take beside it: one definition and one request, so the
// three select the same files by the same words.
type quarantineFilter struct {
	state, reason, receiver, reception, since, until, studyUID, sop string
	cause, manufacturer, model, station                             string
}

// add defines the filter's flags on cmd. The reason and receiver filters
// are --quarantine-reason and --from-receiver on every command, since
// --reason is the justification a decision records and --receiver the
// receiver a file is released at.
func (f *quarantineFilter) add(cmd *cobra.Command) {
	const reasonFlag, receiverFlag = "quarantine-reason", "from-receiver"
	cmd.Flags().StringVar(&f.state, "state", "", "only the files in this state")
	cmd.Flags().StringVar(&f.reason, reasonFlag, "", "only the files quarantined for this reason")
	cmd.Flags().StringVar(&f.receiver, receiverFlag, "", "only the files that arrived at the receiver of this name")
	cmd.Flags().StringVar(&f.reception, "reception", "", "only the files of the reception with this id")
	cmd.Flags().StringVar(&f.since, "since", "", "only files quarantined at or after this time: a date, a time with its offset, or an age (a number and s, m, h, d or w) such as 24h")
	cmd.Flags().StringVar(&f.until, "until", "", "only files quarantined before this time, written like --since")
	cmd.Flags().StringVar(&f.studyUID, "study-uid", "", "only the files of this Study Instance UID, as received (needs the operator role)")
	cmd.Flags().StringVar(&f.sop, "sop-uid", "", "only the files of this SOP Instance UID, as received (needs the operator role)")
	cmd.Flags().StringVar(&f.cause, "cause", "", "only the files of this fixed cause, such as no_pixel_template")
	cmd.Flags().StringVar(&f.manufacturer, "manufacturer", "", "only the files of this device manufacturer (Manufacturer, compared in any case, as a pixel template is; not set on a file held for a value of the patient)")
	cmd.Flags().StringVar(&f.model, "model", "", "only the files of this device model (Manufacturer's Model Name, compared as --manufacturer)")
	cmd.Flags().StringVar(&f.station, "station", "", "only the files of this station (Station Name, compared as --manufacturer)")
	enumCompletion(cmd, "state", v1.QuarantineState_name, quarantineStatePrefix)
	enumCompletion(cmd, reasonFlag, v1.QuarantineReason_name, quarantineReasonPrefix)
}

// request returns the list request that selects the files the filter
// names, in the tenant, with the page size and token left to the caller.
// An unset state is defaultState.
func (f *quarantineFilter) request(a *app, tenant string, defaultState v1.QuarantineState) (*v1.ListQuarantinedFilesRequest, error) {
	req := &v1.ListQuarantinedFilesRequest{Tenant: tenant, State: defaultState, Receiver: f.receiver, Reception: f.reception,
		StudyInstanceUid: f.studyUID, SopInstanceUid: f.sop, Cause: f.cause, DeviceManufacturer: f.manufacturer, DeviceModel: f.model, DeviceStation: f.station}
	var err error
	if f.state != "" {
		if req.State, err = parseEnum[v1.QuarantineState]("state", f.state, v1.QuarantineState_name, quarantineStatePrefix); err != nil {
			return nil, err
		}
	}
	if f.reason != "" {
		if req.Reason, err = parseEnum[v1.QuarantineReason]("quarantine-reason", f.reason, v1.QuarantineReason_name, quarantineReasonPrefix); err != nil {
			return nil, err
		}
	}
	if req.StartTime, req.EndTime, err = a.timeRange(f.since, f.until); err != nil {
		return nil, err
	}
	return req, nil
}

// quarantinePage returns the request for one page of the list req asks for.
func quarantinePage(req *v1.ListQuarantinedFilesRequest, size int32, token string) *v1.ListQuarantinedFilesRequest {
	return &v1.ListQuarantinedFilesRequest{
		Tenant: req.GetTenant(), State: req.GetState(), Reason: req.GetReason(), Receiver: req.GetReceiver(), Reception: req.GetReception(),
		StartTime: req.GetStartTime(), EndTime: req.GetEndTime(), StudyInstanceUid: req.GetStudyInstanceUid(), SopInstanceUid: req.GetSopInstanceUid(),
		Cause: req.GetCause(), DeviceManufacturer: req.GetDeviceManufacturer(), DeviceModel: req.GetDeviceModel(), DeviceStation: req.GetDeviceStation(),
		PageSize: size, PageToken: token,
	}
}
