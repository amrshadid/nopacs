// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"context"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// The fake keeps no key requests: the five methods of asking for a key and
// deciding a request answer as a method nothing serves, until a client test
// needs them to do more.

// RequestKey answers as a method nothing serves.
func (accessHandler) RequestKey(context.Context, *v1.RequestKeyRequest) (*v1.RequestKeyResponse, error) {
	return nil, errNotServed
}

// KeyRequestStatus answers as a method nothing serves.
func (accessHandler) KeyRequestStatus(context.Context, *v1.KeyRequestStatusRequest) (*v1.KeyRequestStatusResponse, error) {
	return nil, errNotServed
}

// ListKeyRequests answers as a method nothing serves.
func (accessHandler) ListKeyRequests(context.Context, *v1.ListKeyRequestsRequest) (*v1.ListKeyRequestsResponse, error) {
	return nil, errNotServed
}

// ApproveKeyRequest answers as a method nothing serves.
func (accessHandler) ApproveKeyRequest(context.Context, *v1.ApproveKeyRequestRequest) (*v1.ApproveKeyRequestResponse, error) {
	return nil, errNotServed
}

// RefuseKeyRequest answers as a method nothing serves.
func (accessHandler) RefuseKeyRequest(context.Context, *v1.RefuseKeyRequestRequest) (*v1.RefuseKeyRequestResponse, error) {
	return nil, errNotServed
}
