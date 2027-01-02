// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"strings"
	"sync"
)

// Statements records the SQL statements a store sends to its database, one
// entry per execution, so a test can say how many an operation costs and
// which they were. CountSQLite and CountPostgres make one.
//
// The statements that open and end a transaction are left out: the two
// drivers send them differently (one through its driver's own calls, one as
// text), and what a guard watches is the statements in between.
type Statements struct {
	mu    sync.Mutex
	texts []string
}

// poolPing is what a pool sends over a connection that stood idle before it
// lends it. It is not recorded either: whether it is sent is a question of
// time.
const poolPing = "-- ping"

// foldStatements are what the Postgres driver sends beside one write in many,
// whichever that one is, to keep its count of changes small. They are not
// recorded: they belong to no operation.
var foldStatements = []string{"SELECT n FROM change_mark FOR UPDATE", "WITH folded AS (DELETE FROM change_log "}

// transactionWords begin the statements that are not recorded.
var transactionWords = []string{"begin", "commit", "rollback", "savepoint", "release", "start transaction", "end"}

// record adds one execution of the statement text.
func (s *Statements) record(text string) {
	text = strings.Join(strings.Fields(text), " ")
	lower := strings.ToLower(strings.TrimSuffix(text, ";"))
	for _, w := range transactionWords {
		if lower == w || strings.HasPrefix(lower, w+" ") {
			return
		}
	}
	if text == "" || text == poolPing {
		return
	}
	for _, f := range foldStatements {
		if strings.HasPrefix(text, f) {
			return
		}
	}
	s.mu.Lock()
	s.texts = append(s.texts, text)
	s.mu.Unlock()
}

// Take returns the statements recorded since the last Take, in order, their
// white space made single spaces, and forgets them.
func (s *Statements) Take() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.texts
	s.texts = nil
	return out
}
