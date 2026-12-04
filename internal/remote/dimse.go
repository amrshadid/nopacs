// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"math/big"
	"slices"
	"strings"

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/version"
)

// maxContexts is the most presentation contexts one association proposes:
// their IDs are the odd numbers 1 to 255 (PS3.8 9.3.2.2).
const maxContexts = 128

// maxAnswerDataSet bounds the data set of one message a node sends on an
// association that carries no instance (a C-FIND's match, a C-MOVE's or
// C-ECHO's response), which the library holds whole while it arrives: a
// match of the keys asked is a few KiB, so a node that sends more is
// aborted rather than held.
const maxAnswerDataSet = 1 << 20

// The information models' SOP classes (PS3.4 C.3, C.4): a query is asked
// in the node's model; a retrieve of a study always in Study Root, whose
// STUDY level needs no Patient ID the job does not keep.
func findClass(m tenant.NodeModel) string {
	if m == tenant.NodePatientRoot {
		return network.PatientRootQueryRetrieveFind
	}
	return network.StudyRootQueryRetrieveFind
}

// storedSyntaxes are the compressed transfer syntaxes a C-GET offers for
// each class whose instances the study is known to hold, each in a context
// of its own beside one of the uncompressed syntaxes (network.GetContexts),
// so the node sends each instance in the syntax it stores it in when that
// is one of them, and nothing is transcoded on the way (PS3.4 C.4.3: the
// sub-operations go on the requestor's contexts).
var storedSyntaxes = []string{
	network.JPEGBaselineUID, network.JPEGExtendedUID, network.JPEGLosslessProcess14UID, network.JPEGLosslessSV1UID,
	network.JPEGLSLosslessUID, network.JPEGLSNearLosslessUID, network.JPEG2000LosslessUID, network.JPEG2000UID,
	network.RLELosslessUID, network.DeflatedExplicitVRLittleEndianUID}

// contexts numbers presentation contexts with odd IDs from 1 (PS3.8
// 9.3.2.2), at most maxContexts.
func contexts(items ...network.PresentationContextItem) []network.PresentationContextItem {
	if len(items) > maxContexts {
		items = items[:maxContexts]
	}
	for i := range items {
		items[i].ID = byte(2*i + 1)
	}
	return items
}

// open associates with the node, proposing ctxs, with the SCU's
// configuration changed by set when it is not nil.
func (c *Client) open(ctx context.Context, ctxs []network.PresentationContextItem, set func(*network.SCUConfig)) (*network.SCU, error) {
	n := c.cfg.Node
	cfg := network.SCUConfig{
		CallingAE: n.DIMSE.CallingAETitle, CalledAE: n.DIMSE.CalledAETitle, DialFunc: c.cfg.Dial, Logger: c.log,
		Network: network.NetworkConfig{ARTIMTimeout: n.ConnectTimeout, DIMSETimeout: n.ResponseTimeout, NetworkTimeout: n.ConnectTimeout,
			MaxPDUSize: version.MaxPDULength, MaxDataSetSize: maxAnswerDataSet,
			// The archive's own implementation identity (PS3.7 D.3.3.2), so
			// the node is told which program is speaking rather than the
			// DICOM library's name.
			ImplementationClassUID: version.ImplementationClassUID, ImplementationVersionName: version.ImplementationVersionName()},
	}
	if set != nil {
		set(&cfg)
	}
	scu := network.NewSCU(cfg)
	if err := scu.Associate(ctx, ctxs); err != nil {
		var ae *network.AssociationError
		if errors.As(err, &ae) && ae.Code == "ASSOCIATION_REJECTED" {
			return nil, &NodeError{Phrase: PhraseRejected, err: err}
		}
		return nil, c.unreachable(err)
	}
	return scu, nil
}

// close releases the association, aborting it when the release is not
// answered.
func closeSCU(scu *network.SCU) {
	if err := scu.Release(context.Background()); err != nil {
		_ = scu.Abort(context.Background())
	}
}

// dimseError returns the NodeError of an operation that failed on an
// association: a final status, a context the node did not accept, or the
// association lost.
func dimseError(err error, status uint16) *NodeError {
	var de *network.DIMSEError
	var ae *network.AssociationError
	switch {
	case status != 0:
		return &NodeError{Phrase: "the node answered a status that is not success", Status: int(status), err: err}
	case errors.As(err, &de) && de.Status != 0:
		return &NodeError{Phrase: "the node answered a status that is not success", Status: int(de.Status), err: err}
	case errors.As(err, &ae) && ae.Code == "NO_CONTEXT":
		return &NodeError{Phrase: PhraseNoContext, err: err}
	}
	return &NodeError{Phrase: PhraseAborted, Unreachable: true, err: err}
}

