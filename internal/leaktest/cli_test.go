// SPDX-License-Identifier: Apache-2.0

package leaktest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// cliCase is one command line: the arguments after the program's name.
type cliCase struct {
	// args are the words of the command, its flags and its operands.
	args []string
	// last runs the case after the others of its key.
	last bool
	// env are variables of the program's environment, "NAME=value", added to
	// the ones every run has.
	env []string
}

// cliFiles are the files the commands read: made once, in a directory of the
// test's own.
type cliFiles struct {
	dir, basic, lists, edited, own, plain, patients, lookup, templates, step, home, out string
}

// writeCLIFiles makes the files the commands name.
func writeCLIFiles(t *testing.T, w *world, files []seedFile) cliFiles {
	t.Helper()
	dir := t.TempDir()
	f := cliFiles{dir: dir, home: filepath.Join(dir, "home"), out: filepath.Join(dir, "out")}
	write := func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	f.basic = write("basic.json", `{"bases":["annex-e/basic:2026d"]}`)
	f.lists = write("lists.json", w.profile)
	// The edited profile is the receivers' document with one more rule: a
	// profile edit that stores it makes a version that differs from the last.
	f.edited = write("edited.json", strings.TrimSuffix(w.profile, "]}")+`,{"name":"remove-station","selector":{"keyword":"StationName"},"action":{"remove":{}}}]}`)
	f.own = write("own.dcm", string(w.own))
	f.plain = filepath.Join(corpusDir, "MR_small.dcm")
	f.patients = write("patients.txt", w.deid.patient+"\n")
	f.lookup = write("lookup.csv", "alpha,A\n")
	f.templates = write("templates.csv", "manufacturer,model,rows,columns,sop_class,x,y,width,height\nAgent Co,A2,32,32,,0,0,32,4\n")
	f.step = write("step.json", `{"00100020":{"vr":"LO","Value":["`+seedIDForCode+`"]}}`)
	if err := os.MkdirAll(f.home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(f.out, 0o700); err != nil {
		t.Fatal(err)
	}
	return f
}

// cliCases returns the command lines the keys run, by the command they
// exercise ("audit list"): each command at least once, as a masked key may
// meet it, with the real names of the world and with names that are not
// there, so that the refusals, the not-found answers and the answers all
// appear.
func cliCases(w *world, f cliFiles, key string) map[string][]cliCase {
	T, s, r := w.tenant, w.deid, w.raw
	path := func(x seriesRef) string { return x.patient + "/" + x.study + "/" + x.series }
	ulid := "01jd0000000000000000000000"
	c := func(args ...string) cliCase { return cliCase{args: args} }
	last := func(args ...string) cliCase { return cliCase{args: args, last: true} }
	// edit is "profile edit" with an editor that copies the edited document
	// over the file it is given, run after the other cases of its key: a stored
	// version changes what "research" names.
	edit := func(name string) cliCase {
		return cliCase{args: []string{"profile", "edit", T, name, "--yes", "--note", "x"}, last: true, env: []string{"EDITOR=cp " + f.edited}}
	}
	m := map[string][]cliCase{
		"agent-guide":       {c("agent-guide")},
		"version":           {c("version")},
		"licenses":          {c("licenses")},
		"whoami":            {c("whoami")},
		"audit checkpoints": {c("audit", "checkpoints"), c("audit", "checkpoints", "--tenant", T)},
		"audit export":      {c("audit", "export", "--out", filepath.Join(f.out, "audit-"+key+".jsonl")), c("audit", "export", "--tenant", T, "--from-seq", "1", "--to-seq", "50")},
		"audit list": {c("audit", "list"), c("audit", "list", "--tenant", T, "--outcome", "refused"), c("audit", "list", "--tenant", T, "--outcome", "done"),
			c("audit", "list", "--outcome", "failed", "--all")},
		"audit public-key":         {c("audit", "public-key")},
		"audit verify":             {c("audit", "verify"), c("audit", "verify", "--tenant", T)},
		"backup create":            {c("backup", "create", "--out", filepath.Join(f.out, "backup-"+key+".bak"))},
		"backup run":               {c("backup", "run")},
		"backup runs":              {c("backup", "runs")},
		"backup bucket show":       {c("backup", "bucket", "show")},
		"backup bucket set":        {c("backup", "bucket", "set", "--prefix", "extra/")},
		"backup bucket test":       {c("backup", "bucket", "test")},
		"backup bucket delete":     {last("backup", "bucket", "delete", "--yes")},
		"catalog series":           {c("catalog", "series", T), c("catalog", "series", T, s.patient, s.study), c("catalog", "series", T, r.patient, "--receiver", "ser-raw")},
		"catalog studies":          {c("catalog", "studies", T), c("catalog", "studies", T, s.patient)},
		"catalog patients":         {c("catalog", "patients", T), c("catalog", "patients", "nosuch")},
		"context add":              {c("context", "add", "agent-"+key, "--server", "http://"+"127.0.0.1:1", "--key-file", f.basic, "--replace")},
		"context list":             {c("context", "list")},
		"context remove":           {c("context", "remove", "agent-"+key)},
		"context show":             {c("context", "show", "agent-"+key)},
		"context use":              {c("context", "use", "agent-"+key)},
		"correction allow":         {c("correction", "allow", T, ulid, "--patient", "pat-nosuchsubject", "--reason", "x")},
		"correction batch-targets": {c("correction", "batch-targets", T, w.jobID)},
		"correction delete": {c("correction", "delete", T, path(s), "--reason", "x", "--preview"), c("correction", "delete", T, "pat-nosuchsubject", "--reason", "x", "--yes"),
			c("correction", "delete", T, path(r), "--reason", "x")},
		"correction delete-batch": {c("correction", "delete-batch", T, "--file", f.patients, "--reason", "x", "--preview"), c("correction", "delete-batch", T, "--from-search", "x", "--reason", "x")},
		"correction edit": {c("correction", "edit", T, path(s), "--set", "SeriesDescription=x", "--reason", "x", "--preview"),
			c("correction", "edit", T, path(s), "--remove", "PatientComments", "--reason", "x", "--preview", "--show-values")},
		"correction list":    {c("correction", "list", T), c("correction", "list", T, "--kind", "delete")},
		"correction purge":   {c("correction", "purge", T, ulid, "--yes")},
		"correction relabel": {c("correction", "relabel", T, "pat-nosuchsubject", "--label", "pat-other", "--reason", "x")},
		"correction replace": {last("correction", "replace", T, w.quarantined[0], "--reason", "x")},
		"correction show":    {c("correction", "show", T, ulid)},
		"correction undo":    {c("correction", "undo", T, ulid, "--reason", "x")},
		"rejection list":     {c("rejection", "list", T)},
		"rejection show":     {c("rejection", "show", T, ulid), c("rejection", "show", T, w.rejection)},
		"rejection undo":     {c("rejection", "undo", T, ulid, "--reason", "x")},
		"deid check":         {c("deid", "check", T, path(s))},
		"deid code":          {c("deid", "code", T, "--patient-id", seedIDForCode), c("deid", "code", T, "--attribute", "AccessionNumber", "--value", seedAccession)},
		"deid dry-run":       {c("deid", "dry-run", T, "research@1", path(s)), c("deid", "dry-run", T, "--own", path(s))},
		"deid coverage":      {c("deid", "coverage", T), c("deid", "coverage", T, "--refresh")},
		"deid rerun":         {c("deid", "rerun", T, path(s), "--profile", "research@1", "--reason", "a newer rule", "--preview")},
		"deid template create": {c("deid", "template", "add", T, "--manufacturer", "Agent Co", "--model", "A1", "--rows", "64", "--columns", "64",
			"--rect", "0,0,64,8")},
		"deid template import": {c("deid", "template", "import", T, f.templates)},
		"deid template list":   {c("deid", "template", "list", T)},
		"deid template update": {c("deid", "template", "set", T, "--manufacturer", "Agent Co", "--model", "A1", "--rows", "64", "--columns", "64",
			"--rect", "0,0,64,16")},
		"deid template delete":     {c("deid", "template", "remove", T, "--manufacturer", "Agent Co", "--model", "A1", "--rows", "64", "--columns", "64")},
		"dataset download":         {c("dataset", "download", T, path(s), "--out", filepath.Join(f.out, "dl-"+key), "--quiet"), c("dataset", "download", T, path(r), "--out", filepath.Join(f.out, "dlraw-"+key), "--quiet")},
		"dataset package create":   {c("dataset", "package", "create", T, path(s), "--yes", "--link-file", filepath.Join(f.out, "pk-"+key+".txt")), c("dataset", "package", "create", T, path(r), "--yes", "--link-file", filepath.Join(f.out, "pkraw-"+key+".txt"))},
		"dataset snapshot create":  {c("dataset", "snapshot", "create", T, s.seriesUID), c("dataset", "snapshot", "create", T, r.seriesUID, "--json")},
		"dataset snapshot list":    {c("dataset", "snapshot", "list", T)},
		"dataset snapshot show":    {c("dataset", "snapshot", "show", T, w.dataset)},
		"dataset snapshot members": {c("dataset", "snapshot", "members", T, w.dataset), c("dataset", "snapshot", "members", T, w.dataset, "--lines")},
		"dataset snapshot resolve": {c("dataset", "snapshot", "resolve", T, w.dataset), c("dataset", "snapshot", "resolve", T, w.dataset, "--json")},
		"dataset snapshot delete":  {last("dataset", "snapshot", "delete", T, "nosuchsnapshot", "--yes")},
		"study link create": {c("study", "link", "create", T, s.patient+"/"+s.study, "--yes", "--link-file", filepath.Join(f.out, "sl-"+key+".txt")),
			c("study", "link", "create", T, r.patient+"/"+r.study, "--yes", "--link-file", filepath.Join(f.out, "slraw-"+key+".txt"))},
		"study link list":        {c("study", "link", "list", T, "--ended"), c("study", "link", "list", T, r.patient+"/"+r.study)},
		"study link show":        {c("study", "link", "show", T, "nosuchlink")},
		"study link revoke":      {last("study", "link", "revoke", T, "nosuchlink", "--yes")},
		"dataset package list":   {c("dataset", "package", "list", T)},
		"dataset package show":   {c("dataset", "package", "show", T, "nosuchpackage")},
		"dataset package revoke": {last("dataset", "package", "revoke", T, "nosuchpackage", "--yes")},
		"grant list":             {c("grant", "list", "--installation"), c("grant", "list", "--tenant", T), c("grant", "list", "--key-id", w.victim.id)},
		"grant unset":            {c("grant", "remove", w.victim.id, "--tenant", T)},
		"grant set":              {c("grant", "set", w.victim.id, "--role", "reader", "--tenant", T)},
		"hold list":              {c("hold", "list", T)},
		"hold place":             {c("hold", "place", T, path(s), "--reason", "x")},
		"hold release":           {c("hold", "release", T, ulid, "--reason", "x", "--yes")},
		"hold show":              {c("hold", "show", T, w.holdID), c("hold", "show", T, ulid)},
		"job cancel":             {c("job", "cancel", T, "j1")},
		"job create":             {c("job", "create", T, "--sender", "pacs", path(s))},
		"job failures":           {c("job", "failures", T, w.jobID)},
		"job files":              {c("job", "files", T, w.jobID)},
		"job finding":            {c("job", "finding", T, ulid)},
		"job findings":           {c("job", "findings", T)},
		"job import":             {c("job", "import", T, "ser-deid", f.out)},
		"job list":               {c("job", "list", T), c("job", "list", T, "--in-progress")},
		"job pause":              {c("job", "pause", T, w.jobID)},
		"job rebuild":            {c("job", "rebuild", T, "--mode", "compare")},
		"job resume":             {c("job", "resume", T, w.jobID)},
		"job retry":              {c("job", "retry", T, "j1")},
		"job scrub":              {c("job", "scrub", T, "--storage", "main")},
		"job show":               {c("job", "show", T, w.jobID)},
		"job units":              {c("job", "units", T, w.jobID)},
		"job watch":              {c("job", "watch", T, w.jobID)},
		"key create":             {c("key", "create", "--holder", "agent made", "--masked", "--no-expiry"), c("key", "create", "--holder", "agent made")},
		"key blocks":             {c("key", "blocks")},
		"key list":               {c("key", "list"), c("key", "list", "--tenant", T)},
		"key reinstate":          {c("key", "reinstate", w.victim.id)},
		"key revoke":             {last("key", "revoke", w.victim.id), last("key", "revoke", w.plainVictim.id)},
		"key rotate":             {c("key", "rotate", w.victim.id), c("key", "rotate", w.plainVictim.id)},
		"key set":                {c("key", "set", w.victim.id, "--network", "127.0.0.1/32")},
		"key show":               {c("key", "show", w.victim.id), c("key", "show", w.plainVictim.id)},
		"key unblock":            {c("key", "unblock", "192.0.2.1")},
		"profile create":         {c("profile", "create", T, "agent-profile", "--document", f.basic), c("profile", "create", T, "research", "--document", f.lists)},
		"profile describe":       {c("profile", "describe", T, "research@1"), c("profile", "describe", T, "--document", f.basic), c("profile", "describe", T, "--document", f.lists)},
		"profile edit":           {edit("research"), edit("no-such-profile")},
		"profile diff":           {c("profile", "diff", T, "research@1", "research@1")},
		"profile explain": {c("profile", "explain", T, "--document", f.basic, f.own), c("profile", "explain", T, "--profile", "research@1", f.own),
			c("profile", "explain", T, "--document", f.basic, "--record", w.quarantined[0])},
		"profile export":        {c("profile", "export", T, "research@1")},
		"profile show":          {c("profile", "show", T, "research"), c("profile", "show", T, "research@1", "--full"), c("profile", "get", T, "research")},
		"profile list":          {c("profile", "list", T)},
		"profile lookup import": {c("profile", "lookup", "import", T, "agent-table", f.lookup)},
		"profile lookup list":   {c("profile", "lookup", "list", T)},
		"profile try": {c("profile", "try", T, "--document", f.basic, f.own), c("profile", "try", T, "--document", f.basic, f.own, "--show-values"),
			c("profile", "try", T, "--profile", "research@1", f.own), c("profile", "try", T, "--document", f.lists, f.own, "--changed-only"),
			c("profile", "try", T, "--document", f.basic, "--record", w.quarantined[0]), c("profile", "try", "--local", "--document", f.basic, f.own)},
		"profile validate":   {c("profile", "validate", T, "--document", f.basic), c("profile", "validate", T, "--document", f.lists)},
		"profile versions":   {c("profile", "versions", T, "research")},
		"quarantine list":    {c("quarantine", "list", T), c("quarantine", "list", T, "--quarantine-reason", "residual-value"), c("quarantine", "list", T, "--from-receiver", "ser-deid")},
		"quarantine reject":  {last("quarantine", "reject", T, w.quarantined[1], "--reason", "x", "--yes")},
		"quarantine release": {last("quarantine", "release", T, w.quarantined[0], "--storage", "main")},
		"quarantine show": {c("quarantine", "show", T, w.quarantined[0]), c("quarantine", "show", T, w.quarantined[1], "--header"),
			c("quarantine", "show", T, w.quarantined[0], "--header", "--show-values"), c("quarantine", "show", T, "q1")},
		"replica recall":  {c("replica", "recall", T, path(s), "--dry-run")},
		"receiver create": {c("receiver", "add", T, "extra", "--storage", "main", "--port", "11999", "--aet", "EXTRA", "--any-caller")},
		"receiver list":   {c("receiver", "list", T)},
		"receiver delete": {c("receiver", "remove", T, "no-such-receiver", "--yes")},
		"route create":    {c("route", "create", T, "no-such-receiver", f.basic)},
		"route get":       {c("route", "get", T, "ser-deid")},
		"route list":      {c("route", "list", T, "ser-deid")},
		"route activate":  {c("route", "activate", T, "no-such-receiver", "1")},
		"route export":    {c("route", "export", T, "ser-deid")},
		"route explain": {c("route", "explain", T, "ser-deid", "--file", f.own, "--calling-aet", "STORESCU"),
			c("route", "explain", T, "ser-deid", "--instance", path(s)+"/"+s.instanceID), c("route", "explain", T, "ser-deid", "--file", f.own, "--show-values")},
		"route dry-run":         {c("route", "dry-run", T, "ser-deid")},
		"route hits":            {c("route", "hits", T, "ser-deid")},
		"transfer create":       {c("transfer", "create", T, s.patient, "--to", w.other, "--reason", "x", "--preview"), c("transfer", "create", T, s.patient, "--to", w.other, "--reason", "x", "--move")},
		"transfer show":         {c("transfer", "show", T, ulid)},
		"transfer list":         {c("transfer", "list", T)},
		"transfer provenance":   {c("transfer", "provenance", T, s.sopUID)},
		"correction move":       {c("correction", "move", T, s.patient+"/"+s.study, "--to", "pat-nosuchsubject", "--reason", "x", "--preview")},
		"correction merge":      {c("correction", "merge", T, s.patient, "--into", "pat-nosuchsubject", "--reason", "x", "--preview")},
		"receiver update":       {c("receiver", "set", T, "ser-deid", "--enabled=true")},
		"receiver try-profile":  {c("receiver", "try-profile", T, "ser-deid", "--profile", "research@1")},
		"receiver show":         {c("receiver", "show", T, "ser-deid"), c("receiver", "show", T, "ser-raw"), c("receiver", "show", T, "web-deid")},
		"reception discard":     {last("reception", "discard", T, w.receptions[0], "--reason", "x", "--yes")},
		"reception list":        {c("reception", "list", T), c("reception", "list", T, "--receiver", "ser-raw")},
		"reception retry":       {last("reception", "retry", T, w.receptions[0])},
		"reception show":        {c("reception", "show", T, w.receptions[0]), c("reception", "show", T, w.receptions[len(w.receptions)-1]), c("reception", "show", T, "r1")},
		"replica repair":        {c("replica", "repair", T, "main", "--all")},
		"replica attach":        {c("replica", "attach", T, "spare", "--primary", "main")},
		"replica backfill":      {c("replica", "backfill", T, "spare")},
		"replica detach":        {c("replica", "detach", T, "spare", "--yes")},
		"replica list":          {c("replica", "list", T)},
		"replica verify":        {c("replica", "verify", T, "main", "--count", "1")},
		"retention clock":       {c("retention", "clock", T)},
		"retention dispose":     {c("retention", "dispose", T, "--rule", "agent-rule", "--reason", "x", "--preview")},
		"retention due":         {c("retention", "due", T)},
		"retention rule create": {c("retention", "rule", "add", T, "agent-rule", "--storage", "main", "--keep-at-least", "1y")},
		"retention rule list":   {c("retention", "rule", "list", T)},
		"retention rule delete": {c("retention", "rule", "remove", T, "agent-rule", "--yes")},
		"retention rule update": {c("retention", "rule", "set", T, "agent-rule", "--keep-at-least", "2y")},
		"retention rule show":   {c("retention", "rule", "show", T, "agent-rule")},
		// "search" itself has the verb "backfill", so the list of leaf
		// commands names the verb: its cases hold the searches too.
		"search backfill": {c("search", "backfill", T, "Modality"), c("search", T), c("search", T, "Modality present", "--count", "--facet", "Modality"),
			c("search", T, "--saved", "leak-probe-"+key)},
		"search attributes": {c("search", "attributes", T)},
		// An extra attribute: every key meets the add, its refusal (a masked
		// key, a role below admin) or "already exists", and the removal.
		"search attribute add":    {c("search", "attribute", "add", T, "ContrastBolusAgent")},
		"search attribute remove": {c("search", "attribute", "remove", T, "ContrastBolusAgent", "--yes")},
		// A saved search is named for the key that makes it, so every key meets
		// its own and the others' answers (already exists, not found, withheld).
		"search save":   {c("search", "save", T, "leak-probe-"+key, `Modality == "MR"`, "--description", "probe")},
		"search saved":  {c("search", "saved", T), c("search", "saved", T, "leak-probe-"+key)},
		"search unsave": {last("search", "unsave", T, "leak-probe-"+key, "--yes")},
		// Topics on the seeded patient and series: every key meets the change,
		// the read and the list, or its refusal, with the seeded labels.
		"topic add":    {c("topic", "add", T, s.patient+"/"+s.study+"/"+s.series, "leak-probe")},
		"topic show":   {c("topic", "show", T, s.patient), c("topic", "show", T, s.patient+"/"+s.study+"/"+s.series)},
		"topic list":   {c("topic", "list", T), c("topic", "list", T, "--level", "series")},
		"topic remove": {c("topic", "remove", T, s.patient+"/"+s.study+"/"+s.series, "leak-probe")},
		// A change by search meets every key's own rows: its preview and job
		// count, or its refusal, never a value the key may not see.
		"topic change":  {c("topic", "change", T, "--level", "series", "--query", "Modality present", "--add", "leak-probe", "--yes"), c("topic", "change", T, "--level", "study", "--remove", "leak-probe", "--preview")},
		"search export": {c("search", "export", T, "--out", filepath.Join(f.out, "export-"+key+".csv")), c("search", "export", T, "--format", "jsonl")},
		"key extend":    {c("key", "extend", w.victim.id, "--by", "30d")},
		// No key request is pending in the world, so these meet the list, the
		// not-found answers and the refusals; a waiting context does not
		// exist either.
		"key requests":       {c("key", "requests"), c("key", "requests", "--state", "all")},
		"key approve":        {c("key", "approve", "nosuchreqid1", "--code", "BCDF-GHJK")},
		"key refuse":         {c("key", "refuse", "nosuchreqid1", "--reason", "x"), c("key", "refuse", "--all-pending", "--tenant", T, "--dry-run")},
		"key request status": {c("key", "request", "status", "--context", "nosuch")},
		"study show":         {c("study", "show", T, s.patient+"/"+s.study), c("study", "show", T, r.patient+"/"+r.study), c("study", "show", T, "pat-nosuch/stu-nosuch")},
		"patient show":       {c("patient", "show", T, s.patient), c("patient", "show", T, r.patient), c("patient", "show", T, "pat-nosuchsubject")},
		"dataset check":      {c("dataset", "check", T, filepath.Join(f.out, "no-such-manifest.json"))},
		"job report":         {c("job", "report", T, w.jobID)},
		"series link":        {c("series", "link", T, path(s)), c("series", "link", T, path(r)), c("series", "link", T, path(s), "--lifetime", "1m")},
		"mcp":                {c("mcp")},
		"mcp config":         {c("mcp", "config"), c("mcp", "config", "--format", "toml"), c("mcp", "config", "--context", "nosuch")},
		"mcp rotate-key":     {c("mcp", "rotate-key", "--gateway-key-file", filepath.Join(f.out, "no-such-gateway.key"))},
		"profile bases":      {c("profile", "bases")},
		"node query":         {c("node", "query", T, "peer", "PatientName = X")},
		"node retrieve": {c("node", "retrieve", T, "peer", "--study", "1.2.3", "--reason", "x"),
			c("node", "retrieve", T, "peer", "--study", seedStudyUID, "--patient-label", "leak-pat", "--reason", "x")},
		"prepared patient create": {c("prepared", "patient", "create", T, "leak-cli-"+key)},
		"prepared patient list":   {c("prepared", "patient", "list", T)},
		"prepared patient show":   {c("prepared", "patient", "show", T, "pat_aaaaaaaaaaaaaaaa")},
		"prepared patient update": {c("prepared", "patient", "update", T, "pat_aaaaaaaaaaaaaaaa", "--label", "leak-pat-2")},
		"prepared patient remove": {last("prepared", "patient", "remove", T, "pat_aaaaaaaaaaaaaaaa", "--reason", "x", "--yes")},
		"prepared study create": {c("prepared", "study", "create", T, "leak-cli-"+key+"/made"),
			c("prepared", "study", "create", T, "leak-cli-"+key+"/given", "--study-uid", seedStudyUID),
			c("prepared", "study", "create", T, "leak-cli-"+key+"/not-a-uid", "--study-uid", seedStudyUID+"x")},
		"prepared study list":   {c("prepared", "study", "list", T), c("prepared", "study", "list", T, "--patient", "leak-cli-"+key, "--json")},
		"prepared study show":   {c("prepared", "study", "show", T, "stu_aaaaaaaaaaaaaaaa")},
		"prepared study update": {c("prepared", "study", "update", T, "stu_aaaaaaaaaaaaaaaa", "--label", "leak-stu-2")},
		"prepared study remove": {last("prepared", "study", "remove", T, "stu_aaaaaaaaaaaaaaaa", "--reason", "x", "--yes")},
		"node create": {c("node", "create", T, "peer", "--receiver", "ser-deid", "--host", "127.0.0.1", "--port", "1", "--called-aet", "PACS",
			"--calling-aet", "NOPACS")},
		"node list":          {c("node", "list", T)},
		"node show":          {c("node", "show", T, "peer")},
		"node update":        {c("node", "update", T, "peer", "--max-associations", "2")},
		"node echo":          {c("node", "echo", T, "peer")},
		"node delete":        {c("node", "delete", T, "no-such-node", "--yes")},
		"webhook deliveries": {c("webhook", "deliveries", T, "hook")},
		"worklist create":    {c("worklist", "create", T, "--file", f.step)},
		"worklist update":    {c("worklist", "update", T, ulid, "--file", f.step)},
		"worklist cancel":    {c("worklist", "cancel", T, ulid)},
		"worklist show":      {c("worklist", "show", T, ulid)},
		"worklist list":      {c("worklist", "list", T), c("worklist", "list", T, "--status", "scheduled")},
		"study ingest":       {c("study", "ingest", T, s.patient+"/"+s.study), c("study", "ingest", T, r.patient+"/"+r.study), c("study", "ingest", T, "pat-nosuch/stu-nosuch")},
		"health":             {c("health")},
		"series show":        {c("series", "show", T, path(s)), c("series", "show", T, path(s), "--metadata"), c("series", "show", T, path(r), "--metadata")},
		"sender create":      {c("sender", "add", T, "pacs2", "--type", "dimse", "--host", "127.0.0.1", "--port", "1", "--called-aet", "PACS", "--calling-aet", "NOPACS")},
		"sender list":        {c("sender", "list", T)},
		"sender delete":      {c("sender", "remove", T, "no-such-sender", "--yes")},
		"sender update":      {c("sender", "set", T, "pacs", "--enabled=true")},
		"sender show":        {c("sender", "show", T, "pacs")},
		"sender test":        {c("sender", "test", T, "pacs")},
		"webhook create":     {c("webhook", "create", T, "hook", "https://127.0.0.1:1/in", "--type", "study-settled")},
		"webhook list":       {c("webhook", "list", T)},
		"webhook show":       {c("webhook", "show", T, "hook")},
		"webhook update":     {c("webhook", "update", T, "hook", "--all-types")},
		"webhook rotate":     {c("webhook", "rotate", T, "hook")},
		"webhook pause":      {c("webhook", "pause", T, "hook")},
		"webhook resume":     {c("webhook", "resume", T, "hook", "--from-now")},
		"webhook skip":       {c("webhook", "skip", T, "hook", "--yes")},
		"webhook test":       {c("webhook", "test", T, "hook")},
		"webhook delete":     {c("webhook", "delete", T, "no-such-webhook", "--yes")},
		"setting add":        {c("setting", "add", "sender.destinations", "agent.example"), c("setting", "add", "key.default-lifetime", "30d")},
		"setting remove":     {c("setting", "remove", "sender.destinations", "agent.example"), c("setting", "remove", "sender.destinations", "none.example")},
		"setting get":        {c("setting", "get", "retention.max-per-pass", "--tenant", T), c("setting", "get", "receiver.header-limit")},
		"setting list":       {c("setting", "list"), c("setting", "list", "--tenant", T)},
		"setting set":        {c("setting", "set", "retention.max-per-pass", "500", "--tenant", w.other)},
		"setting unset":      {c("setting", "unset", "retention.max-per-pass", "--tenant", w.other)},
		"storage create":     {c("storage", "add", T, "extra", "--type", "dir", "--root", "fast", "--path", "extra")},
		"storage list":       {c("storage", "list", T)},
		"storage delete":     {last("storage", "remove", T, "spare", "--yes")},
		"storage update":     {c("storage", "set", T, "spare", "--capacity", "1MB")},
		"storage show":       {c("storage", "show", T, "main"), c("storage", "show", T, "raw")},
		"storage status":     {c("storage", "status", T), c("storage", "status", T, "main")},
		"storage test":       {c("storage", "test", T, "main")},
		"replica switch":     {c("replica", "switch", T, "main", "spare", "--validate")},
		"tenant create":      {c("tenant", "create", "lab8")},
		"tenant export":      {c("tenant", "export", T, "--out", filepath.Join(f.out, "t-"+key+".tenant"), "--key-out", filepath.Join(f.out, "t-"+key+".key"))},
		"tenant list":        {c("tenant", "list")},
		"tenant reclaim":     {c("tenant", "reclaim", T)},
		"tenant delete":      {last("tenant", "remove", w.other, "--yes"), last("tenant", "remove", "nosuch", "--yes")},
		"tenant restore":     {c("tenant", "restore", T, "--preview"), c("tenant", "restore", "never-removed", "--preview")},
		// The plan an upload shows is read from the file on the caller's own
		// computer, so the file is a public one: the seeded files' values are
		// what the server's answers are searched for.
		"upload":                  {c("upload", T, f.plain, "--dry-run"), c("upload", T, f.plain, "--receiver", "no-such-receiver", "--quiet")},
		"receiver naming presets": {c("receiver", "naming", "presets", T)},
		"receiver naming test": {c("receiver", "naming", "test", T, "ser-raw", f.own), c("receiver", "naming", "test", T, "ser-raw", "--value", "PatientID="+seedIDForCode),
			c("receiver", "naming", "test", T, "ser-raw", "--value", "PatientID="+seedIDForCode, "--naming-extract", "PatientID=(?P<subject>.+)",
				"--naming-patient", "p-{subject}", "--naming-study", "stu-{#StudyInstanceUID}", "--naming-series", "ser-{#SeriesInstanceUID}", "--show-values"),
			c("receiver", "naming", "test", T, "ser-deid", "--value", "PatientID="+seedIDForCode, "--naming-patient", "p-{PatientID}",
				"--naming-study", "stu-{#StudyInstanceUID}", "--naming-series", "ser-{#SeriesInstanceUID}")},
		"tenant show":   {c("tenant", "show", T), c("tenant", "show", "nosuch")},
		"tenant status": {c("tenant", "status", T)},
		"tenant watch":  {c("tenant", "watch", T, "--count", "50")},
	}
	return m
}

// seedAccession is the Accession Number of the first seeded file, asked of
// the forward lookup.
var seedAccession = func() string { _, _, _, acc, _, _, _, _, _ := seedValues(1); return acc }()

// guideLeaves returns the commands the program's own guide lists that have no
// command under them, each of which a case must run, and every command it
// lists: a command with commands under it may run too ("mcp" serves, "mcp
// config" prints), so a case may name it.
func guideLeaves(t *testing.T, bin string) (leaves, paths []string) {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), filepath.Join(bin, "nopacs"), "agent-guide", "--json").Output() // #nosec G204 -- the test's own binary.
	if err != nil {
		t.Fatalf("agent-guide: %v", err)
	}
	var g struct {
		Commands []struct{ Path string } `json:"commands"`
	}
	if err := json.Unmarshal(out, &g); err != nil {
		t.Fatal(err)
	}
	for _, c := range g.Commands {
		paths = append(paths, strings.TrimPrefix(c.Path, "nopacs "))
	}
	for _, p := range paths {
		leaf := true
		for _, q := range paths {
			if strings.HasPrefix(q, p+" ") {
				leaf = false
			}
		}
		if leaf {
			leaves = append(leaves, p)
		}
	}
	sort.Strings(leaves)
	return leaves, paths
}

