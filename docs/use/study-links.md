# Study links

<!-- description: Make a study link: an outside person's DICOMweb viewer, such as OHIF, opens one study of a tenant, read-only, until the link expires or is revoked. -->

[Documentation index](../README.md) · [Download links](links.md) · [Download packages](packages.md) · [DICOMweb](../api/dicomweb.md) · [The security model](../concepts/security.md)

A study link lets a DICOMweb viewer outside your platform read **one study** of
a tenant, read-only, until the link expires or is revoked. A platform built on
nopacs makes it with its own key, after it has checked its own permissions, and
gives it to the viewer of the person it shows the study to. The platform's key,
which reads the whole tenant, never reaches a browser, and no DICOM passes
through the platform's server.

This page is for platform developers and archive administrators. To hand over
files rather than open them in a viewer, use a [download link](links.md) (one
instance, for minutes) or a [download package](packages.md) (a set frozen as one
archive).

## Turn study links on

Letting a person without a key read a study is a choice someone makes, so study
links are **off until an admin of the tenant turns them on**:

```sh
nopacs setting set study-link.enabled true --tenant lab1
```

While it is off, making a link is refused with a message that names the setting.
Setting it to `false` is also the way to stop every link of the tenant at once:
each open link is refused at its next request, and an answer in progress is cut
within 15 seconds. The links are not revoked: those that have not expired open
again when the setting is turned on, so revoke the ones that must stay ended. A
masked key, such as an assistant's, cannot change this setting.

## Make a link

The key needs the reader role on the tenant. The local socket's caller holds no
key a link could belong to, so it makes none.

```sh
export NOPACS_SERVER=https://archive.example.org:8443
export NOPACS_KEY=...   # the platform's key, reader on lab1
nopacs study link create lab1 pat-3f9a/stu-81c2 --lifetime 2d --description "second opinion"
```

In a terminal the command shows what the link opens and asks before it makes it; a
script, which nobody answers, gives `--yes`.

The same from a platform's server, with the study named by the Study Instance
UID the archive holds it under instead of its labels:

```sh
curl -sS -X POST "$NOPACS_SERVER/nopacs.v1.StudyLinkService/CreateStudyLink" \
  -H "Authorization: Bearer $NOPACS_KEY" -H "Content-Type: application/json" \
  -d '{"tenant":"lab1","studyUid":"2.25.1234567890","lifetime":"172800s","description":"second opinion"}'
```

```json
{"link": {"id": "…", "state": "STUDY_LINK_STATE_OPEN", "study": "pat-3f9a/stu-81c2", "studyUid": "2.25.1234567890", "expireTime": "…"},
 "token": "nopacslink_…43 characters…",
 "linkPath": "/study-links/lab1/nopacslink_…/dicom-web",
 "tenantPath": "/tenants/lab1/dicom-web"}
```

The clients have the same call: `client.study_links` in Python and
`nopacs.studyLinks` in TypeScript.

The token is 32 random bytes and is **shown once**: the archive keeps only its
SHA-256, the way it keeps a key. A lost link cannot be shown again: revoke it
and make another.

| Field | Meaning |
|---|---|
| `study` or `study_uid` | The one study, by its labels (`patient/study`) or its archived Study Instance UID. Exactly one of them. |
| `lifetime` | From a minute to the tenant's `study-link.lifetime` (7 days by default, 30 at most), which is also the life of a link made without one. |
| `description` | What the link is for, at most 256 bytes. Put no patient's name in it. |

One key holds at most `study-link.per-key` open links (100 by default).

## Two ways to use it

Both open the same study with the same token and pass the same check.

| | The DICOMweb root | What the viewer sends |
|---|---|---|
| **The link itself** | `https://archive.example.org:8443/study-links/lab1/nopacslink_…/dicom-web` | Nothing more |
| **The token in a header** | `https://archive.example.org:8443/tenants/lab1/dicom-web` | `Authorization: Bearer nopacslink_…` (RFC 6750 2.1) |

