// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"slices"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// rejectionConfig is a DIMSE or stow receiver's rejection policy
// (tenant.RejectionPolicy) as the config column keeps it.
type rejectionConfig struct {
	Callers       []string `json:"callers,omitempty"`
	Titles        []string `json:"titles,omitempty"`
	Scope         string   `json:"scope,omitempty"`
	BeforeSeconds int64    `json:"before_storage_seconds,omitempty"`
}

// rejectionConfigOf returns the policy of r's type as the config column
// keeps it; nil for none.
func rejectionConfigOf(r tenant.Receiver) *rejectionConfig {
	p := r.RejectionsOf()
	if p == nil {
		return nil
	}
	out := &rejectionConfig{Callers: slices.Clone(p.Callers), Scope: string(p.Scope), BeforeSeconds: int64(p.BeforeStorage / time.Second)}
	for _, t := range p.Titles {
		out.Titles = append(out.Titles, string(t))
	}
	return out
}

// setRejections sets the policy c keeps on r's block of its type; none for
// nil or for a type that takes no notes.
func setRejections(r *tenant.Receiver, c *rejectionConfig) {
	r.DIMSE.Rejections, r.STOW.Rejections = nil, nil
	if c == nil {
		return
	}
	p := &tenant.RejectionPolicy{Callers: slices.Clone(c.Callers), Scope: tenant.RejectionScope(c.Scope),
		BeforeStorage: time.Duration(c.BeforeSeconds) * time.Second}
	for _, t := range c.Titles {
		p.Titles = append(p.Titles, tenant.RejectionTitle(t))
	}
	switch r.Type {
	case tenant.ReceiverDIMSE:
		r.DIMSE.Rejections = p
	case tenant.ReceiverSTOW:
		r.STOW.Rejections = p
	}
}
