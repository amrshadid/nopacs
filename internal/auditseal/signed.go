// SPDX-License-Identifier: Apache-2.0

package auditseal

import (
	"strconv"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/secret"
)

// CheckSigned returns nil when c is a checkpoint this installation signed
// for the log named log: it names installation and log, its digest is that
// of its signed text, and its signature checks under the public key of the
// key version it names, derived from the key file (PublicKeys), never read
// from a database. A row written by hand to look like a checkpoint, or one
// another installation signed, is Precondition.
func CheckSigned(keys *secret.Keys, installation, log string, c master.AuditCheckpoint) error {
	if c.Installation != installation || c.Log != log {
		return fault.New(fault.Precondition, "the checkpoint names another installation or log")
	}
	if d, ok := computedDigest(c); !ok || d != c.Digest {
		return fault.New(fault.Precondition, "the checkpoint's digest is not that of its signed text")
	}
	pubs, err := PublicKeys(keys, installation)
	if err != nil {
		return err
	}
	for _, p := range pubs {
		if p.Version == c.KeyVersion {
			if chainCheckpoint(c).VerifySignature(p.Key) {
				return nil
			}
			return fault.New(fault.Precondition, "the checkpoint's signature does not check")
		}
	}
	return fault.New(fault.Precondition, "the checkpoint names the key version "+strconv.FormatUint(uint64(c.KeyVersion), 10)+", which the key file does not hold")
}
