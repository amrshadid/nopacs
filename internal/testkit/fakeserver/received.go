// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
)

// recordingStream keeps a copy of each request message a call receives, so
// a test can show what a command sent (LastRequest) when the fake answers
// the same whatever a field says.
type recordingStream struct {
	connect.ServerStream
	s         *Server
	procedure string
}

// Receive reads the next request message and keeps a copy of it.
func (r recordingStream) Receive(msg any) error {
	if err := r.ServerStream.Receive(msg); err != nil {
		return err
	}
	if m, ok := msg.(proto.Message); ok {
		r.s.mu.Lock()
		if r.s.received == nil {
			r.s.received = map[string]proto.Message{}
		}
		r.s.received[r.procedure] = proto.Clone(m)
		r.s.mu.Unlock()
	}
	return nil
}

// LastRequest returns a copy of the last request message the procedure
// received, such as nopacsv1connect.StorageServiceCreateStorageProcedure,
// or nil when it received none.
func (s *Server) LastRequest(procedure string) proto.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.received[procedure]
	if !ok {
		return nil
	}
	return proto.Clone(m)
}
