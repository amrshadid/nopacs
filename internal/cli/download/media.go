// SPDX-License-Identifier: Apache-2.0

package download

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filereader"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/mediaset"
)

// LayoutMedia is the layout of a DICOM file-set (PS3.10 8, 9): the files
// under DICOM/ with File IDs of 8 uppercase characters, and a DICOMDIR at the
// root that indexes them, the layout the IHE Portable Data for Imaging
// profile expects on a disc or a drive. LayoutBagItMedia is the same inside a
// bag's data/ directory.
const (
	LayoutMedia      = "media"
	LayoutBagItMedia = "bagit,media"
)

// DefaultMaxMedia is the most instances a file-set holds: the DICOMDIR is
// built whole in memory, at about 300 bytes an instance and twice over while
// it is written, so 100,000 instances take about 60 MB.
const DefaultMaxMedia = 100_000

// mediaRoot, syntaxExplicitLE and dicomdirName are the file-set's root
// directory, the transfer syntax PS3.11's uncompressed profiles allow and the
// index's name (PS3.10 8.1, 8.2), as the server's packages name them.
const (
	mediaRoot        = mediaset.Root
	syntaxExplicitLE = mediaset.SyntaxExplicitLE
	dicomdirName     = mediaset.DICOMDIRName
)

// layoutOf reads the layout o names: whether the files go in a bag, and
// whether they are laid out as a file-set. "bagit,media" and "media,bagit"
// are the same.
func layoutOf(l string) (bag, media bool, err error) {
	if l == "" {
		return false, false, nil
	}
	for _, part := range strings.Split(l, ",") {
		switch part {
		case LayoutBagIt:
			bag = true
		case LayoutMedia:
			media = true
		default:
			return false, false, fault.New(fault.Invalid, fmt.Sprintf("the layout %q is not one this program writes: use %q, %q, %q or none", cleanText(l), LayoutBagIt, LayoutMedia, LayoutBagItMedia))
		}
	}
	return bag, media, nil
}

// NormalLayout returns the layout as the program records it: "bagit,media"
// for the pair in either order, the same word otherwise.
func NormalLayout(l string) (string, error) {
	bag, media, err := layoutOf(l)
	switch {
	case err != nil:
		return "", err
	case bag && media:
		return LayoutBagItMedia, nil
	case bag:
		return LayoutBagIt, nil
	case media:
		return LayoutMedia, nil
	}
	return "", nil
}

// cleanText keeps a value that is shown to a person from carrying control
// characters.
func cleanText(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return '?'
		}
		return r
	}, s)
}

// mediaEntry is one instance's File ID in the selection file: the reference
// of the instance and its path under the file-set's root.
type mediaEntry = mediaset.Entry

// mediaIDs gives each instance of a file-set its File ID (package mediaset),
// numbering patients, studies, series and instances in the order the catalog
// lists them; the numbers are kept in the selection file.
type mediaIDs = mediaset.IDs

// newMediaIDs returns an empty numbering.
func newMediaIDs() *mediaIDs { return mediaset.NewIDs() }

// restoreMediaIDs takes up the File IDs an earlier run kept. An entry whose
// reference is not four labels is refused as one that is not of this layout.
func restoreMediaIDs(m *mediaIDs, entries []mediaEntry) error {
	for _, e := range entries {
		if ref, err := ParseRef(e.Ref); err != nil || len(ref) != 4 {
			return fmt.Errorf("the selection file holds a File ID that is not one of this layout")
		}
	}
	return m.Restore(entries)
}

// FileSetID makes the File-set ID of a file-set from a name (PS3.10 8.4: at
// most 16 characters of A-Z, 0-9 and "_"): the name in upper case, every other
// character an underscore, cut to 16; NOPACS when nothing is left.
func FileSetID(name string) string { return mediaset.FileSetID(name) }

