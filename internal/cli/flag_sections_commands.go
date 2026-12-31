// SPDX-License-Identifier: Apache-2.0

package cli

import "github.com/spf13/cobra"

// sectionReceiverFlags groups the flags of receiver create and update by what
// they configure. The first section holds what a first receiver needs: where
// what arrives is kept, the port and AE title it answers on, one caller it
// admits, and switching it on. The rest follow the order a receiver is
// thought through in.
func sectionReceiverFlags(cmd *cobra.Command, forSet bool) {
	first := "Needed for a first receiver"
	if forSet {
		first = "Most changed"
	}
	sectionFlags(cmd,
		flagSection{first, []string{"type", "storage", "port", "aet", "allow-aet", "enabled"}},
		flagSection{"DICOM (DIMSE)", []string{"bind-address", "allow-aet-from", "allow-from", "any-caller", "no-callers", "sop-class", "transfer-syntax", "accept-unknown-*"}},
		flagSection{"STOW-RS", []string{"allow-key", "no-keys", "max-request-size"}},
		flagSection{"Import", []string{"root", "layout", "pattern", "unit-depth", "map-*"}},
		flagSection{"De-identification and routing", []string{"profile", "as-received", "forward-to", "naming-*", "namespace", "default-naming", "allow-identifying-labels", "accept-given-labels", "deface", "join-*"}},
		flagSection{"Query/Retrieve", []string{"qr-*"}},
		flagSection{"Worklist and MPPS", []string{"wl-*"}},
		flagSection{"Storage commitment", []string{"commit-*"}},
		flagSection{"Rejection notes (IHE IOCM)", []string{"rejection-*", "no-rejections"}},
		flagSection{"TLS", []string{"tls-*", "no-tls"}},
		flagSection{"Limits", []string{"max-file-size", "max-open-time", "quiet-period"}},
	)
}

// sectionSenderFlags groups the flags of sender create and update by the kind
// of peer they describe.
func sectionSenderFlags(cmd *cobra.Command) {
	sectionFlags(cmd,
		flagSection{"Kind and switch", []string{"type", "enabled", "allow-identified"}},
		flagSection{"DICOM (DIMSE)", []string{"host", "port", "called-aet", "calling-aet", "max-associations"}},
		flagSection{"STOW-RS", []string{"url", "authentication", "username", "header-name", "credential-*", "max-instances-per-request", "max-request-size"}},
		flagSection{"TLS", []string{"tls-*"}},
		flagSection{"Timing and rate", []string{"connect-timeout", "response-timeout", "max-bytes-per-second"}},
	)
}

// sectionStorageFlags groups the flags of storage create and update by the
// storage type they apply to, so a person making a directory is not shown the
// bucket's flags among them.
func sectionStorageFlags(cmd *cobra.Command) {
	sectionFlags(cmd,
		flagSection{"Both", []string{"type", "capacity", "tier", "replica-of"}},
		flagSection{"Directory", []string{"path", "root", "encrypted-at-rest-declared"}},
		flagSection{"S3", []string{"bucket", "region", "endpoint", "prefix", "path-style", "access-key-id", "credential-*", "purge-versions", "recall-*"}},
	)
}
