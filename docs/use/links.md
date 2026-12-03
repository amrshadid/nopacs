# Download links

[Documentation index](../README.md) · [Reading the archive](reading.md) · [The command line](command-line.md) · [The API](../api/overview.md)

A download link is a URL that fetches one archived file without a key, for a
few minutes: to paste into a browser, to hand to `curl`, or to give a node of
a pipeline that should not hold a key of its own. A key with the reader role
on the tenant makes it; whoever holds the URL fetches that one file until it
ends.

```
$ nopacs series link lab1 pat-3f9a/stu-81c2/ser-07d4 --lifetime 5m
INSTANCE              SIZE     SHA-256        LINK
1.2.826.0.1.3680043…  513 KiB  6c1f…9a0e      https://nopacs.example.org:8443/tenants/lab1/instances/pat-3f9a/stu-81c2/ser-07d4/1.2.826…?link=AQAAAAE…
2 links, ending 2026-11-30 14:05:12
```

`--instance ID` makes the link of one instance; `--json` writes the links as a
JSON document. The clients have the same helper: `client.make_links(...)` in
Python and `makeLinks(clients, {...})` in TypeScript, each answering whole
URLs with each file's length, SHA-256 and end.

## What a link is

A link is the [plain HTTP download](../api/overview.md) of the instance, with
a token in its query:

```
GET /tenants/<tenant>/instances/<patient>/<study>/<series>/<instance id>?link=<token>
```

The token is signed with a key derived from the installation key file
(HMAC-SHA-256, RFC 2104), and names the key that made it, the tenant, the
series, the instance and the moment it ends. It is kept nowhere: the server
checks the signature at each fetch and needs no table of links.

## What a fetch keeps

A fetch is the download of the key that made the link, with every check a
download has:

- **The key, at every fetch.** Its state, its own network and certificate
  rules, and its grant are read again each time: revoking or suspending the
  key, letting it expire, or removing its grant, ends every link it made at
  once (401, or 403 for the grant). A download already in progress ends as a
  download does when its key is revoked.
- **One file, as a reader.** The link fetches the one instance it names and
  nothing else. Its token on another instance, series or tenant is refused
  (403); on a route that takes no links (any other route) the token is not
  read at all, so the request carries no key (401). A link never makes
  another link.
- **Masked keys.** A masked key makes no link to an instance, or a series,
  archived as received; its fetches answer only de-identified files, as its
  own downloads do.
- **Its end.** Past its end a link is refused (401). Links live at most the
  tenant's `download.link-lifetime` (15 minutes by default), and never more
  than 15 minutes, whatever is set.
- **The bytes.** The SHA-256 is checked as the file is sent, a replica in step
  serves it when the storage does not, a file a scrub marked damaged is
  refused, and ranges, `If-Range`, `HEAD` and the strong ETag work as for any
  download; the file counts against the key's open reads.
- **Gone or changed files.** A link names the file's bytes by their SHA-256:
  a file deleted after its link was made, or replaced or edited by a
  correction since, is not found (404), and the link never hands on bytes it
  was not made for.
- **No cache.** Every answer to a link (200, 206, 304 and the redirect)
  carries `Cache-Control: private, no-store`.
- **The audit.** The making is audited (`MakeLinks`, with the series, how many
  links and their lifetime), and each fetch as a download of the key that made
  the link, with `link=present` in its details. No entry holds a token.

The answer carries `Content-Disposition: attachment` with the file name
`<instance id>.dcm` (RFC 6266), so a browser saves the file.

A link is a credential until it ends: anyone who holds it fetches the file.
Hand it only to whom the fetch is meant for, prefer a short `--lifetime`, and
keep links out of tickets and chat logs. The token travels in the URL's
query, so a reverse proxy or load balancer in front of the server that logs
each request's URL writes the token into its access log: drop or mask the
query of `/tenants/*/instances/*` in such logs. Revoking the key that made it
is the way to end it early.

## Direct from the storage

On an S3 storage, a tenant may let a link's fetch go to the storage itself
instead of through the server: set `download.direct` to `true` on the tenant
(the installation's admin only; off by default). A `GET` of a whole instance
(no `Range`, `If-Range`, `If-None-Match` or window) that was archived
de-identified, is not marked damaged, and is served now by its own storage,
online and with the archive's SHA-256 when the storage keeps one, gets a
`307 Temporary Redirect` to a URL the storage signed, valid for one minute,
with the archive's SHA-256 in `Repr-Digest` (RFC 9530) and in the ETag. A
`HEAD`, a range, a conditional request, a window, and an instance a replica
or a recall would serve all go through the server.

Every check up to the redirect is made (the link, the key and grant, the
masked key, the lookup, the damaged mark), but then the bytes come from the
storage: the server does not check their SHA-256 as they go, turns to no
replica, counts no open read, and cannot end the transfer when the key is
revoked. Check what you receive against the SHA-256 the link gave. The
redirect names the storage's endpoint as the server reaches it, which the
client must reach too. An instance archived as received, and any instance on
a directory storage, is always served through the server.

## Limits

- A link is the URL of the address the client called (`--server`); behind a
  proxy, use the address the people fetching it reach.
- The local socket's caller holds no key to revoke, so it makes no link:
  `nopacs series link` needs `--server` and a key.
- A series' links come a page at a time (up to 1,000 a page; the command line
  and the clients ask for every page).
