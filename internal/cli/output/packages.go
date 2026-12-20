// SPDX-License-Identifier: Apache-2.0

package output

import (
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// PackageFormat is a download package's archive as a word: tar or zip. An
// unspecified one is the default, a tar.
func PackageFormat(f v1.PackageFormat) string {
	if f == v1.PackageFormat_PACKAGE_FORMAT_ZIP {
		return "zip"
	}
	return "tar"
}

// PackageLayout is a download package's layout as a word: plain or bagit. An
// unspecified one is the default, plain.
func PackageLayout(l v1.PackageLayout) string {
	switch l {
	case v1.PackageLayout_PACKAGE_LAYOUT_BAGIT:
		return "bagit"
	case v1.PackageLayout_PACKAGE_LAYOUT_MEDIA:
		return "media"
	}
	return "plain"
}

// PackageMetadata is a download package's metadata table as a word: none,
// csv or jsonl.
func PackageMetadata(m v1.PackageMetadata) string {
	switch m {
	case v1.PackageMetadata_PACKAGE_METADATA_CSV:
		return "csv"
	case v1.PackageMetadata_PACKAGE_METADATA_JSONL:
		return "jsonl"
	}
	return "none"
}

// PackageState is a download package's state as a word.
func PackageState(s v1.PackageState) string {
	if s == v1.PackageState_PACKAGE_STATE_UNSPECIFIED {
		return "unknown"
	}
	return enumWord(s.String(), "PACKAGE_STATE_")
}

// PackageStatus is where a package stands for whoever holds its link: revoked
// or ended (past its end) first, as those answer its link 410 whatever its
// state, then its state.
func PackageStatus(p *v1.DownloadPackage, now time.Time) string {
	switch {
	case p.GetRevokeTime() != nil:
		return "revoked"
	case p.GetExpireTime() != nil && !p.GetExpireTime().AsTime().After(now):
		return "ended"
	}
	return PackageState(p.GetState())
}

// PackageStateNote says what a package's state means for whoever holds its
// link: ready is served; preparing is written but not served yet (its link
// answers 503 until it is ready); gone is never served again.
func PackageStateNote(s v1.PackageState) string {
	switch s {
	case v1.PackageState_PACKAGE_STATE_READY:
		return "the link is served until the package ends or is revoked"
	case v1.PackageState_PACKAGE_STATE_PREPARING:
		return "being written: the link answers 503 and a retry later, until it is ready"
	case v1.PackageState_PACKAGE_STATE_GONE:
		return "a member changed or was deleted: the link answers 410 Gone; make a new package"
	}
	return ""
}
