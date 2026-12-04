// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"context"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// SetCrashAt makes the engine stop at each durable step for which at
// answers an error, as a crash there would, nothing after it run.
func (e *Engine) SetCrashAt(at func(step string) error) { e.seams.at = at }

// SetEditBound makes a move's identity rewrite split a study of more than n
// instances into one edit per series, and refuse a series of more than n.
func (e *Engine) SetEditBound(n int64) { e.seams.editBound = n }

// SetHeld makes the engine's purge ask held before each object.
func (e *Engine) SetHeld(held func(context.Context, tenant.Correction) bool) { e.seams.held = held }
