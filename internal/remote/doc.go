// SPDX-License-Identifier: Apache-2.0

// Package remote asks a tenant's node, another archive: a query of its
// studies, series or instances, and a retrieve of a whole study.
//
// A DIMSE node (PS3.4 Annex C) is asked by C-FIND in its information
// model, and a study is retrieved by C-MOVE to an AE title the node routes
// to the tenant's receiver, or by C-GET, whose sub-operations come back on
// the association that asked and are handed on as whole Part 10 files,
// streamed. A DICOMweb node (PS3.18) is asked by QIDO-RS and a study is
// retrieved by WADO-RS, each part handed on as it is read. Every DICOM
// byte is read and written by go-dicom; this package only says what to
// ask.
//
// The condition a query is asked with is the archive's condition language
// (package query), restricted to what a query identifier says (PS3.4
// C.2.2.2): Build maps it onto the keys of an identifier, or onto QIDO-RS
// parameters, and refuses what has no form there, naming the leaf by its
// attribute, never by its value.
//
// What a node answers is original data. Nothing here logs or keeps it; the
// caller streams it to whoever asked. Connections are the caller's
// (Config.Dial, Config.HTTP): the server makes them through the
// installation's sender.destinations, as every outbound DICOM connection.
package remote
