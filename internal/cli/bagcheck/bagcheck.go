// SPDX-License-Identifier: Apache-2.0

// Package bagcheck reads the manifest of a bag that a download wrote and says
// what became of each file since, from what a tenant answers about its
// instances. The command line's "dataset check" and the interactive program's
// screen for it share it, so the two cannot judge a file differently.
package bagcheck

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
)

// The bounds of a manifest a check reads, so a damaged or planted
// file cannot take the machine's memory: a line is a SHA-256, two spaces and
// a path of four labels; ten million lines is far more than one bag holds.
const (
	maxLine    = 64 << 10
	maxEntries = 10_000_000
	// Batch is the most pairs ResolveInstances takes in one call.
	Batch = 1000
)

// The states a check gives a manifest's file.
const (
	Present = "present"
	Changed = "changed"
	Missing = "missing"
)

// Entry is one payload line of a bag's manifest-sha256.txt.
type Entry struct {
	// Path is the line's path, decoded, from the bag's directory.
	Path string
	// SHA256 is the checksum the line gives, in lowercase hexadecimal.
	SHA256 string
	// Patient, Study, Series and Instance are what the path names, in the
	// layout "download --layout bagit" writes: data/<patient>/<study>/
	// <series>/<instance id>.dcm.
	Patient, Study, Series, Instance string
}

// Row is what a check says of one file.
type Row struct {
	Path       string `json:"path"`
	InstanceID string `json:"instanceId"`
	State      string `json:"state"`
	// Detail says why a file is changed or missing, or where a present one
	// is now after a relabel.
	Detail string `json:"detail,omitempty"`
	// CurrentRevision and SHA256 are the revision the tenant serves now and
	// its checksum, when it serves one.
	CurrentRevision int32  `json:"currentRevision,omitempty"`
	SHA256          string `json:"sha256,omitempty"`
	// Correction is the correction that replaced or deleted the instance.
	Correction string `json:"correction,omitempty"`
	// Now is the instance's patient/study/series in the tenant now, when it
	// differs from the manifest's path.
	Now string `json:"now,omitempty"`
}

// decodeBagPath reverses the percent-encoding RFC 8493 2.1.3 asks of a
// manifest's path ("%25", "%0D", "%0A").
func decodeBagPath(p string) string {
	return strings.NewReplacer("%0D", "\r", "%0d", "\r", "%0A", "\n", "%0a", "\n", "%25", "%").Replace(p)
}

// ReadManifest reads a bag's manifest-sha256.txt (path, or the bag's
// directory holding it) into its entries, refusing a line that is not a
// checksum and a path of the layout "download --layout bagit" writes.
func ReadManifest(path string) (string, []Entry, error) {
	if st, err := os.Stat(path); err == nil && st.IsDir() {
		path = filepath.Join(path, "manifest-sha256.txt")
	}
	f, err := os.Open(path) // #nosec G304 -- the manifest the person names.
	if err != nil {
		return path, nil, fault.Wrap(fault.Invalid, err, "cannot read the manifest "+output.Clean(path))
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 4096), maxLine)
	var out []Entry
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimRight(sc.Text(), "\r")
		if line == "" {
			continue
		}
		if len(out) == maxEntries {
			return path, nil, fault.New(fault.Invalid, fmt.Sprintf("%s has more than %d files; check it in parts", output.Clean(path), maxEntries))
		}
		e, err := manifestLine(line)
		if err != nil {
			return path, nil, fault.New(fault.Invalid, fmt.Sprintf("%s line %d: %s", output.Clean(path), n, err))
		}
		out = append(out, e)
	}
	if err := sc.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return path, nil, fault.New(fault.Invalid, fmt.Sprintf("%s has a line longer than %d bytes: it is not a manifest this program wrote", output.Clean(path), maxLine))
		}
		return path, nil, fault.Wrap(fault.Invalid, err, "cannot read the manifest "+output.Clean(path))
	}
	if len(out) == 0 {
		return path, nil, fault.New(fault.Invalid, output.Clean(path)+" lists no file")
	}
	return path, out, nil
}