// MediaReport is what a file-set download says of the set it wrote.
type MediaReport struct {
	// Instances is how many instances the DICOMDIR indexes.
	Instances int
	// Syntaxes counts the instances by transfer syntax UID, as they are on
	// disk.
	Syntaxes map[string]int
	// Converted counts the instances replaced by a copy in Explicit VR Little
	// Endian the server made without loss (--media-syntax explicit).
	Converted int
	// Kept names, with why, each instance that stayed in its stored syntax
	// though Explicit VR Little Endian was asked for.
	Kept []string
	// Profile is "STD-GEN-CD" when every instance is in Explicit VR Little
	// Endian (the transfer syntax PS3.11 Annex D allows), and empty otherwise.
	Profile string
	// DICOMDIRBytes is the size of the index written.
	DICOMDIRBytes int64
}

// readHeader reads the header of the DICOM file at path without its pixel
// data: bulk values stay in the file, and the tree held is bounded.
func readHeader(path string) (*filereader.DICOMFile, error) {
	f, err := os.Open(path) // #nosec G304 -- a file this run wrote under its directory.
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(f), filereader.ReadOptions{
		SkipBulkData: true, MaxHeaderBytes: 256 << 20, MaxValueLength: 256 << 20, Logger: slog.New(slog.DiscardHandler),
	})
}

// mediaFinish makes what is left of a file-set once every file is whole:
// the copies in Explicit VR Little Endian when they were asked for, then the
// DICOMDIR, written whole or not at all. It returns what the set is.
func (r *run) mediaFinish(ctx context.Context) (*MediaReport, error) {
	rep := &MediaReport{Syntaxes: map[string]int{}}
	b := mediaset.NewIndex(r.o.FileSetID, "")
	var unplaced []string
	for _, e := range r.sel.entries() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		full := filepath.Join(r.root, filepath.FromSlash(e.Path))
		df, err := readHeader(full)
		if err != nil {
			unplaced = append(unplaced, e.Path+": "+readWhy(err))
			continue
		}
		ts := df.GetDataset().TransferSyntaxUID()
		if r.o.MediaExplicit && ts != syntaxExplicitLE {
			switch err := r.convert(ctx, e, full, df); {
			case err == nil:
				rep.Converted++
				if df, err = readHeader(full); err != nil {
					unplaced = append(unplaced, e.Path+": "+readWhy(err))
					continue
				}
				ts = df.GetDataset().TransferSyntaxUID()
			case errors.Is(err, errNotConverted):
				rep.Kept = append(rep.Kept, e.Path+": "+err.Error())
			default:
				return nil, err
			}
		}
		if err := b.Add(strings.Split(e.Path, "/"), df.GetDataset()); err != nil {
			unplaced = append(unplaced, e.Path+": "+err.Error())
			continue
		}
		rep.Syntaxes[ts]++
	}
	if len(unplaced) > 0 {
		return nil, fault.New(fault.Precondition, fmt.Sprintf("no DICOMDIR was written: %d files cannot be placed in it, and an index that leaves files out is not written: %s", len(unplaced), cleanText(strings.Join(unplaced, "; "))))
	}
	index, err := b.Bytes()
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "no DICOMDIR was written: "+err.Error())
	}
	if err := writeAtomic(filepath.Join(r.root, dicomdirName), index); err != nil {
		return nil, fault.Wrap(fault.Internal, err, "cannot write the DICOMDIR: "+err.Error())
	}
	sum := sha256.Sum256(index)
	r.index = &BagFile{Path: bagPayloadDir + "/" + dicomdirName, SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(index))}
	rep.Instances, rep.DICOMDIRBytes = b.Len(), int64(len(index))
	if len(rep.Syntaxes) == 1 && rep.Syntaxes[syntaxExplicitLE] == rep.Instances && rep.Instances > 0 {
		rep.Profile = "STD-GEN-CD"
	}
	return rep, nil
}

// readWhy says why a header cannot be read, without what the file holds.
func readWhy(err error) string {
	if k := filereader.ErrorKind(err); k != filereader.ReadErrorUnclassified {
		return "it is not a DICOM file the index can be made from (" + k.String() + ")"
	}
	return "its header cannot be read: " + cleanText(err.Error())
}

// removeIndex deletes the DICOMDIR of an earlier run before the files are
// fetched, so a download that stops half way never leaves an index that
// names a set it no longer is.
func (r *run) removeIndex() {
	_ = os.Remove(filepath.Join(r.root, dicomdirName))
}
