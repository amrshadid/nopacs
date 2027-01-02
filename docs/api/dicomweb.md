# DICOMweb

<!-- description: Search, retrieve and store DICOM through each tenant's DICOMweb (QIDO-RS, WADO-RS, STOW-RS) service, with the same keys, roles and audit as the API. -->

[Documentation index](../README.md) · [The API: an overview](overview.md) · [Reading the archive](../use/reading.md) · [A reception, end to end](../use/receiving.md)

Each tenant serves a DICOMweb (PS3.18) service under
`https://host:port/tenants/<tenant>/dicom-web`, for viewers and tools that speak it,
and the URI service (WADO-URI) at `https://host:port/tenants/<tenant>/wado`.
It uses the same keys, roles and audit as the rest of the API: a key needs the **reader** role on the
tenant to search and retrieve, and a **STOW-RS** receiver that lists the key (and the
key must hold writer or more, or the uploader role, a key that can only upload:
[security](../concepts/security.md#a-key-that-can-only-upload)) to store.

| What | Request | Standard |
|---|---|---|
| Search studies, series and instances | `GET .../studies`, `.../series`, `.../instances` and the nested forms | QIDO-RS, PS3.18 10.6 |
| Retrieve instances, a study or a series | `GET .../studies/<uid>[/series/<uid>[/instances/<uid>]]` | WADO-RS, PS3.18 10.4 |
| Retrieve metadata | `.../metadata` | WADO-RS |
| Retrieve frames and bulk data | `.../frames/<list>`, bulk data URIs | WADO-RS |
| Rendered pictures | `.../rendered` of a study, a series, an instance, and `.../frames/<list>/rendered` | WADO-RS, PS3.18 10.4.1.1.3 |
| Thumbnails | `.../thumbnail` of a study, a series, an instance, and `.../frames/<n>/thumbnail` | WADO-RS, PS3.18 10.4.1.1.6 |
| Store | `POST .../studies`, or `.../studies/<uid>` for the files of one study, into a STOW-RS receiver ([labels](#labels-given-with-the-files)) | STOW-RS, PS3.18 10.5 |
| One instance, or a picture of it, named by query parameters | `GET /tenants/<tenant>/wado?requestType=WADO&...` ([below](#wado-uri)) | WADO-URI, PS3.18 9 |

Search answers come from the catalog, and the metadata from files kept beside each
series; retrieved instances are sent as they are stored and compared with their SHA-256
as they go out.

## Signing in from another library

The key goes in the `Authorization` header as a bearer token (RFC 6750 2.1),
on every request, whatever library makes it. A key in the query string
(`?access_token=...`) is **not read**: the request then carries no key and is
refused with `401`, since a URL is kept in logs and histories. A browser page
cannot keep a key safe; see [using a viewer](#using-a-viewer).

With [dicomweb-client](https://github.com/ImagingDataCommons/dicomweb-client)
for Python (`pip install dicomweb-client`), the header goes in `headers`:

```python
import os
from dicomweb_client.api import DICOMwebClient

client = DICOMwebClient(
    url="https://archive.example.org:8443/tenants/lab1/dicom-web",
    headers={"Authorization": "Bearer " + os.environ["NOPACS_KEY"]},
)
for study in client.search_for_studies(search_filters={"ModalitiesInStudy": "CT"}):
    print(study["0020000D"]["Value"][0])
```

With `fetch`, in Node or a browser behind your own server:

```js
const root = "https://archive.example.org:8443/tenants/lab1/dicom-web";
const headers = { Authorization: `Bearer ${process.env.NOPACS_KEY}`, Accept: "application/dicom+json" };
const res = await fetch(`${root}/studies?ModalitiesInStudy=CT`, { headers });
if (!res.ok) throw new Error(`${res.status} ${await res.text()}`);
for (const study of await res.json()) console.log(study["0020000D"].Value[0]);
```

The same header works for retrieving (`GET .../studies/<uid>`) and, with a
writer's or an uploader's key a STOW-RS receiver lists, for storing. An
uploader's store answer has no Retrieve URL (0008,1190): it names each file
stored by its SOP Instance UID, and still marks one already there. A search that matches nothing
answers `200` with `[]`, never `204` (PS3.18, CP-2473).

## Labels given with the files

A store into one study can say the patient and study label its files are archived
under, in two request headers of nopacs' own (STOW-RS has no place for a label,
PS3.18 10.5.1):

```sh
curl -X POST "https://archive.example.org:8443/tenants/lab1/dicom-web/studies/$STUDY_UID" \
    -H "Authorization: Bearer $NOPACS_KEY" \
    -H 'Content-Type: multipart/related; type="application/dicom"; boundary=part' \
    -H 'Nopacs-Patient-Label: S-001' \
    -H 'Nopacs-Study-Label: S-001-MR1' \
    --data-binary @request.bin
```

- Each value is the label's UTF-8, percent-encoded (RFC 3986 2.1). A label holds
  only letters, digits, `.`, `_` and `-`, so a valid one can be sent as it is.
- The patient's label may be alone; the receiver's naming rule then makes the
  study's. A study's label needs the patient's.
- The receiver's `accept_given_labels` must be on. The labels are kept as a
  [prepared study](../use/prepared-studies.md) before the first file is, and are
  used when the files are archived: a `200` says the files are kept, and a file
  whose label repeats a value of the patient still goes to quarantine after it.
- Send the same headers on every request of a study. The same request sent again
  gives the same result.

| Answer | Why; no file of the request is kept |
|---|---|
| `400` | a header is empty, given twice, badly encoded or not a valid label; a study's label is without the patient's; or the request does not name one study in its path. The message names the header and never repeats its value |
| `403` | the key is masked: labels go with the original Study Instance UID, which such a key may not ask about |
| `409` | the receiver does not accept given labels; the study is prepared or archived under other labels; the study label is another study's; files sent with the Study Instance UID the server made for the study prepared under these labels are arriving, held in quarantine or in a reception that failed; or the tenant, the patient or a key that can only upload (1000) has as many studies waiting as it may. A key that can only upload is told only that the labels cannot be used |
| `413` | the request's `Content-Length` is larger than the receiver's largest request; nothing of it was read |

**Check that the labels were taken.** An answer to a request whose labels were
taken has the header `Nopacs-Labels: accepted`, and never a label. When files were
stored (`200` or `202`) and the header is missing, the server is older than these
headers or a proxy dropped them, and the files may be archived under the naming
rule's labels: stop, and look at the study before sending more. `nopacs upload` and
the clients do this themselves, and stop after the first such answer. To know before
sending, read the receiver: `accept_given_labels` is in the answer of
`ReceiverService.GetReceiver`, to a key that can only upload too.

The labels are kept only for a request that brings a file of the study: one whose
files are all of another study, or that holds none, prepares nothing. A file found
too large only after its first 64 KiB is refused and leaves the study prepared under
its labels, so the same request with a smaller file is accepted.

A web page of an allowed origin may send both headers and read the answer's.

## When a store is turned away

A store the archive cannot take now is answered `503` with `Retry-After: 60` and a
plain-text sentence, before any part is read. The response header
`Nopacs-Refusal-Reason` carries a short fixed word for why, and the sentence says it
in plain words (none holds a name or an identifier):

| `Nopacs-Refusal-Reason` | Meaning | Clears by itself |
|---|---|---|
| `storage_nearly_full` | The receiver's storage is below its free-space reserve: free space or raise the reserve | no |
| `incoming_nearly_full` | The incoming area's disk is below its free-space reserve: free space or raise the reserve | no |
| `rebuilding` | The tenant's catalog is being rebuilt, or the tenant is not ready | yes |
| `switching` | The receiver's storage is being switched to its replica | yes |
| `over_limit` | The tenant is over its incoming limit | yes |
| `stopping` | The receiver is stopping | yes |

A sender that waits out every `503` keeps working as before; the
[store helpers](clients.md#storing-files) of the Python and TypeScript clients
stop at once on the first two, since waiting cannot help.

A receiver that [joins results to their study](../use/receiving.md#results-that-join-their-study)
also answers `503` with `Retry-After: 60` after reading the request, when every
refused part was refused because the tenant's database could not be read: each
part carries Failure Reason A700 in the response body, and no
`Nopacs-Refusal-Reason` is sent. The client sends the request again.

## What a search matches

A key's value is read one way at every level, the way a
[C-FIND](../use/query-retrieve.md) reads it (PS3.4 C.2.2.2): a UID or a list of UIDs
separated by `,` or `\`, a date, time or date-time range (`a-b`, `-b`, `a-`, both ends
included; a bound with fewer digits is the start of what it names), a pattern with `*`
and `?`, a person's name without regard to case or accents and by any of its component
groups, a number by its value. A value the attribute cannot take (a date that is not
`YYYYMMDD`, a pattern in a number or a UID, several values separated by `\`) is refused
with `400` at every level.

With `fuzzymatching=true` (PS3.18 8.3.4.2), a person's name is matched the way a
C-FIND that agreed to fuzzy names matches it: without case or accents, the family and
the given name in either order, each by its beginning. `smith^john`, `john^smith` and
`jo^smi` all find `SMITH^Jöhn`. It applies to `PatientName` at every level, to the
other names a search of series or studies takes (`OperatorsName`), and to any person's
name in a search of instances. Names are not compared by how they sound, and the other
keys of the search are matched as always. With `false`, or without the parameter,
nothing changes.

A single name (`smith`), or one typed with a space (`john smith`), may be a given name,
which no index finds, so it is compared with every row the other keys leave. Such a
search reads at most 10,000 rows that do not match, studies and series from the one
archived last, instances in the order of their labels. One that stops there answers
`200` with what it found and a `Warning` header that says it stopped; what was archived
before is then not searched, and no `offset` reaches it. Give the family and the given
name, a `StudyDate` or a `PatientID`; or, for a family name over a large archive, leave
`fuzzymatching` out and ask `PatientName=smith*`, which an index serves however many
studies there are. A masked key gets the same answer for a name held only by studies
archived as received as for a name nobody has.

| Level | Keys |
|---|---|
| Studies | `StudyInstanceUID`, `PatientID` (the patient's label), `StudyDate`, `ModalitiesInStudy` from the catalog; `PatientName`, `PatientSex`, `PatientAge`, `StudyDescription`, `StudyTime`, `AccessionNumber`, `StudyID` from the [search tables](../use/searching.md), on the same columns a C-FIND's keys are matched on, so one identifier finds the same studies by both |
| Series | the study's and series' UIDs, `Modality`, `SeriesDescription`, `SeriesNumber`, and every attribute the search tables index |
| Instances | any attribute, matched on each instance's line of its series' metadata file |

A search of studies by a key only the search tables hold lists its studies in the
order they were archived; one by the catalog's keys alone, or by a name matched
fuzzily, newest first.

## Rendered pictures, thumbnails and decoded frames

For a viewer that cannot decode the stored syntax, the archive decodes and draws
frames itself, with go-dicom's decoders and renderer (the Modality LUT, then the
window, then color converted to RGB):

- **Rendered** (`.../rendered`): every frame named, or every frame of the instance,
  series or study (instances without pixel data are passed over), as `image/jpeg`
  (the default) or `image/png`. One picture is sent alone; several only as
  `multipart/related; type="image/jpeg"` (or `image/png`), so a request that accepts
  only a bare picture for several frames is refused with `406`. Other types, such as
  `image/gif`, are `406`.
- **Thumbnail** (`.../thumbnail`): one picture that stands for the resource: the first
  frame of the instance named; for a series or study the middle frame of the middle
  instance (so a thumbnail shows more of the anatomy than the first slice), or, for
  a whole slide image, the first tile of the level with the fewest pixels, so the
  work stays within `transcode.max-bytes` however large the slide. Fitted to 128
  pixels without being enlarged.
- **Query parameters** (PS3.18 8.3.5.1): `window=center,width,function` (`linear`,
  `linear-exact` or `sigmoid`), `viewport=vw,vh` (and `sx,sy,sw,sh` for a rendered
  region; at most 8192 pixels a side), `quality` (1 to 100, JPEG only, 90 when not
  given), `iccprofile` (`no`, `yes`, `srgb`, `adobergb`, `rommrgb`, `displayp3`) and
  `annotation` (`patient`, `technique` or both, burned into the picture: the
  patient's name, identifier, birth date and sex; the modality, study date,
  series and image numbers, window and slice; a masked key is refused it with
  `403`). A value not well formed is `400`.
- **With no window**: a picture is drawn with the window the request names, or
  else the image's own window or VOI LUT. A grayscale image of one frame that
  has neither is drawn from its lowest value to its highest (after its
  rescale; padding values left out), as dcmtk's `--min-max-window` and most
  viewers show it; checked within one gray level of dcmtk and equal to
  pydicom's values. An image of several frames with neither is drawn over the
  range its stored bits can hold, so every frame has one scale: a CT of
  12 bits stored in 16 then looks nearly flat gray, and a `window` parameter
  draws it as wanted.
- **Decoded frames**: a compressed frame asked as
  `multipart/related; type="application/octet-stream"; transfer-syntax=1.2.840.10008.1.2.1`
  (or with no transfer syntax) is sent decoded, its samples pixel after pixel, little
  endian. A frame asked in a compressed type it is not stored in (`image/jls`,
  `image/jp2`, `image/jxl`, `image/dicom-rle`, ...) is decoded, if it is stored
  compressed, and encoded without loss in that
  type's lossless syntax; it is encoded into a lossy syntax only when the request
  names it with `transfer-syntax` and the frame has not lost detail already. A frame
  that has (a JPEG frame asked as `image/jls`) is `406`, as is one no coder writes,
  and one larger than `transcode.max-bytes` decoded is `413`. JPEG XL is asked as
  `multipart/related; type="image/jxl"`, with `transfer-syntax` naming JPEG XL
  Lossless (`1.2.840.10008.1.2.4.110`) or JPEG XL (`1.2.840.10008.1.2.4.112`);
  frames the server codes under either are coded without loss.
- An instance without pixel data is `501` for its own rendered or thumbnail
  resource, as is a study or series with none. Float pixel data is `501`. Frames
  that are not byte ranges of the file (a deflated data set, 1-bit pixels), frames in
  Explicit VR Big Endian, and a syntax go-dicom does not decode (the video syntaxes,
  a JPEG XL frame using a feature it refuses, a frame its decoder cannot read
  though the stored bytes are whole) are `406`; such frames are still served as
  stored. A frame whose stored bytes fail their checksum is `500` (data loss).
- **Bounds.** One request turns at most 256 frames into pixels, a frame may take at
  most 128 MiB decoded, and a request at most 1 GiB of decoded samples in all;
  past any of them it is refused with `413` before a frame is decoded. Ask for fewer
  frames in each request. The frames are read by range and checked against their
  SHA-256 as frames sent as stored are.
- What a retrieve refuses a key, a rendered picture or thumbnail refuses it too, with
  the same status: a masked key is answered every picture of an instance archived
  as received, and of a series or study that holds one, as not held (`404`), the
  same as a UID the tenant never held.
- **A masked key is given only pixels known clean.** A picture shows any text
  burned into the pixels, which no header rule removes (PS3.15 E.3.1), and a slice
  of a head shows the face (PS3.15 E.3.2). So every resource that holds an
  instance's pixels (a rendered picture or thumbnail of an instance, a frame or a
  series; the retrieve of an instance, a series or a study; its frames, decoded or
  as stored; its bulk data) is refused a masked key with `403`, the body naming the
  reason and what an administrator can do, and audited as refused, when the
  instance:
  - was let through at risk of burned-in text by a pixel rule that accepted it as
    received, or its de-identifying profile version cannot be told;
  - has an archived header at risk by the judgment a reception holds images by:
    Burned In Annotation (0028,0301) YES, a secondary capture, or a modality or SOP
    class commonly drawn on (ultrasound among them) without Burned In Annotation NO,
    or a slide's label or overview;
  - has an Image Type (0008,0008) that names a screen save, a screen capture, a
    dose page or a report (`SCREEN SAVE`, `SCREEN CAPTURE`, `DOSE INFO`,
    `DOSE REPORT`, `REPORT`), without Burned In Annotation NO. This is stricter
    than reception, which archives and sends such images as before;
  - is an MR or CT image that may show a face (Body Part Examined names the head,
    the neck, a part scanned with the head in view, or no part, or its series'
    defacing record says it may hold a head), or a rendering of a head, whose record holds no
    defacing (code 113102), unless an administrator of the installation set
    `deface.masked-pictures` for the tenant;
  - has an archived header that cannot be read to judge it.

  The resources that hand out the pixels as stored (the retrieve, the frames and
  the bulk data, not a picture) are also refused for an instance whose archived
  header keeps an overlay: Overlay Data (60xx,3000), or an overlay embedded in the
  samples' unused bits (Overlay Bits Allocated (60xx,0100) above 1, or Overlay Bit
  Position (60xx,0102) not 0). An overlay can hold text a device drew (PS3.3
  C.9.2). They are refused too for an instance that holds an Icon Image Sequence
  (0088,0200), a small copy of an image, anywhere in its header. Both rules hold
  for an instance with no Pixel Data of its own, such as a presentation state.
  A picture leaves every overlay out, so it is drawn. The basic profile removes
  overlays, and only a profile that keeps them leaves one; the pipeline removes
  every icon.

  A retrieve of a series or a study leaves such instances out and answers `206`
  with a `Warning` header that says a masked key's instances were left out
  (PS3.18 10.4.3.1), and is refused with the first one's reason when it leaves
  nothing. An image a redact pixel rule or a pixel template filled records Burned
  In Annotation NO and is given; one a detector filled keeps its header as
  received and is not. An MR or CT image of its scanner of another part of the
  body, a `DERIVED\SECONDARY` reconstruction among them, is given. An instance
  without pixel data, overlay or icon is given as before. A masked key's metadata and search
  answers leave out Overlay Data (60xx,3000) and the Icon Image Sequence
  (0088,0200), two small pictures a header can hold inline. Everything else in
  them is as before. A key that is not masked is given every instance its grant
  allows.

## WADO-URI

Older viewers and tools ask for one instance by query parameters, the URI
service of PS3.18 chapter 9, at the tenant's own address:

```
GET https://host:port/tenants/<tenant>/wado?requestType=WADO&studyUID=<uid>&seriesUID=<uid>&objectUID=<uid>&contentType=application/dicom
```

A study link answers it too, under the link's root with `/wado` in place of
`/dicom-web`, or with its token as the bearer token at the address above; it
reads its own study alone. The key is sent in the `Authorization` header as
for every DICOMweb read. A key in the query string is never read (RFC 6750
2.3), and the request is refused `401`.

A request is answered by the same code as the WADO-RS read that asks the
same, so the reader role, a masked key's rules, the open-read bounds, the
bounds on pictures and conversions, the checksums and the audit are those of
WADO-RS. The audit entry names the route `GET /tenants/{tenant}/wado` and the
resource as WADO-RS names it. The request log never holds the query.

| Parameter | What it does |
|---|---|
| `requestType=WADO`, `studyUID`, `seriesUID`, `objectUID` | Required. A missing or invalid one is `400`; an instance the tenant does not hold is `404` |
| `contentType=application/dicom` | The instance. With `transferSyntax`, in that syntax; with none, in Explicit VR Little Endian, the default. An instance held in another syntax is converted without loss, as WADO-RS converts (`406` when it cannot be, as for a lossy syntax named). The answer's type is `application/dicom` with no parameter (PS3.18 9.1.3) |
| `contentType=image/jpeg` or `image/png` | A picture. `image/jpeg` is the default: a request with no `contentType` gets JPEG, unless its `Accept` header names `image/png` |
| `frameNumber` | The frame drawn. Without it, an instance of several frames is `406`: a JPEG or PNG holds one picture |
| `rows`, `columns` | The picture fitted inside rows by columns, its proportions kept. Both are given or neither (`400`) |
| `region` | `xmin,ymin,xmax,ymax`, fractions of the image: that part drawn, fitted to `rows` and `columns` when they are given and at its own size otherwise |
| `windowCenter`, `windowWidth` | A linear window. Both are given or neither (`400`) |
| `imageQuality` | The JPEG quality, 1 to 100 |
| `annotation` | `patient`, `technique`: as WADO-RS draws them, refused `403` to a masked key |
| `charset` | Ignored: a picture and an instance hold no text to convert |

Refused:

- `anonymize=yes` is `400`. An instance is archived as its receiver's profile
  made it (as received, where the receiver names none), and no second
  de-identification is made at a read.
- `presentationUID` and `presentationSeriesUID` are `400`: a picture is drawn
  without a presentation state.
- Every other type, `image/gif`, video, and the types of a report or a document
  (`text/html`, `text/plain`, `application/pdf`) among them, is `406`, with a
  body that names the three types served. Retrieve such an instance with
  `contentType=application/dicom`.

## What it does not do

- **No lossy transcoding of an instance.** An instance is answered as it is stored
  when the request accepts its transfer syntax. Otherwise, it is converted without
  loss into the first syntax the request names that a coder writes (Explicit VR
  Little Endian, Implicit VR Little Endian, RLE, JPEG-LS lossless, JPEG lossless, JPEG
  2000 lossless, JPEG XL Lossless; not JPEG XL `.112`, a syntax that may lose): `transfer-syntax=1.2.840.10008.1.2.1` gets every instance decoded,
  `*` gets the stored bytes, and a request that names only a lossy syntax is `406`
  (`206` when some instances were kept); an instance whose header marks it
  lossy, asked for in a compressed syntax, is left out the same way, and a
  conversion that finds no free place within 30 seconds is `503` with
  `Retry-After`. An instance larger than
  `transcode.max-bytes` is left out the same way, and `413` when it was the only
  cause. The audit entry's `transcoded_to` detail lists the syntaxes and how many
  instances went in each.
- **No matching inside a sequence.** A key with a dotted path is refused with `400`.
- A tenant that de-identifies answers a stored instance by the SOP Instance UID it
  was sent with and gives no Retrieve URL: the archive holds it under remapped UIDs,
  and a URL by them would hand the sender the mapping.

A search that would be too large is refused (`413`), but one with a name matched
fuzzily that [stops at its bound](#what-a-search-matches) answers what it found. A read past the open-read bounds
(`read.per-caller`, `read.per-server`) waits up to 10 seconds for one of the reads
ahead of it to end, since a viewer asks for a series' frames all at once; one still
waiting then, or past four waiting for each place, is refused with `429` and
`Retry-After: 1`.
An instance whose header is longer than 1 MiB is still answered whole by a search
and by metadata, up to 64 MiB for one answer (the gRPC `MetadataService` keeps its
1 MiB bound and sets `json_too_large`). An instance that cannot be answered whole, because its header is longer than
`receiver.header-limit` or its DICOM JSON longer than one answer holds (64 MiB), is
refused with `413` and the reason, not `429`: asking again does not help, and the
instance's own download answers its header. When such an instance comes after others
were already sent, the answer is cut and its JSON array never closes, so a client
never takes it as whole.

## Using a viewer

A viewer is a browser page, so it needs the server to list its origin
(`api.cors-origins`) and something that opens the archive.

- **To show one study to a person outside**, make a [study link](../use/study-links.md):
  a DICOMweb root of its own, `/study-links/<tenant>/<token>/dicom-web`, that answers
  the searches and retrieves of this page for that one study and needs no header, or
  its token as `Authorization: Bearer` on the tenant's root. It is read-only and ends by
  itself. Links are off until an admin of the tenant sets `study-link.enabled` to
  `true`. The page has the least OHIF needs.
- **For a viewer of your own staff**, a short-lived **reader** key made for it, not an
  operator's: it reads the whole tenant. A key that works only with a TLS client
  certificate is possible too.

## Checked against

QIDO-RS and WADO-RS are checked against pydicom (`make check-dicomweb`); rendered
frames are compared pixel by pixel with pydicom's own Modality LUT and window,
decoded frames with pydicom's samples, through dicomweb-client and curl
(`TestDICOMwebPicturesWithDicomwebClient`, run by the same variable); STOW-RS
against `dicomweb-client` (`make check-stow`); see
[gates and outside checks](../develop/gates.md).
