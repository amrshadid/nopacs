# Reading the archive

<!-- description: Read the archive back through the nopacs API: catalog, files, metadata, frames and downloads, each read audited. -->

[Documentation index](../README.md) · [Architecture](../develop/architecture.md) · [A reception, end to end](receiving.md) · [Receiving through the API](../api/reception-walkthrough.md)

This page is for people and programs that read archived data back: a reader on
a tenant, or a developer of a platform built on nopacs. Everything archived is
read back through the API, with a key that holds a grant on the tenant, and
every read is audited. The contract is in `api/proto/nopacs/v1`; the handlers
are [internal/api](../../internal/api/doc.go).

From the command line, a first read looks like this:

```sh
nopacs catalog patients lab1
nopacs catalog series lab1 --modality MR
nopacs series show lab1 PATIENT/STUDY/SERIES --metadata
nopacs dataset download lab1 PATIENT/STUDY/SERIES --out ./downloaded
```

| What you want | Where it is served |
|---|---|
| Patients, studies and series, with filters and pages | `CatalogService` (`nopacs catalog`) |
| Each instance's DICOM header as JSON | `MetadataService` (`nopacs series show --metadata`) |
| The files of a series, checked as they stream | `DataService` over gRPC and Connect; one instance over HTTP, resumable by range (`nopacs dataset download`) |
| A URL that fetches a file without a key, for a few minutes | `DataService.MakeLinks` (`nopacs series link`); see [download links](links.md) |
| Search, retrieve, metadata, frames and bulk data in the DICOMweb way | QIDO-RS and WADO-RS under `/tenants/<name>/dicom-web` (PS3.18 10.4, 10.6) |
| Store through HTTP | STOW-RS at the same path, into a receiver that lists the key (PS3.18 10.5); see [a reception](receiving.md) |

A series description given as a prefix to the catalog (`--description-prefix`) is
folded as search folds it (case and accents) and is at most 64 characters.

A video instance (MPEG-2, MPEG-4 AVC/H.264 or HEVC/H.265) holds one stream, so
its frame 1 is the whole video, in the media type PS3.18 Table 8.7.3-5 gives it:
`video/mp4` for H.264, `video/H265` for H.265 and `video/mpeg` for MPEG-2. An H.264 or
H.265 stream stored in a transport stream is put into that type as it is sent, its
pictures copied and none decoded; a request that takes `application/octet-stream` and
not the video's type is sent the stored stream. The instance's file is read and
checked against its checksum before the first byte goes out, so a video is read twice.
No picture of a video is drawn. A video cut into more than about a million fragments is refused 406 as a video
stream, saying so; the instance and its bulk data are still served.

## How a read goes

After the [path every request takes](../develop/architecture.md#the-path-of-a-request), a
read is answered from the catalog in the tenant's database, from what each series'
[sidecar](../../internal/receive/sidecar/doc.go) holds on the storage (headers and
[frame tables](../../internal/receive/frames/doc.go)), and from the instance files
themselves, which [checkedread](../../internal/checkedread/doc.go) compares with the
manifest as they go out.

```mermaid
flowchart LR
    client["Caller with a key"] --> check["front step and access check<br/>role on the tenant, audit entry"]
    check --> catalogsvc["CatalogService<br/>patients, studies, series"]
    check --> metasvc["MetadataService<br/>instance headers as JSON"]
    check --> datasvc["DataService and download route<br/>files, resumable by range"]
    check --> web["DICOMweb routes<br/>QIDO-RS, WADO-RS"]
    catalogsvc --> db[("tenant database<br/>catalog")]
    web --> db
    metasvc --> sidecar[("storage: series sidecar<br/>headers, frame tables")]
    web --> sidecar
    metasvc -->|"what the sidecar lacks"| files
    web --> checked["checkedread<br/>compares length and SHA-256<br/>as bytes go out"]
    datasvc --> checked
    checked --> files[("storage: instance files<br/>and manifest")]
```

[dicomweb](../../internal/dicomweb/doc.go) holds the protocol without the archive: what
a path names, how a search is read, matching, paging, media types and Warning
headers. [place](../../internal/place/doc.go) opens the storage a series lives on.

## What a read checks, and its bounds

Each read is checked as its bytes go out and is bounded: what a check cuts, what it
does not check, the 413 limits of a search and the open-read slots are in
[internal/api](../../internal/api/doc.go) (its bounds of the reads) and
[internal/checkedread](../../internal/checkedread/doc.go) (what a checked read guarantees).

## When a read fails

A read that meets a failure before its answer has begun (a series' metadata file
missing from its storage, an instance's file short or changed) is answered with an
error status and a message, as any request is: `500` with
`{"code":"data_loss","message":"the series' metadata file is missing from the storage"}`,
for example. A DICOMweb answer (QIDO-RS, WADO-RS, metadata, frames, bulk data) holds
its first 64 KiB before it sends its status, and a download its first piece, so a
failure within them is answered that way.

A failure met after the answer has begun cannot change its status, which is already
sent. The server ends the answer short, and the client can tell:

| Answer | What the client sees |
|---|---|
| QIDO-RS, WADO-RS metadata (a JSON array) | the array has no closing `]`; the body ends without its last chunk |
| WADO-RS instances, frames, bulk data (multipart) | the body has no closing boundary (`--boundary--`) |
| One instance, a bare instance, a bulk window (with `Content-Length`) | fewer bytes than `Content-Length` |

Over HTTP/1.1 the connection is closed before the body's end, which a client reports
as an error (curl exits non-zero, 18 for a body short of its length; Python raises
`http.client.IncompleteRead`); over HTTP/2 the stream is reset. Treat any such
answer as failed and ask again: a download resumes by range. Either way the request
is audited as failed with its reason, and the server's log line of the request names
the failure (`"code":"data_loss"`, for example), never `"ok"`. `DataService/ReadFiles`
ends its stream with an error instead, which the client reads as one.

## From Python and TypeScript

A program reads a series' headers from the catalog's metadata service and its files with their checksums checked as they arrive. In both blocks `client` is made as the guides' [connect](../api/python.md#connect) section ([in TypeScript](../api/typescript.md#connect)) shows, from the variables of the command line. The full task is in the guides: [Python](../api/python.md#read-a-study), [TypeScript](../api/typescript.md#read-a-study).

### Python

```python
from nopacs.v1 import metadata_pb2

request = metadata_pb2.GetSeriesMetadataRequest(
    tenant="lab1", patient_label="pat-0017", study_label="stu-0001", series_label="ser-0001")
for instance in client.pages(client.metadata.GetSeriesMetadata, request, "instances"):
    print(instance.sop_instance_uid, len(instance.dicom_json))

done = client.download("lab1", "pat-0017", "./out", study_label="stu-0001", series_label="ser-0001")
print(len(done.files), "files, each checked against its SHA-256")
```

### TypeScript

```ts
import { download, pages } from "nopacs/node";

const request = { tenant: "lab1", patientLabel: "pat-0017", studyLabel: "stu-0001", seriesLabel: "ser-0001" };
for await (const instance of pages(client.metadata.getSeriesMetadata, request, "instances")) {
  console.log(instance.sopInstanceUid, instance.dicomJson.length);
}

const done = await download(client, { ...request, directory: "./out" });
console.log(done.files.length, "files, each checked against its SHA-256");
```
