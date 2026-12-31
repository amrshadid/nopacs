// SPDX-License-Identifier: Apache-2.0

package dimse

// Receivers of a port that are away: enabled, and not listening now. One is
// away while it starts again after a change, and as long as it cannot start.
// Its callers are not strangers, so the port tells them to try again
// (rejected-transient, PS3.8 9.3.4) in place of the permanent refusal of a
// title it does not know, which makes many senders give the study up.

// receiverKey names a receiver of a tenant.
type receiverKey struct{ tenant, name string }

// keyOf returns l's receiver.
func keyOf(l *Listener) receiverKey { return receiverKey{l.cfg.Tenant, l.cfg.Receiver.Name} }

// place is where a receiver listens as its row says it: the bind address of
// the row, not the default it stands for, so a receiver is known on its port
// whatever the default is when it is asked.
type place struct {
	tenant, bind string
	number       int
}

// placeOf returns where l's receiver listens.
func placeOf(l *Listener) place {
	d := l.cfg.Receiver.DIMSE
	return place{l.cfg.Tenant, d.BindAddress, d.Port}
}

// Expect says that l's receiver is enabled and about to start, so that a port
// it shares knows its title before it listens. Start says it too; said for
// several receivers before the first of them starts, none of them is unknown
// while the others start.
func (l *Listener) Expect() {
	ps := l.cfg.Ports
	ps.mu.Lock()
	defer ps.mu.Unlock()
	ps.away[keyOf(l)] = l
	ps.settle()
}

// Forget says that l's receiver is disabled or removed, or its tenant no
// longer served here: from then on its title is one the port does not have.
func (l *Listener) Forget() {
	ps := l.cfg.Ports
	ps.mu.Lock()
	defer ps.mu.Unlock()
	delete(ps.away, keyOf(l))
	ps.settle()
}

// settle gives every open port its receivers away. ps.mu is held.
func (ps *Ports) settle() {
	for _, p := range ps.open {
		p.mu.Lock()
		p.away = ps.awayAt(p.place)
		p.mu.Unlock()
	}
}

// awayAt returns the receivers away of a place, by AE title. ps.mu is held.
func (ps *Ports) awayAt(at place) map[string]*Listener {
	out := map[string]*Listener{}
	for _, l := range ps.away {
		if placeOf(l) == at {
			out[l.cfg.Receiver.DIMSE.AETitle] = l
		}
	}
	return out
}
