// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"strconv"
	"time"

	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/dirimport"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/snapshot"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/trial"
)

// HoldServerReads takes every read the server of h holds open at once, as
// MaxServerReads callers each holding one would, and returns their release.
func HoldServerReads(h Handlers) func() {
	var releases []func()
	for i := range MaxServerReads {
		release, err := h.c.reads.Take("held/" + strconv.Itoa(i))
		if err != nil {
			break
		}
		releases = append(releases, release)
	}
	return func() {
		for _, r := range releases {
			r()
		}
	}
}

// ReadsWaiting is how many reads of h wait for one to end.
func ReadsWaiting(h Handlers) int { return h.c.reads.Waiting() }

// SetReadWait makes a DICOMweb read of h past its bound wait d for one to
// end instead of checkedread.ReadWait; a negative d refuses it at once.
func SetReadWait(h Handlers, d time.Duration) { h.c.seams.readWait = d }

// SetExportPage makes the bulk export of h read n rows a page instead of the
// most a page holds.
func SetExportPage(h Handlers, n int) { h.c.seams.exportPage = n }

// SetSortRows makes the searches and exports of h bound an order the
// database sorts by n rows instead of the tenant's search.sort-rows.
func SetSortRows(h Handlers, n int64) { h.c.seams.sortRows = n }

// SetSortRowsRead makes the services of h tell read the search.sort-rows
// each sorted search or export reads from the tenant's settings.
func SetSortRowsRead(h Handlers, read func(n int64)) { h.c.seams.sortRowsRead = read }

// SetPortProbe makes the services of h probe a port with probe instead of
// binding it, so a test sees each port tried and on which address.
func SetPortProbe(h Handlers, probe place.Probe) { h.c.seams.probe = probe }

// SetImportCheck makes the services of h check an import job against roots
// instead of the installation's import roots, bounded by timeout instead of
// the server's bound when timeout is not zero.
func SetImportCheck(h Handlers, roots dirimport.Roots, timeout time.Duration) {
	h.c.seams.importRoots, h.c.seams.importCheck = roots, timeout
}

// SetSummarySend makes the summary of every export by h meet err in place
// of its Send, after the export's data was streamed.
func SetSummarySend(h Handlers, err error) { h.c.seams.summarySend = err }

// SetBackupDatabases makes every backup by h read each database through
// wrap, given the tenant's name ("" for the master) and the database.
func SetBackupDatabases(h Handlers, wrap func(tenantName string, db snapshot.Database) snapshot.Database) {
	h.c.seams.backupDatabase = wrap
}

// SetBackupStarter makes h begin the backups asked for with b.
func SetBackupStarter(h Handlers, b BackupStarter) { h.c.backupRuns = b }

// SetBackupLimit makes every backup by h bounded by limit in place of
// backup.max-duration, whose least value is a minute.
func SetBackupLimit(h Handlers, limit time.Duration) { h.c.seams.backupLimit = limit }

// SetWebMaxAnswer makes every DICOMweb answer by h hold at most n bytes of
// results in place of the 64 MiB it holds.
func SetWebMaxAnswer(h Handlers, n int64) { h.c.seams.maxAnswer = n }

// SetWebDecodeWait makes a DICOMweb read by h wait at most d for a place
// among the server's transcodes in place of the 30 seconds it waits.
func SetWebDecodeWait(h Handlers, d time.Duration) { h.c.seams.decodeWait = d }

// SetWebResultMade makes made run as each result of a DICOMweb search by h
// is made, before it is written.
func SetWebResultMade(h Handlers, made func()) { h.c.seams.resultMade = made }

// SetWebMaxPassed makes every DICOMweb search by h pass over at most n rows
// it does not keep, in place of the 10,000 it passes over.
func SetWebMaxPassed(h Handlers, n int) { h.c.seams.maxPassed = n }

// SetRecheck makes every stream by h check its caller's key again each
// every, in place of RecheckInterval.
func SetRecheck(h Handlers, every time.Duration) { h.c.seams.recheck = every }

// SetBeforeLinkCheck makes run run just before h judges an answer by a study
// link for its first byte, when the answer is planned and nothing of it sent.
func SetBeforeLinkCheck(h Handlers, run func()) { h.c.seams.beforeLinkCheck = run }

// SetLinkLookupFails makes each check of a study link by h after the one its
// request arrives with meet the error fails returns, when it returns one,
// instead of the database's answer.
func SetLinkLookupFails(h Handlers, fails func() error) { h.c.seams.linkLookupFails = fails }

// SetLayoutBuilt makes built run each time h lays out a package part.
func SetLayoutBuilt(h Handlers, built func()) { h.c.seams.layoutBuilt = built }

// SetPackageRead makes read run before each read of a package member's bytes
// by h, with the request's context.
func SetPackageRead(h Handlers, read func(ctx context.Context)) { h.c.seams.packageRead = read }

// SetPackageLookupFails makes each check of a package during a transfer by
// h meet the error fails returns, when it returns one, instead of the
// database's answer.
func SetPackageLookupFails(h Handlers, fails func() error) { h.c.seams.packageLookupFails = fails }

// SetCRCFilled makes filled run each time h reads an instance to fill its
// CRC-32 for a ZIP package.
func SetCRCFilled(h Handlers, filled func()) { h.c.seams.crcFilled = filled }

// SetGuarding makes the guard of every delete by h that lifts retention,
// and of every clock's confirmation on the installation, run fn first,
// inside the change's transaction, after the request was let in.
func SetGuarding(h Handlers, fn func()) { h.c.seams.guarding = fn }

