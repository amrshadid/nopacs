# AI assistants over MCP

<!-- description: Let an AI assistant read and help run NoPACs over the Model Context Protocol, with identifying values masked before they reach it. -->

[Documentation index](../README.md) · [The command line](command-line.md) · [Searching a tenant](searching.md) · [The security model](../concepts/security.md)

`nopacs mcp` lets an AI assistant read the archive and help configure and run
it. It is a [Model Context Protocol](https://modelcontextprotocol.io) (MCP)
server. An assistant on your computer (a desktop chat application, a coding
assistant, an agent framework) starts it as a program and talks to it over its
standard input and output. An assistant in a browser connects instead from
its provider's cloud to `nopacs mcp --listen`, the same server over HTTPS
([the gateway](#3-an-assistant-in-a-browser-the-gateway)). The assistant can then list tenants, browse the
catalog, search, read a series' header, see whether a study has settled,
follow jobs and take the rows of a search, and answer a person's questions with
them; and, previewing each change first, change settings, receivers,
profiles, retention rules and the like
([changing things](#changing-things-through-the-assistant)). A person
approves each change only if the host asks before each tool call: set it to.

It runs only with a **masked key**: a key that is never answered a value
outside its de-identified form, and that the server refuses whatever chooses
where data goes ([masked keys](../concepts/security.md#keys-for-ai-agents-masked-keys)).
No tool sends, downloads, retrieves or transfers data, reads or writes a file
of the assistant's computer, or makes a key. The assistant has exactly the
key's grants, and every call it makes is in the server's audit log under the
key.

## 1. Make a masked key with a grant

On a machine that reaches the server as an administrator:

```sh
mkdir -p ~/.nopacs
(umask 077; nopacs key create --holder "lab1 assistant" --masked --expires 30d > ~/.nopacs/lab1-assistant.key)
nopacs grant set <key-id> --tenant lab1 --role reader
```

`key create` prints the whole key once, on standard output, and its id on
standard error. The `umask` makes the file private to you from the moment it
is created, so the key is never readable by others, even briefly. Copy the
file to the assistant's computer the same way (to `~/.nopacs/lab1-assistant.key`,
mode 0600) if it is another one. Give the key the reader role on the tenants the assistant may
read, and nothing more; give it the operator or admin role only on a tenant
whose configuration it is to help with. The masked flag cannot be removed from
a key; to change what the assistant may do, change its grants or revoke the
key.

## 2. An assistant on your computer: a program it starts

A host on your computer starts `nopacs mcp` itself. Save a context for the key
on the computer where the host runs:

```sh
nopacs context add lab1-assistant --server https://nopacs.example.org:8443 \
    --key-file ~/.nopacs/lab1-assistant.key
nopacs --context lab1-assistant whoami
```

`whoami` should show the key and its grant (`nopacs key show <key-id>`, run by
an administrator, says it is masked). The key stays in its file; the context
holds only the file's path ([contexts](command-line.md#contexts)).

Then tell the host to start it. Most hosts take a
JSON file that names each MCP server by the command that starts it. For
`nopacs`:

```json
{
  "mcpServers": {
    "nopacs": {
      "command": "/usr/local/bin/nopacs",
      "args": ["mcp", "--context", "lab1-assistant"]
    }
  }
}
```

A host that reads a TOML file instead (such as `~/.codex/config.toml`) takes
the same command and arguments:

```toml
[mcp_servers.nopacs]
command = "/usr/local/bin/nopacs"
args = ["mcp", "--context", "lab1-assistant"]
```

On Windows, write the path as `C:\\Program Files\\nopacs\\nopacs.exe` in JSON
or TOML (each backslash doubled), or with forward slashes.

Use the full path of `nopacs`: a host does not always start programs with your
shell's `PATH`. A host that adds servers with a command of its own takes the
same command line after its `--`: `/usr/local/bin/nopacs mcp --context
lab1-assistant`.

Without a context, name the key's
file, never the key: `"args": ["mcp", "--server",
"https://nopacs.example.org:8443", "--key-file",
"/home/you/.nopacs/lab1-assistant.key"]`, the file mode 0600. Do not put the
key itself in the host's file (as an `NOPACS_KEY` value in its `env`): that
file is often readable by other programs, copied into backups and shared, and
it would then hold the secret.

Restart the host. It lists the tools below; asking it "which tenants can you
see?" should make it call `list_tenants`.

## 3. An assistant in a browser: the gateway

An assistant in a browser never starts a program. They connect from their
provider's cloud to a remote MCP server at an HTTPS address. `nopacs mcp
--listen` is that server: the same tools and resources, over MCP's Streamable
HTTP transport at `/mcp`, in front of the archive's API. It is a gateway you
can run on another machine than the archive and expose alone
([exposing the gateway](#4-exposing-the-gateway)).

The gateway holds no key of its own. Every request carries `Authorization:
Bearer` with either a masked key or a token the gateway issued when a person
signed in on its approval page, and runs as that key: the archive's grants,
network rules, masking and audit apply as to any client. It needs only where
the archive is:

```sh
nopacs mcp --server https://nopacs.internal:8443 \
    --listen 0.0.0.0:8765 \
    --tls-cert /etc/nopacs-mcp/fullchain.pem --tls-key /etc/nopacs-mcp/privkey.pem \
    --public-url https://mcp.example.org:8765
```

Its endpoint is then `https://mcp.example.org:8765/mcp`. `--public-url` is the
address the providers reach, which its sign-in documents name; give
`--ca-file` too when the archive's certificate comes from a private authority.
On its first start the gateway makes its own key file, `mcp-gateway.key` beside
your [contexts file](command-line.md#contexts) unless you name one with
`--gateway-key-file`. That file seals the tokens it issues (AES-256-GCM); it is
not a key of the archive. Keep it private: replacing it signs every assistant
out. Beside it the gateway keeps `mcp-gateway.approvals` (the key file's name
with `.approvals`), private to you as well: the sign-ins it has approved and
which refresh token of each is the current one, sealed under the key file and
naming keys only by a digest. It is saved before each sign-in or refresh is
answered, so a restart neither revives a refresh token already used nor a
sign-in already revoked. If the file is lost, or does not open under the key
file, every refresh token issued before is refused and people sign in again;
it is never read as "everything allowed". Only one gateway may use a key
file at a time: a second one started on the same file is refused, since its
copy of the approvals would bring back a sign-in the first one ended. Standard error gets one line per request (the key's id, the method, the
tool and the outcome) and per sign-in, never a key, a token or a value.

In the assistant's settings, add a custom connector or remote MCP server with
the URL `https://mcp.example.org:8765/mcp`. A provider offers one of two ways
in, or both:

- **A fixed header.** Where the connector's settings take request headers,
  add `Authorization` with the value `Bearer ` followed by the masked key. No
  sign-in page is shown, and no `--redirect-uri` is needed. Where an
  organization's administrator enters the header for every member, every
  member works as that one key.
- **Sign-in (OAuth).** The assistant registers itself with the gateway and
  opens its approval page, where each person pastes their own masked key
  ([the approval page](#the-approval-page)). The gateway sends a person back
  only to a callback it was told about: start it with `--redirect-uri` and the
  exact callback address the provider publishes (repeat the flag for more
  than one). For ChatGPT that is
  `https://chatgpt.com/connector_platform_oauth_redirect`, or the address
  its settings page for the server shows, such as
  `https://chatgpt.com/connector/oauth/<id>`; for another provider, its
  documentation on custom connectors names it. Without `--redirect-uri`
  nobody can sign in, and the gateway says so when it starts.

```sh
nopacs mcp --server https://nopacs.internal:8443 --listen 0.0.0.0:8765 \
    --tls-cert /etc/nopacs-mcp/fullchain.pem --tls-key /etc/nopacs-mcp/privkey.pem \
    --public-url https://mcp.example.org:8765 \
    --redirect-uri https://chatgpt.com/connector_platform_oauth_redirect
```

### The approval page

The page names the client (a name the client chose, which proves nothing) and,
in large type, the site your browser goes to after you approve, such as
`chatgpt.com`. Deny if you did not just start connecting an
assistant, or if that is not your assistant's site. Otherwise paste a masked
key and approve. The gateway asks the archive who the key is and refuses a key
that is not masked, unless it was started with `--allow-unmasked`: the
assistant's provider is an outside service, and a key that is not masked can
read original patient values. The provider then gets an access token that
lasts an hour and a refresh token that lasts 30 days, never past the key's own
expiry. Each refresh token works once; one presented twice ends every token of
that approval. One key holds at most 32 sign-ins: a 33rd ends that key's
oldest, whose assistant then signs in again. At most 8 approvals of one key
may wait to be completed at once, and 4,096 sign-ins are kept in all; past
that a new sign-in is refused until older ones expire. The sign-in follows the MCP authorization rules: PKCE with
S256 only, a code good once for 60 seconds, the issuer in the answer, and
dynamic client registration limited to the callbacks given with
`--redirect-uri`.

## 4. Exposing the gateway

A provider's cloud must reach the gateway; the archive's API should never be
reachable from the internet. So:

- **Expose only the gateway's port.** Run it where the internet can reach it
  (a DMZ, a small virtual machine) and let only it reach the archive's API.
- **Use TLS** with a certificate a public authority signs: the providers check
  it. Without `--tls-cert` and `--tls-key` the gateway listens on a loopback
  address only, as the server does.
- **Allow only the providers' addresses** where they publish the ranges
  their connectors come from; check each provider's documentation for the
  current ranges.
- **Know the archive's limit on refused keys.** The archive counts the requests
  it refuses for their key by the address they come from, and blocks an
  address for `access.block-time` (15 minutes by default) after twice
  `access.failure-limit` (10 by default) in `access.failure-window` (a minute).
  Every request of the gateway comes from the gateway's address, so the
  gateway guards it for everyone:
  - it refuses a value that is not shaped like a key without asking the
    archive, and remembers for a minute a key the archive refused;
  - while it remembers a key the archive refused, it refuses that key's
    tokens itself, and when the archive has refused a key for ten minutes
    with no success between, it ends every sign-in made with that key, whose
    tokens then never reach the archive again. It waits because the archive
    answers a revoked key, a refused network and a blocked address the same
    way, on purpose, so a caller cannot learn which keys exist: a network
    rule set wrong for a few minutes, or another client on the gateway's
    address getting it blocked, refuses the assistants for that long and
    signs nobody out;
  - it lets the archive refuse at most `--lookup-budget` keys a minute (8 by
    default, from 2 to 1000), split in two halves: one for keys it does not
    know yet (new sign-ins and new bearer keys), of which one client address
    may spend half (an IPv6 address counts by its /64, as the archive counts
    it), and one for keys it knows (a token it issued, or a key that worked in
    the last hour).

  Past a half it answers `429` with `Retry-After` (on the endpoint, the
  approval page and the token endpoint) without asking the archive. The trade:
  someone who sends many made-up keys can hold off new sign-ins and new keys
  for a minute at a time, while the assistants already connected keep
  working; and when many keys with connected assistants are revoked at once,
  their refusals use up the other half until the gateway has refused each
  of them for ten minutes and ended its sign-ins: meanwhile an assistant
  whose check with the archive falls due (every 15 seconds) may be answered
  `429` too, for ten minutes or more, without the archive blocking the
  gateway. The
  archive has no setting that exempts one address from its count; if you
  raise `access.failure-limit`, you may raise `--lookup-budget` with it, and
  keep it below the limit.
- **Use masked keys**, one per person or assistant, with only the grants the
  assistant needs. The archive sees every call coming from the gateway's
  address, so a key's network rules (`nopacs key set --network`) name that
  address.
- **Revoke a key to cut an assistant off**: `nopacs key revoke <key-id>`. The
  gateway asks the archive about a key at least every 15 seconds and every
  tool call reaches the archive, so every token made from the key stops
  working at once; once its assistants have been refused for ten minutes,
  the gateway ends the key's sign-ins. To sign out every assistant, stop the gateway, remove its
  key file and start it again.
- **Browsers** send an `Origin` header, which the gateway refuses unless it is
  its own address or one given with `--allow-origin`; the providers' servers
  send none.

## Troubleshooting

| What you see | Why, and what to do |
|---|---|
| The gateway will not start: "without TLS is refused" | It listens on an address other machines reach. Give `--tls-cert` and `--tls-key`, or listen on `127.0.0.1`. |
| "give --public-url" | The gateway listens on all addresses and cannot know the one the providers reach. Give the `https://` address of the gateway as they see it. |
| The connector says it cannot reach the server | The provider's cloud cannot open the address: check the firewall, the port and that the certificate is valid for the name in `--public-url`. |
| "redirect URI ... is not one this gateway allows" | The provider's callback is not on the list. Start the gateway with `--redirect-uri` and the exact callback its settings show. |
| The approval page says the key is not masked | Make a masked key (`nopacs key create --masked`), grant it what the assistant needs, and paste that one. |
| The approval page says the archive does not accept the key | The key is unknown, expired, suspended or revoked, or the gateway reaches another archive than the one the key belongs to. |
| "this form was not sent from the page this gateway showed" | The page was open across a restart of the gateway, or cookies are blocked. Start the connection again from the assistant. |
| 401 with `invalid_token` after it worked | The access token expired and the provider will refresh it; or the key was revoked; or the gateway's key file was replaced, which signs everyone out. Connect again. |
| `429` with `Retry-After`, or "Too many keys were refused here lately" | Many keys the archive does not know were tried through the gateway in the last minute, so it stopped asking the archive to keep its own address from being blocked there. Wait the seconds it names. New keys and known keys have separate halves of the budget, so a flood of made-up keys does not hold back a key that worked in the last hour or a token the gateway issued. |
| "another nopacs mcp --listen uses the table of approvals" | A gateway already runs with this key file. Stop it, or give the new one its own `--gateway-key-file` (its assistants then sign in to it apart). |
| Every assistant must sign in again after a restart | The approvals file beside the gateway's key file was lost, could not be read, or the key file was replaced. |
| 403 `insufficient_scope` with a key sent as a header | The key is not masked. Use a masked key. |
| A tool call answers `PERMISSION_DENIED` | The key lacks a grant for that tenant or that change. Change its grants; the gateway passes the archive's refusals on unchanged. |
| A two-step change asks for a preview again | The confirm token expired after 5 minutes, or the gateway restarted between the preview and the approval. Preview it again. |

## What the assistant can do

| Tool | What it answers |
|---|---|
| `list_tenants` | The tenants the key can read, with their state |
| `list_patients` | A tenant's patients, with counts and sizes; by label prefix |
| `list_studies` | Studies of a patient or of the tenant; by label prefix, study dates or modality |
| `list_series` | Series of a study, a patient or the tenant; by modality or series description |
| `search` | Series, studies or patients that meet a [condition](searching.md), with a count or a facet |
| `search_attributes` | The fields a tenant's conditions can name |
| `series_metadata` | A series' DICOM header as archived, cut to the attributes named |
| `study_completion` | Whether a study has settled, and each arrival with what it brought ([study complete](study-complete.md)) |
| `list_jobs`, `get_job`, `job_report` | A tenant's jobs, one job, and a job's report |
| `export_search` | The rows of a search as a table ([export](export.md)), at most 1,000, without writing a file |
| `agent_guide` | The [agent guide](command-line.md) of the command line, to suggest a command a person can run |
| `manage_...`, `verify_audit`, `command_help` | The command line's configuration commands, each change previewed and confirmed ([below](#changing-things-through-the-assistant)) |

Every patient, study and series a tool answers carries its [stable id](../concepts/archive.md#stable-ids)
beside its labels. `list_studies` takes `patient_id`, `list_series` takes `patient_id` or
`study_id`, and `series_metadata` and `study_completion` take `id`, each instead of the
labels, so an assistant can keep a reference that survives a relabel.

Resources (what a host may attach to a conversation): `nopacs://guide/agent`,
`nopacs://guide/conditions` (how to write a condition) and
`nopacs://tenants/<tenant>/search-attributes`.

A list answers at most 200 rows (25 unless the assistant asks for more) and a
`nextPageToken` to read on. A refusal is a tool error that starts with the
server's reason word (`NOT_FOUND`, `PERMISSION_DENIED`, `INVALID_ARGUMENT`,
`HELD`, ...) and holds the request id, so the assistant can correct its call and
a person can find it in the audit log.

## What it will not do

- **Start with a key that is not masked**, or as the local operator on the
  local socket: it exits with code 3 and says how to make a masked key.
- **Show an original value.** The server answers a masked key with archived,
  de-identified values only: a search leaves out every series archived as
  received, and the metadata of such a series is refused. What the assistant
  reads is what the profile left.
- **Move data or choose where it goes.** There is no send, retrieve, transfer,
  download, link, header edit or batch delete tool, and the server refuses the
  masked key every change that chooses a destination (below).
- **Change anything other than what its preview showed.** Every change is a
  preview first and acts only on a second call with the preview's token. The
  token binds the change to its preview; it does not prove a person saw it,
  since the assistant gets the token with the preview and can make the second
  call alone. A person's approval comes from the host's own tool-approval
  prompt ([preview, then confirm](#preview-then-confirm)).
- **Flood the assistant.** One answer is at most 256 KiB of text; a longer page
  is cut, says so, and asks for a smaller limit. At most 4 requests run at once
  and 32 wait or run; each has `--timeout` (30 seconds unless set).

Standard output carries only the protocol. Standard error gets one line per
request (its method, the tool, the outcome and the time it took), never an
argument, a value or a confirm token; most hosts keep it in their log of the
server.

## Changing things through the assistant

The `manage_` tools run the configuration commands of the
[command line](command-line.md), each exactly as `nopacs` runs it, with the
key `nopacs mcp` was started with. There is one tool per kind of thing, and
its `action` is the command's own name:

| Tool | Commands |
|---|---|
| `manage_settings` | `setting get`, `list` (with `--definitions`: what each setting means, its default and bounds), `set`, `unset` |
| `manage_tenants` | `tenant create` (a key that is admin on the installation) |
| `manage_keys` | `key extend`, `revoke`, `set` (network rules, a certificate's SHA-256), of other masked keys; a masked key may revoke itself |
| `manage_grants` | `grant set`, `unset`, of other masked keys, within what the key may hand out and never admin |
| `manage_storages` | `storage test`, `delete`; `replica detach`, `verify`; `repair`; `switch`; `recall` |
| `manage_receivers` | `receiver create`, `update`, `delete` |
| `manage_peers` | `sender test`, `delete`; `node echo` |
| `manage_profiles` | `profile create`, `validate`, `describe`, `diff` |
| `manage_routes` | `route create`, `dry-run`, `explain` |
| `manage_retention` | `retention rule create`, `update`, `delete`; `retention clock`; `retention dispose`; `hold place`, `release` |
| `manage_quarantine` | `quarantine release`, `reject` (one file); `reception retry`, `discard` |
| `manage_corrections` | `correction delete` (one target), `relabel`, `replace`, `undo`, `purge` |
| `manage_jobs` | `job cancel`, `pause`, `resume`, `retry`, `scrub`, `rebuild`, `import`; `deid check`, `dry-run`; `search backfill` |
| `verify_audit` | `audit verify` |

A call names the command's arguments in `args`, in the order of its usage, and
its flags in `flags` by name without the dashes (`{"tenant": "lab1",
"quiet-period": "2m"}`); `command_help` answers a command's whole help. A
profile document or a routing rule set is given as text in `document`, never as
a file: no tool reads or writes a file of the assistant's computer, its
environment or its standard input, so the flags that would (`--file`,
`--credential-file`, `--map-csv`, `--out`, ...) are refused, as are `--yes`
and `--wait` and the connection's own flags. An argument or a value with a
control character (a line break, an escape) is refused, so the command line a
preview shows reads the same to a person and to a shell. A command runs with
none of the computer's environment variables.

### Preview, then confirm

A command that only reads (`setting list`, `storage test`, `profile validate`,
`route dry-run`, `audit verify`, ...) runs at once, as does a call with
`--dry-run`, `--preview`, `--validate` or `--test-only` (an add or a change the
server checks and tests, saving nothing, such as `receiver create ... --test-only`).
Any other call is made twice:

1. The first call changes nothing. It answers a **preview**: the exact command
   line the second call runs (its flags first, then `--` and its arguments,
   as `nopacs setting set --tenant=lab1 -- quota.warn 80%`), what the thing
   changed holds now (the receiver, the setting, the rule, the held file...)
   and, for each flag given, its value before (where it can be read) and
   after; where the command has a preview of the server's own
   (`correction delete --preview`, `recall --dry-run`, ...), what that says;
   and a `confirmToken`. For `correction delete` and `recall` the server's
   own token from that preview is kept with the `confirmToken` and the change
   carries it, so the server acts on exactly what was shown or refuses.
2. The assistant is told to show the preview to the person and to call again,
   with the same arguments and `confirm_token`, only once they approve. That
   call makes the change and answers what the command answers.

A token is good for one change, for 5 minutes, and only for exactly the
arguments it was issued for: a second use, other arguments, a token past its
time, or one from another run of `nopacs mcp` is refused with
`INVALID_ARGUMENT` and the assistant previews again. The token is an HMAC
under a key that each run of `nopacs mcp` draws at random and never writes
down. Where the server's two steps are the command's own (`retention
dispose`, `switch`), a call without `--confirm` answers the server's preview
and its token, and no `confirmToken`; the call with `--confirm` and that token
is then previewed (the server's preview shown again) and confirmed as any
other change. The tools' hints tell the host
which tools change things and which may remove or replace, so a host that asks
a person before each such call does.

The token binds the change to its preview: what is made is exactly what was
shown, or nothing. It is not a person's approval. The assistant receives the
token inside the preview, so nothing in `nopacs mcp` stops it from making the
second call on its own. A person approves each change only through the
assistant host's own prompt before a tool call: set the host to ask before
every call of a `manage_` tool, and do not let it approve them automatically.

### What a masked key is refused, and why

The server, not the tools, decides what the key may do; the tools never work
around it, and a refusal comes back as a tool error that starts with the
server's reason word and holds the request id. A masked key is held by a
service outside the site, which reads everything it is answered, so the server
refuses it:

- **whatever chooses where data goes**: adding or changing a storage or a
  sender, a node, any change of a webhook, attaching or filling a replica, a
  send job, a transfer, a move or merge of patients, a receiver that forwards
  (`--forward-to`), a Query/Retrieve, worklist or storage commitment block, a
  routing rule set with forward rules, and activating a rule set;
- **whatever answers or writes values that are not de-identified**: a value's
  code, a lookup import, a held header, a query of another node, a retrieve, a
  header edit, a re-run of a profile, pixel templates, a trial on a receiver;
- **acting in bulk**: a batch delete, a decision on many held files
  (`quarantine release --all`), resuming a batch delete;
- **whatever lets identified data into the archive**: a receiver that keeps
  files as received (`--as-received`) or has no profile, a change forced past
  a profile's trial (`receiver update --force`, `route create --activate
  --force`), a held file released through a profile the request names
  (`quarantine release --profile`), and the setting
  `receiver.allow-as-received`; a masked key may point a receiver only at a
  profile version a person's trial passed, or leave it where it is, and add
  one only with a version a person already chose; on a receiver that keeps
  files as received it may not turn it on or change its callers, AE title,
  storage, listening address, port, keys or import fields; and on any
  receiver it opens nothing to any caller, sets no naming rule with a plain
  placeholder, and sets, changes or clears no TLS;
- **lifting a delete's hold** (`correction allow`): data deleted because
  consent was withdrawn would arrive again;
- **power over people's keys**: changing a key that is not masked (its
  grants, rules, expiry, revocation), its own grants, rules and expiry, and
  giving admin to any key; a masked key may change other masked keys and
  revoke itself;
- **removing or restoring a tenant**: what a tenant holds is a person's to take away or bring back;
- the settings of quotas, the tenant's base profile and the worklist's
  retention, and those of network trust and key lifetimes, destinations and
  plain transport, the audit's and the events' retention, and the safeguards
  of retention, profile trials, scrubs and free space
  ([the full list](../concepts/security.md#keys-for-ai-agents-masked-keys)).

The tools also leave out, whatever the key: making or rotating a key (its
secret would be answered into the conversation), what only the local operator
may do (`key reinstate`, `tenant reclaim`), and what works on the assistant's
computer (`profile try` and `explain` of local files, exports, backups,
contexts). Each tool's description lists what it leaves to a person and why;
the program's own test fails when a command of the command line has neither a
tool nor a recorded reason.

## Audit

The server records every API call the assistant makes, as it records any key's:
the key's id, the method, the tenant and the outcome, with the masked flag on
the entry ([audit](../concepts/security.md)). A change is recorded with what it
changed, before and after, in the same transaction as the change; a preview
records only the reads it made (and the server's own preview, where there is
one). `nopacs audit list --tenant lab1 --key-id <key-id> --exclude-reads`
lists what an assistant changed in a tenant; the installation's log, without
`--tenant`, holds its calls that name no tenant and the refusals of its access
check. Reads and refusals are written in batches, so the newest may take a
moment to appear.

## The protocol

The server speaks both forms of MCP: the stateless revision 2026-07-28, where
each request carries its protocol version, and the revisions 2025-11-25,
2025-06-18, 2025-03-26 and 2024-11-05, which open with an `initialize`
handshake. A host of either kind works without configuration.

Over HTTP (`--listen`) each message is one POST to `/mcp`, answered with one
JSON object; a notification is answered `202`, and `GET` and `DELETE` are
answered `405`, since the gateway opens no event stream and keeps no session.
A request of the 2026-07-28 revision must carry the headers that mirror its
body (`MCP-Protocol-Version`, `Mcp-Method`, and `Mcp-Name` for a tool call or a
resource read); one whose headers differ is refused with `400`. A request of an
earlier revision is served by the version its `MCP-Protocol-Version` header
names, 2025-03-26 when it names none. The bounds are those of standard input:
a message of at most 1 MiB, 8 requests at once and 64 waiting or running
across every key, each within `--timeout`; one key may have at most 4 of them
running and 16 waiting or running, so one assistant cannot hold the others
back. `--public-url` is read without a default port (`:443` for https,
`:80` for http), as clients write the address.