// runCLI runs the command line with args as a caller of the server at addr
// with key (or none), and records what it wrote to standard output and
// standard error, apart, at label.
func runCLI(bin, addr, key, who, home string, rec *recorder, label string, args, env []string) (code int) {
	// A command that follows a feed or a job is given a few seconds to
	// print what it holds now.
	limit := 25 * time.Second
	if len(args) > 1 && (args[0] == "tenant" || args[0] == "job") && args[1] == "watch" {
		limit = 6 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(bin, "nopacs"), args...) // #nosec G204 -- the test's own binary.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "XDG_CONFIG_HOME=" + home, "NO_COLOR=1", "NOPACS_SERVER=http://" + addr}
	if key != "" {
		cmd.Env = append(cmd.Env, "NOPACS_KEY="+key)
	}
	cmd.Env = append(cmd.Env, env...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	code = 0
	var ee *exec.ExitError
	switch {
	case errors.As(err, &ee):
		code = ee.ExitCode()
	case err != nil:
		code = -1
	}
	rec.add(label+" stdout", who, out.String())
	rec.add(label+" stderr", who, errb.String())
	return code
}

// cliKey is a key the command line runs as.
type cliKey struct{ name, secret string }

// runCLICases runs every case of every command as each key, as written and
// with --json, and records the output. It returns how many runs of each key
// ended with each exit code, so that a key whose every run ended in a usage
// error is seen, and the exit code of each key's "profile edit" of research as
// written.
func runCLICases(t *testing.T, bin, addr string, w *world, f cliFiles, keys []cliKey, rec *recorder) (codes map[string]map[int]int, edits map[string]int) {
	t.Helper()
	codes = map[string]map[int]int{}
	edits = map[string]int{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for _, k := range keys {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			home := filepath.Join(f.home, k.name)
			if err := os.MkdirAll(home, 0o700); err != nil {
				t.Error(err)
				return
			}
			cases := cliCases(w, f, k.name)
			names := make([]string, 0, len(cases))
			for n := range cases {
				names = append(names, n)
			}
			sort.Strings(names)
			mine := map[int]int{}
			for _, pass := range []bool{false, true} {
				for _, n := range names {
					for _, cc := range cases[n] {
						if cc.last != pass {
							continue
						}
						for _, js := range []bool{false, true} {
							args := append([]string{}, cc.args...)
							label := "cli/" + n
							if js {
								args = append(args, "--json")
								label += " --json"
							}
							code := runCLI(bin, addr, k.secret, k.name, home, rec, label, args, cc.env)
							mine[code]++
							if n == "profile edit" && !js && args[3] == "research" {
								mu.Lock()
								edits[k.name] = code
								mu.Unlock()
							}
						}
					}
				}
			}
			mu.Lock()
			codes[k.name] = mine
			mu.Unlock()
		}()
	}
	wg.Wait()
	return codes, edits
}

// checkProfileEdit proves what "profile edit" does for the two kinds of key,
// so that a run that failed early cannot pass unseen. Every key the cases run
// as is masked, and a masked key must be refused (exit 3) before any edit,
// since the profile's text lists hold original terms: the profile must still
// lack the rule the editor adds. A key that is not masked, made here and kept
// out of the scanned surfaces (its answers hold the lists' terms by right),
// must store the version: exit 0, and the profile then holds the rule.
func checkProfileEdit(t *testing.T, s *site, bin string, w *world, f cliFiles, edits map[string]int) {
	t.Helper()
	if code, ok := edits["tenant-admin"]; !ok || code != 3 {
		t.Errorf("profile edit as the masked tenant-admin ended with %d (ran: %v), want 3", code, ok)
	}
	home := filepath.Join(f.home, "check-edit")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	probe := &recorder{}
	admin := s.makeKey("unmasked-admin", false, false, "ROLE_ADMIN")
	run := func(label string, args ...string) (int, string) {
		t.Helper()
		before := len(probe.items)
		code := runCLI(bin, s.listen, admin.secret, admin.name, home, probe, label, args, []string{"EDITOR=cp " + f.edited})
		var out strings.Builder
		for _, it := range probe.items[before:] {
			out.WriteString(it.text)
		}
		return code, out.String()
	}
	if code, out := run("get before", "profile", "get", w.tenant, "research", "--full", "--json"); code != 0 || strings.Contains(out, "remove-station") {
		t.Fatalf("before the edit: exit %d, output:\n%s", code, out)
	}
	if code, out := run("edit", "profile", "edit", w.tenant, "research", "--yes", "--note", "x"); code != 0 {
		t.Fatalf("profile edit as a key that is not masked ended with %d:\n%s", code, out)
	}
	if code, out := run("get after", "profile", "get", w.tenant, "research", "--full", "--json"); code != 0 || !strings.Contains(out, "remove-station") {
		t.Errorf("after the edit: exit %d; the latest version of research lacks the rule the edit added:\n%s", code, out)
	}
}
