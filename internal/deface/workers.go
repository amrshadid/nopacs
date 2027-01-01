// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"fmt"
	"runtime/debug"
	"sync"
)

// workers is a sync.WaitGroup whose goroutines' panics reach the one that
// waits. A panic ends the whole process unless the goroutine it is in recovers
// it, so a caller of Decide that recovers would not see one of a worker: Wait
// raises it again, once every worker is done.
type workers struct {
	group sync.WaitGroup
	once  sync.Once
	first *WorkerPanic
}

// WorkerPanic is what a panic in one of the engine's goroutines is raised as
// in the goroutine that called the engine.
type WorkerPanic struct {
	// Value is what the worker panicked with.
	Value any
	// Stack is the worker's, which the caller's does not show.
	Stack []byte
}

// String says what the worker panicked with, and where.
func (p *WorkerPanic) String() string { return fmt.Sprintf("%v\n%s", p.Value, p.Stack) }

// Go calls f in a goroutine of its own.
func (w *workers) Go(f func()) {
	w.group.Go(func() {
		defer func() {
			if v := recover(); v != nil {
				stack := debug.Stack()
				if inner, ok := v.(*WorkerPanic); ok {
					v, stack = inner.Value, inner.Stack
				}
				w.once.Do(func() { w.first = &WorkerPanic{Value: v, Stack: stack} })
			}
		}()
		f()
	})
}

// Wait waits for every goroutine, and panics if one did.
func (w *workers) Wait() {
	w.group.Wait()
	if w.first != nil {
		panic(w.first)
	}
}
