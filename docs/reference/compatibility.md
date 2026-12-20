# nopacs with other products

<!-- description: What happened when the same public DICOM files were sent into nopacs and out of it with dcmtk, pynetdicom, Orthanc, dcm4chee-arc and dicomweb-client. -->

[Documentation index](../README.md) · [DICOM Conformance Statement](../../CONFORMANCE.md) · [Receiving](../use/receiving.md) · [Sending](../use/sending.md) · [Query and retrieve](../use/query-retrieve.md)

For people who will connect nopacs to an archive, a workstation or a script
they already have: what each pair did with the same files, and what to set
when something differs.

The files are public and cover CT, MR, CR, DX, mammography, ultrasound, XA,
nuclear medicine, PET, waveforms, segmentations, structured reports, key
objects, presentation states, PDF, radiotherapy and whole slides, and the
transfer syntaxes JPEG, JPEG-LS, JPEG 2000, High-Throughput JPEG 2000, RLE,
deflated and big endian. Each file is moved, then read by pydicom and compared
with the one that was sent, element by element.

- **Equal**: every element has the same value and value representation.
- **Converted**: the other side does not take the file's transfer syntax, so
  it received the same image in another one.
- **Changed**: the file arrived under its own transfer syntax with an element
  that differs.
- **Not moved**: not sent, or refused.

nopacs is set to archive what it receives as it came, without de-identifying
it. The other products run as they are delivered. Nothing here measures speed,
and this is a test of these versions with these files: try your own devices
before you rely on them.

<!-- results: written by make check-compatibility -->

Run on 2026-12-20 with dcmtk 3.7.0, pynetdicom 3.0.4, dicomweb-client 0.61.2, pydicom 3.0.2, Orthanc 1.13.0, DICOMweb plugin 1.24, dcm4chee-arc 5.36.0.

41 files, each a study of its own.

## Into nopacs

| Sent by | Equal | Converted | Changed | Not moved | Why |
| --- | --- | --- | --- | --- | --- |
| dcmtk `storescu`, C-STORE | 36 | - | 3 | 2 | 1, 2 |
| pynetdicom, C-STORE | 41 | - | - | - | - |
| dicomweb-client, STOW-RS | 41 | - | - | - | - |
| Orthanc, C-STORE | 38 | - | 3 | - | 1 |
| Orthanc, STOW-RS | 41 | - | - | - | - |
| dcm4chee-arc, C-STORE | 0 | - | 37 | 4 | 3, 4, 5 |

## Out of nopacs: senders

| Sent to | Equal | Converted | Changed | Not moved | Why |
| --- | --- | --- | --- | --- | --- |
| dcmtk `storescp`, C-STORE | 41 | - | - | - | - |
| pynetdicom, C-STORE | 41 | - | - | - | - |
| Orthanc, C-STORE | 38 | - | 3 | - | 1 |
| Orthanc, STOW-RS | 41 | - | - | - | - |
| dcm4chee-arc, C-STORE | 37 | 4 | - | - | 6 |
| dcm4chee-arc, STOW-RS | 41 | - | - | - | - |

## Out of nopacs: retrieves

| Retrieved by | Equal | Converted | Changed | Not moved | Why |
| --- | --- | --- | --- | --- | --- |
| dcmtk `movescu`, C-MOVE | 26 | 15 | - | - | 7, 8, 9, 10 |
| dcmtk `getscu`, C-GET | 16 | 25 | - | - | 7, 8, 9, 10 |
| pynetdicom, C-MOVE | 41 | - | - | - | - |
| pynetdicom, C-GET | 41 | - | - | - | - |
| Orthanc, C-MOVE | 38 | - | 3 | - | 1 |
| Orthanc, C-GET | 0 | - | - | 41 | 11 |
| Orthanc, WADO-RS | 41 | - | - | - | - |
| dicomweb-client, WADO-RS | 41 | - | - | - | - |

The numbers under "Why":

