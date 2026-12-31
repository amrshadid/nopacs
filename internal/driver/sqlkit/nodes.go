// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// ListNodes is the nodes' list's name, the first field of its cursors.
const ListNodes = "tenant-nodes"

// Nodes (tenant.Nodes) on a SQL database: a node's row, its configuration
// of its type as JSON, and a DICOMweb node's sealed credential, which no
// read selects but as whether it is set.

// nodeColumns are a node's columns as a read returns them.
const nodeColumns = `name, type, config, credential IS NOT NULL, receiver, max_associations, connect_us, response_us, created, updated,
	allow_identified`

// nodeConfig is a node's configuration of its type as its config column
// holds it, written and read here so both drivers keep the same text. The
// field names are the column's contract and never change; a field added
// later is read as its zero value from an older row.
type nodeConfig struct {
	Host           string           `json:"host,omitempty"`
	Port           int              `json:"port,omitempty"`
	CalledAETitle  string           `json:"called_ae_title,omitempty"`
	CallingAETitle string           `json:"calling_ae_title,omitempty"`
	Model          string           `json:"model,omitempty"`
	Method         string           `json:"method,omitempty"`
	StoreAETitle   string           `json:"store_ae_title,omitempty"`
	URL            string           `json:"url,omitempty"`
	Authentication string           `json:"authentication,omitempty"`
	Username       string           `json:"username,omitempty"`
	HeaderName     string           `json:"header_name,omitempty"`
	TLS            *senderTLSConfig `json:"tls,omitempty"`

	PullWindows       []pullWindowConfig `json:"pull_windows,omitempty"`
	PullZone          string             `json:"pull_time_zone,omitempty"`
	MaxBytesPerSecond int64              `json:"max_bytes_per_second,omitempty"`
	MaxStudiesPerHour int                `json:"max_studies_per_hour,omitempty"`
}

// pullWindowConfig is one pull window in a node's config column: its days of
// the week, 0 for Sunday, and its times as HH:MM, 24:00 for the end of a day.
type pullWindowConfig struct {
	Days  []time.Weekday `json:"days"`
	Start string         `json:"start"`
	End   string         `json:"end"`
}

// setPulling gives n when and how fast studies are pulled in from it, as c
// holds them.
func (c nodeConfig) setPulling(n *tenant.Node) error {
	n.PullZone, n.MaxBytesPerSecond, n.MaxStudiesPerHour = c.PullZone, c.MaxBytesPerSecond, c.MaxStudiesPerHour
	for _, w := range c.PullWindows {
		start, err := tenant.ParsePullStart(w.Start)
		if err != nil {
			return fault.Wrap(fault.Internal, err, "a stored node's pull window does not start at a time of day")
		}
		end, err := tenant.ParsePullEnd(w.End)
		if err != nil {
			return fault.Wrap(fault.Internal, err, "a stored node's pull window does not end at a time of day")
		}
		n.PullWindows = append(n.PullWindows, tenant.PullWindow{Days: w.Days, Start: start, End: end})
	}
	return nil
}

// nodeConfigText returns the text of a node's config column.
func nodeConfigText(n tenant.Node) (string, error) {
	c := nodeConfig{Host: n.DIMSE.Host, Port: n.DIMSE.Port, CalledAETitle: n.DIMSE.CalledAETitle, CallingAETitle: n.DIMSE.CallingAETitle,
		Model: string(n.DIMSE.Model), Method: string(n.DIMSE.Method), StoreAETitle: n.DIMSE.StoreAETitle, URL: n.Web.URL,
		Authentication: string(n.Web.Authentication), Username: n.Web.Username, HeaderName: n.Web.HeaderName,
		PullZone: n.PullZone, MaxBytesPerSecond: n.MaxBytesPerSecond, MaxStudiesPerHour: n.MaxStudiesPerHour}
	for _, w := range n.PullWindows {
		c.PullWindows = append(c.PullWindows, pullWindowConfig{Days: w.Days, Start: w.Start.String(), End: w.End.String()})
	}
	t := n.DIMSE.TLS
	if n.Type == tenant.NodeDICOMweb {
		t = n.Web.TLS
	}
	if t != nil {
		tc := senderTLSConfig(*t)
		c.TLS = &tc
	}
	return JSONText(c)
}

