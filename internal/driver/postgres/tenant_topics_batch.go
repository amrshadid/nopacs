// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Changes of topics by search (tenant.TopicBatches), on the table of
// migrations/tenant/0008_topics_batch.sql: package sqlkit's one
// implementation, the rows found by this tenant's search.

// topicBatches returns the changes of topics by search on this tenant.
func (t *Tenant) topicBatches() sqlkit.TopicBatches[time.Time] {
	return sqlkit.TopicBatches[time.Time]{Search: t.search(), Sending: t.sending()}
}

// PreviewTopicsBatch implements tenant.TopicBatches.
func (t *Tenant) PreviewTopicsBatch(ctx context.Context, b tenant.TopicsBatch) (tenant.TopicsBatchPreview, error) {
	return t.topicBatches().PreviewTopicsBatch(ctx, b)
}

// ChangeTopicsBySearch implements tenant.TopicBatches.
func (t *Tenant) ChangeTopicsBySearch(ctx context.Context, q tenant.TopicsBatchQueue, audit master.AuditEntry, guard tenant.Guard) (tenant.Job, error) {
	return t.topicBatches().ChangeTopicsBySearch(ctx, q, audit, guard)
}

// TopicsBatchJob implements tenant.TopicBatches.
func (t *Tenant) TopicsBatchJob(ctx context.Context, id string) (tenant.TopicsBatchJob, error) {
	return t.topicBatches().TopicsBatchJob(ctx, id)
}

// RunTopicsBatch implements tenant.TopicBatches.
func (t *Tenant) RunTopicsBatch(ctx context.Context, id string, now time.Time) (tenant.TopicsBatchJob, error) {
	return t.topicBatches().RunTopicsBatch(ctx, id, now)
}
