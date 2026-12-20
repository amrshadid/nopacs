// SPDX-License-Identifier: Apache-2.0

//go:build !race

package deface

// raceEnabled says the race detector is on, where a fit takes about ten times
// as long: the tests of many placements of one head then run a few of them,
// since every fit runs the same goroutines.
const raceEnabled = false
