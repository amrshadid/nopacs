// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/dicomweb"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A request by a study link reads one study. The study is found once, when
// the request starts, and every way from a request to the catalog passes one
// of three gates here: a retrieve finds its study or series through opens, a
// search is bound to the study before it is planned (bindSearch), and each
// row a search keeps is held to it again (opensRow). The gates answer
// another study as one the tenant lacks, with the same words, so a link
// tells nothing of what else the tenant holds.

// linkedStudy is the one study a request by a study link reads.
type linkedStudy struct {
	// id is the link's id.
	id string
	// study is the study as the catalog held it when the request started,
	// and held whether it did: a study deleted, or one that a rebuild of the
	// catalog gave the link's id in place of it, opens nothing.
	study tenant.CatalogStudy
	held  bool
}

// bindLink finds the study of the study link the request came by, and sets
// the headers every answer by a link carries; it does nothing for a request
// by a key.
func (x *webRequest) bindLink(ctx context.Context) error {
	l, linked := x.d.Principal().StudyLink()
	if !linked {
		return nil
	}
	x.link = &linkedStudy{id: l.ID}
	s, err := tenant.StudyOfLink(ctx, x.p, tenant.StudyLink{ID: l.ID, StudyID: l.StudyID, StudyUID: l.StudyUID})
	if fault.KindOf(err) == fault.NotFound {
		return nil
	}
	if err != nil {
		return err
	}
	x.link.study, x.link.held = s, true
	return nil
}

// linkHeaders sets what every answer to a study link's holder carries, a
// refusal too: no cache keeps it past the link's end, and a page that opened
// a URL holding the token sends it to no other site.
func linkHeaders(h http.Header) {
	h.Set("Cache-Control", "private, no-store")
	h.Set("Referrer-Policy", "no-referrer")
}

// opens reports whether the request may read the study of the Study Instance
// UID: any for a request by a key, the link's own for one by a study link.
func (x *webRequest) opens(studyUID string) bool {
	return x.link == nil || (x.link.held && studyUID == x.link.study.StudyUID)
}

// opensRow is opens for a row of the catalog, by its study's stable id.
func (x *webRequest) opensRow(studyID string) bool {
	return x.link == nil || (x.link.held && studyID == x.link.study.ID)
}

// bindSearch makes q a search of the link's study alone, whatever it asked,
// and reports whether it can match anything there: a query that names
// another study, or that comes by a link whose study is gone, matches
// nothing, before anything of it is planned or refused. A request by a key
// is left as it is.
func (x *webRequest) bindSearch(q *dicomweb.Query) bool {
	if x.link == nil {
		return true
	}
	if !x.link.held {
		return false
	}
	uid := x.link.study.StudyUID
	if k, ok := q.Key(dicomweb.TagStudyInstanceUID); ok && !slices.Contains(uidsOf(k), uid) {
		return false
	}
	keys := slices.DeleteFunc(slices.Clone(q.Keys), func(k dicomweb.Key) bool { return k.Tag == dicomweb.TagStudyInstanceUID })
	keys = append(keys, dicomweb.Key{Tag: dicomweb.TagStudyInstanceUID, Keyword: dicomweb.TagStudyInstanceUID.GetKeyword(),
		VR: "UI", Match: dicomweb.MatchSingle, Value: uid})
	slices.SortStableFunc(keys, func(a, b dicomweb.Key) int { return int(int64(a.Tag) - int64(b.Tag)) })
	q.Keys = keys
	return true
}

// root returns the path of the DICOMweb root the request was made under, so
// a Retrieve URL or a BulkDataURI of its answer is fetched the way the
// request was: by the header on the tenant's own root, or by the token on
// the root that holds it.
func (x *webRequest) root() string {
	if token := x.r.PathValue("token"); token != "" {
		return StudyLinkPath(x.tenant, token)
	}
	return tenantWebPath(x.tenant)
}

// withoutToken returns text with the study link's token the request presented
// left out: a refusal names the search key it could not serve, and a holder
// who puts the token there by mistake must not write it into the audit log.
func (x *webRequest) withoutToken(text string) string {
	if _, linked := x.d.Principal().StudyLink(); !linked {
		return text
	}
	token := x.r.PathValue("token")
	if token == "" {
		_, token, _ = strings.Cut(strings.TrimSpace(x.r.Header.Get("Authorization")), " ")
		token = strings.TrimSpace(token)
	}
	if token == "" {
		return text
	}
	return strings.ReplaceAll(text, token, "(the link's token)")
}

// errLinkEnded ends a request whose study link ended while it was served.
// It is the answer a new request would get; reason says which end, for the
// audit entry alone.
type errLinkEnded struct {
	error
	reason string
}

// Unwrap returns the answer.
func (e errLinkEnded) Unwrap() error { return e.error }

// linkEnd returns errLinkEnded when the request's link, read again, no longer
// opens its study, the error of a link that could not be read, and nil for
// an open one.
func (x *webRequest) linkEnd(ctx context.Context) error {
	if f := x.c.seams.linkLookupFails; f != nil {
		if err := f(); err != nil {
			return err
		}
	}
	ended := func(reason string) error {
		return errLinkEnded{error: fault.New(fault.Unauthenticated, access.MessageUnauthenticated), reason: reason}
	}
	l, err := x.p.StudyLink(ctx, x.link.id)
	if fault.KindOf(err) == fault.NotFound {
		return ended("the study link is no longer kept")
	}
	if err != nil {
		return err
	}
	state, err := x.c.studyLinkState(ctx, x.tenant, x.st, l)
	if err != nil {
		return err
	}
	switch state {
	case access.StudyLinkOpen:
		return nil
	case access.StudyLinkRevoked:
		return ended("the study link was revoked while its request was served")
	case access.StudyLinkExpired:
		return ended("the study link expired while its request was served")
	case access.StudyLinkOff:
		return ended("study links were turned off for the tenant (study-link.enabled) while the request was served")
	default:
		return ended("the tenant was handed to another installation while the request was served")
	}
}

// watchLink is linkEnd for the checks of an answer in progress: only a
// definite end cuts it. A lookup that fails for another reason (a database
// briefly unreachable) is asked again at the next check.
func (x *webRequest) watchLink(ctx context.Context) error {
	err := x.linkEnd(ctx)
	if errors.As(err, new(errLinkEnded)) {
		return err
	}
	return nil
}

// stillOpen judges a request by a study link again just before the first
// byte of its answer: a search or a picture may take longer to plan than the
// link has left, and what is checked when the request arrives says nothing
// of that. It records what it refuses; nil for a request by a key, which is
// checked again while its answer runs.
func (x *webRequest) stillOpen(ctx context.Context) error {
	if x.link == nil {
		return nil
	}
	if f := x.c.seams.beforeLinkCheck; f != nil {
		f()
	}
	if _, err := x.c.access.Confirm(ctx, x.d); err != nil {
		return err
	}
	err := x.linkEnd(ctx)
	if err != nil {
		x.recordLinkEnd(err, x.facts(nil))
	}
	return err
}

// recordLinkEnd records a request its link's end refused, in the
// installation's log as the check's own refusals are: a refused caller
// causes no write in a tenant's database. An error that is no end is
// recorded as the failure it is.
func (x *webRequest) recordLinkEnd(err error, facts access.Facts) {
	var ended errLinkEnded
	if errors.As(err, &ended) {
		x.c.record(x.d, nil, master.OutcomeRefused, ended.reason, facts)
		return
	}
	outcome, reason := outcomeOf(err)
	x.c.record(x.d, x.st, outcome, reason, facts)
}
