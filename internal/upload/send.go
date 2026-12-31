// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"context"
	"time"
)

// The bounds of the requests an upload sends, past the receiver's own.
const (
	// DefaultRequestBytes bounds one request's files to 256 MiB, below a
	// receiver's request bound when that is larger: a request lost on the
	// way is sent again whole, so a smaller one costs less to repeat and
	// shows its answer sooner.
	DefaultRequestBytes = 256 << 20
	// DefaultParts bounds one request to 500 files, far below the 10000
	// parts a nopacs receiver reads in one request.
	DefaultParts = 500
	// DefaultParallel is how many requests are in flight at once.
	DefaultParallel = 2
	// MaxParallel bounds Parallel.
	MaxParallel = 8
	// DefaultAttempts is how many times a request that got no answer, or a
	// server failure (5xx), is sent before its files are reported
	// unconfirmed.
	DefaultAttempts = 5
	// maxWaits bounds the times a request waits for a server that asked it
	// to (429, 503) before its files are reported unconfirmed.
	maxWaits = 30
	// DefaultMaxWait is the longest one wait the server asks for is
	// honored: a server that asks for an hour is asked again sooner.
	DefaultMaxWait = 2 * time.Minute
	// defaultWait is the wait when a 429 or 503 names none.
	defaultWait = 5 * time.Second
	// DefaultGrace is how long a request in flight may go on after the
	// upload is stopped (Ctrl-C), so its answer says what became of its
	// files; past it the request is cut.
	DefaultGrace = 30 * time.Second
	// answerBound is how long the answer may take once a request's last
	// part is sent: the server answers once each part is kept, which takes
	// a moment, not this long.
	answerBound = 5 * time.Minute
	// requestOverhead is room a request's body takes past its files: the
	// multipart boundaries and part headers.
	requestOverhead = 64 << 10
)

// Outcome is what the answer said of one file. Its values are fixed words.
type Outcome string

// The outcomes of a file sent.
const (
	// Stored: the server kept the file and will archive it, hold it as a
	// duplicate, or quarantine it (Follow says which).
	Stored Outcome = "stored"
	// Warned: kept, with a warning reason (PS3.18 10.5.3, Table I.2-3).
	Warned Outcome = "warned"
	// Refused: the answer listed it as not kept, with its failure reason.
	Refused Outcome = "refused"
	// Dropped: a rule of the receiver drops such files, so the archive did
	// not keep it and would not if it were sent again. It is an answer the
	// receiver's admin chose, not a failure to act on.
	Dropped Outcome = "dropped"
	// Unconfirmed: sent, and no answer said what became of it: the
	// connection was lost too often, or the server did not list it.
	// Running the upload again sends it again.
	Unconfirmed Outcome = "unconfirmed"
	// NotSent: the upload stopped before it was sent, or it changed on
	// this machine after the scan.
	NotSent Outcome = "not_sent"
)

// FileResult is what became of one file of the plan.
type FileResult struct {
	Outcome Outcome `json:"outcome"`
	// Reason is the failure or warning reason the answer gave, 0 for none.
	Reason uint16 `json:"reason,omitempty"`
	// Detail says it in words.
	Detail string `json:"detail,omitempty"`
}

// StudyProgress is how far one study of the plan is.
type StudyProgress struct {
	Files   int   `json:"files"`
	Done    int   `json:"done"`
	Stored  int   `json:"stored"`
	Refused int   `json:"refused"`
	Dropped int   `json:"dropped"`
	Bytes   int64 `json:"bytes"`
}

// Progress is how far a send is. Every field is a copy.
type Progress struct {
	FilesTotal int   `json:"filesTotal"`
	BytesTotal int64 `json:"bytesTotal"`
	// FilesDone counts the files with an outcome; BytesDone sums their
	// sizes.
	FilesDone int   `json:"filesDone"`
	BytesDone int64 `json:"bytesDone"`
	// Streamed counts every byte sent, a request sent again included.
	Streamed int64 `json:"bytesStreamed"`
	// Rate is the bytes sent per second since the first request.
	Rate float64 `json:"rate"`
	// Waiting says why the send waits now, empty when it does not.
	Waiting string          `json:"waiting,omitempty"`
	Studies []StudyProgress `json:"studies"`
}

// SendOptions are how a send goes.
type SendOptions struct {
	// Receiver is the receiver the requests go to; its bounds bound them.
	Receiver Receiver
	// MaxRequestBytes and MaxParts bound one request; zero is
	// DefaultRequestBytes (or the receiver's bound, when smaller) and
	// DefaultParts.
	MaxRequestBytes int64
	MaxParts        int
	// Parallel is how many requests are in flight at once; zero is
	// DefaultParallel.
	Parallel int
	// Attempts, MaxWait and Grace: zero is DefaultAttempts,
	// DefaultMaxWait and DefaultGrace.
	Attempts int
	MaxWait  time.Duration
	Grace    time.Duration
	// OnProgress, when set, is told the progress after each change. It is
	// called from the requests' goroutines, one call at a time.
	OnProgress func(Progress)

	// test holds what a test changes.
	test sendSeams
}

// sendSeams are what a test of this package changes about a send.
type sendSeams struct {
	// wait waits d or until ctx ends; nil waits on a timer.
	wait func(ctx context.Context, d time.Duration) error
}

// Sent is what a send did: an outcome for each file of the plan.
type Sent struct {
	// Results holds, for each study of the plan, the outcome of each file,
	// in the plan's order.
	Results [][]FileResult `json:"-"`
	// Started and Ended are this machine's clock around the send.
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended"`
	// Since is the server's clock a little before the first request
	// began: this machine's start of it, moved by the server's clock as the
	// first answer's Date header gave it (this machine's clock less a
	// minute when no answer gave one). A file the upload sent arrived after
	// it.
	Since time.Time `json:"-"`
	// Requests counts the requests sent, Retries those sent again.
	Requests int `json:"requests"`
	Retries  int `json:"retries"`
	// Stopped says the send was stopped before every file was sent.
	Stopped bool `json:"stopped"`
}

// Requests splits a study's files into requests: consecutive files, each
// request at most maxParts files and maxBytes bytes of files, a file larger
// than maxBytes alone in its own. It returns each request as the indexes of
// its files.
func Requests(files []File, maxBytes int64, maxParts int) [][]int {
	var out [][]int
	var cur []int
	var bytes int64
	for i, f := range files {
		if len(cur) > 0 && (len(cur) >= maxParts || bytes+f.Size > maxBytes) {
			out = append(out, cur)
			cur, bytes = nil, 0
		}
		cur = append(cur, i)
		bytes += f.Size
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// FileBound is the largest file the receiver can take in a request: its
// file bound, and room for one file in its request bound.
func (r Receiver) FileBound() int64 {
	bound := r.MaxFileBytes
	if r.MaxRequestBytes > requestOverhead {
		if b := r.MaxRequestBytes - requestOverhead; bound <= 0 || b < bound {
			bound = b
		}
	}
	return bound
}
