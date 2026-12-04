// SPDX-License-Identifier: Apache-2.0

package s3

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/fault"
)

var _ blob.Conditional = (*Store)(nil)

// UnsupportedAdvice is what a refusal of a server that does not enforce
// conditional writes tells the operator to do.
const UnsupportedAdvice = "use an S3 server that enforces If-Match and If-None-Match on PutObject (and lets this storage's key put and delete objects)"

// condState is what the store knows of whether its server enforces
// conditional writes: found out on the first PutIf, by a probe on a name of
// its own, and kept while the store is open.
type condState struct {
	mu sync.Mutex
	// decided is set once the probe gave a verdict; err is that verdict, nil
	// when the server enforces conditions.
	decided bool
	err     error
}

// Version returns the object's ETag as its version, from a HEAD request: S3
// changes an object's ETag with its bytes, and PutIf's If-Match compares
// against it. A key that holds nothing is blob.NoVersion.
func (s *Store) Version(ctx context.Context, key string) (blob.Version, error) {
	if err := s.begin(ctx, "the version call"); err != nil {
		return blob.NoVersion, err
	}
	if err := blob.CheckKey(key); err != nil {
		return blob.NoVersion, err
	}
	if !s.fits(key) {
		return blob.NoVersion, nil
	}
	ctx, cancel := context.WithTimeout(ctx, s.set.callTimeout)
	defer cancel()
	out, err := s.client.HeadObject(ctx, &awss3.HeadObjectInput{Bucket: aws.String(s.set.bucket), Key: s.object(key)})
	if err != nil {
		if err = fail(ctx, err, "the version call"); fault.KindOf(err) == fault.NotFound {
			return blob.NoVersion, nil
		}
		return blob.NoVersion, err
	}
	etag := aws.ToString(out.ETag)
	if etag == "" {
		return blob.NoVersion, fault.Wrap(fault.Unavailable, errMalformed, "the version call failed: the storage gave the object no ETag")
	}
	return blob.Version(etag), nil
}

// PutIf writes r to key in one PutObject request that carries If-Match with
// the version read, or If-None-Match: * when nothing was there; see
// blob.Conditional. A server that answers 412 (PreconditionFailed) or 409
// (ConditionalRequestConflict, a concurrent conditional write) has kept the
// other writer's object, and the call is a precondition failure. A server
// that does not enforce the condition is found out before the first write
// (probeConditional), and every PutIf is then refused: a write that cannot be
// held to its condition is never made.
func (s *Store) PutIf(ctx context.Context, key string, r io.Reader, current blob.Version) (blob.Written, error) {
	if err := s.beginWrite(ctx, "the conditional put"); err != nil {
		return blob.Written{}, err
	}
	if err := blob.CheckKey(key); err != nil {
		return blob.Written{}, err
	}
	if !s.fits(key) {
		return blob.Written{}, fault.New(fault.Invalid, "storage key is too long for this storage's prefix: the name in the bucket would pass 1024 bytes")
	}
	b, err := blob.ReadBounded(r)
	if err != nil {
		return blob.Written{}, err
	}
	if err := s.probeConditional(ctx); err != nil {
		return blob.Written{}, err
	}
	out, sum, err := s.putConditional(ctx, s.object(key), b, current)
	if err != nil {
		return blob.Written{}, err
	}
	if err := confirmed(out.ChecksumSHA256, sum); err != nil {
		return blob.Written{}, err
	}
	w := blob.Written{Size: int64(len(b)), Confirmed: s.checksumsChecked}
	w.SHA256 = sha256.Sum256(b)
	return w, nil
}

