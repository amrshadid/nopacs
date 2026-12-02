# AI assistants over MCP

[Documentation index](../README.md) · [The command line](command-line.md) · [Searching a tenant](searching.md) · [The security model](../concepts/security.md)

`nopacs mcp` lets an AI assistant read the archive and help configure and run
it. It is a [Model Context Protocol](https://modelcontextprotocol.io) (MCP)
server that the assistant's host (a desktop chat application, a coding
assistant, an agent framework) starts as a program and talks to over its
standard input and output. The assistant can then list tenants, browse the
catalog, search, read a scan's header, see whether a session has settled,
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

## 2. Save a context for it

On the computer where the assistant's host runs:

```sh
nopacs context add lab1-assistant --server https://nopacs.example.org:8443 \
    --key-file ~/.nopacs/lab1-assistant.key
nopacs --context lab1-assistant whoami
```

`whoami` should show the key and its grant (`nopacs key show <key-id>`, run by
an administrator, says it is masked). The key stays in its file; the context
holds only the file's path ([contexts](command-line.md#contexts)).

## 3. Tell the host to start it

Most hosts take a JSON file that names each MCP server by the command that
starts it. For `nopacs`:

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

Use the full path of `nopacs`: a host does not always start programs with your
shell's `PATH`. A host that adds servers with a command takes the same command
line, `nopacs mcp --context lab1-assistant`. Without a context, name the key's
file, never the key: `"args": ["mcp", "--server",
"https://nopacs.example.org:8443", "--key-file",
"/home/you/.nopacs/lab1-assistant.key"]`, the file mode 0600. Do not put the
key itself in the host's file (as an `NOPACS_KEY` value in its `env`): that
file is often readable by other programs, copied into backups and shared, and
it would then hold the secret.

Restart the host. It lists the tools below; asking it "which tenants can you
see?" should make it call `list_tenants`.

## What the assistant can do

| Tool | What it answers |
|---|---|
| `list_tenants` | The tenants the key can read, with their state |
| `list_subjects` | A tenant's subjects, with counts and sizes; by label prefix |
| `list_sessions` | Sessions of a subject or of the tenant; by label prefix, study dates or modality |
| `list_scans` | Scans of a session, a subject or the tenant; by modality or series description |
| `search` | Scans, sessions or subjects that meet a [condition](searching.md), with a count or a facet |
| `search_attributes` | The fields a tenant's conditions can name |
| `scan_metadata` | A scan's DICOM header as archived, cut to the attributes named |
| `session_completion` | Whether a session has settled, and each arrival with what it brought ([study complete](study-complete.md)) |
| `list_jobs`, `get_job`, `job_report` | A tenant's jobs, one job, and a job's report |
| `export_search` | The rows of a search as a table ([export](export.md)), at most 1,000, without writing a file |
| `agent_guide` | The [agent guide](command-line.md) of the command line, to suggest a command a person can run |
| `manage_...`, `verify_audit`, `command_help` | The command line's configuration commands, each change previewed and confirmed ([below](#changing-things-through-the-assistant)) |

Every subject, session and scan a tool answers carries its [stable id](../concepts/archive.md#stable-ids)
beside its labels. `list_sessions` takes `subject_id`, `list_scans` takes `subject_id` or
`session_id`, and `scan_metadata` and `session_completion` take `id`, each instead of the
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
  de-identified values only: a search leaves out every scan archived as
  received, and the metadata of such a scan is refused. What the assistant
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
  send job, a transfer, a move or merge of subjects, a receiver that forwards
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
- **removing a tenant**, a loss only the host's operator can take back;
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
