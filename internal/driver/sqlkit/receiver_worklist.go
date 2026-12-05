// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"slices"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// worklistConfig is a DIMSE receiver's worklist block (tenant.Worklist) as
// its config column keeps it.
type worklistConfig struct {
	Find       bool                   `json:"find,omitempty"`
	MPPS       bool                   `json:"mpps,omitempty"`
	Callers    []worklistCallerConfig `json:"callers,omitempty"`
	RequireTLS bool                   `json:"require_tls,omitempty"`
}

// worklistCallerConfig is one caller rule of a worklist block.
type worklistCallerConfig struct {
	callerRuleConfig
	Stations []string `json:"stations,omitempty"`
}

// worklistConfigOf returns w as the config column keeps it; nil for none.
func worklistConfigOf(w *tenant.Worklist) *worklistConfig {
	if w == nil {
		return nil
	}
	out := &worklistConfig{Find: w.Find, MPPS: w.MPPS, RequireTLS: w.RequireTLS}
	for _, c := range w.Callers {
		out.Callers = append(out.Callers, worklistCallerConfig{callerRuleConfig: callerRuleConfig(c.Rule), Stations: slices.Clone(c.Stations)})
	}
	return out
}

// worklistOf returns the block c keeps; nil for none.
func worklistOf(c *worklistConfig) *tenant.Worklist {
	if c == nil {
		return nil
	}
	out := &tenant.Worklist{Find: c.Find, MPPS: c.MPPS, RequireTLS: c.RequireTLS}
	for _, cr := range c.Callers {
		out.Callers = append(out.Callers, tenant.WorklistCaller{Rule: tenant.CallerRule(cr.callerRuleConfig), Stations: slices.Clone(cr.Stations)})
	}
	return out
}
