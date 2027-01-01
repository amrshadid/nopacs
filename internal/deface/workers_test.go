// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"strings"
	"testing"
)

// TestWorkerPanicReachesTheCaller guards a panic in one of the engine's
// goroutines, inside another one's too: it is raised in the goroutine that
// called, which can recover it, with the stack of the one it happened in.
// Otherwise it ends the process whatever the caller recovers.
func TestWorkerPanicReachesTheCaller(t *testing.T) {
	defer func() {
		p, ok := recover().(*WorkerPanic)
		if !ok || p.Value != "odd voxel" || !strings.Contains(string(p.Stack), "TestWorkerPanicReachesTheCaller") {
			t.Errorf("recovered %v", p)
		}
	}()
	err := inParallel(3, func(i int) error {
		return inParallel(2, func(j int) error {
			if i == 1 && j == 1 {
				panic("odd voxel")
			}
			return nil
		})
	})
	t.Errorf("the call returned %v", err)
}
