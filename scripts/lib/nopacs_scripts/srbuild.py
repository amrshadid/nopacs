# SPDX-License-Identifier: Apache-2.0
"""Structured reports written by pydicom alone, one for each place a typed
name or a false reference can hide in a report's content (PS3.3 C.17.3).

  sr-beside.dcm      a Text Value (0040,A160) beside the value an item
                     declares: in a NUM and a CODE item, and in the root;
                     and one in no content item, in the measured value's item
  sr-untyped.dcm     the same in an item with no Value Type, which is no valid
                     report (Type 1, PS3.3 Table C.17-5) and arrives all the same
  sr-table.dcm       a TABLE item (PS3.3 C.18.10) whose cells hold a text, a
                     UID, a number and the position of another item, one of
                     them a Text Value too
  sr-references.dcm  items by reference (Referenced Content Item Identifier
                     (0040,DB73)) to items that come after a comment PS3.15
                     Table E.3.4-1 removes, at two levels, and to a comment

Each text a cleaning must leave something of holds REPORT_NAME, the name of
the patient, and KEPT_WORDS. Plain functions; build returns the paths.
"""

from pydicom.dataset import Dataset, FileMetaDataset
from pydicom.sequence import Sequence
from pydicom.uid import ExplicitVRLittleEndian

REPORT_NAME = "Fennimore^Ulricka"
KEPT_WORDS = "stands at fourteen"
TYPED = "Ulricka Fennimore " + KEPT_WORDS
COMPREHENSIVE_SR = "1.2.840.10008.5.1.4.1.1.88.33"
EXTENSIBLE_SR = "1.2.840.10008.5.1.4.1.1.88.35"
FILES = ("sr-beside.dcm", "sr-untyped.dcm", "sr-table.dcm", "sr-references.dcm")


def code(value, scheme, meaning):
    """One item of a code sequence."""
    ds = Dataset()
    ds.CodeValue, ds.CodingSchemeDesignator, ds.CodeMeaning = value, scheme, meaning
    return ds


def item(value_type, concept, relation="CONTAINS", **elements):
    """A content item of a concept of the local scheme 99PROOF, or of the
    (value, scheme, meaning) given; no Value Type for a value_type of None."""
    ds = Dataset()
    ds.RelationshipType = relation
    if value_type:
        ds.ValueType = value_type
    if concept:
        ds.ConceptNameCodeSequence = Sequence([code(*(concept if isinstance(concept, tuple) else (concept, "99PROOF", "Local " + concept)))])
    if value_type == "CONTAINER":
        ds.ContinuityOfContent = "SEPARATE"
    for k, v in elements.items():
        setattr(ds, k, v)
    return ds


def text(concept, words, **elements):
    return item("TEXT", concept, TextValue=words, **elements)


def comment(**elements):
    """A comment, which PS3.15 Table E.3.4-1 removes."""
    return text(("121106", "DCM", "Comment"), TYPED, **elements)


def refers(*position):
    """A content item by reference to the item at a position of the content
    tree, 1 for the root and then the item's number at each level (PS3.3
    Table C.17-6)."""
    ds = Dataset()
    ds.RelationshipType = "INFERRED FROM"
    ds.ReferencedContentItemIdentifier = list(position)
    return ds


def report(name, uid, sop_class, items, **root):
    """A report of the items, its UIDs made from its name by uid."""
    ds = Dataset()
    ds.file_meta = FileMetaDataset()
    ds.file_meta.TransferSyntaxUID = ExplicitVRLittleEndian
    ds.file_meta.MediaStorageSOPClassUID = ds.SOPClassUID = sop_class
    ds.file_meta.MediaStorageSOPInstanceUID = ds.SOPInstanceUID = uid(name + "-instance")
    ds.StudyInstanceUID, ds.SeriesInstanceUID = uid(name + "-study"), uid(name + "-series")
    ds.PatientName, ds.PatientID, ds.PatientBirthDate, ds.PatientSex = REPORT_NAME, "FENN-7741", "", ""
    ds.StudyDate = ds.ContentDate = "20240102"
    ds.StudyTime = ds.ContentTime = "101500"
    ds.Modality, ds.Manufacturer, ds.AccessionNumber, ds.ReferringPhysicianName, ds.StudyID = "SR", "Proof", "", "", ""
    ds.SeriesNumber, ds.InstanceNumber = 1, 1
    ds.ReferencedPerformedProcedureStepSequence, ds.PerformedProcedureCodeSequence = Sequence([]), Sequence([])
    ds.CompletionFlag, ds.VerificationFlag = "COMPLETE", "UNVERIFIED"
    ds.ValueType, ds.ContinuityOfContent = "CONTAINER", "SEPARATE"
    ds.ConceptNameCodeSequence = Sequence([code("18748-4", "LN", "Diagnostic imaging report")])
    ds.ContentSequence = Sequence(items)
    for k, v in root.items():
        setattr(ds, k, v)
    return ds


def beside(uid):
    """The report of sr-beside.dcm."""
    measured = Dataset()
    measured.MeasurementUnitsCodeSequence = Sequence([code("mm", "UCUM", "millimeter")])
    measured.NumericValue = "14.2"
    measured.TextValue = TYPED
    return report("sr-beside", uid, COMPREHENSIVE_SR, [
        item("NUM", "P1", MeasuredValueSequence=Sequence([measured]), TextValue=TYPED),
        item("CODE", "P2", ConceptCodeSequence=Sequence([code("P2A", "99PROOF", "An answer")]), TextValue=TYPED),
        text("P3", TYPED)], TextValue=TYPED)


def untyped(uid):
    """The report of sr-untyped.dcm."""
    return report("sr-untyped", uid, COMPREHENSIVE_SR, [item(None, "P1", TextValue=TYPED)])


def table(uid):
    """The report of sr-table.dcm: one row of four cells after a comment,
    the last the value of the item P2."""
    cells = []
    for column, (keyword, value) in enumerate((("SelectorUCValue", TYPED), ("SelectorUIValue", "1.2.3.4.55"), ("SelectorDSValue", "14.2"),
                                               ("ReferencedContentItemIdentifier", [1, 3])), 1):
        cell = Dataset()
        cell.TableRowNumber, cell.TableColumnNumber = 1, column
        setattr(cell, keyword, value)
        cells.append(cell)
    cells[2].TextValue = TYPED
    values = Dataset()
    values.NumberOfTableRows, values.NumberOfTableColumns, values.CellValuesSequence = 1, len(cells), Sequence(cells)
    return report("sr-table", uid, EXTENSIBLE_SR, [
        comment(), item("TABLE", "P1", TabulatedValuesSequence=Sequence([values])), text("P2", "a note")])


def references(uid):
    """The report of sr-references.dcm."""
    within = item("CONTAINER", "P3", ContentSequence=Sequence([comment(), text("P31", "a note"), text("P32", "a note")]))
    return report("sr-references", uid, COMPREHENSIVE_SR, [
        comment(), text("P2", "a note"), within,
        text("P4", "inferred from P32", ContentSequence=Sequence([refers(1, 3, 3)])),
        text("P5", "inferred from P2 and a comment", ContentSequence=Sequence([refers(1, 2), refers(1, 1)])),
        text("P6", "inferred from a comment in P3", ContentSequence=Sequence([refers(1, 3, 1)]))])


def build(path_of, uid):
    """Writes each report to path_of(name) and returns the paths. uid gives a
    UID for a name."""
    out = []
    for name, ds in zip(FILES, (beside(uid), untyped(uid), table(uid), references(uid))):
        path = path_of(name)
        ds.save_as(path, enforce_file_format=True)
        out.append(path)
    return out