// scanNode reads one row of nodeColumns.
func scanNode(row Row) (tenant.Node, error) {
	var n tenant.Node
	var typ, config string
	var set bool
	var connect, response int64
	var created, updated DBTime
	if err := row.Scan(&n.Name, &typ, &config, &set, &n.Receiver, &n.MaxAssociations, &connect, &response, &created, &updated,
		&n.AllowIdentified); err != nil {
		return n, err
	}
	n.Type = tenant.NodeType(typ)
	n.ConnectTimeout, n.ResponseTimeout = time.Duration(connect)*time.Microsecond, time.Duration(response)*time.Microsecond
	n.Created, n.Updated = created.T, updated.T
	var c nodeConfig
	if err := FromJSON(config, &c); err != nil {
		return n, err
	}
	if err := c.setPulling(&n); err != nil {
		return n, err
	}
	var t *tenant.SenderTLS
	if c.TLS != nil {
		v := tenant.SenderTLS(*c.TLS)
		t = &v
	}
	switch n.Type {
	case tenant.NodeDIMSE:
		n.DIMSE = tenant.DIMSENode{Host: c.Host, Port: c.Port, CalledAETitle: c.CalledAETitle, CallingAETitle: c.CallingAETitle, TLS: t,
			Model: tenant.NodeModel(c.Model), Method: tenant.NodeMethod(c.Method), StoreAETitle: c.StoreAETitle}
	case tenant.NodeDICOMweb:
		n.Web = tenant.WebNode{URL: c.URL, Authentication: tenant.StowAuthentication(c.Authentication), Username: c.Username,
			HeaderName: c.HeaderName, CredentialSet: set, TLS: t}
	}
	return n, nil
}

// nodeInTx reads a node inside a transaction with the lock given, or
// NotFound.
func nodeInTx(ctx context.Context, tx SendingTx, name, lock string) (tenant.Node, error) {
	var n tenant.Node
	found := false
	err := tx.Query(ctx, `SELECT `+nodeColumns+` FROM nodes WHERE name = ?`+lock, []any{name}, func(r Row) error {
		found = true
		var err error
		n, err = scanNode(r)
		return err
	})
	if err != nil {
		return n, err
	}
	if !found {
		return n, notFound("the tenant has no node named " + name)
	}
	return n, nil
}

// checkNodeReceiver refuses a node whose receiver the tenant does not have,
// or whose type is not the one the node's method lands its files through:
// a C-MOVE's files come to a DIMSE receiver the node opens an association
// to, a C-GET's and a WADO-RS retrieve's are handed by the job to a
// receiver of type job, which nothing else feeds. A receiver that archives
// as received is refused unless the node is marked AllowIdentified
// (tenant.NodeReceiverRefusal).
func (k Sending) checkNodeReceiver(ctx context.Context, tx SendingTx, n tenant.Node) error {
	var typ, config string
	found, err := tx.QueryRow(ctx, `SELECT type, config FROM receivers WHERE name = ?`+k.D.Share, []any{n.Receiver}, &typ, &config)
	if err != nil {
		return err
	}
	if !found {
		return tenant.Precondition("the tenant has no receiver named " + n.Receiver)
	}
	if want := n.ReceiverType(); tenant.ReceiverType(typ) != want {
		return tenant.Precondition("a node that retrieves by " + string(n.Method()) + " names a receiver of type " + string(want))
	}
	deid, err := ReceiverDeidentifies(config)
	if err != nil {
		return err
	}
	if why := tenant.NodeReceiverRefusalOf(n, n.Receiver, deid); why != "" {
		return tenant.Precondition(why)
	}
	return nil
}