Prefer the header where the viewer can send one: a URL that holds a credential
ends up in more places than a header does (see [Keep the link
private](#keep-the-link-private)). Every URL in an answer (a Retrieve URL, a
BulkDataURI) stays under the root that was asked, so a viewer never leaves the
form it was given. A token in a query is refused.

```sh
curl -fsS "$LINK/studies"        # one study, whatever the query asks
```

## Open it in OHIF

The least a page needs is the OHIF Viewer with a data source whose three roots
are the link. Serve this as its `app-config.js`, made by your platform for the
person it shows the study to:

```js
window.config = {
  routerBasename: '/',
  extensions: [],
  modes: [],
  showStudyList: false,
  defaultDataSourceName: 'nopacs',
  dataSources: [{
    namespace: '@ohif/extension-default.dataSourcesModule.dicomweb',
    sourceName: 'nopacs',
    configuration: {
      friendlyName: 'nopacs',
      name: 'nopacs',
      qidoRoot: 'https://archive.example.org:8443/study-links/lab1/nopacslink_…/dicom-web',
      wadoRoot: 'https://archive.example.org:8443/study-links/lab1/nopacslink_…/dicom-web',
      wadoUriRoot: 'https://archive.example.org:8443/study-links/lab1/nopacslink_…/dicom-web',
      qidoSupportsIncludeField: false,
      imageRendering: 'wadors',
      thumbnailRendering: 'wadors',
      supportsFuzzyMatching: false,
      bulkDataURI: { enabled: true },
    },
  }],
};
```

Then:

1. Serve the archive's API with a certificate the viewer's browser trusts: one
   from a public certificate authority, or from the site's own authority where
   every computer that opens the viewer trusts it. A browser refuses a
   certificate it cannot trace to an authority it knows, and the viewer then
   shows nothing (the server logs `tls: unknown certificate`). Where the
   archive's own certificate cannot change, put the site's reverse proxy, with
   a trusted certificate, in front of it and set `server.public-url` to the
   proxy's address.
2. List the address the viewer is served from, so a browser lets the page read
   the archive: `nopacs setting set api.cors-origins https://viewer.example.org`
   (an admin on the installation; the setting is empty, closed, by default).
3. Open `https://viewer.example.org/viewer?StudyInstanceUIDs=<studyUid>`, with
   the `studyUid` the answer gave.

Whoever can fetch that `app-config.js` can read the link in it: serve it only to
the person it is for, with `Cache-Control: no-store`, and never one file for
everybody.

## What it opens, and what it does not

- **The DICOMweb reads of that one study:** its searches (QIDO-RS), instances,
  metadata, frames, rendered pictures, thumbnails and bulk data (WADO-RS).
- **No other study.** A search answers as if the tenant held that one study,
  whatever it asks for, and any other study is answered exactly as one that does
  not exist.
- **Nothing else.** A store (STOW-RS), every method of the API, a download, the
  event feed and the MCP server refuse the token.
- **What its key may see, no more.** The link reads as the key that made it. A
  link made by a [masked key](../concepts/security.md#keys-for-ai-agents-masked-keys)
  shows only what that key may see, so a series archived as received stays
  refused, and so do the pixels of an image not known free of burned-in text
  or of a face not defaced.

**The study is live.** The link names the study, not a copy of it: a series that
arrives later is seen too, a relabel or a move inside the tenant keeps the link,
and a deleted study is answered as not found. To hand over a set that never
changes, make a [download package](packages.md).

De-identification is not the link's doing: a viewer sees what the archive holds.
A study archived as received shows the patient's identity to whoever holds its
link.

## When it ends

- At its expiry, or when it is revoked:
  `nopacs study link revoke lab1 <id>`. A revoke cannot be undone.
- With the key that made it: a key that is revoked, suspended, expired or left
  without its grant on the tenant opens nothing, and neither do its links.
- When the tenant's `study-link.enabled` is turned off, for as long as it is off.
- When the tenant is moved to another installation: from the hand-off its links
  open nothing there or here.
- At a [restore](../operate/backup.md#open-links-are-ended), which revokes every open
  link of each tenant it brings back.

The link and its key are read again at every request. An answer in progress is
cut within seconds of the end (the check repeats every 15 seconds). An unknown, an
expired and a revoked link get one and the same answer, `401`, and so does any
link while the tenant's database cannot be reached, so a link tells its holder
nothing; `show` and `list` tell you where it stands, and the server's log says when
a link could not be looked up:

```sh
nopacs study link list lab1 --ended     # with those that ended within the last day
nopacs study link show lab1 <id>
```

A key sees the links it made; an admin on the tenant sees, and may revoke, all. An
ended link is kept for a day, then removed.

## What is recorded

Every read is audited in the tenant's log as a read by the key that made the link,
with the link's id in the entry's `study_link` detail; a refused link is audited
in the installation's log with the reason its holder is not told. The events
`STUDY_LINK_MADE`, `STUDY_LINK_REVOKED` and `STUDY_LINK_EXPIRED`
([events](../reference/events.md)) tell a platform a link began or ended, with
the link's id alone. An expiry is told within about two minutes. No log, audit
entry, event, metric or error holds a token.

## Which way to show a study

| | A study link | One tenant per audience | Your platform's own proxy |
|---|---|---|---|
| **How** | The viewer reads the archive with a link to one study | The studies are copied to a tenant, and the viewer gets a reader key on it | Your server takes the viewer's requests, checks them, and asks the archive with its key |
| **What the browser holds** | A token for one study, with an end | A key for everything in that tenant | Your platform's own session, nothing of the archive |
| **Who filters** | The archive | The tenant's edge | You: every search and every URL in every answer must be held to the study |
| **DICOM through your server** | No | No | All of it |
| **Ends** | By itself, or on revoke | When you revoke the key and remove the copies | When your session does |
| **Best for** | One person, one study, some days | A lasting audience with many studies, such as an external reading group | A login, a permission or an audit the archive cannot know, at every request |

A reader key in the browser, without any of these, gives its holder the whole
tenant: never hand one to show a single study.

## Keep the link private

A link is a credential until it ends: whoever holds it reads the study.

- Use HTTPS. Over plain HTTP the token crosses the network in the clear.
- The link's path holds the token. The server never logs it, and answers with
  `Referrer-Policy: no-referrer` and `Cache-Control: private, no-store`, but a
  reverse proxy or load balancer that logs each URL writes it to its access log:
  drop or mask the path of `/study-links/*` there, or use the header form.
- Give links short lives, and revoke one when the reading is done.
- `--link-file FILE` writes the link to a new file private to you instead of the
  terminal.

## In the interactive program and through the assistant

`nopacs` in a terminal has the screen **Study links** in each tenant: `a` makes a
link for a study picked from the catalog and shows it once, `r` revokes the one
under the cursor.

An assistant with a masked key has the tool
[`manage_study_links`](mcp.md#changing-things-through-the-assistant). It writes
the link to a private file in `--links-dir` and never answers it into the
conversation.

## Limits

- **The holder is judged as the key is.** A key's own network rules, its client
  certificate and the tenant's allowed networks are asked of the viewer's address
  too. A key usable only from the platform's server makes links only that server
  can open: make the links with a reader key of their own, without such rules.
- A link's open reads are counted apart from its key's, so a viewer takes none of
  what the platform's key reads with. One link holds at most half of
  `read.per-caller` (8 by default), the links of one key together at most a quarter
  of `read.per-server` (64), and all links half of it (128). A read past a bound
  waits up to 10 seconds for one to end, then is answered `429` with `Retry-After`,
  as for a key.
- After a restore, or in a tenant moved here, make again the links that are still
  needed: the earlier ones are revoked.
- A viewer that uses its link while the tenant's database is down gets `401`, not
  `503`: it looks as if the link had ended, and works again when the database does.
  Its address is not blocked for it.
- After a catalog is rebuilt from storage, a link opens its study only if the
  study kept its id; otherwise it is answered as not found.
- A viewer that starts in the last seconds of a link may open and then be refused.
- Opening a study in a viewer needs that viewer's own support: this page was
  checked with OHIF Viewer 3.13, dicomweb-client and curl.
