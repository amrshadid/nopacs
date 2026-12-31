// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// path splits the catalog path a place was opened with, "patient/study" or
// "patient/study/series", into its labels, always three.
func path(a placeArgs) []string {
	p := strings.SplitN(a.name, "/", 3)
	for len(p) < 3 {
		p = append(p, "")
	}
	return p
}

// pathOf is the labels of the path that are given, for a form that takes as
// much of a path as is known.
func pathOf(a placeArgs) []string {
	if a.name == "" {
		return nil
	}
	return strings.Split(a.name, "/")
}

// dataPlaces are the places of what a tenant holds and of moving it: the
// catalog from patient to instance, search, sending, downloading, the jobs
// that do the work and the transfers between tenants.
func dataPlaces() []Place {
	adminPlain := need{role: v1.Role_ROLE_ADMIN, plain: true}
	operatorPlain := need{role: v1.Role_ROLE_OPERATOR, plain: true}
	return []Place{
		{ID: "tenant/catalog", Parent: "tenant", Words: "catalog", Title: "Patients of {tenant}", Group: "Explore", Key: "c", Command: "nopacs catalog patients {tenant}",
			Topic: string(topicCatalog), need: readerNeed, jump: true, rows: "patient", Methods: []string{"CatalogService.ListPatients"},
			open: byTenant(newPatientList)},
		{ID: "tenant/patient", Parent: "tenant/catalog", Words: "patient studies", Title: "Studies of {name}", Command: "nopacs catalog studies {tenant} {name}",
			Topic: string(topicCatalog), need: readerNeed, jump: true, thing: "patient", Methods: []string{"CatalogService.ListStudies"},
			open: rowOf(newPatientList)},
		{ID: "tenant/study", Parent: "tenant/patient", Words: "study series", Title: "Series of {name}", Command: "nopacs catalog series {tenant} {name}",
			Topic: string(topicCatalog), need: readerNeed, Methods: []string{"CatalogService.ListSeries"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				p := path(a)
				return newSeriesList(c, a.tenant, p[0], p[1])
			}},
		{ID: "tenant/series", Parent: "tenant/study", Words: "series", Title: "Series {name}", Command: "nopacs series show {tenant} {name}",
			Topic: string(topicCatalog), need: readerNeed, Methods: []string{"CatalogService.GetSeries"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				p := path(a)
				return fetched(newSeriesDetail(c, a.tenant, &v1.Series{PatientLabel: p[0], StudyLabel: p[1], Label: p[2]}), nil)
			}},
		{ID: "tenant/series/instances", Parent: "tenant/series", Words: "instances headers", Title: "Instances of {name}", Command: "nopacs series show {tenant} {name} --metadata",
			Topic: string(topicCatalog), need: readerNeed, Methods: []string{"MetadataService.GetSeriesMetadata"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				p := path(a)
				return newHeaderList(c, a.tenant, &v1.Series{PatientLabel: p[0], StudyLabel: p[1], Label: p[2]})
			}},
		{ID: "tenant/series/header", Parent: "tenant/series/instances", Words: "instance header", Title: "Header of {other}", Command: "nopacs series show {tenant} {name} --metadata",
			Topic: string(topicCatalog), need: readerNeed, Methods: []string{"MetadataService.GetInstanceMetadata"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				p := path(a)
				return newInstanceHeader(c, a.tenant, &v1.Series{PatientLabel: p[0], StudyLabel: p[1], Label: p[2]}, a.other)
			}},
		{ID: "tenant/series/links", Parent: "tenant/series", Words: "download links", Title: "Links of {name}", Command: "nopacs series link {tenant} {name}",
			Topic: string(topicLinks), need: readerNeed, Undo: "cannot be undone: a link works until it expires", Methods: []string{"DataService.MakeLinks"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				p := path(a)
				return newLinks(c, a.tenant, &v1.Series{PatientLabel: p[0], StudyLabel: p[1], Label: p[2]}, a.other)
			}},
		{ID: "tenant/ingest", Parent: "tenant/patient", Words: "how it arrived", Title: "How {name} arrived", Command: "nopacs study ingest {tenant} {name}",
			Topic: string(topicReceptions), need: readerNeed, Methods: []string{"ReceptionService.GetStudyIngest"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				p := path(a)
				return newStudyIngest(c, a.tenant, p[0], p[1])
			}},
		{ID: "tenant/selection", Parent: "tenant/catalog", Words: "selection", Title: "Selection of {tenant}", Command: "nopacs dataset download {tenant} --plan",
			Topic: string(topicCatalog), need: readerNeed, jump: true, open: func(c *ctx, a placeArgs) (screen, tea.Cmd) { return newSelectionScreen(c, a.tenant) }},
		{ID: "tenant/download", Parent: "tenant/catalog", Words: "download", Title: "Download {name}", Command: "nopacs dataset download {tenant}",
			Topic: string(topicDownload), need: readerNeed, Methods: []string{"DataService.ReadFiles"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				if len(pathOf(a)) == 0 {
					return newSelectionDownloadForm(c, a.tenant), nil
				}
				return newDownloadForm(c, a.tenant, pathOf(a)), nil
			}},
		{ID: "tenant/packages", Parent: "tenant", Words: "download packages", Title: "Download packages of {tenant}", Command: "nopacs dataset package list {tenant}",
			Topic: string(topicPackages), need: readerNeed, jump: true, rows: "package", Methods: []string{"DownloadService.ListPackages"},
			Purpose: "The archives of a set that one link serves without a key, for a platform to hand its user. Make one after its plan is shown, and revoke a link to end it.",
			open:    byTenant(newPackageList)},
		{ID: "tenant/package", Parent: "tenant/packages", Words: "package", Title: "Package {name}", Command: "nopacs dataset package show {tenant} {name}",
			Topic: string(topicPackages), need: readerNeed, thing: "package", Methods: []string{"DownloadService.GetPackage"},
			Purpose: "One download package: where it stands, what it holds, when its link ends and what it left out. The link itself is never shown again.",
			open:    rowOf(newPackageList)},
		{ID: "tenant/package/new", Parent: "tenant/packages", Words: "make package", Title: "Make a download package in {tenant}", Command: "nopacs dataset package create {tenant}",
			Topic: string(topicPackages), need: need{role: v1.Role_ROLE_READER, byKey: true}, jump: true, Undo: "nopacs dataset package revoke TENANT ID",
			Methods: []string{"DownloadService.CreatePackage", "DownloadService.PlanPackage"},
			open:    func(c *ctx, a placeArgs) (screen, tea.Cmd) { return newPackageForm(c, a.tenant, a.name), nil }},
		{ID: "tenant/package/revoke", Parent: "tenant/package", Words: "revoke package", Title: "Revoke package {name}", Command: "nopacs dataset package revoke {tenant} {name}",
			Topic: string(topicPackages), need: readerNeed, Undo: "cannot be undone: make a new package",
			Methods: []string{"DownloadService.RevokePackage"},
			open:    formByName(newRevokePackage)},
		{ID: "tenant/datasets", Parent: "tenant", Words: "dataset snapshots", Title: "Dataset snapshots of {tenant}", Command: "nopacs dataset snapshot list {tenant}",
			Topic: string(topicDatasets), need: readerNeed, jump: true, rows: "snapshot", Methods: []string{"DatasetService.ListDatasets"},
			Purpose: "Exactly which instances a set was, with their checksums, never changed. Make one before you train a model, to say later which images it used.",
			open:    byTenant(newDatasetList)},
		{ID: "tenant/dataset", Parent: "tenant/datasets", Words: "snapshot", Title: "Dataset snapshot {name}", Command: "nopacs dataset snapshot show {tenant} {name}",
			Topic: string(topicDatasets), need: readerNeed, thing: "snapshot", Methods: []string{"DatasetService.GetDataset"},
			Purpose: "One snapshot: its moment, how many instances it names and the digest that stands for all of them. See what became of each, export the files, or delete the list.",
			open:    rowOf(newDatasetList)},
		{ID: "tenant/dataset/members", Parent: "tenant/dataset", Words: "snapshot instances", Title: "Instances of snapshot {name}", Command: "nopacs dataset snapshot resolve {tenant} {name}",
			Topic: string(topicDatasets), need: readerNeed, Methods: []string{"DatasetService.ResolveDataset"},
			Purpose: "What became of each instance since: current, replaced by another revision, deleted, or with its file out of reach now.",
			open:    listByName(newDatasetMembers)},
		{ID: "tenant/dataset/new", Parent: "tenant/datasets", Words: "make snapshot", Title: "Make a dataset snapshot in {tenant}", Command: "nopacs dataset snapshot create {tenant}",
			Topic: string(topicDatasets), need: operatorNeed, jump: true, Undo: "nopacs dataset snapshot delete TENANT ID",
			Methods: []string{"DatasetService.CreateDataset"},
			open:    formOf(newDatasetForm)},
		{ID: "tenant/dataset/export", Parent: "tenant/dataset", Words: "export snapshot", Title: "Export snapshot {name}", Command: "nopacs dataset package create {tenant} --snapshot {name}",
			Topic: string(topicDatasets), need: readerNeed, Undo: "nopacs dataset package revoke TENANT ID",
			Methods: []string{"DownloadService.PlanPackage", "DownloadService.CreatePackage"},
			open:    formByName(newDatasetExport)},
		{ID: "tenant/dataset/delete", Parent: "tenant/dataset", Words: "delete snapshot", Title: "Delete snapshot {name}", Command: "nopacs dataset snapshot delete {tenant} {name}",
			Topic: string(topicDatasets), need: operatorNeed, Undo: "cannot be undone: the same list cannot be made again once the catalog has changed",
			Methods: []string{"DatasetService.DeleteDataset"},
			open:    formByName(newDeleteDataset)},
		{ID: "tenant/study-links", Parent: "tenant", Words: "study links", Title: "Study links of {tenant}", Command: "nopacs study link list {tenant} --ended",
			Topic: string(topicStudyLinks), need: readerNeed, jump: true, rows: "study link", Methods: []string{"StudyLinkService.ListStudyLinks"},
			Purpose: "Who may read a study from outside: each link opens one study, read-only, in a DICOMweb viewer until it ends. Make one, and revoke one to end it.",
			open:    byTenant(newStudyLinkList)},
		{ID: "tenant/study-link", Parent: "tenant/study-links", Words: "study link", Title: "Study link {name}", Command: "nopacs study link show {tenant} {name}",
			Topic: string(topicStudyLinks), need: readerNeed, thing: "study link", Methods: []string{"StudyLinkService.GetStudyLink"},
			Purpose: "One study link: where it stands, the study it opens now, when it ends and the key that made it. The link itself is never shown again.",
			open:    rowOf(newStudyLinkList)},
		{ID: "tenant/study-link/new", Parent: "tenant/study-links", Words: "make study link", Title: "Make a study link in {tenant}", Command: "nopacs study link create {tenant}",
			Topic: string(topicStudyLinks), need: need{role: v1.Role_ROLE_READER, byKey: true}, jump: true, Undo: "nopacs study link revoke TENANT ID",
			Methods: []string{"StudyLinkService.CreateStudyLink"},
			open:    func(c *ctx, a placeArgs) (screen, tea.Cmd) { return newStudyLinkForm(c, a.tenant, a.name), nil }},
		{ID: "tenant/study-link/revoke", Parent: "tenant/study-link", Words: "revoke study link", Title: "Revoke study link {name}", Command: "nopacs study link revoke {tenant} {name}",
			Topic: string(topicStudyLinks), need: readerNeed, Undo: "cannot be undone: make a new link",
			Methods: []string{"StudyLinkService.RevokeStudyLink"},
			open:    formByName(newRevokeStudyLink)},
		{ID: "tenant/prepared", Parent: "tenant", Words: "prepared studies", Title: "Prepared studies of {tenant}", Command: "nopacs prepared study list {tenant}",
			Topic: string(topicPrepared), need: readerNeed, Group: "Data in", Key: "P", jump: true, rows: "prepared study", Methods: []string{"PreparedService.ListPreparedStudies", "MonitorService.Watch"},
			Purpose: "Studies prepared before their files arrive: whether each still waits, was filled or expired. Prepare one, change its label or expiry, or remove it.",
			open:    byTenant(newPreparedStudyList)},
		{ID: "tenant/prepared/add", Parent: "tenant/prepared", Words: "prepare study", Title: "Prepare a study in {tenant}", Command: "nopacs prepared study create {tenant}",
			Topic: string(topicPrepared), need: need{role: v1.Role_ROLE_WRITER}, jump: true, Undo: "nopacs prepared study remove TENANT ID --reason TEXT", Methods: []string{"PreparedService.CreatePreparedStudy", "PreparedService.ListPreparedPatients"},
			open: flowOf(newPreparedStudyFlow)},
		{ID: "tenant/prepared/study", Parent: "tenant/prepared", Words: "prepared study", Title: "Prepared study {name}", Command: "nopacs prepared study show {tenant} {name}",
			Topic: string(topicPrepared), need: readerNeed, thing: "prepared study", Methods: []string{"PreparedService.GetPreparedStudy"},
			Purpose: "One prepared study: where it stands, the labels its files will be archived under and when it is removed if nothing arrives.",
			open:    rowOf(newPreparedStudyList)},
		{ID: "tenant/prepared/change", Parent: "tenant/prepared/study", Words: "change prepared study", Title: "Change prepared study {name}", Command: "nopacs prepared study update {tenant} {name}",
			Topic: string(topicPrepared), need: need{role: v1.Role_ROLE_WRITER}, Undo: "nopacs prepared study update TENANT ID with the values it had", Methods: []string{"PreparedService.UpdatePreparedStudy", "PreparedService.GetPreparedStudy"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return nil, preparedByIDFlow(c, a.tenant, "study", a.name)
			}},
		{ID: "tenant/prepared/remove", Parent: "tenant/prepared/study", Words: "remove prepared study", Title: "Remove prepared study {name}", Command: "nopacs prepared study remove {tenant} {name}",
			Topic: string(topicPrepared), need: need{role: v1.Role_ROLE_WRITER}, Undo: "cannot be undone: prepare it again, with a new id and UID", Methods: []string{"PreparedService.RemovePreparedStudy"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newRemovePrepared(c, a.tenant, "study", a.name, 1), nil
			}},
		{ID: "tenant/prepared/patients", Parent: "tenant/prepared", Words: "prepared patients", Title: "Prepared patients of {tenant}", Command: "nopacs prepared patient list {tenant}",
			Topic: string(topicPrepared), need: readerNeed, jump: true, rows: "prepared patient", Methods: []string{"PreparedService.ListPreparedPatients", "MonitorService.Watch"},
			Purpose: "Patients prepared before their files arrive, those made with a prepared study among them.",
			open:    byTenant(newPreparedPatientList)},
		{ID: "tenant/prepared/patient/add", Parent: "tenant/prepared/patients", Words: "prepare patient", Title: "Prepare a patient in {tenant}", Command: "nopacs prepared patient create {tenant}",
			Topic: string(topicPrepared), need: need{role: v1.Role_ROLE_WRITER}, jump: true, Undo: "nopacs prepared patient remove TENANT ID --reason TEXT", Methods: []string{"PreparedService.CreatePreparedPatient"},
			open: formOf(newPreparedPatientForm)},
		{ID: "tenant/prepared/patient", Parent: "tenant/prepared/patients", Words: "prepared patient", Title: "Prepared patient {name}", Command: "nopacs prepared patient show {tenant} {name}",
			Topic: string(topicPrepared), need: readerNeed, thing: "prepared patient", Methods: []string{"PreparedService.GetPreparedPatient"},
			Purpose: "One prepared patient: where it stands, its id and when it is removed if nothing arrives.",
			open:    rowOf(newPreparedPatientList)},
		{ID: "tenant/prepared/patient/change", Parent: "tenant/prepared/patient", Words: "change prepared patient", Title: "Change prepared patient {name}", Command: "nopacs prepared patient update {tenant} {name}",
			Topic: string(topicPrepared), need: need{role: v1.Role_ROLE_WRITER}, Undo: "nopacs prepared patient update TENANT ID with the values it had", Methods: []string{"PreparedService.UpdatePreparedPatient", "PreparedService.GetPreparedPatient"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return nil, preparedByIDFlow(c, a.tenant, "patient", a.name)
			}},
		{ID: "tenant/prepared/patient/remove", Parent: "tenant/prepared/patient", Words: "remove prepared patient", Title: "Remove prepared patient {name}", Command: "nopacs prepared patient remove {tenant} {name}",
			Topic: string(topicPrepared), need: need{role: v1.Role_ROLE_WRITER}, Undo: "cannot be undone: prepare it again, with a new id", Methods: []string{"PreparedService.RemovePreparedPatient"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newRemovePrepared(c, a.tenant, "patient", a.name, 1), nil
			}},
		{ID: "tenant/send", Parent: "tenant/catalog", Words: "send", Title: "Send {name}", Command: "nopacs job create {tenant} --sender SENDER",
			Topic: string(topicJobs), need: operatorPlain, Undo: "nopacs job cancel TENANT ID while it runs",
			Methods: with(choiceMethods, "AccessService.WhoAmI", "JobService.CreateJob"),
			open:    func(c *ctx, a placeArgs) (screen, tea.Cmd) { return nil, newSendFlow(c, a.tenant, pathOf(a)) }},
		{ID: "tenant/edit", Parent: "tenant/catalog", Words: "edit headers", Title: "Edit headers in {tenant}", Command: "nopacs correction edit {tenant}",
			Topic: string(topicCorrections), need: adminPlain, Undo: "nopacs correction undo TENANT ID", Methods: []string{"CorrectionService.Edit", "CorrectionService.GetCorrection"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) { return newEditForm(c, a.tenant, a.name, a.other), nil }},
		{ID: "tenant/move", Parent: "tenant/catalog", Words: "move study", Title: "Move a study in {tenant}", Command: "nopacs correction move {tenant} {name}",
			Topic: string(topicCorrections), need: adminPlain, Undo: "nopacs correction undo TENANT ID", Methods: []string{"CorrectionService.Merge", "CorrectionService.Move"},
			open: formByName(newMoveForm)},
		{ID: "tenant/merge", Parent: "tenant/catalog", Words: "merge patient", Title: "Merge a patient in {tenant}", Command: "nopacs correction merge {tenant} {name}",
			Topic: string(topicCorrections), need: adminPlain, Undo: "nopacs correction undo TENANT ID", Methods: []string{"CorrectionService.Merge", "CorrectionService.Move"},
			open: formByName(newMergeForm)},
		{ID: "tenant/batch", Parent: "tenant/catalog", Words: "batch delete", Title: "Delete a batch in {tenant}", Command: "nopacs correction delete-batch {tenant}",
			Topic: string(topicBatch), need: adminPlain, Undo: "cannot be undone once purged: nopacs correction undo TENANT ID before",
			Methods: []string{"CatalogService.ListSeries", "CorrectionService.DeleteBatch"},
			open:    flowOf(newBatchFlow)},

		{ID: "tenant/search", Parent: "tenant", Words: "search", Title: "Search attributes of {tenant}", Group: "Explore", Key: "m", Command: "nopacs search {tenant}",
			Topic: string(topicSearchAttrs), need: readerNeed, jump: true,
			Methods: []string{"MonitorService.Watch", "SearchService.ListSearchAttributes", "SearchService.Search"},
			open:    byTenant(newSearchAttributes)},
		{ID: "tenant/search/form", Parent: "tenant/search", Words: "search form", Title: "Search {tenant}", Command: "nopacs search {tenant}",
			Topic: string(topicSearch), need: readerNeed, jump: true, Methods: []string{"MonitorService.Watch", "SearchService.Search"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newSearchForm(c, a.tenant, searchParams{}, ""), nil
			}},
		{ID: "tenant/search/results", Parent: "tenant/search", Words: "search results", Title: "Search of {tenant}", Command: "nopacs search {tenant}",
			Topic: string(topicSearch), need: readerNeed, Methods: []string{"MonitorService.Watch", "SearchService.Search"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				l := newSearchResults(c, a.tenant, searchParams{})
				return fetched(l, nil)
			}},
		{ID: "tenant/search/export", Parent: "tenant/search/results", Words: "export search", Title: "Export the rows of the search of {tenant}", Command: "nopacs search export {tenant}",
			Topic: string(topicSearch), need: readerNeed, Undo: "cannot be undone: remove the file it wrote",
			Methods: []string{"SearchService.ListSearchAttributes"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newSearchExportForm(c, a.tenant, searchParams{})
			}},
		{ID: "tenant/search/saved", Parent: "tenant/search", Words: "saved searches", Title: "Saved searches of {tenant}", Command: "nopacs search saved {tenant}",
			Topic: string(topicSavedSearches), need: readerNeed, jump: true, Methods: []string{"SearchService.ListSavedSearches", "SearchService.Search"},
			open: byTenant(newSavedList)},
		{ID: "tenant/search/save", Parent: "tenant/search", Words: "keep search", Title: "Keep this search of {tenant}", Command: "nopacs search save {tenant} {name}",
			Topic: string(topicSavedSearches), need: readerNeed, Undo: "nopacs search unsave TENANT NAME",
			Methods: []string{"SearchService.GetSavedSearch", "SearchService.SaveSearch"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newSaveSearchForm(c, a.tenant, searchParams{}), nil
			}},
		{ID: "tenant/search/unsave", Parent: "tenant/search/saved", Words: "remove saved search", Title: "Remove saved search {name}", Command: "nopacs search unsave {tenant} {name}",
			Topic: string(topicSavedSearches), need: readerNeed, Undo: "nopacs search save TENANT NAME with its condition again",
			Methods: []string{"SearchService.DeleteSavedSearch"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newUnsaveForm(c, a.tenant, &v1.SavedSearch{Name: a.name}, 1), nil
			}},
		{ID: "tenant/topics", Parent: "tenant", Words: "topics", Title: "Topics of {tenant}", Command: "nopacs topic list {tenant}",
			Topic: string(topicTopics), need: readerNeed, jump: true, Methods: []string{"TopicService.ListTopicNames"},
			open: byTenant(newTopicNameList)},
		{ID: "tenant/topic", Parent: "tenant/catalog", Words: "row topics", Title: "Topics of {name}", Command: "nopacs topic show {tenant} {name}",
			Topic: string(topicTopics), need: readerNeed, thing: "topic row", Methods: []string{"TopicService.GetTopics"},
			open: listByName(newTopicRowList)},
		{ID: "tenant/topic/add", Parent: "tenant/topic", Words: "add topics", Title: "Add topics to {name}", Command: "nopacs topic add {tenant} {name}",
			Topic: string(topicTopics), need: writerNeed, Undo: "nopacs topic remove TENANT ROW NAME...",
			Methods: []string{"TopicService.AddTopics", "TopicService.GetTopics", "TopicService.ListTopicNames"},
			open:    func(c *ctx, a placeArgs) (screen, tea.Cmd) { return nil, newTopicAddFlow(c, a.tenant, a.name) }},
		{ID: "tenant/topic/remove", Parent: "tenant/topic", Words: "remove topics", Title: "Remove topics from {name}", Command: "nopacs topic remove {tenant} {name}",
			Topic: string(topicTopics), need: writerNeed, Undo: "nopacs topic add TENANT ROW NAME...",
			Methods: []string{"TopicService.RemoveTopics", "TopicService.GetTopics"},
			open:    func(c *ctx, a placeArgs) (screen, tea.Cmd) { return nil, newTopicRemoveFlow(c, a.tenant, a.name, "") }},
		{ID: "tenant/search/topics", Parent: "tenant/search/results", Words: "change topics by search", Title: "Change the topics of the rows of the search of {tenant}", Command: "nopacs topic change {tenant}",
			Topic: string(topicTopics), need: writerNeed, Undo: "adding a name back or removing it again by the same search reaches every row the search finds, including rows that held the name before the change; undo with the opposite change by the same search only when that is what is meant",
			Methods: []string{"TopicService.ChangeTopicsBySearch", "TopicService.ListTopicNames"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return nil, newTopicsBatchFlow(c, a.tenant, v1.TopicLevel_TOPIC_LEVEL_SERIES, "")
			}},
		{ID: "tenant/search/backfill", Parent: "tenant/search", Words: "backfill attribute", Title: "Backfill {name}", Command: "nopacs search backfill {tenant} {name}",
			Topic: string(topicSearchAttrs), need: adminNeed, Undo: "cannot be undone: the values found stay indexed", Methods: []string{"SearchService.BackfillAttribute"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) {
				return newBackfillForm(c, a.tenant, &v1.SearchAttribute{Field: a.name}), nil
			}},

		{ID: "tenant/search/attribute/add", Parent: "tenant/search", Words: "add search attribute", Title: "Add a search attribute to {tenant}", Command: "nopacs search attribute add {tenant} {name}",
			Topic: string(topicSearchAttrs), need: adminPlain, Undo: "nopacs search attribute remove TENANT ATTRIBUTE", Methods: []string{"SearchService.AddSearchAttribute", "SearchService.Search"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) { return newAddAttributeForm(c, a.tenant, nil), nil }},
		{ID: "tenant/search/attribute/remove", Parent: "tenant/search", Words: "remove search attribute", Title: "Remove {name} from the search of {tenant}", Command: "nopacs search attribute remove {tenant} {name}",
			Topic: string(topicSearchAttrs), need: adminPlain, Undo: "nopacs search attribute add TENANT ATTRIBUTE: a new job fills it again", Methods: []string{"SearchService.RemoveSearchAttribute"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) { return newRemoveAttributeForm(c, a.tenant, a.name), nil }},

		{ID: "tenant/jobs", Parent: "tenant", Words: "jobs", also: "import export progress", Title: "Jobs of {tenant}", Group: "Data out", Key: "w", Command: "nopacs job list {tenant}",
			Topic: string(topicJobs), need: readerNeed, jump: true, rows: "job", Methods: []string{"JobService.ListJobs"},
			open: byTenant(newJobList)},
		{ID: "tenant/jobs/of", Parent: "tenant/sender", Words: "jobs of sender", Title: "Jobs of {tenant} to {name}", Command: "nopacs job list {tenant} --sender {name}",
			Topic: string(topicJobs), need: readerNeed, Methods: []string{"JobService.ListJobs"},
			open: listByName(newJobListOf)},
		{ID: "tenant/job", Parent: "tenant/jobs", Words: "job", Title: "Job {name}", Command: "nopacs job show {tenant} {name}",
			Topic: string(topicJobs), need: readerNeed, thing: "job",
			Methods: []string{"JobService.GetJob", "JobService.PauseJob", "JobService.ResumeJob", "MonitorService.GetStatus"},
			open:    listByName(newJobDetail)},
		{ID: "tenant/job/failures", Parent: "tenant/job", Words: "job failures", Title: "Failures of job {name}", Command: "nopacs job failures {tenant} {name}",
			Topic: string(topicJobs), need: readerNeed, Methods: []string{"JobService.ListJobFailures"},
			open: listByName(newJobFailureList)},
		{ID: "tenant/job/cancel", Parent: "tenant/job", Words: "cancel job", Title: "Cancel job {name}", Command: "nopacs job cancel {tenant} {name}",
			Topic: string(topicJobs), need: operatorNeed, Undo: "nopacs job retry TENANT ID runs what was left", Methods: []string{"JobService.CancelJob"},
			open: formByName(newCancelJob)},
		{ID: "tenant/job/retry", Parent: "tenant/job", Words: "retry job", Title: "Retry job {name}", Command: "nopacs job retry {tenant} {name}",
			Topic: string(topicJobs), need: operatorNeed, Undo: "nopacs job cancel TENANT ID", Methods: []string{"JobService.RetryJob"},
			open: formByName(newRetryJob)},
		{ID: "tenant/job/units", Parent: "tenant/job", Words: "import units", Title: "Units of import {name}", Command: "nopacs job units {tenant} {name}",
			Topic: string(topicJobs), need: operatorPlain, Methods: []string{"JobService.ListImportUnits"},
			open: listByName(newImportUnits)},
		{ID: "tenant/job/files", Parent: "tenant/job", Words: "import files of job", Title: "Files of import {name}", Command: "nopacs job files {tenant} {name}",
			Topic: string(topicJobs), need: operatorPlain, Methods: []string{"JobService.ListImportFiles"},
			open: func(c *ctx, a placeArgs) (screen, tea.Cmd) { return newImportFiles(c, a.tenant, a.name, a.other) }},
		{ID: "tenant/job/report", Parent: "tenant/job", Words: "retrieve report", Title: "Report of retrieve {name}", Command: "nopacs job report {tenant} {name}",
			Topic: string(topicRetrieve), need: readerNeed, Methods: []string{"JobService.GetJobReport"},
			open: listByName(newRetrieveReport)},
		{ID: "tenant/job/targets", Parent: "tenant/job", Words: "batch targets", Title: "Targets of job {name}", Command: "nopacs correction batch-targets {tenant} {name}",
			Topic: string(topicBatch), need: operatorNeed, Methods: []string{"CorrectionService.ListDeleteBatchTargets"},
			open: listByName(newBatchTargets)},

		{ID: "tenant/transfers", Parent: "tenant", Words: "transfers", Title: "Transfers of {tenant}", Group: "Data out", Key: "y", Command: "nopacs transfer list {tenant}",
			Topic: string(topicTransfers), need: operatorNeed, jump: true, rows: "transfer", Methods: []string{"TransferService.ListTransfers"},
			open: byTenant(newTransferList)},
		{ID: "tenant/transfer", Parent: "tenant/transfers", Words: "transfer", Title: "Transfer {name}", Command: "nopacs transfer show {tenant} {name}",
			Topic: string(topicTransfers), need: operatorNeed, thing: "transfer", Methods: []string{"TransferService.GetTransfer"},
			open: rowOf(newTransferList)},
		{ID: "tenant/transfer/new", Parent: "tenant/transfers", Words: "new transfer", Title: "Transfer data out of {tenant}", Command: "nopacs transfer create {tenant}",
			Topic: string(topicTransfers), need: operatorPlain, jump: true, Undo: "cannot be undone: the copy in the other tenant stays; remove it there",
			Methods: []string{"AccessService.WhoAmI", "ReceiverService.ListReceivers", "TenantService.ListTenants", "TransferService.CreateTransfer"},
			open:    func(c *ctx, a placeArgs) (screen, tea.Cmd) { return nil, newTransferFlow(c, a.tenant, a.name) }},
	}
}
