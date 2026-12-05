# DICOMweb

<!-- description: Search, retrieve and store DICOM through each tenant's DICOMweb (QIDO-RS, WADO-RS, STOW-RS) service, with the same keys, roles and audit as the API. -->

[Documentation index](../README.md) · [The API: an overview](overview.md) · [Reading the archive](../use/reading.md) · [A reception, end to end](../use/receiving.md)

Each tenant serves a DICOMweb (PS3.18) service under
`https://host:port/tenants/<tenant>/dicom-web`, for viewers and tools that speak it.
It uses the same keys, roles and audit as the rest of the API: a key needs the **reader** role on the
tenant to search and retrieve, and a **STOW-RS** receiver that lists the key (and the
key must hold writer or more) to store.

| What | Request | Standard |
|---|---|---|
| Search studies, series and instances | `GET .../studies`, `.../series`, `.../instances` and the nested forms | QIDO-RS, PS3.18 10.6 |
| Retrieve instances, a study or a series | `GET .../studies/<uid>[/series/<uid>[/instances/<uid>]]` | WADO-RS, PS3.18 10.4 |
| Retrieve metadata | `.../metadata` | WADO-RS |
| Retrieve frames and bulk data | `.../frames/<list>`, bulk data URIs | WADO-RS |
| Rendered pictures | `.../rendered` of a study, a series, an instance, and `.../frames/<list>/rendered` | WADO-RS, PS3.18 10.4.1.1.3 |
| Thumbnails | `.../thumbnail` of a study, a series, an instance, and `.../frames/<n>/thumbnail` | WADO-RS, PS3.18 10.4.1.1.6 |
| Store | `POST .../studies` into a STOW-RS receiver | STOW-RS, PS3.18 10.5 |

Search answers come from the catalog, and the metadata from files kept beside each
series; retrieved instances are sent as they are stored and compared with their SHA-256
as they go out.

## What a search matches

A key's value is read one way at every level, the way a
[C-FIND](../use/query-retrieve.md) reads it (PS3.4 C.2.2.2): a UID or a list of UIDs
separated by `,` or `\`, a date, time or date-time range (`a-b`, `-b`, `a-`, both ends
included; a bound with fewer digits is the start of what it names), a pattern with `*`
and `?`, a person's name without regard to case or accents and by any of its component
groups, a number by its value. A value the attribute cannot take (a date that is not
`YYYYMMDD`, a pattern in a number or a UID, several values separated by `\`) is refused
with `400` at every level.

| Level | Keys |
|---|---|
| Studies | `StudyInstanceUID`, `PatientID` (the patient's label), `StudyDate`, `ModalitiesInStudy` from the catalog; `PatientName`, `PatientSex`, `PatientAge`, `StudyDescription`, `StudyTime`, `AccessionNumber`, `StudyID` from the [search tables](../use/searching.md), on the same columns a C-FIND's keys are matched on, so one identifier finds the same studies by both |
| Series | the study's and series' UIDs, `Modality`, `SeriesDescription`, `SeriesNumber`, and every attribute the search tables index |
| Instances | any attribute, matched on each instance's line of its series' metadata file |

A search of studies by a key only the search tables hold lists its studies in the
order they were archived; one by the catalog's keys alone, newest first.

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
  frame of the instance named, or of the first instance of the series or study that
  can be drawn, fitted to 128 pixels without being enlarged.
- **Query parameters** (PS3.18 8.3.5.1): `window=center,width,function` (`linear`,
  `linear-exact` or `sigmoid`), `viewport=vw,vh` (and `sx,sy,sw,sh` for a rendered
  region; at most 8192 pixels a side), `quality` (1 to 100, JPEG only, 90 when not
  given), `iccprofile` (`no`, `yes`, `srgb`, `adobergb`, `rommrgb`, `displayp3`) and
  `annotation` (understood and not drawn: the answer carries a `Warning` header). A
  value not well formed is `400`.
- **Decoded frames**: a compressed frame asked as
  `multipart/related; type="application/octet-stream"; transfer-syntax=1.2.840.10008.1.2.1`
  (or with no transfer syntax) is sent decoded, its samples pixel after pixel, little
  endian. A frame is never encoded into another compressed syntax: asking a JPEG
  frame as `image/jls` is `406`.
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
  the same status: a masked key is refused every picture of an instance archived as
  received, and of a series or study that holds one.

## What it does not do

- **No transcoding into another compressed syntax.** An instance is answered as it
  is stored, and a frame as stored or decoded (above), or refused with `406` when the
  request accepts only another transfer syntax.
- **No fuzzy matching of person names.** A request that asks for it is matched
  as any other (without regard to case), and a `Warning` header says so.
- **No matching inside a sequence.** A key with a dotted path is refused with `400`.
- A tenant that de-identifies answers a stored instance by the SOP Instance UID it
  was sent with and gives no Retrieve URL: the archive holds it under remapped UIDs,
  and a URL by them would hand the sender the mapping.

A search that would be too large is refused (`413`); reads past the open-read bounds
are refused with `429` and `Retry-After` (`read.per-caller`, `read.per-server`).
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
(`api.cors-origins`) and a key it can send. A viewer should be given a short-lived
**reader** key made for it, not an operator's. A key that works only with a TLS client
certificate is possible too. A recipe for a viewer behind a login is not written yet.

## Checked against

QIDO-RS and WADO-RS are checked against pydicom (`make check-dicomweb`); rendered
frames are compared pixel by pixel with pydicom's own Modality LUT and window,
decoded frames with pydicom's samples, through dicomweb-client and curl
(`TestDICOMwebPicturesWithDicomwebClient`, run by the same variable); STOW-RS
against `dicomweb-client` (`make check-stow`); see
[gates and outside checks](../develop/gates.md).