// echoDIMSE sends a C-ECHO on an association of its own (PS3.4 A.4).
func (c *Client) echoDIMSE(ctx context.Context) error {
	scu, err := c.open(ctx, contexts(network.DefaultVerificationContexts()...), nil)
	if err != nil {
		return err
	}
	defer closeSCU(scu)
	if err := scu.Echo(ctx); err != nil {
		var de *network.DIMSEError
		if errors.As(err, &de) {
			return &NodeError{Phrase: PhraseEchoFailed, Status: int(de.Status), err: err}
		}
		return dimseError(err, 0)
	}
	return nil
}

// cfind asks the node r by C-FIND in its model (PS3.4 C.4.1), handing each
// match to onMatch up to limit, and canceling past it (C-CANCEL, C.4.1.3.1).
func (c *Client) cfind(ctx context.Context, r Request, limit int, onMatch func(Match) error) (FindResult, error) {
	class := findClass(c.cfg.Node.DIMSE.Model)
	scu, err := c.open(ctx, contexts(network.PresentationContextItem{AbstractSyntax: class, TransferSyntaxes: network.DefaultTransferSyntaxes()}), nil)
	if err != nil {
		return FindResult{}, err
	}
	defer closeSCU(scu)
	var out FindResult
	res, err := scu.FindEach(ctx, class, r.Dataset(), network.FindOptions{}, func(m network.FindMatch) error {
		if out.Total >= int64(limit) {
			out.Truncated = true
			return errLimit
		}
		match := matchOf(m.DataSet, r)
		match.KeysNotSupported = m.Status == network.StatusPendingWarning
		out.KeysNotSupported = out.KeysNotSupported || match.KeysNotSupported
		out.Total++
		return onMatch(match)
	})
	switch {
	case errors.Is(err, errLimit):
		// Canceled at the limit; the node's final response was read.
		return out, nil
	case res == nil && err != nil:
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		return out, dimseError(err, 0)
	case err != nil:
		// The error onMatch returned, or the context's: the query was
		// canceled and its final response read.
		return out, err
	case res.Status != network.StatusSuccess:
		return out, dimseError(nil, res.Status)
	}
	return out, nil
}

// FindOneStudy asks a DIMSE node a C-FIND in its information model (PS3.4
// C.4.1) that matches nothing: the test of a node before it is saved, which
// shows the node answers queries from this AE title without asking for, or
// being answered, any value of a patient. On Study Root it asks at the
// STUDY level for a Study Instance UID made for the test alone (single
// value matching, C.2.2.2.1); on Patient Root, whose hierarchy a STUDY
// query without a Patient ID breaks (an SCP that checks it answers C000),
// at the PATIENT level for a Patient ID made for the test alone, which no
// patient holds. A match, should a node answer one, is dropped unread. It
// returns nil when the node answered success, and a NodeError that says why
// otherwise.
func (c *Client) FindOneStudy(ctx context.Context) error {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails (Go 1.24).
	// A UUID-derived UID (PS3.5 B.2): "2.25." and the 128 bits in decimal.
	r := Request{Level: LevelStudy, Keys: []Key{{Tag: tagStudyInstanceUID, VR: "UI", Value: "2.25." + new(big.Int).SetBytes(b[:]).String()}}}
	if c.cfg.Node.DIMSE.Model == tenant.NodePatientRoot {
		r = Request{Level: LevelPatient, Keys: []Key{{Tag: tagPatientID, VR: "LO", Value: "nopacs-try-" + hex.EncodeToString(b[:8])}}}
	}
	_, err := c.cfind(ctx, r, 1, func(Match) error { return nil })
	return err
}

