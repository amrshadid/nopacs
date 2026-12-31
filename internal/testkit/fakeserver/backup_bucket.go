// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"context"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// UnwritableBackupBucket is the bucket name whose test the fake fails at the
// write, as credentials with no right to write would on a real server.
const UnwritableBackupBucket = "unwritable"

// backupBucketHeld is the fake's backup bucket and the secret it was given.
type backupBucketHeld struct {
	bucket *v1.BackupBucket
	secret string
}

// BackupBucketSecret is the secret access key the backup bucket was last
// given.
func (s *Server) BackupBucketSecret() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.backupBucket.secret
}

// GetBackupBucket answers the bucket held, without its secret.
func (h backupHandler) GetBackupBucket(context.Context, *v1.GetBackupBucketRequest) (*v1.GetBackupBucketResponse, error) {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	return &v1.GetBackupBucketResponse{Bucket: proto.CloneOf(h.s.backupBucket.bucket)}, nil
}

// SetBackupBucket keeps the bucket given, or only tests it. A secret left out
// is kept while the endpoint and the access key id stay, as the server keeps
// it.
func (h backupHandler) SetBackupBucket(_ context.Context, req *v1.SetBackupBucketRequest) (*v1.SetBackupBucketResponse, error) {
	s := h.s
	s.mu.Lock()
	defer s.mu.Unlock()
	b, held := proto.CloneOf(req.GetBucket()), s.backupBucket.bucket
	if b.GetEndpoint() == "" || b.GetRegion() == "" || b.GetBucket() == "" || b.GetAccessKeyId() == "" {
		return nil, fault.New(fault.Invalid, "bucket: endpoint, region, bucket and access_key_id are required")
	}
	secret := b.GetSecretAccessKey()
	if secret == "" {
		if held == nil || held.GetEndpoint() != b.GetEndpoint() || held.GetAccessKeyId() != b.GetAccessKeyId() {
			return nil, fault.New(fault.Precondition, "bucket.secret_access_key: no secret is held for this endpoint and access key id")
		}
		secret = s.backupBucket.secret
	}
	b.SecretAccessKey, b.SecretAccessKeySet, b.CreateTime, b.UpdateTime = "", true, nil, nil
	if req.GetValidateOnly() {
		st := &v1.Storage{}
		if b.GetBucket() == UnwritableBackupBucket {
			st.Type = &v1.Storage_Directory{Directory: &v1.DirectoryStorage{Path: unwritablePath}}
		}
		return &v1.SetBackupBucketResponse{Bucket: b, Test: testOf(st)}, nil
	}
	b.UpdateTime = timestamppb.New(s.now())
	b.CreateTime = b.GetUpdateTime()
	if held != nil {
		b.CreateTime = held.GetCreateTime()
	}
	s.backupBucket = backupBucketHeld{bucket: b, secret: secret}
	return &v1.SetBackupBucketResponse{Bucket: proto.CloneOf(b)}, nil
}

// DeleteBackupBucket forgets the bucket.
func (h backupHandler) DeleteBackupBucket(context.Context, *v1.DeleteBackupBucketRequest) (*v1.DeleteBackupBucketResponse, error) {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	if h.s.backupBucket.bucket == nil {
		return nil, fault.New(fault.NotFound, "no backup bucket is set")
	}
	h.s.backupBucket = backupBucketHeld{}
	return &v1.DeleteBackupBucketResponse{}, nil
}
