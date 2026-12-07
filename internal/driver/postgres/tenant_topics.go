// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The topics of the tenant's patients, studies and series (tenant.Topics),
// on the tables of migrations/tenant/0005_topics.sql: package sqlkit's one
// implementation.

// ChangeTopics implements tenant.Topics.
func (t *Tenant) ChangeTopics(ctx context.Context, c tenant.TopicChange, audit master.AuditEntry, guard tenant.Guard) (tenant.TopicChanged, error) {
	return t.sending().ChangeTopics(ctx, c, audit, guard)
}

// TopicsOf implements tenant.Topics.
func (t *Tenant) TopicsOf(ctx context.Context, p label.Path, masked bool) (tenant.TopicRow, error) {
	return t.sending().TopicsOf(ctx, p, masked)
}

// ListTopicNames implements tenant.Topics.
func (t *Tenant) ListTopicNames(ctx context.Context, f tenant.TopicNameFilter, page master.Page) ([]tenant.TopicName, string, error) {
	return t.sending().ListTopicNames(ctx, f, page)
}
