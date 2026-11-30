package sqlkit

import (
	"context"
	"slices"
	"strings"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// CheckQueryRetrieve refuses, as a precondition, a DIMSE receiver's
// Query/Retrieve block the tenant cannot answer now: a destination that is
// not one of its DIMSE senders, or two that share a called AE title
// (tenant.CheckQRDestinations), each sender's row held from removal to the
// commit; a required key whose search attribute is still being filled for
// the scans already archived, since a required key must be matched (PS3.4
// C.2.2.1.1); and, without allow_identified, a tenant that holds a session
// archived as received or has a receiver that archives as received, since
// a DIMSE caller has no masked key to keep it from those values. A driver
// calls it in the transaction that adds or changes the receiver, with the
// receiver as it will be stored.
func CheckQueryRetrieve(ctx context.Context, tx SendingTx, d SendingDialect, r tenant.Receiver) error {
	q := r.DIMSE.QueryRetrieve
	if r.Type != tenant.ReceiverDIMSE || q == nil {
		return nil
	}
	senders := map[string]tenant.Sender{}
	for _, name := range q.Destinations {
		s, err := senderInTx(ctx, tx, name, d.Share)
		switch {
		case fault.KindOf(err) == fault.NotFound:
			continue
		case err != nil:
			return err
		}
		senders[name] = s
	}
	if err := tenant.CheckQRDestinations(q, senders); err != nil {
		return err
	}
	var building []string
	for _, f := range search.QueryRetrieveFields() {
		var state string
		found, err := tx.QueryRow(ctx, `SELECT state FROM search_attributes WHERE field = ?`, []any{f}, &state)
		if err != nil {
			return err
		}
		if found && state != "ready" {
			building = append(building, f)
		}
	}
	if len(building) > 0 {
		return tenant.Precondition("dimse.query_retrieve: the search attributes " + strings.Join(building, ", ") +
			" are still being filled for the scans already archived, and a C-FIND must match every required key; enable it when the fill ends")
	}
	if q.AllowIdentified {
		return nil
	}
	held, err := exists(ctx, tx, `SELECT 1 FROM sessions WHERE as_received = ?`, d.Bool(true))
	if err != nil {
		return err
	}
	if held {
		return tenant.Precondition("dimse.query_retrieve: the tenant holds data archived as received, which a DIMSE caller would read with its original values; " +
			"set allow_identified to answer it, or leave it out to keep such data from every caller")
	}
	receiving := ""
	if !r.Deidentifies() {
		receiving = r.Name
	} else if receiving, err = otherReceiverWhose(ctx, tx, r.Name, func(c dimseConfig) bool { return c.DeidProfile == "" }); err != nil {
		return err
	}
	if receiving != "" {
		return tenant.Precondition("dimse.query_retrieve: the receiver " + receiving + " archives as received, so the tenant may hold original values a DIMSE caller would read; " +
			"set allow_identified to answer them")
	}
	return nil
}

// otherReceiverWhose returns the name of the first receiver but the one
// named skip, by name, whose configuration ok holds for, or "".
func otherReceiverWhose(ctx context.Context, tx SendingTx, skip string, ok func(dimseConfig) bool) (string, error) {
	found := ""
	err := tx.Query(ctx, `SELECT name, config FROM receivers WHERE name <> ? ORDER BY name`, []any{skip}, func(r Row) error {
		var name, config string
		if err := r.Scan(&name, &config); err != nil {
			return err
		}
		var c dimseConfig
		if err := FromJSON(config, &c); err != nil {
			return err
		}
		if found == "" && ok(c) {
			found = name
		}
		return nil
	})
	return found, err
}

// receiverMovingTo returns the name of a receiver whose Query/Retrieve
// block lists the sender as a C-MOVE destination, or "".
func receiverMovingTo(ctx context.Context, tx SendingTx, sender string) (string, error) {
	return receiverWhose(ctx, tx, func(c dimseConfig) bool {
		return c.QueryRetrieve != nil && slices.Contains(c.QueryRetrieve.Destinations, sender)
	})
}

// checkMovesAfterSenderChange refuses a change of a sender that a
// receiver's Query/Retrieve block lists when, after it, the block's
// destinations would no longer be DIMSE senders of distinct called AE
// titles (tenant.CheckQRDestinations). next is the sender as it will be
// stored.
func checkMovesAfterSenderChange(ctx context.Context, tx SendingTx, next tenant.Sender) error {
	var blocks []*tenant.QueryRetrieve
	err := tx.Query(ctx, `SELECT config FROM receivers ORDER BY name`, nil, func(r Row) error {
		var config string
		if err := r.Scan(&config); err != nil {
			return err
		}
		var c dimseConfig
		if err := FromJSON(config, &c); err != nil {
			return err
		}
		if q := queryRetrieveOf(c.QueryRetrieve); q != nil && slices.Contains(q.Destinations, next.Name) {
			blocks = append(blocks, q)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, q := range blocks {
		senders := map[string]tenant.Sender{}
		for _, name := range q.Destinations {
			if name == next.Name {
				senders[name] = next
				continue
			}
			s, err := senderInTx(ctx, tx, name, "")
			if err != nil {
				return err
			}
			senders[name] = s
		}
		if err := tenant.CheckQRDestinations(q, senders); err != nil {
			return err
		}
	}
	return nil
}