// nodeArgs are a node's values for its columns but its name, type and
// credential, in the order of an UPDATE's SET list.
func (d SendingDialect) nodeArgs(n tenant.Node) ([]any, error) {
	config, err := nodeConfigText(n)
	if err != nil {
		return nil, err
	}
	return []any{config, n.Receiver, n.MaxAssociations, n.ConnectTimeout.Microseconds(), n.ResponseTimeout.Microseconds(),
		d.Time(n.Updated), d.Bool(n.AllowIdentified)}, nil
}

// AddNode implements tenant.Nodes.
func (k Sending) AddNode(ctx context.Context, n tenant.Node, now time.Time, audit master.AuditEntry, guard tenant.Guard) (tenant.Node, error) {
	n = n.Normalize()
	n.Web.CredentialSet = false
	if err := n.Validate(); err != nil {
		return tenant.Node{}, err
	}
	if err := master.ValidateTime("time", now); err != nil {
		return tenant.Node{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Node{}, err
	}
	n.Created, n.Updated = now, now
	args, err := k.D.nodeArgs(n)
	if err != nil {
		return tenant.Node{}, err
	}
	var credential any
	if len(n.Web.SealedCredential) > 0 {
		credential = n.Web.SealedCredential
	}
	a, err := AddDetails(audit, tenant.DetailNodeType, string(n.Type), tenant.DetailNodeDestination, n.Destination())
	if err != nil {
		return tenant.Node{}, err
	}
	var out tenant.Node
	err = k.Host.Write(ctx, "the node cannot be added", func(tx SendingTx) error {
		if err := tx.LockConfig(ctx); err != nil {
			return err
		}
		taken, err := exists(ctx, tx, `SELECT 1 FROM nodes WHERE name = ?`, n.Name)
		if err != nil {
			return err
		}
		if taken {
			return fault.New(fault.Conflict, "the tenant has a node named "+n.Name)
		}
		if err := k.checkNodeReceiver(ctx, tx, n); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO nodes (name, type, config, receiver, max_associations, connect_us, response_us, updated,
			allow_identified, created, credential) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			append(append([]any{n.Name, string(n.Type)}, args...), k.D.Time(now), credential)...); err != nil {
			return err
		}
		if out, err = nodeInTx(ctx, tx, n.Name, ""); err != nil {
			return err
		}
		return tx.Audited(ctx, a, guard)
	})
	if err != nil {
		return tenant.Node{}, err
	}
	return out, nil
}

// Node implements tenant.Nodes.
func (k Sending) Node(ctx context.Context, name string) (tenant.Node, error) {
	if err := tenant.ValidateName("node", name); err != nil {
		return tenant.Node{}, err
	}
	var out tenant.Node
	err := k.Host.Read(ctx, "the node cannot be read", func(tx SendingTx) error {
		var err error
		out, err = nodeInTx(ctx, tx, name, "")
		return err
	})
	return out, err
}

// NodeCredential implements tenant.Nodes. The sealed bytes are read as
// stored and handed back as they are; nothing here opens or logs them.
func (k Sending) NodeCredential(ctx context.Context, name string) ([]byte, error) {
	if err := tenant.ValidateName("node", name); err != nil {
		return nil, err
	}
	var out []byte
	err := k.Host.Read(ctx, "the node's credential cannot be read", func(tx SendingTx) error {
		found, err := tx.QueryRow(ctx, `SELECT credential FROM nodes WHERE name = ? AND credential IS NOT NULL`, []any{name}, &out)
		if err == nil && !found {
			return notFound("the tenant has no node named " + name + " that holds a credential")
		}
		return err
	})
	return out, err
}

// ListNodes implements tenant.Nodes.
func (k Sending) ListNodes(ctx context.Context, page master.Page) ([]tenant.Node, string, error) {
	if err := page.Validate(); err != nil {
		return nil, "", err
	}
	after := ""
	if page.Cursor != "" {
		f, err := DecodeCursor(page.Cursor, ListNodes, k.Host.Binding(), 1)
		if err != nil {
			return nil, "", err
		}
		after = f[0]
	}
	var out []tenant.Node
	err := k.Host.Read(ctx, "the nodes cannot be listed", func(tx SendingTx) error {
		out = nil
		return tx.Query(ctx, `SELECT `+nodeColumns+` FROM nodes WHERE name > ? ORDER BY name LIMIT ?`, []any{after, page.Limit + 1},
			func(r Row) error {
				n, err := scanNode(r)
				out = append(out, n)
				return err
			})
	})
	if err != nil {
		return nil, "", err
	}
	out, last, more := Cut(out, page.Limit)
	if !more {
		return out, "", nil
	}
	return out, EncodeCursor(ListNodes, k.Host.Binding(), last.Name), nil
}

