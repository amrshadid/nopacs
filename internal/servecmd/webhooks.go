// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"errors"

	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/events"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/fhir"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/qr"
	"github.com/amrshadid/nopacs/internal/registry"
	"github.com/amrshadid/nopacs/internal/settingvalue"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/version"
	"github.com/amrshadid/nopacs/internal/webhook"
)

// newWebhooks returns the supervisor of every tenant's webhooks, over the
// registry's tenants: each webhook's secret opened with the installation
// key under the context it was sealed with (place.WebhookSecretContext),
// each event written as the API's JSON answers it, and wake called after a
// delivery stops a webhook, whose event a watch then reads at once.
func newWebhooks(d Deps, reg *registry.Registry, wake func(tenantName string)) (*webhook.Supervisor, error) {
	// The installation's webhooks run under the empty name, and their feed
	// is woken under its own.
	var installation webhook.Store
	if f, ok := d.Master.(tenant.InstallationFeed); ok {
		installation = f
	}
	feedWake := func(name string) {
		if name == webhook.InstallationName {
			name = events.InstallationFeed
		}
		wake(name)
	}
	return webhook.New(webhook.Config{
		Tenants:          registryTenants{master: d.Master, registry: reg},
		InstallationFeed: installation,
		Installation:     settingvalue.Reader{Master: d.Master},
		TenantID: func(ctx context.Context, name string) (string, error) {
			row, err := d.Master.TenantByName(ctx, name)
			return row.ID, err
		},
		Keys:           d.Keys,
		EventJSON:      api.EventJSON,
		Study:          webhookStudies{d: d, reg: reg}.studyUID,
		PatientStudies: webhookStudies{d: d, reg: reg}.patientStudies,
		Wake:           feedWake,
		UserAgent:      "nopacs-webhook/" + version.Get().Version,
		Logger:         d.Log,
	})
}

// webhookStudies reads a study for a webhook of the FHIR format: the
// catalog from the tenant's database in the registry, and each series' SOP
// classes from its metadata file, read from its storage or a replica in
// step as the image level of a query reads them (qr.SeriesInstanceClasses).
type webhookStudies struct {
	d   Deps
	reg *registry.Registry
}

// study reads the study of the tenant named tenantName with these labels.
func (w webhookStudies) studyUID(ctx context.Context, tenantName, patientLabel, studyLabel string, identified bool) (fhir.Study, error) {
	st, err := w.reg.Store(tenantName)
	if err != nil {
		return fhir.Study{}, err
	}
	p, ok := st.(tenant.Pipeline)
	if !ok {
		return fhir.Study{}, fault.New(fault.Internal, "the tenant's database lacks the catalog a study is read from")
	}
	values := settingvalue.Reader{Master: w.d.Master}
	opener := place.Opener{Values: values, Keys: w.d.Keys, StaleUploadAge: -1}
	tenantID := func(ctx context.Context, name string) (string, error) {
		row, err := w.d.Master.TenantByName(ctx, name)
		return row.ID, err
	}
	stores := checkedread.NewStores(opener, tenantID, p, tenantName)
	facts := func(ctx context.Context, sc tenant.CatalogSeries) (map[string]fhir.InstanceFacts, error) {
		classes, found, err := qr.SeriesInstanceClasses(ctx, stores, sc)
		if err != nil {
			// The series is sent without its instances (fhir.Facts); the
			// line names the series by its labels only.
			if w.d.Log != nil {
				w.d.Log.Warn("webhooks: a series' metadata file could not be read; its series is sent without instances",
					"tenant", tenantName, "patient", sc.PatientLabel, "study", sc.StudyLabel, "series", sc.Label, "reason", fault.Message(err))
			}
			return nil, err
		}
		if !found {
			return nil, fhir.ErrNoFacts
		}
		out := make(map[string]fhir.InstanceFacts, len(classes))
		for uid, c := range classes {
			out[uid] = fhir.InstanceFacts{SOPClass: c.SOPClassUID, Number: c.InstanceNumber}
		}
		return out, nil
	}
	study, err := fhir.Load(ctx, p, facts, tenantName, patientLabel, studyLabel, identified)
	if errors.Is(err, fhir.ErrNoStudy) {
		// A study a published delete took is no longer in the catalog, and
		// whether it was ever sent to this webhook is read from the rows the
		// delete hides.
		err = fhir.NoStudy(ctx, st, patientLabel, studyLabel, identified)
	}
	if err == nil {
		// Read at each study, so a change of server.public-url applies to
		// the next resource built. An unreadable value names no endpoint.
		if public, perr := values.PublicURL(ctx); perr == nil && public != "" {
			study.DICOMwebBase = public + api.TenantWebPath(tenantName)
		}
	}
	return study, err
}

// patientStudies names the studies of a patient for an event that corrects
// the whole patient: the catalog's, or, for a published delete, those it
// hides when the tenant's database can read them.
func (w webhookStudies) patientStudies(ctx context.Context, tenantName, patientLabel string, hidden bool) ([]fhir.StudyName, bool, error) {
	st, err := w.reg.Store(tenantName)
	if err != nil {
		return nil, false, err
	}
	if hidden {
		hc, ok := st.(fhir.HiddenCatalog)
		if !ok {
			return nil, false, fhir.ErrNoHiddenRead
		}
		return fhir.HiddenStudies(ctx, hc, patientLabel)
	}
	reads, ok := st.(fhir.StudyReads)
	if !ok {
		return nil, false, fault.New(fault.Internal, "the tenant's database lacks the catalog a patient's studies are read from")
	}
	return fhir.PatientStudies(ctx, reads, patientLabel)
}

// webhookDeliveries answers the API's test of a webhook from the
// supervisor, and passes the API's notice of a change of a tenant's webhooks
// to it.
type webhookDeliveries struct{ s *webhook.Supervisor }

var _ api.WebhookDeliveries = webhookDeliveries{}

// WebhooksChanged makes the supervisor read the tenant's webhooks at once.
func (w webhookDeliveries) WebhooksChanged(tenantName string) { w.s.Poke(tenantName) }

// TestWebhook makes the test delivery through the supervisor, which
// connects and signs as a delivery would.
func (w webhookDeliveries) TestWebhook(ctx context.Context, tenantName, name string) (api.WebhookTestResult, error) {
	return apiTestResult(w.s.Test(ctx, tenantName, name))
}

// TestCandidate makes the test delivery to a webhook not saved through the
// supervisor.
func (w webhookDeliveries) TestCandidate(ctx context.Context, tenantName string, hook tenant.Webhook, fresh bool) (api.WebhookTestResult, error) {
	return apiTestResult(w.s.TestCandidate(ctx, tenantName, hook, fresh))
}

// apiTestResult gives a test delivery's result in the API's terms.
func apiTestResult(res webhook.TestResult, err error) (api.WebhookTestResult, error) {
	if err != nil {
		return api.WebhookTestResult{}, err
	}
	return api.WebhookTestResult{ID: res.ID, Code: res.Code, Phrase: res.Phrase, Delivered: res.Delivered, Unreachable: res.Unreachable, Refused: res.Refused, Unreadable: res.Unreadable, Duration: res.Duration}, nil
}
