// SPDX-License-Identifier: Apache-2.0

package tui

// screenActions is the actions a list or a detail screen offers, each as the
// screen words it: the letter that does it, when the action has one of the
// letters every screen shares, then its words. An action without a letter is
// reached by tab (a list) or enter (a detail screen). Other screens offer none.
func screenActions(s screen) []string {
	var acts []action
	switch v := s.(type) {
	case listScreen:
		acts = v.actions
	case detailScreen:
		acts = v.actions
	}
	out := make([]string, 0, len(acts))
	for _, a := range acts {
		if sharedLetters[a.key] {
			out = append(out, a.key+" "+a.help)
		} else {
			out = append(out, a.help)
		}
	}
	return out
}

// placeKeyTable are the actions each place's screen offers, for the reference
// page of the screens; a test opens every place and fails when a screen and
// this table differ.
var placeKeyTable = map[string][]string{
	"tenants":                  {"a new", "d remove"},
	"keys":                     {"a make a key", "renew", "extend", "revoke", "reinstate", "pending key requests", "blocked addresses and keys"},
	"backup/runs":              {"back up now", "backup bucket"},
	"backup/bucket":            {"t test", "e change or set", "d remove"},
	"backup/bucket/test":       {"test again"},
	"keys/blocks":              {"lift the block"},
	"keys/requests":            {"approve", "refuse", "refuse every pending request"},
	"keys/key/grants":          {"a add a role", "d remove"},
	"settings/list":            {"a add a value", "d remove its value", "u undo the last change made here"},
	"audit":                    {"show everything", "filter by outcome, key, object and method", "verify seal", "public keys", "export to a file"},
	"clocks":                   {"confirm clock of every paused tenant"},
	"contexts":                 {"a add a context: a server and a key file, checked before it is saved", "d remove the context under the cursor from the file; its key file stays", "renew your own key: the key this program uses makes its successor, saved to a file", "make default: make the context under the cursor the default: the one every command and the next start of the program use when none is named (as nopacs context use)", "check servers"},
	"events":                   {"kind shown"},
	"webhooks":                 {"a add", "deliveries", "e change", "t test delivery", "pause/resume", "rotate secret", "skip event", "d delete"},
	"tenant/prepared":          {"a prepare a study", "e change", "d remove", "state shown", "prepared patients"},
	"tenant/prepared/study":    {"e change", "d remove"},
	"tenant/prepared/patients": {"a prepare a patient", "e change", "d remove", "state shown"},
	"tenant/prepared/patient":  {"e change", "d remove"},
	"tenant/grants":            {"a add a role", "d remove", "make a key with a role here"},
	"tenant/audit":             {"show everything", "filter by outcome, key, object and method", "verify seal", "public keys", "export to a file"},
	"tenant/webhooks":          {"a add", "deliveries", "e change", "t test delivery", "pause/resume", "rotate secret", "skip event", "d delete"},
	"tenant/webhook":           {"deliveries", "e change", "t test delivery", "pause/resume", "rotate secret", "skip event", "d delete"},
	"tenant/webhook/test":      {"try again"},
	"tenant/worklist":          {"status shown", "a schedule", "schedule from DICOM JSON", "show values", "change", "cancel"},
	"tenant/storages":          {"a add", "t test", "e change", "d remove"},
	"tenant/storage":           {"t test", "e change", "a add a replica of it", "move to another storage", "d remove"},
	"tenant/storage/test":      {"test again"},
	"tenant/replicas":          {"a attach", "d detach", "repair", "switch", "backfill", "recall", "sample"},
	"tenant/replica/repair":    {"repair this", "repair all"},
	"tenant/nodes":             {"t test", "switch on or off", "receptions/jobs", "a add a node", "query", "retrieve", "e change", "d remove"},
	"tenant/node":              {"t try", "query", "retrieve", "e change", "d remove"},
	"tenant/receivers":         {"a add", "e change", "d remove"},
	"tenant/receiver/routes":   {"rule sets: where the rules are made"},
	"tenant/receiver/versions": {"hits", "explain", "dry run", "make a version (from this one; the first, with none yet)", "new from file", "activate (tries it on the latest studies first)", "force activate", "run none"},
	"tenant/senders":           {"a add", "t test", "e change", "switch on or off", "d remove"},
	"tenant/sender":            {"t test", "e change", "switch on or off", "allow identified", "d remove"},
	"tenant/receptions":        {"retry", "d discard"},
	"tenant/receptions/of":     {"retry", "d discard"},
	"tenant/reception":         {"retry", "d discard"},
	"tenant/catalog":           {"download", "space mark", "view the selection", "sort", "topics", "e edit headers", "batch delete", "hold", "merge", "transfer", "send"},
	"tenant/patient":           {"download", "space mark", "view the selection", "sort", "topics", "e edit headers", "batch delete", "hold", "move", "transfer", "send", "how it arrived"},
	"tenant/study":             {"record", "download", "space mark", "view the selection", "topics", "e edit headers", "batch delete", "hold", "send"},
	"tenant/series":            {"instances and DICOM headers", "topics", "download", "e edit headers", "send"},
	"tenant/series/instances":  {"download", "space mark", "view the selection", "e edit headers"},
	"tenant/ingest":            {"open a reception"},
	"tenant/selection":         {"d remove the mark (a part left out is taken again)", "clear the selection", "download the selection: a plan first", "write the references to a file", "send the selection", "transfer the selection to another tenant", "batch delete"},
	"tenant/datasets":          {"a make a snapshot"},
	"tenant/dataset":           {"instances, and what became of each", "d delete the list"},
	"tenant/search":            {"run and count", "remove last condition", "level", "a add a field to sort by", "d remove the last sort field", "worked examples", "clear", "type a condition", "values of the attribute", "keep this search by name", "open the saved searches", "backfill", "add an attribute", "remove an added attribute"},
	"tenant/search/results":    {"space mark", "download", "view the selection", "change the search", "keep this search by name", "values of a field", "export the rows to a file", "download every row found", "change topics of these rows", "send", "transfer"},
	"tenant/search/saved":      {"d remove the saved search"},
	"tenant/topic":             {"a add topics", "d remove topics"},
	"tenant/transfers":         {"new"},
	"tenant/transfer":          {"refresh", "job"},
	"tenant/retention":         {"rules", "due now", "coming due in 30 days", "coming due in 90 days", "coming due in a year", "holds", "a add a rule", "confirm clock"},
	"tenant/retention/rules":   {"due now under the rule", "a add a rule", "e change", "d remove", "dispose all due under this rule"},
	"tenant/retention/rule":    {"due now under the rule", "coming due in 30 days", "coming due in 90 days", "coming due in a year", "e change", "d remove", "dispose all due under this rule"},
	"tenant/retention/due":     {"dispose this study", "dispose all due under this rule"},
	"tenant/holds":             {"a place a hold", "release"},
	"tenant/hold":              {"release"},
	"tenant/corrections":       {"d delete", "relabel", "replace", "u undo", "purge", "e edit headers", "move", "merge", "batch delete"},
	"tenant/correction":        {"allow arrivals"},
	"tenant/rejections":        {"u undo"},
	"tenant/rejection":         {"u undo"},
	"tenant/findings":          {"scrub", "rebuild"},
	"tenant/templates":         {"a add from a sample", "e change the rectangles", "d remove"},
	"tenant/template":          {"preview on samples", "outline", "held files of this device", "e change the rectangles", "d remove"},
	"tenant/template/change":   {"a add a rectangle", "e change the rectangle", "d remove the rectangle", "add a band across the top or bottom", "outline", "next: preview on samples"},
	"tenant/coverage":          {"refresh"},
	"tenant/lookup":            {"a add codes from a file"},
	"tenant/quarantine":        {"decide all shown", "filter by reason, cause, receiver or device"},
	"tenant/held":              {"release", "d reject", "header", "try a profile", "replace the archived one"},
	"tenant/held/header":       {"show values"},
	"tenant/profiles":          {"t try it on a sample", "explain a file by it", "compare two versions", "e edit its rules: a new version", "open its document in your editor", "a new profile or version from a document file", "re-run on archived data"},
	"tenant/profile":           {"t try it on a sample", "explain a file by it", "compare with the version before", "effective at a receiver", "e edit its rules: a new version from it", "open its document in your editor", "put it in force on a receiver"},
	"tenant/profile/version":   {"t try it on a sample", "explain a file by it", "compare with the version before", "effective at a receiver", "e edit its rules: a new version from it", "open its document in your editor", "put it in force on a receiver"},
}