// putConditional sends b as one PutObject whose condition is current. A
// refusal by the condition is the precondition failure, never Unavailable.
func (s *Store) putConditional(ctx context.Context, key *string, b []byte, current blob.Version) (*awss3.PutObjectOutput, string, error) {
	ctx, cancel := context.WithTimeout(ctx, s.set.dataTimeout)
	defer cancel()
	sum := checksum(b)
	in := &awss3.PutObjectInput{
		Bucket:            aws.String(s.set.bucket),
		Key:               key,
		Body:              bytes.NewReader(b),
		ContentLength:     aws.Int64(int64(len(b))),
		ChecksumAlgorithm: types.ChecksumAlgorithmSha256,
		ChecksumSHA256:    aws.String(sum),
	}
	if current == blob.NoVersion {
		in.IfNoneMatch = aws.String("*")
	} else {
		in.IfMatch = aws.String(string(current))
	}
	out, err := s.client.PutObject(ctx, in)
	if err != nil {
		if conditionRefused(err) {
			return nil, "", blob.ChangedError()
		}
		// If-Match on a key that holds nothing is answered 404 NoSuchKey: the
		// object the writer read is gone.
		if code, _ := apiError(err); current != blob.NoVersion && code == "NoSuchKey" {
			return nil, "", blob.ChangedError()
		}
		if code, status := apiError(err); code == "NotImplemented" || status == http.StatusNotImplemented {
			return nil, "", fault.Wrap(fault.Unavailable, blob.ErrConditionalUnsupported, "the conditional put failed: the server does not implement conditional writes; "+UnsupportedAdvice)
		}
		return nil, "", fail(ctx, err, "the conditional put")
	}
	return out, sum, nil
}

// conditionRefused reports whether err is a server's refusal of a write by
// its condition: 412 PreconditionFailed, or 409 with the code
// ConditionalRequestConflict for a conditional write that met another in
// flight. Any other 409 (OperationAborted, for one) says nothing of the
// condition: it is the storage not answering, and is not a lost race.
func conditionRefused(err error) bool {
	code, status := apiError(err)
	return code == "PreconditionFailed" || code == "ConditionalRequestConflict" || status == http.StatusPreconditionFailed
}

// probeConditional finds out, once per store, that the server holds a write
// to its condition, by writing a probe object under a name of its own (the
// reserved prefix: no key of the port can name it and no listing shows it):
// a create-if-absent must succeed, a second must be refused, and a write
// against an ETag the object does not have must be refused. A server that
// accepts either of the last two ignores the headers, and the answer is
// blob.ErrConditionalUnsupported for the life of the store; a probe that
// could not be made (the server did not answer) is made again at the next
// PutIf. The probe object is removed.
func (s *Store) probeConditional(ctx context.Context) error {
	s.cond.mu.Lock()
	defer s.cond.mu.Unlock()
	if s.cond.decided {
		return s.cond.err
	}
	var rnd [6]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return fault.Wrap(fault.Internal, err, "the conditional put failed: no random bytes")
	}
	key := aws.String(s.set.prefix + blob.ReservedPrefix + "cas-probe-" + hex.EncodeToString(rnd[:]))
	defer s.deleteProbe(ctx, key)
	// unsupported keeps the verdict for the life of the store. Only a clear
	// answer is kept: a request accepted that had to be refused, or a 501.
	// Any other failure leaves the verdict unset, and the next call probes
	// again.
	unsupported := func(why string) error {
		s.cond.decided = true
		s.cond.err = fault.Wrap(fault.Unavailable, blob.ErrConditionalUnsupported, "the conditional put failed: "+why+"; "+UnsupportedAdvice)
		return s.cond.err
	}
	undecided := func(err error) error {
		if errors.Is(err, blob.ErrConditionalUnsupported) {
			return unsupported("the server does not implement conditional writes")
		}
		return err
	}
	body := []byte("nopacs conditional probe")
	if _, _, err := s.putConditional(ctx, key, body, blob.NoVersion); err != nil {
		return undecided(err)
	}
	_, _, err := s.putConditional(ctx, key, body, blob.NoVersion)
	switch {
	case err == nil:
		return unsupported("the server does not enforce If-None-Match")
	case fault.KindOf(err) != fault.Precondition:
		return undecided(err)
	}
	_, _, err = s.putConditional(ctx, key, body, blob.Version(`"00000000000000000000000000000000"`))
	switch {
	case err == nil:
		return unsupported("the server does not enforce If-Match")
	case fault.KindOf(err) != fault.Precondition:
		return undecided(err)
	}
	s.cond.decided, s.cond.err = true, nil
	return nil
}