- **1.** dcmtk, and Orthanc, which sends and receives with dcmtk, write compressed Pixel Data as OB, which PS3.5 A.4 asks for; these files hold it as OW. The bytes of the pixels are the same, and nopacs keeps and sends what it is given.
- **2.** `storescu` has no option to propose High-Throughput JPEG 2000, so the two files are not sent.
- **3.** dcm4chee-arc as delivered does not accept big endian or deflated files, nor an RT dose in RLE, so it has none of these four to send.
- **4.** dcm4chee-arc adds the Issuer of Patient ID it made for a patient that came without one to what it sends; nopacs archives it as it came.
- **5.** dcm4chee-arc writes the name of one file without the line feed at its end.
- **6.** nopacs converts what the peer does not accept to a transfer syntax it does accept, without loss: the four files dcm4chee-arc does not take as they are.
- **7.** `movescu` and `getscu` propose uncompressed transfer syntaxes only unless told otherwise, so nopacs decodes the file for them.
- **8.** A converted copy is written in UTF-8 (`ISO_IR 192`); its text reads the same.
- **9.** A lossy image is decoded by nopacs on one side and by pydicom's decoders on the other, whose rounding differs by 1, or by up to 3 where the color is converted too.
- **10.** A decoded copy of a lossy image says that it was compressed with loss (PS3.3 C.7.6.1.1.5), which the file did not.
- **11.** Orthanc sends the Accession Number in the identifier of a C-GET. An identifier of a retrieve holds unique keys only (PS3.4 C.4.3.1.3), and nopacs refuses the others with `A900`. Orthanc's C-MOVE sends none and works: set the modality's `RetrieveMethod` to `C-MOVE`.

## Queries

| Asked by | Questions | Answered as the files say |
| --- | --- | --- |
| dcmtk `findscu`, C-FIND | 9 | 9 |
| pynetdicom, C-FIND | 9 | 9 |
| Orthanc, C-FIND | 9 | 9 |
| Orthanc, QIDO-RS | 9 | 9 |
| dicomweb-client, QIDO-RS | 9 | 9 |

## Storage commitment

| Asked | nopacs | dcm4chee-arc |
| --- | --- | --- |
| pynetdicom asks about two instances it holds | 2 committed, 0 failed | 2 committed, 0 failed |
| pynetdicom asks about an instance it does not hold | 1 committed, 1 failed (0112H) | 1 committed, 1 failed (0112H) |
| pynetdicom asks about an instance named with another SOP class | 1 committed, 1 failed (0119H) | 1 committed, 1 failed (0119H) |

| nopacs is asked by | Its report |
| --- | --- |
| Orthanc | success, 1 committed, 0 failed |
| dcm4chee-arc | completed, 1 requested, 0 failed |

## Rejection notes

| Asked | nopacs | dcm4chee-arc |
| --- | --- | --- |
| 113001, Rejected for Quality Reasons | 0000H, hidden | 0000H, hidden |
| 113001, the instance sent again | 0000H, hidden, held in quarantine (was_rejected) | 0000H, hidden |
| 113037, Rejected for Patient Safety Reasons | 0000H, hidden | 0000H, hidden |
| 113037, the instance sent again | 0000H, hidden, held in quarantine (was_rejected) | A771H, hidden |
| 113038, Incorrect Modality Worklist Entry | 0000H, hidden | 0000H, hidden |
| 113038, the instance sent again | 0000H, hidden, held in quarantine (was_rejected) | A771H, hidden |
| 113039, Data Retention Policy Expired | 0000H, hidden | 0000H, hidden |
| 113039, the instance sent again | 0000H, hidden, held in quarantine (was_rejected) | 0000H, shown |
| 131360, Rejection Withdrawn | 0000H, shown | 0000H, hidden |

<!-- end of the results -->

## What the last two tables mean

- **Storage commitment.** `0112H` is "no such object instance", `0119H` is
  "class / instance conflict" (PS3.4 J.3.3). nopacs waits for an instance it
  has not got until `commitment.timeout` has passed (1 hour unless you change
  it); dcm4chee-arc answers at once. [More](../use/commitment.md).
- **A rejected instance sent again.** dcm4chee-arc refuses it with `A771H` for
  two of the titles, and shows it again for `113039`. nopacs answers `0000H`
  and then holds it in quarantine without keeping its bytes, because it decides
  after it has answered. A sender therefore learns nothing from the answer:
  look at `nopacs quarantine list`.
- **Rejection Withdrawn** (`131360`) is newer than the configuration
  dcm4chee-arc is delivered with, which stores the note and does nothing. It
  has a title of its own for this.
- A note works in nopacs only from the callers you list for it
  ([rejection notes](../use/correcting.md#rejection-notes-from-a-sender)).

## Not tested

DICOM over TLS, worklist and procedure steps, commercial archives,
workstations and modalities, and Orthanc or dcm4chee-arc with other plugins or
settings. Orthanc as delivered has no rejection notes, so only dcm4chee-arc is
compared there.

## Run it yourself

```sh
make fetch-corpus PYTHON=...
make check-compatibility PYTHON=... DCMTK=/path/to/dcmtk/bin
```

It needs Docker, dcmtk and the packages of
`scripts/requirements/prove-kinds.txt`, and fails when a product does something
this page does not say.
