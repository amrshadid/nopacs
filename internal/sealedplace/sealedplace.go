// SPDX-License-Identifier: Apache-2.0

// Package sealedplace says what each value sealed with the installation key
// is sealed under: its context, which the cipher binds to the value (package
// secret), made from its tenant's id and its row. The packages that seal a
// value (registry, place) make the same context; those that take every value
// there is, whatever it holds (a rotation of the key file, a tenant's export
// and import), ask here, so there is one list of them, and a place missing
// from it is an error rather than a value left behind.
package sealedplace

import (
	"strconv"
	"strings"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/registry"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// kind is what this package knows of one place of sealed values.
type kind struct {
	// row is how many names a value's row has.
	row int
	// context returns what the value is sealed under, in the database of
	// the tenant with this id, "" for the master's.
	context func(tenantID string, row []string) string
}

// kinds are every place of sealed values. A place missing here cannot be
// opened, and its first value stops a rotation or an export before anything
// is changed.
var kinds = map[master.SealedKind]kind{
	master.SealedTenantAddress: {1, func(_ string, r []string) string { return registry.AddressContext(r[0]) }},
	master.SealedTenantSecret: {1, func(id string, r []string) string {
		return registry.SecretContext(id, tenant.SecretName(r[0]))
	}},
	master.SealedStorageSecret:     {1, func(id string, r []string) string { return place.SecretContext(id, r[0]) }},
	master.SealedSenderCredential:  {1, func(id string, r []string) string { return place.CredentialContext(id, r[0]) }},
	master.SealedWebhookCredential: {1, func(id string, r []string) string { return place.WebhookCredentialContext(id, r[0]) }},
	master.SealedWebhookSecret: {2, func(id string, r []string) string {
		version, err := strconv.Atoi(r[1])
		if err != nil {
			return ""
		}
		return place.WebhookSecretContext(id, r[0], version)
	}},
	master.SealedNodeCredential:    {1, func(id string, r []string) string { return place.NodeCredentialContext(id, r[0]) }},
	master.SealedRetrieveSelection: {1, func(id string, r []string) string { return place.RetrieveSelectionContext(id, r[0]) }},
	master.SealedCommitmentRequest: {2, func(id string, r []string) string { return place.CommitmentRequestContext(id, r[0], r[1]) }},
	master.SealedBackupSecret:      {1, func(_ string, r []string) string { return place.SecretContext("", r[0]) }},
	master.SealedWorklistStep:      {1, func(id string, r []string) string { return place.WorklistStepContext(id, r[0]) }},
}

// Kinds returns every place's name, in no order.
func Kinds() []master.SealedKind {
	out := make([]master.SealedKind, 0, len(kinds))
	for k := range kinds {
		out = append(out, k)
	}
	return out
}

// Context returns the context the value of this kind and row is sealed under
// in the database of the tenant with this id, "" for the master's.
func Context(tenantID string, k master.SealedKind, row []string) (string, error) {
	known, ok := kinds[k]
	if !ok || len(row) != known.row {
		return "", fault.New(fault.Internal, "a sealed value of the kind "+string(k)+" has no known context")
	}
	return known.context(tenantID, row), nil
}

// Name returns what a message calls the value of this kind and row: its place
// and its row, never anything of the value.
func Name(k master.SealedKind, row []string) string {
	return strings.ReplaceAll(string(k), "-", " ") + " " + strings.Join(row, " ")
}