// StudyClasses asks a DIMSE node, at STUDY level, the SOP classes a study's
// instances are of (SOP Classes in Study, PS3.4 C.6.2.1.2), which a C-GET
// proposes contexts for; nil when the node does not answer them.
func (c *Client) StudyClasses(ctx context.Context, studyUID string) ([]string, error) {
	r := Request{Level: LevelStudy, Keys: []Key{{Tag: tagSOPClassesInStudy, VR: "UI"}, {Tag: tagStudyInstanceUID, VR: "UI", Value: studyUID}}}
	var out []string
	_, err := c.Find(ctx, r, 1, func(m Match) error {
		for _, u := range strings.Split(m.Value(tagSOPClassesInStudy), `\`) {
			if u = strings.TrimSpace(u); u != "" && !slices.Contains(out, u) {
				out = append(out, u)
			}
		}
		return nil
	})
	return out, err
}

// outcomeOf returns a retrieve's final response as an Outcome.
func outcomeOf(res *network.RetrieveResult) Outcome {
	return Outcome{Completed: int64(res.Completed), Failed: int64(res.Failed), Warning: int64(res.Warning),
		FailedUIDs: int64(len(res.FailedSOPInstanceUIDs)), Status: int32(res.Status)}
}

// retrieveError returns the error of a retrieve whose final response was
// read: nil for success and for warning B000, whose failures the Outcome
// counts (PS3.4 C.4.2.1.5), a NodeError with its status otherwise.
func retrieveError(res *network.RetrieveResult) error {
	if res.Err() == nil {
		return nil
	}
	return &NodeError{Phrase: "the node answered the retrieve with a status that is not success", Status: int(res.Status)}
}

// Move asks the node to send a study to the AE title destination by
// C-MOVE (PS3.4 C.4.2), Study Root, and answers the node's final counts.
// It returns when the node answers its final response: every file it sent
// has been answered by the destination by then.
func (c *Client) Move(ctx context.Context, studyUID, destination string) (Outcome, error) {
	scu, err := c.open(ctx, contexts(network.PresentationContextItem{AbstractSyntax: network.StudyRootQueryRetrieveMove,
		TransferSyntaxes: network.DefaultTransferSyntaxes()}), nil)
	if err != nil {
		return Outcome{}, err
	}
	defer closeSCU(scu)
	res, err := scu.MoveWithSOPClass(ctx, network.StudyRootQueryRetrieveMove, RetrieveIdentifier(studyUID), destination, network.RetrieveOptions{})
	if res == nil {
		if ctx.Err() != nil {
			return Outcome{}, ctx.Err()
		}
		return Outcome{}, dimseError(err, 0)
	}
	if err != nil && ctx.Err() != nil {
		return outcomeOf(res), ctx.Err()
	}
	return outcomeOf(res), retrieveError(res)
}

// Get asks the node for a study by C-GET (PS3.4 C.4.3), Study Root, and
// hands each instance it sends back to land as a whole Part 10 file: the
// library's file meta information before the data set's bytes as sent
// (network.WriteCStoreFile), streamed, so an instance is never held whole.
// classes are the SOP classes to propose storage contexts for (getContexts),
// with the SCP role (PS3.7 D.3.3.4). An instance land does not keep is
// answered out of resources (A700), which the node counts failed. maxFile
// bounds one instance's data set (the receiver's largest file): a node that
// sends more is aborted.
func (c *Client) Get(ctx context.Context, studyUID string, classes []string, maxFile int64, land Land) (Outcome, error) {
	items, roles := getContexts(classes)
	scu, err := c.open(ctx, contexts(items...), func(cfg *network.SCUConfig) {
		cfg.Network.MaxDataSetSize = max(maxFile, maxAnswerDataSet)
		cfg.ExtendedNegotiation = &network.ExtendedNegotiation{RoleSelections: roles}
		cfg.OnCStoreStream = func(ctx context.Context, class, instance, syntax string, data io.Reader) uint16 {
			if landStream(ctx, class, instance, syntax, data, land) {
				return network.StatusSuccess
			}
			return network.StatusOutOfResources
		}
	})
	if err != nil {
		return Outcome{}, err
	}
	defer closeSCU(scu)
	res, err := scu.GetWithSOPClass(ctx, network.StudyRootQueryRetrieveGet, RetrieveIdentifier(studyUID), network.RetrieveOptions{})
	if res == nil {
		if ctx.Err() != nil {
			return Outcome{}, ctx.Err()
		}
		return Outcome{}, dimseError(err, 0)
	}
	if err != nil && ctx.Err() != nil {
		return outcomeOf(res), ctx.Err()
	}
	return outcomeOf(res), retrieveError(res)
}

// getContexts returns the presentation contexts and role selections a
// C-GET of a study proposes: for the study's classes, when the node said
// them (SOP Classes in Study), each uncompressed and in each of
// storedSyntaxes alone; for a node that did not, the library's common
// image classes in the compressed syntaxes archives hold and its document
// classes uncompressed (network.DefaultGetContexts, 119 contexts), so an
// instance stored compressed comes in its own syntax rather than failing
// or being decoded by the node. Each storage class is proposed the SCP role.
func getContexts(classes []string) ([]network.PresentationContextItem, []network.SCPSCURoleSelection) {
	var items []network.PresentationContextItem
	if len(classes) == 0 {
		items = network.DefaultGetContexts(network.StudyRootQueryRetrieveGet)
	} else {
		items = network.GetContexts(network.StudyRootQueryRetrieveGet, classes, storedSyntaxes)
	}
	return items, network.DefaultGetRoleSelections(items)
}

// landStream writes one C-GET sub-operation's data set as a Part 10 file
// into a pipe land reads, and reports whether land kept it and the file was
// written whole.
func landStream(ctx context.Context, class, instance, syntax string, data io.Reader, land Land) bool {
	pr, pw := io.Pipe()
	wrote := make(chan error, 1)
	go func() {
		_, err := network.WriteCStoreFile(ctx, pw, &network.CStoreRequest{AffectedSOPClass: class, AffectedSOPInstance: instance}, syntax, data)
		_ = pw.CloseWithError(err) // A nil error is the end of the file.
		wrote <- err
	}()
	kept := land(ctx, Arrival{SOPClassUID: class, SOPInstanceUID: instance, TransferSyntaxUID: syntax, Body: pr})
	_ = pr.CloseWithError(io.ErrClosedPipe)
	werr := <-wrote
	return kept && werr == nil
}
