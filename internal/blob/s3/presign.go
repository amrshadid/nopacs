// SPDX-License-Identifier: Apache-2.0

package s3

import (
	"context"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/fault"
)

var _ blob.Presigner = (*Store)(nil)

// MaxPresign is the longest a presigned URL this driver signs is valid:
// seven days, the most Signature Version 4 allows a presigned request
// (AWS S3 API Reference, "Authenticating Requests: Using Query
// Parameters", X-Amz-Expires).
const MaxPresign = 7 * 24 * time.Hour

// PresignGet returns a presigned URL of a GET of the whole object at key
// (Signature Version 4 in the query, signed with the store's credentials
// for its endpoint, bucket and prefix), valid for ttl, at most MaxPresign.
// It signs locally and sends nothing. Only the host is signed, so any HTTP
// client that sends no header of its own beyond those fetches it; a client
// that adds a Range still gets those bytes, since S3 does not sign the
// range. The URL names the endpoint as the server reaches it.
func (s *Store) PresignGet(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if err := s.begin(ctx, "the signing of a URL"); err != nil {
		return "", err
	}
	if err := blob.CheckKey(key); err != nil {
		return "", err
	}
	if ttl <= 0 || ttl > MaxPresign {
		return "", fault.New(fault.Invalid, "a presigned URL is valid for more than nothing and at most seven days")
	}
	if !s.fits(key) {
		return "", fault.New(fault.NotFound, "the storage holds no object under that key")
	}
	req, err := awss3.NewPresignClient(s.client).PresignGetObject(ctx,
		&awss3.GetObjectInput{Bucket: aws.String(s.set.bucket), Key: s.object(key)},
		awss3.WithPresignExpires(ttl))
	if err != nil {
		return "", fault.Wrap(fault.Internal, err, "s3: a URL of the object cannot be signed")
	}
	return req.URL, nil
}
