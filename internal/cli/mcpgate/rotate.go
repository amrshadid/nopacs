// SPDX-License-Identifier: Apache-2.0

package mcpgate

import (
	"strconv"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/secret"
)

// Rotation is what RotateKeyFile did: the version new tokens are sealed
// under from now on, whether it added that version (false when it only
// finished a rotation stopped after the key file had its new version), and
// whether it sealed the table of approvals again under it.
type Rotation struct {
	Version  uint32
	Added    bool
	Resealed bool
}

// RotateKeyFile adds a new version to the gateway's key file at path and
// seals the table of approvals store holds again under it, so the next
// approval saved, and every token issued after the gateway starts again,
// is sealed under a key no copy of the old file holds. The older versions
// stay in the file: the access and refresh tokens and the client ids
// issued under them still open until they expire, so no assistant is
// signed out. A file replaced by a new one signs every assistant out.
//
// It is resumable: when the table is already sealed under an older version
// than the file's newest, a rotation stopped after the file took its new
// version is finished, and no version is added. The caller keeps the
// gateway stopped meanwhile (the table's lock): a running gateway holds
// the keys it loaded and would save the table under the old version.
func RotateKeyFile(path string, store Store) (Rotation, error) {
	keys, err := secret.LoadKeyFile(path)
	if err != nil {
		return Rotation{}, err
	}
	doc, err := store.Load()
	if err != nil {
		return Rotation{}, fault.Wrap(fault.Internal, err, "the table of approvals beside "+path+" cannot be read: "+err.Error()+"; nothing was changed")
	}
	r := Rotation{Version: keys.SealVersion()}
	sealed, isSealed := secret.SealedVersion(doc)
	if doc == nil || !isSealed || sealed >= keys.SealVersion() {
		// Nothing is left of an earlier rotation: add the version.
		if keys, err = secret.AddKeyVersion(path); err != nil {
			return Rotation{}, err
		}
		r.Version, r.Added = keys.SealVersion(), true
	} else if err := secret.SyncKeyFile(path); err != nil {
		// The rotation stopped may have ended between the file's rename
		// and its directory's sync: nothing is sealed under the new
		// version until the file is sure to be on the disk.
		return Rotation{}, err
	}
	if doc == nil {
		return r, nil
	}
	plain, err := keys.Open(sealContext+familyContext, doc)
	if err != nil {
		// A table that does not open is one the gateway drops at its next
		// start, signing its assistants in again; it is not sealed again.
		return r, fault.New(fault.Precondition, "the key file "+path+" is at version "+strconv.FormatUint(uint64(r.Version), 10)+
			", but the table of approvals beside it does not open under any of its versions, so it was left as it is; "+
			"the gateway drops it at its next start, and its assistants sign in again")
	}
	defer clear(plain)
	again, err := keys.Seal(sealContext+familyContext, plain)
	if err != nil {
		return r, err
	}
	if err := store.Save(again); err != nil {
		return r, fault.Wrap(fault.Internal, err, "the key file "+path+" is at version "+strconv.FormatUint(uint64(r.Version), 10)+
			", but the table of approvals could not be saved sealed under it: "+err.Error()+"; run the rotation again to finish it")
	}
	r.Resealed = true
	return r, nil
}
