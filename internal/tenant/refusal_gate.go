// SPDX-License-Identifier: Apache-2.0

package tenant

// RefusalGate names which gate made a receiver turn files away now. It is
// finer than AssociationFailure, which says only "nearly_full" for both disks
// and is a closed list other surfaces carry: a sender that is told the gate
// can stop at once for a disk below its reserve, which does not clear by
// itself, and wait for a rebuild or a switch, which does.
type RefusalGate string

// The gates. The values are stable tokens: a client reads them from a
// response header.
const (
	// GateIncomingNearlyFull: the incoming area's disk is below the reserve.
	GateIncomingNearlyFull RefusalGate = "incoming_nearly_full"
	// GateStorageNearlyFull: the receiver's storage is below the reserve.
	GateStorageNearlyFull RefusalGate = "storage_nearly_full"
	// GateRebuilding: the tenant's catalog is being rebuilt or the tenant is not ready.
	GateRebuilding RefusalGate = "rebuilding"
	// GateSwitching: the receiver's storage is being switched to its replica.
	GateSwitching RefusalGate = "switching"
	// GateOverLimit: the tenant is over its incoming limit.
	GateOverLimit RefusalGate = "over_limit"
	// GateStopping: the receiver is stopping.
	GateStopping RefusalGate = "stopping"
)

// Clears reports whether the gate is one that does not lift by itself soon:
// a disk below its reserve stays so until someone frees space or lowers the
// reserve, so a sender should stop and tell its user rather than wait.
func (g RefusalGate) Clears() bool {
	return g != GateIncomingNearlyFull && g != GateStorageNearlyFull
}

// Phrase says the gate in plain words, with what to do; it holds no name and
// no identifier.
func (g RefusalGate) Phrase() string {
	switch g {
	case GateStorageNearlyFull:
		return "the archive's storage is below its free-space reserve; free space or raise the reserve, then send again"
	case GateIncomingNearlyFull:
		return "the incoming area is below its free-space reserve; free space or raise the reserve, then send again"
	case GateRebuilding:
		return "the catalog is being rebuilt; send again later"
	case GateSwitching:
		return "the storage is switching to its replica; send again later"
	case GateOverLimit:
		return "the tenant is over its incoming limit; send again later"
	case GateStopping:
		return "the receiver is stopping; send the instances again"
	}
	return "the archive cannot take instances now; send them again later"
}
