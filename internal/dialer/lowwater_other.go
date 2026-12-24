// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package dialer

import "errors"

// errNoLowWater is a system where TCP_NOTSENT_LOWAT does not bound the
// backlog. macOS has the option, but there it only delays when a socket is
// told writable: one write still takes as much as the send buffer has room
// for, so the bytes left unsent are bounded by the buffer, not the option.
var errNoLowWater = errors.New("dialer: TCP_NOTSENT_LOWAT bounds no backlog on this system")

// setNotSentLowWater sets nothing (errNoLowWater): a connection is made as
// it was without it.
func setNotSentLowWater(uintptr, int) error { return errNoLowWater }