// manifestLine reads one line: "<sha256> <path>", the path under data/ in
// the layout a download writes.
func manifestLine(line string) (Entry, error) {
	sum, rest, ok := strings.Cut(line, " ")
	if !ok || len(sum) != 64 || strings.Trim(strings.ToLower(sum), "0123456789abcdef") != "" {
		return Entry{}, errors.New("not a SHA-256 followed by a path")
	}
	p := decodeBagPath(strings.TrimLeft(rest, " \t"))
	parts := strings.Split(p, "/")
	if len(parts) != 5 || parts[0] != "data" || !strings.HasSuffix(parts[4], ".dcm") {
		return Entry{}, fmt.Errorf("%q is not data/<patient>/<study>/<series>/<instance>.dcm, the layout of \"dataset download --layout bagit\"", output.Clean(p))
	}
	e := Entry{Path: p, SHA256: strings.ToLower(sum), Patient: parts[1], Study: parts[2], Series: parts[3], Instance: strings.TrimSuffix(parts[4], ".dcm")}
	for _, l := range []string{e.Patient, e.Study, e.Series, e.Instance} {
		if label.Check(l) != nil {
			return Entry{}, fmt.Errorf("%q is not a path of labels and an instance id", output.Clean(p))
		}
	}
	return e, nil
}

// Judge says what became of one manifest file from what ResolveInstances
// answered for its instance's first revision: the tenant's current bytes
// are compared with the manifest's checksum, so a bag of a revision that a
// replace made is present while it is still the one served.
func Judge(e Entry, r *v1.ResolvedInstance) Row {
	row := Row{Path: e.Path, InstanceID: e.Instance, CurrentRevision: r.GetCurrentRevision(), SHA256: r.GetSha256(), Correction: r.GetCorrection()}
	switch r.GetDisposition() {
	case v1.InstanceDisposition_INSTANCE_DISPOSITION_CURRENT, v1.InstanceDisposition_INSTANCE_DISPOSITION_SUPERSEDED:
		now := r.GetPatientLabel() + "/" + r.GetStudyLabel() + "/" + r.GetSeriesLabel()
		if now != e.Patient+"/"+e.Study+"/"+e.Series {
			row.Now = now
		}
		if r.GetSha256() == e.SHA256 {
			row.State = Present
			if row.Now != "" {
				row.Detail = "relabeled: now " + now
			}
			return row
		}
		row.State = Changed
		row.Detail = fmt.Sprintf("the tenant serves revision %d, whose SHA-256 differs from the manifest's", r.GetCurrentRevision())
		if r.GetCorrection() != "" {
			row.Detail += " (replaced by correction " + r.GetCorrection() + ")"
		}
		return row
	case v1.InstanceDisposition_INSTANCE_DISPOSITION_DELETED:
		row.State, row.Detail = Missing, "deleted by correction "+r.GetCorrection()
		return row
	}
	row.State, row.Detail = Missing, "the tenant holds no record of this instance"
	return row
}

// Check asks the tenant, through resolve and a thousand files a call, what
// became of each file's instance, and judges each. Every instance has a
// revision 1: what became of it, and the revision served now, follow from it.
// A call that answers a different number of instances than were asked is
// refused.
func Check(entries []Entry, resolve func(members []*v1.InstanceRef) ([]*v1.ResolvedInstance, error)) ([]Row, error) {
	rows := make([]Row, 0, len(entries))
	for start := 0; start < len(entries); start += Batch {
		batch := entries[start:min(start+Batch, len(entries))]
		members := make([]*v1.InstanceRef, len(batch))
		for i, e := range batch {
			members[i] = &v1.InstanceRef{InstanceId: e.Instance, Revision: 1}
		}
		got, err := resolve(members)
		if err != nil {
			return nil, err
		}
		if len(got) != len(batch) {
			return nil, fault.New(fault.Internal, fmt.Sprintf("the server answered %d instances for %d asked", len(got), len(batch)))
		}
		for i, r := range got {
			rows = append(rows, Judge(batch[i], r))
		}
	}
	return rows, nil
}
