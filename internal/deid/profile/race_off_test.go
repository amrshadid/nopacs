// SPDX-License-Identifier: Apache-2.0

//go:build !race

package profile_test

// raceOn says the race detector is on, whose bookkeeping slows each
// memory access many times, so a bound on time measured under it must be
// wider.
const raceOn = false
