// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"

	"github.com/amrshadid/nopacs/internal/cli/client"
)

// The calls source code makes through client.Client: a service field and a
// method ("c.Storages.ListStorages("), or one of the helpers that wrap a call
// whose shape is not one request and one answer.
var (
	serviceCall = regexp.MustCompile(`\.([A-Z][A-Za-z]*)\.([A-Z][A-Za-z]*)\(`)
	// clientCall is a method of the client itself, called on a variable
	// with a context first ("cl.Watch(ctx"), never a field of something
	// else ("x.y.Watch(") nor a URL's query ("u.Query()").
	clientCall = regexp.MustCompile(`(?:^|[^.\w])[a-z]\w*\.(Query|Watch)\(ctx\b`)
	// exportWriter is one of the audit export writers named, called or
	// chosen into a variable first ("write := auditexport.ToFile").
	exportWriter = regexp.MustCompile(`\b(auditexport\.(?:ToFile|DICOMFile))\b`)
	packageCall  = regexp.MustCompile(`\b(download\.Run|backupfile\.ToFile)\(`)
)

// wrappedCalls are the API methods behind the client's own streaming methods
// and the shared helpers: what a scan of source must count for them.
var wrappedCalls = map[string]string{
	"Query":                 "NodeService.Query",
	"Watch":                 "MonitorService.Watch",
	"download.Run":          "DataService.ReadFiles",
	"auditexport.ToFile":    "AuditSealService.ExportAudit",
	"auditexport.DICOMFile": "AuditSealService.ExportAudit",
	"backupfile.ToFile":     "BackupService.CreateBackup",
}

// SourceCalls finds, in the Go files of dir and the directories under it
// (tests left out), every API method the code calls through client.Client,
// by "Service.Method": through a service field, through the client's
// streaming methods, and through the helpers that download files and export
// the audit log. A surface that claims to call a method is checked against
// what its code does with it.
func SourceCalls(dir string) (map[string]bool, error) {
	fields := map[string]string{}
	ct := reflect.TypeFor[client.Client]()
	for i := range ct.NumField() {
		f := ct.Field(i)
		if svc, ok := strings.CutSuffix(f.Type.Name(), "Client"); ok && f.IsExported() && strings.HasSuffix(svc, "Service") {
			fields[f.Name] = svc
		}
	}
	if len(fields) < 20 {
		return nil, fmt.Errorf("only %d service fields found on client.Client", len(fields))
	}
	out := map[string]bool{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		b, err := os.ReadFile(p) //nolint:gosec // G304, G122: a source file of the tree being scanned, read only.
		if err != nil {
			return err
		}
		src := string(b)
		for _, m := range serviceCall.FindAllStringSubmatch(src, -1) {
			if svc, ok := fields[m[1]]; ok {
				out[svc+"."+m[2]] = true
			}
		}
		for _, m := range clientCall.FindAllStringSubmatch(src, -1) {
			out[wrappedCalls[m[1]]] = true
		}
		for _, m := range exportWriter.FindAllStringSubmatch(src, -1) {
			out[wrappedCalls[m[1]]] = true
		}
		for _, m := range packageCall.FindAllStringSubmatch(src, -1) {
			out[wrappedCalls[m[1]]] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