// SetSenderHealths makes the services of h answer a sender's health from
// healths, as the part of the server that sends would.
func SetSenderHealths(h Handlers, healths SenderHealths) { h.c.senders = healths }

// SetSenderTests makes the services of h test a sender's peer through
// tester, as the part of the server that sends would.
func SetSenderTests(h Handlers, tester SenderTester) { h.c.senderTests = tester }

// SetWebhooks makes the services of h tell w of each change of a tenant's
// webhooks and test a webhook through it, as the part of the server that
// delivers would.
func SetWebhooks(h Handlers, w WebhookDeliveries) { h.c.webhooks = w }

// SetNodes sets what the handlers reach a tenant's nodes through.
func SetNodes(h Handlers, n NodeClients) { h.c.nodes = n }

// SetDirectoryProbeTimeout sets how long the test of a directory storage
// not saved may hold the lock of the installation's places.
func SetDirectoryProbeTimeout(h Handlers, d time.Duration) { h.c.seams.directoryProbe = d }

// SetTLSDir sets where the handlers find a tenant's TLS directory.
func SetTLSDir(h Handlers, dir func(tenantName string) string) { h.c.tlsDir = dir }

// TakeNodeQuery takes a place among a tenant's queries of nodes running at
// once, as a query does.
func TakeNodeQuery(h Handlers, tenantName string) (release func(), err error) {
	return h.c.takeNodeQuery(tenantName)
}

// Pending is the table of the methods whose service is not served yet,
// with the methods of Methods, so a test holds each of its lines to the
// method's Role line before the service is served.
type Pending struct{}

// RequestFor is Methods.RequestFor over the methods not served yet.
func (Pending) RequestFor(procedure string) (proto.Message, bool) {
	return requestFor(pendingRules, procedure)
}

// Requirement is Methods.Requirement over the methods not served yet.
func (Pending) Requirement(procedure string, msg proto.Message) (access.Requirement, access.Request) {
	return requirementIn(pendingRules, procedure, msg)
}

// Procedures returns the full procedure name of every method not served
// yet that has a line in the table.
func (Pending) Procedures() []string {
	out := make([]string, 0, len(pendingRules))
	for p := range pendingRules {
		out = append(out, p)
	}
	return out
}

// DownloadMethod is the method the audit entry of a plain HTTP download
// names.
const DownloadMethod = DownloadPattern

// DownloadFacts is the requirement and the audit facts of a plain HTTP
// download of an instance with these parts of its path, and whether it
// carries a Range and a window.
func DownloadFacts(tenant, patient, study, series, instance string, ranged, window bool) (access.Requirement, access.Request) {
	return downloadNeed(download{Tenant: tenant, Patient: patient, Study: study, Series: series, Instance: instance, Ranged: ranged, Window: window})
}

// HoldTrialPlaces takes n of the places the services keep for trial runs,
// as that many trials running would, and returns the function that gives
// them back.
func HoldTrialPlaces(h Handlers, n int) func() {
	for range n {
		h.c.trials <- struct{}{}
	}
	return func() {
		for range n {
			<-h.c.trials
		}
	}
}

// SafeTrial is trial.SafeError: what a trial's error is answered and logged as.
func SafeTrial(err error) error { return trial.SafeError(err) }

// EncryptionMessage is encryptionMessage, for the test of what a status
// says of an S3 storage's encryption.
var EncryptionMessage = encryptionMessage

// SetSeriesFromCatalog makes a search of series by h answer the keys the
// catalog also holds (modality, description, number) from the catalog's
// lists instead of the search tables.
func SetSeriesFromCatalog(h Handlers, on bool) { h.c.seams.seriesFromCatalog = on }

// PackageEnded is packageEnded, for the test of what each state of a package
// answers.
func PackageEnded(pk tenant.Package, now time.Time) (string, int) { return packageEnded(pk, now) }

// ReadFailsClosed is readFailsClosed, for the test of which callers a failed
// read of a retried job ends.
func ReadFailsClosed(masked bool, err error) bool { return readFailsClosed(masked, err) }

// JudgeMasked returns the judge of one stream by h of the masked key of d:
// which of the events given of a tenant, of the types it judges, the stream
// carries, by cursor. What the stream keeps of one call serves the next.
func JudgeMasked(h Handlers, d access.Decision) func(ctx context.Context, tenantName string, st tenant.Store, evs []tenant.Event) map[string]bool {
	return newMaskedFeed(h.c, d).decide
}

// LeftHidden is leftHidden, what a masked key is told of the members it may
// not read.
const LeftHidden = leftHidden

// PackageMessage is packageMessage, for the test of how long an answer may be.
func PackageMessage(p tenant.Package, left []tenant.PackageLeftOut) *v1.DownloadPackage {
	return packageMessage(p, left)
}

// GroupLeftOut is groupLeftOut, for the test of what the answer of a package
// of a snapshot holds whatever the number of instances it lacks.
func GroupLeftOut(id string, rows []tenant.PackageLeftOut) []tenant.PackageLeftOut {
	return groupLeftOut(id, rows)
}

// AskFiles asks stat for the files of members with one worker and returns why
// each cannot be read now.
func AskFiles(members []tenant.DatasetMemberNow, stat func(tenant.DatasetMemberNow) (blob.Info, error)) []string {
	out := make([]string, len(members))
	askFiles(members, 1, out, func() (fileAsk, func()) { return stat, func() {} })
	return out
}

// WithoutPictures is withoutPictures, the data set a masked key's header is
// answered with.
func WithoutPictures(js []byte) ([]byte, error) { return withoutPictures(js) }