// SetNode implements tenant.Nodes.
func (k Sending) SetNode(ctx context.Context, n tenant.Node, fields []tenant.NodeField, now time.Time, audit master.AuditEntry, guard tenant.Guard) (tenant.Node, error) {
	if err := tenant.ValidateName("node", n.Name); err != nil {
		return tenant.Node{}, err
	}
	if err := master.ValidateTime("time", now); err != nil {
		return tenant.Node{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Node{}, err
	}
	var out tenant.Node
	err := k.Host.Write(ctx, "the node cannot be changed", func(tx SendingTx) error {
		if err := tx.LockConfig(ctx); err != nil {
			return err
		}
		stored, err := nodeInTx(ctx, tx, n.Name, k.D.Lock)
		if err != nil {
			return err
		}
		next, cleared, err := tenant.ApplyNode(stored, n, fields)
		if err != nil {
			return err
		}
		next.Updated = tenant.NextUpdated(stored.Updated, now)
		if err := k.checkNodeReceiver(ctx, tx, next); err != nil {
			return err
		}
		args, err := k.D.nodeArgs(next)
		if err != nil {
			return err
		}
		var credential any
		if len(next.Web.SealedCredential) > 0 {
			credential = next.Web.SealedCredential
		}
		// The credential is written only when the change names it
		// (coalesce keeps the held one otherwise), and removed when the
		// authentication became none.
		if _, err := tx.Exec(ctx, `UPDATE nodes SET config = ?, receiver = ?, max_associations = ?, connect_us = ?, response_us = ?,
			updated = ?, allow_identified = ?, credential = coalesce(?, credential) WHERE name = ?`, append(args, credential, n.Name)...); err != nil {
			return err
		}
		if cleared {
			if _, err := tx.Exec(ctx, `UPDATE nodes SET credential = NULL WHERE name = ?`, n.Name); err != nil {
				return err
			}
		}
		if out, err = nodeInTx(ctx, tx, n.Name, ""); err != nil {
			return err
		}
		a, err := AddDetails(audit, tenant.DetailNodeType, string(out.Type), tenant.DetailNodeDestination, out.Destination())
		if err != nil {
			return err
		}
		return tx.Audited(ctx, a, guard)
	})
	if err != nil {
		return tenant.Node{}, err
	}
	return out, nil
}

// RemoveNode implements tenant.Nodes.
func (k Sending) RemoveNode(ctx context.Context, name string, audit master.AuditEntry, guard tenant.Guard) (tenant.Node, error) {
	if err := tenant.ValidateName("node", name); err != nil {
		return tenant.Node{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Node{}, err
	}
	var out tenant.Node
	err := k.Host.Write(ctx, "the node cannot be removed", func(tx SendingTx) error {
		if err := tx.LockConfig(ctx); err != nil {
			return err
		}
		var err error
		if out, err = nodeInTx(ctx, tx, name, k.D.Lock); err != nil {
			return err
		}
		busy, err := exists(ctx, tx, `SELECT 1 FROM retrieve_jobs r JOIN jobs ON jobs.id = r.job_id WHERE r.node = ? AND `+k.D.NotEnded, name)
		if err != nil {
			return err
		}
		if busy {
			return tenant.Precondition("a retrieve job of the node has not ended; cancel it first")
		}
		for _, q := range []string{`DELETE FROM node_pulls WHERE node = ?`, `DELETE FROM nodes WHERE name = ?`} {
			if _, err := tx.Exec(ctx, q, name); err != nil {
				return err
			}
		}
		return tx.Audited(ctx, audit, guard)
	})
	if err != nil {
		return tenant.Node{}, err
	}
	return out, nil
}
