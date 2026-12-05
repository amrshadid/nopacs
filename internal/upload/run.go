// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"context"

	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
)

// RunOptions are an upload's send and follow, after its plan and receiver
// are chosen.
type RunOptions struct {
	Tenant   string
	Receiver Receiver
	Caller   Caller
	// Send are the send's options; its Receiver is set from Receiver.
	Send SendOptions
	// NoWait ends the upload once every file is sent, without following
	// the receptions.
	NoWait bool
	// Follow are the follow's options; Tenant, Receiver, Since, KeyID,
	// Studies, MatchUID and Paths are set here.
	Follow FollowOptions
	// OnSent, when set, is told the report of the send before the follow
	// starts, so a front-end can show the answers while it waits.
	OnSent func(*Report)

	// test holds the seams of the tests.
	test struct {
		// follow takes the place of Follow.
		follow func(context.Context, *client.Client, FollowOptions) (*Followed, error)
	}
}

// Run sends the plan through store and follows what the server made of it,
// and returns the report. The report is returned with an error too,
// whenever there is one to show: a key refused part way leaves the files
// sent before it, and a stop leaves what was answered. A follow that fails
// (the server stopped answering) returns the report of the send with the
// error.
func Run(ctx context.Context, cl *client.Client, store Store, plan *Plan, o RunOptions) (*Report, error) {
	o.Send.Receiver = o.Receiver
	sent, err := Send(ctx, store, plan, o.Send)
	rep := Build(o.Tenant, o.Receiver, plan, sent, nil)
	if o.OnSent != nil {
		o.OnSent(rep)
	}
	// A stop for a disk below its free-space reserve (a Precondition) leaves
	// studies stored before it: they are followed, so their outcome is shown
	// beside the error. Any other failure ends the upload where it is.
	if err != nil && fault.KindOf(err) != fault.Precondition {
		return rep, err
	}
	if sent.Stopped || o.NoWait {
		return rep, err
	}
	studies := StoredStudies(rep)
	if len(studies) == 0 {
		return rep, err
	}
	f := o.Follow
	f.Tenant, f.Receiver, f.Since, f.Studies, f.Paths = o.Tenant, o.Receiver, sent.Since, studies, PathsByUID(plan)
	f.MatchUID = o.Receiver.AsReceived && !o.Caller.Masked
	f.KeyID = o.Caller.KeyID
	follow := Follow
	if o.test.follow != nil {
		follow = o.test.follow
	}
	followed, ferr := follow(ctx, cl, f)
	if ferr != nil {
		return rep, ferr
	}
	return Build(o.Tenant, o.Receiver, plan, sent, followed), err
}
