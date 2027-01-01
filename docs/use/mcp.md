# AI assistants over MCP

<!-- description: Let an AI assistant read and help run nopacs over the Model Context Protocol, with identifying values masked before they reach it. -->

[Documentation index](../README.md) · [The command line](command-line.md) · [Searching a tenant](searching.md) · [The security model](../concepts/security.md)

`nopacs mcp` lets an AI assistant read the archive and help configure and run
it. It is a [Model Context Protocol](https://modelcontextprotocol.io) (MCP)
server. An assistant on your computer (a desktop chat application, a coding
assistant, an agent framework) starts it as a program and talks to it over its
standard input and output. An assistant in a browser connects instead from
its provider's cloud to `nopacs mcp --listen`, the same server over HTTPS
([the gateway](#3-an-assistant-in-a-browser-the-gateway)). The assistant can then list tenants, browse the
catalog, search, read a series' header, look at a series' images
([looking at images](#looking-at-images)), see whether a study has settled,
follow jobs and take the rows of a search, and answer a person's questions with
them; and, previewing each change first, change settings, receivers,
profiles, retention rules and the like
([changing things](#changing-things-through-the-assistant)). A person
approves each change only if the host asks before each tool call: set it to.

It runs only with a **masked key**: a key that is never answered a value
outside its de-identified form, and that the server refuses whatever chooses
where data goes ([masked keys](../concepts/security.md#keys-for-ai-agents-masked-keys)).
No tool retrieves or transfers data, or makes a key. One tool, `send_data`,
sends: only to a sender the tenant's setting `mask.send-to` lists for masked
keys, after a preview and a confirmation ([sending](sending.md#sending-with-a-masked-key)).
Two tools make a link to data, which works without a key until it expires or is
revoked: `manage_packages` makes a [download package](packages.md), whose link
fetches the chosen data, and `manage_study_links` makes a
[study link](study-links.md), which opens one study in an outside viewer. Each
writes its link to a new file private to you in `--links-dir`
and never answers it into the conversation. Besides that file, no tool reads
or writes a file of the assistant's computer outside the one folder you name
with `--folder` (inside it a disc is read and uploaded, and chosen data is
downloaded into a new subfolder, each only after you approve its plan). The assistant has exactly the
key's grants, and every call it makes is in the server's audit log under the
key.

**What the assistant reads goes to its model's vendor.** An assistant sends
what a tool answers to the model that writes its replies, and that model
usually runs at an outside company. A masked key keeps what it can read to
the de-identified archive; whether that vendor may see even de-identified
data is your site's decision and your agreement with the vendor, not
nopacs'. De-identified data can still point to a person
([what masking protects, and what it does not](#what-masking-protects-and-what-it-does-not)).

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

Then tell the host to start it. `nopacs mcp config` prints the entry in the
shape your host takes, with the full path of the `nopacs` you ran and the
context's name. It asks the server first and refuses a context whose key is not
masked, saying how to make one. It writes no file; you paste or run what it
prints:

| `--format` | What it prints | Where it usually goes |
|---|---|---|
| `servers-json` | `{"mcpServers": {"nopacs": {"type": "stdio", "command": ..., "args": [...]}}}` | the `mcpServers` object of a host's JSON settings file |
| `entry-json` | one server as an object with its `name`, `type`, `command` and `args` | a host's add-server command that takes the server as JSON |
| `toml` | a `[mcp_servers.nopacs]` table with `command` and `args` | a host's TOML settings file |
| `command` | the path and `mcp --context NAME`, shell-quoted | after a host's own add-server command, after its `--` |

```sh
nopacs mcp config --format servers-json --context lab1-assistant
```

```json
{
  "mcpServers": {
    "nopacs": {
      "args": ["mcp", "--context", "lab1-assistant"],
      "command": "/usr/local/bin/nopacs",
      "type": "stdio"
    }
  }
}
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
network rules, masking and audit apply as to any client. Two consequences: the
archive sees the gateway's address, not the assistant's, so the audit's "from
where" and a key's network rules name the gateway; and the TLS client
certificate of the gateway's own context, if it has one, is presented for
every assistant's key, so a key rule that asks for that certificate is met by
any of them. It needs only where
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
    signs nobody out (an installation's admin sees the block with `nopacs
    key blocks` and, once its cause is fixed, lifts it with `nopacs key
    unblock ADDRESS`);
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
| The assistant lists fewer tools than this page (no `view_images`) | The host runs an older `nopacs`. Find the command its configuration starts (the `command` of the server in the host's MCP configuration file), run that path with `version`, and replace the program if it is old. A host starts the program once and keeps it: quit the host entirely and open it again so it lists the tools anew. |
| Every call answers `UNAUTHENTICATED` | The key in the context's key file is unknown, expired, suspended or revoked, or was replaced. Run `nopacs --context NAME whoami` with the same context the host names. If it is refused, make a new masked key with the same grants (`nopacs key show <old-id>` lists them), save it over the old one with `nopacs context add NAME --server URL --key-stdin --replace` (it checks the key with the server before it saves anything), and restart the host. |
| The gateway will not start: "without TLS is refused" | It listens on an address other machines reach. Give `--tls-cert` and `--tls-key`, or listen on `127.0.0.1`. |
| "give --public-url" | The gateway listens on all addresses and cannot know the one the providers reach. Give the `https://` address of the gateway as they see it. |
| The connector says it cannot reach the server | The provider's cloud cannot open the address: check the firewall, the port and that the certificate is valid for the name in `--public-url`. |
| "redirect URI ... is not one this gateway allows" | The provider's callback is not on the list. Start the gateway with `--redirect-uri` and the exact callback its settings show. |
| The approval page says the key is not masked | Make a masked key (`nopacs key create --masked`), grant it what the assistant needs, and paste that one. |
| The approval page says the archive does not accept the key | The key is unknown, expired, suspended or revoked, or the gateway reaches another archive than the one the key belongs to. |
| "this form was not sent from the page this gateway showed" | The page was open across a restart of the gateway, or cookies are blocked. Start the connection again from the assistant. |
| 401 with `invalid_token` after it worked | The access token expired and the provider will refresh it; or the key was revoked; or the gateway's key file was replaced, which signs everyone out. Connect again. |
| `429` with `Retry-After`, or "Too many keys were refused here lately" | Many keys the archive does not know were tried through the gateway in the last minute, so it stopped asking the archive to keep its own address from being blocked there. Wait the seconds it names. New keys and known keys have separate halves of the budget, so a flood of made-up keys does not hold back a key that worked in the last hour or a token the gateway issued. |
| "another nopacs mcp --listen, or a nopacs mcp rotate-key, uses the table of approvals" | A gateway already runs with this key file, or its key file is being rotated. Stop the gateway or wait for the rotation to end, or give the new one its own `--gateway-key-file` (its assistants then sign in to it apart). |
| Every assistant must sign in again after a restart | The approvals file beside the gateway's key file was lost, could not be read, or the key file was replaced. |
| 403 `insufficient_scope` with a key sent as a header | The key is not masked. Use a masked key. |
| A tool call answers `PERMISSION_DENIED` | The key lacks a grant for that tenant or that change. Change its grants; the gateway passes the archive's refusals on unchanged. |
| A two-step change asks for a preview again | The confirm token expired after 5 minutes, or the gateway restarted between the preview and the approval. Preview it again. |

## What the assistant can do

Each tool's description says what it does, when to use it, which tool to call
before it and after it, and the command of the command line it matches, so an
assistant needs nothing but the tool list to choose. The table is the same
list.

| Tool | What it answers | Command line |
|---|---|---|
| `list_tenants` | The tenants the key can read, with their state | `nopacs tenant list` |
| `list_patients` | A tenant's patients, with counts and sizes; by label prefix | `nopacs catalog patients` |
| `list_studies` | Studies of a patient or of the tenant; by label prefix, study dates or modality | `nopacs catalog studies` |
| `list_series` | Series of a study, a patient or the tenant; by modality, series description or having no defacing record | `nopacs catalog series` |
| `search` | Series, studies, patients or [instances](searching.md#instances) that meet a [condition](searching.md), with a count, a facet or an [order](searching.md#ordering), or a [saved search](searching.md#saved-searches) by name | `nopacs search` |
| `search_attributes` | The fields a tenant's conditions can name, and which of them sort; the attributes of an instance row and whether the instance rows are built (`instanceAttributes`) | `nopacs search attributes` |
| `saved_searches` | A tenant's [saved searches](searching.md#saved-searches): list, show, keep and remove (each change previewed and confirmed); `search` runs one with `saved_search` | `nopacs search save`, `search saved`, `search unsave` |
| `read_topics` | A patient's, study's or series' [topics](searching.md#topics) (view `row`), and the topic names in use with how many rows hold each (view `names`) | `nopacs topic show`, `topic list` |
| `add_topics`, `remove_topics`, `change_topics_by_search` | Put topics on a row, take them off, or change them on every row a search finds (each change previewed and confirmed) | `nopacs topic add`, `topic remove`, `topic change` |
| `series_metadata` | A series' DICOM header as archived, cut to the attributes named | `nopacs series show --metadata` |
| `study_completion` | Whether a study has settled, and each arrival with what it brought ([study complete](study-complete.md)) | `nopacs study ingest` |
| `show_record` | One patient, study or series (view `patient`, `study`, `series`) | `nopacs patient show`, `study show`, `series show` |
| `job_details` | What a job did: its failures, files, units and findings (views `failures`, `files`, `units`, `finding`, `findings`) | `nopacs job failures`, `job files`, `job units`, `job finding`, `job findings` |
| `read_storage` | The storages and their replicas: list, show, status | `nopacs storage list`, `storage show`, `storage status`, `replica list` |
| `read_endpoints` | Receivers (and their naming presets), senders, nodes, webhooks (and their deliveries), transfers and worklists: list and show | `nopacs receiver list`, `receiver show`, `receiver naming presets`, `sender list`, `sender show`, `node list`, `node show`, `webhook list`, `webhook show`, `webhook deliveries`, `transfer list`, `transfer show`, `transfer provenance`, `worklist list`, `worklist show` |
| `read_profiles` | De-identification profiles, their bases, versions, exports, lookups and templates, and the coverage of a profile | `nopacs profile list`, `profile show`, `profile bases`, `profile versions`, `profile export`, `profile lookup list`, `deid template list`, `deid coverage` |
| `read_routes` | A tenant's routes: list, get, hits, export | `nopacs route list`, `route get`, `route hits`, `route export` |
| `read_access` | Keys, grants and who the key is, and the addresses and keys blocked for failed calls | `nopacs key list`, `key show`, `key blocks`, `grant list`, `whoami` |
| `read_audit` | The audit entries, their checkpoints and the public key that signs them | `nopacs audit list`, `audit checkpoints`, `audit public-key` |
| `read_retention` | Retention rules, what is due, and the holds | `nopacs retention rule list`, `retention rule show`, `retention due`, `hold list`, `hold show` |
| `read_held` | What is held back: quarantined files, receptions, corrections (and their batch targets) and rejection notes | `nopacs quarantine list`, `quarantine show`, `reception list`, `reception show`, `correction list`, `correction show`, `correction batch-targets`, `rejection list`, `rejection show` |
| `read_tenant` | A tenant, its status, the server's health and version | `nopacs tenant show`, `tenant status`, `health`, `version` |
| `contexts` | The contexts on this computer: list, check, use (a switch is previewed and confirmed); never a key or a path of a key file | `nopacs context list`, `context show`, `context use` |
| `key_request_status` | Whether a key requested from this computer has been approved | `nopacs key request status` |
| `view_images` | Look at a series: mode `sheet` (many images tiled into one picture, each tile labeled; [below](#looking-at-images)), `series` (every image in order, a page at a time), `instance` (one image at up to 1,024 pixels) or `attributes` (every archived attribute of an instance, with the functional groups of the frames asked) | none: the program and a viewer show images (`nopacs series show --metadata` reads the header) |
| `list_jobs`, `get_job`, `job_report` | A tenant's jobs, one job, and a job's report | `nopacs job list`, `job show`, `job report` |
| `dicomdir_tree`, `upload_selection` | A disc's DICOMDIR tree, and the upload of a disc or of chosen records of it, inside the folder the server was started with ([below](#bringing-in-a-disc)) | `nopacs upload TENANT PATH --tree`, `nopacs upload TENANT PATH --select` |
| `upload_files` | The plan of an upload of a plain folder's DICOM files, or a subfolder's, inside the folder the server was started with (counts only), then the upload through a STOW-RS receiver; no link is followed | `nopacs upload` |
| `download_data` | The plan of a download, then the files, checked, in a new subfolder of the folder the server was started with ([below](#taking-data-to-this-computer)) | `nopacs dataset download` |
| `send_data` | The plan of a send to a sender the tenant lists for masked keys (`mask.send-to`), then one send job per target; previewed, confirmed, and asked of the person where the client can ask ([sending](sending.md#sending-with-a-masked-key)) | `nopacs job create` |
| `export_search` | The rows of a search as a table ([export](export.md)), at any level (instances too), in an order if one is given, at most 1,000, without writing a file | `nopacs search export` |
| `agent_guide` | The [agent guide](command-line.md) of the command line, to suggest a command a person can run | `nopacs agent-guide` |
| `command_help` | The full help of a command a `manage_` tool runs | `nopacs COMMAND --help` |
| `manage_settings`, `manage_tenants`, `manage_keys`, `manage_grants`, `manage_storages`, `manage_receivers`, `manage_peers`, `manage_profiles`, `manage_routes`, `manage_retention`, `manage_quarantine`, `manage_corrections`, `manage_jobs`, `manage_packages`, `manage_study_links`, `manage_prepared`, `manage_datasets`, `verify_audit` | The command line's configuration commands, each change previewed and confirmed ([below](#changing-things-through-the-assistant)); each action is a command, named in the tool's description | the commands of `setting`, `tenant`, `key`, `grant`, `storage`, `replica`, `receiver`, `sender`, `node`, `profile`, `route`, `retention`, `hold`, `quarantine`, `reception`, `correction`, `job`, `dataset package`, `study link`, `prepared patient`, `prepared study`, `dataset snapshot`, `audit verify` |

### Commands no tool runs

Every command of the command line has a tool or a reason it has none; the
program's own test fails when a command has neither. For a command with no
tool, the assistant is not left silent: `command_help` and the agent guide
(`nopacs://guide/agent`) answer with the exact command line for the person to
run and the reason, and a call that the archive refuses a masked key answers
the refusal with the same line. When an answer carries a `maskNotice`, the
instructions tell the assistant to pass it on to the person.

| Reason | Commands |
|---|---|
| Works on this computer, not on the archive | `audit export`, `backup create`, `context add`, `context remove`, `dataset check`, `key request`, `licenses`, `mcp`, `mcp config`, `profile edit`, `profile explain`, `profile try`, `receiver naming test`, `tenant export` |
| Chooses a destination (the archive refuses it to every masked key) | `correction merge`, `correction move`, `node create`, `node delete`, `node update`, `replica attach`, `replica backfill`, `route activate`, `sender create`, `sender update`, `storage create`, `storage update`, `transfer create`, `webhook create`, `webhook delete`, `webhook pause`, `webhook resume`, `webhook rotate`, `webhook skip`, `webhook test`, `webhook update` |
| Answers or writes values that are not de-identified | `correction edit`, `deid code`, `node query`, `node retrieve`, `profile lookup import`, `worklist cancel`, `worklist create`, `worklist update` |
| Answers a secret shown once | `key create`, `key rotate` |
| Acts in bulk | `correction delete-batch`, `retention dispose` |
| Refused to masked keys by the archive | `correction allow`, `deid rerun`, `deid template create`, `deid template delete`, `deid template import`, `deid template update`, `key approve`, `key refuse`, `key requests`, `key unblock`, `receiver try-profile`, `rejection undo`, `search attribute add`, `search attribute remove`, `tenant delete`, `tenant restore` |
| Moves data itself | `search export` (its rows are the tool `export_search`), `series link`, `upload` (the disc tools above) |
| Only the local operator may do it | `key reinstate`, `tenant reclaim` |
| Follows a stream | `job watch`, `tenant watch` (`get_job` and `read_tenant` answer the same state once) |

### Tasks

Four tasks, each end to end, are written once and served three ways: the first
line of each in the server's instructions, the whole in the `nopacs://guide/agent`
resource, and one prompt of the same name a host offers a person:

| Prompt | The tools, in order |
|---|---|
| `find_data` | `list_tenants`, `search_attributes`, `search` (the condition language in `nopacs://guide/conditions`), `series_metadata`, `study_completion` |
| `take_data_to_this_computer` | `search` or the list tools, `download_data` for the plan, `download_data` again with its token, or `manage_packages` for a link |
| `bring_data_in` | `dicomdir_tree`, `upload_selection` for the plan, `upload_selection` again with its token, `study_completion`, `list_studies` |
| `see_what_happened` | `study_completion`, `list_jobs`, `get_job`, `job_report`, `verify_audit` |

`tour` and `explain_masking` are the two older prompts. The program's own test
fails when a task names a tool that does not exist, or a tool's description
names no command and no tool to call next.

Tools whose answer is a JSON object declare an `outputSchema` and answer the
same JSON as `structuredContent` beside the text, so a host can read either;
the text is cleaned of hidden characters and cut as before, and the structured
part is made from the cleaned text. The tools that answer text (`agent_guide`,
`command_help`) or pictures declare none.

A search at the `instance` level answers each file's labels, SOP Instance UID, SOP Class
UID, Instance Number and size under `instances`; its rows are built first (a search
before then is refused and says so, and `search_attributes` shows their state). The
assistant lists and exports what a search found; to copy it to the computer it
calls `download_data` with the same condition and `level`
([below](#taking-data-to-this-computer)), and a set past that tool's bound is
the person's to run with `nopacs dataset download --search ... --level instance`,
or by piping `search --refs` into `dataset download --refs-file -`.

Every patient, study and series a tool answers carries its [stable id](../concepts/archive.md#stable-ids)
beside its labels. `list_studies` takes `patient_id`, `list_series` takes `patient_id` or
`study_id`, and `series_metadata` and `study_completion` take `id`, each instead of the
labels, so an assistant can keep a reference that survives a relabel. The four
image tools take the series the same way, by its three labels or its `id`.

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
- **Move data or choose where it goes.** There is no retrieve, transfer,
  header edit or batch delete tool. The one send, `send_data`, goes only to
  a sender a person listed in `mask.send-to` (empty by default, so nowhere),
  never to one marked allow-identified, and is previewed and confirmed (a
  download goes only into a new
  subfolder of the folder you started the server with, after you approve its
  plan), and the server refuses the
  masked key every change that chooses a destination (below). A download
  package's link, which `manage_packages` makes, fetches data without a key,
  and a study link, which `manage_study_links` makes, opens one study in a
  viewer; each is written to a private file in `--links-dir` and never reaches
  the assistant, so whoever you give that file to is who can read.
- **Change anything other than what its preview showed.** Every change is a
  preview first and acts only on a second call with the preview's token. The
  token binds the change to its preview; it does not prove a person saw it,
  since the assistant gets the token with the preview and can make the second
  call alone. A person's approval comes from the host's own tool-approval
  prompt ([preview, then confirm](#preview-then-confirm)).
- **Show pixels that may carry a name or a face.** A picture is drawn only
  of an instance whose pixels the archive knows free of burned-in text, and
  of a head only once defaced, unless an administrator of the installation
  allowed it ([below](#what-the-assistant-is-shown)).
- **Flood the assistant.** One answer is at most 256 KiB of text and 8 MiB of
  pictures (as sent, base64); a longer page of rows is cut, says so, and asks
  for a smaller limit, and an answer of pictures past its bound is refused
  whole with how to ask for less. At most 4 requests run at once
  and 32 wait or run; each has `--timeout` (30 seconds unless set), but
  `download_data` and `upload_selection`, which move at most 2,000 files and
  1 GiB and run for at most 10 minutes.

**The masking holds only for what goes through `nopacs mcp`.** An assistant
that can also run commands or read files on the computer (a coding assistant,
an agent with shell or file tools) can read another key file of the same user
or run `nopacs` with another context, and see what that key sees. Give such
an assistant no shell or file access under an account that holds an unmasked
key or context: run it as another user or in a sandbox, or keep only masked
contexts on that computer.

Standard output carries only the protocol. Standard error gets one line per
request (its method, the tool, the outcome and the time it took), never an
argument, a value or a confirm token; most hosts keep it in their log of the
server.

## What masking protects, and what it does not

Masking is enforced by the server for every client, not by the assistant,
and `internal/leaktest` checks it: the test seeds unmistakable identifiers,
drives every surface a masked key can reach (the API, DICOMweb, downloads,
the command line, the server's log, the audit, events) and fails if any of
them shows an original value, as it was or changed.

It protects against:

- **An original value reaching the assistant through nopacs**, and so its
  host and its model's vendor.
- **A confused or manipulated assistant moving data.** No tool retrieves, the
  one send goes only to a sender a person listed in `mask.send-to` and only
  what is archived de-identified, a download writes only inside the folder you
  named, a package's link is written to a private file in `--links-dir` and
  never answered, and the server refuses a masked key everything that chooses
  a destination. Data cannot be sent anywhere a person did not list,
  whatever the assistant is told; a package's link leaves your computer only
  if you pass its file on.
- **Bulk or irreversible acts**: batch deletes, lifting a delete's hold,
  changes to keys, administrator grants.
- **Names burned into pixels**: an image's pixels reach a masked key only
  when the archive knows them clean
  ([what the assistant is shown](#what-the-assistant-is-shown)), however the
  key asks for them: a picture the server draws, or the file as stored.
- **Faces**: a head MR or CT, or a rendering of a head, reaches a masked key
  only once its face was removed by [defacing](defacing.md), unless an
  administrator of the installation set `deface.masked-pictures` for the
  tenant.
- **Use nobody sees**: every call is in the audit under the key, marked
  masked, and revoking the key stops it.

It does not protect against:

- **What the vendor does with de-identified data.** That is the site's
  choice and agreement.
- **Re-identification of de-identified data.** Dates, rare findings and free
  text a profile keeps can point to a person. The assistant sees what the
  profile left.
- **What the judgment of pixels believes.** The rules below read the
  archived header: a device's Burned In Annotation NO and a defacing record
  that arrived with the file are believed as they are archived. An image they
  clear is given to a masked key as stored, by every route, so keep the
  assistant's key inside the MCP server and give it to nothing else.
- **Instances without pixels.** An encapsulated PDF or CDA document, a
  structured report or another instance with no Pixel Data is given to a
  masked key as stored, unless it holds an overlay or an icon (below). Only
  the de-identification check, which reads its values when it is received,
  judges it. Text drawn into a scanned page inside a PDF is not read.
- **What a sender sends.** A send to a sender named in `mask.send-to` is
  judged by how the instance was archived (de-identified, or as received),
  not by this judgment of pixels: an image a masked key is refused here can
  still go to that sender.
- **Faces where a person allowed them.** With `deface.masked-pictures` set,
  the image tools draw head series that keep their face. Defacing also leaves
  the ears' and the brain's shape where its mask does not reach
  ([what defacing cannot promise](defacing.md#what-defacing-cannot-promise)).
  `view_images` in mode `attributes` answers a head's archived header either
  way: it holds no picture.
- **Instructions hidden in the data.** A study description, a report's text
  or an encapsulated document is text from outside, and a model may obey it
  as if it were an instruction (prompt injection). nopacs answers such text
  marked as data and cut to a bound, and sends nowhere a person did not list, whatever it says; but
  if the same assistant also has a web, mail or shell tool, injected text
  can make it send what it read elsewhere. Give the assistant no tool that
  sends data out in the same session, and keep the host's approval of each
  tool call on.
- **Other keys on the same computer**, through shell or file access (above).
- **A key that may both send files in and read**: it can test a guess by
  sending a file that holds the guessed value and reading what the archive
  made of it. Give an assistant's key no grant to send files in.

## Looking at images

The assistant can look at a series as a person at a viewer would: the whole
volume first, then the images it wants at full size. Every picture is drawn by
the server's own rendering service (WADO-RS rendered resources) from the
archived, de-identified file, and every request is in the audit log under the
key.

| Mode of `view_images` | Use it to |
|---|---|
| `sheet` | See a whole volume in a few pictures: up to 64 tiles of 128 pixels in a sheet of 1,024 (100 tiles at most, tile sizes from 64 to 256), in order, each tile labeled in yellow with its instance number (a series of single-frame files), its frame number (one multi-frame file) or both as `instance:frame`. The text lists each tile's image number and place. |
| `series` | Read every image in order, a page at a time: `count` images (8 unless asked, 50 at most) of `size` pixels (512 unless asked, 1,024 at most), the page ending early before its pictures pass 5 MiB. Each answer says `nextStart` until `complete` is true. |
| `instance` | See one image at up to 1,024 pixels, by its `image` number, or by its instance's `position` and `frame` (the middle instance and its middle frame unless asked). |
| `attributes` | Read every archived attribute of an instance, and for an enhanced multi-frame file the Shared and Per-frame Functional Groups (each frame's position, orientation, sequence and timing) of `frame_count` frames from `frame`. |

A series is ordered the same way by every tool: its instances by Instance
Number (those without one last), then each instance's frames. An image's
number is its place in that order, so a series of 300 single-frame files and
one enhanced file of 300 frames both have images 1 to 300. Each image comes
with its instance position and number, its frame, and its slice location or
image position; each answer with the series' technique as archived: modality,
series description, body part, image type, and for MR the scanning sequence,
sequence variant, repetition, echo and inversion times, flip angle and field
strength, for CT the kVp and kernel, with slice thickness, pixel spacing,
frame count, rows and columns. An image is drawn at its own size or smaller,
never enlarged; `window` takes a preset (`brain`, `subdural`, `soft_tissue`,
`mediastinum`, `lung`, `liver`, `bone`, in Hounsfield units for CT) or
`window_center` with `window_width`, and keeps the image's own window unless
given.

A conversation, with a T1-weighted MR series:

> **Person:** Is series 3 of pat-01's first study T1-weighted? Anything odd in
> it?
>
> **Assistant** calls `list_series` for pat-01, then `view_images` (mode `sheet`) for series
> 3: one sheet of 24 tiles labeled 1 to 24, and the technique: MR, SE, TR 500,
> TE 12.
>
> **Assistant:** It is T1-weighted: a spin echo with a short TR (500 ms) and a
> short TE (12 ms), and fat and white matter are bright on the sheet. Slices
> 11 to 14 show a bright area by the left lateral ventricle; I looked closer.
>
> **Assistant** calls `view_images` (mode `instance`) with `image` 12: one picture of 256
> pixels, its slice location 42.5.
>
> **Assistant:** On slice 12 it is a rounded bright area of about 1 cm. This
> is a description of the pictures, not a reading: a radiologist should look
> at the series.

### What the assistant is shown

A picture shows whatever text is burned into the pixels, and no header rule
removes it, so the server gives a masked key an image's pixels only when the
archive knows them clean, by the rules it already keeps. The same rules hold
on every route that hands out pixels: the rendered and thumbnail resources
the image tools use, and a DICOMweb retrieve of an instance, a series or a
study, its frames and its bulk data, a download of the instance or a link to
it, a `ReadFiles` stream and a package. A retrieve of several instances leaves
out those refused, answers 206 with a `Warning` that says so, and is refused
with the first one's reason when it leaves nothing; a package names them in its
list of what was left out; a `ReadFiles` stream and a page of download links,
which cannot say an instance was left out, are refused whole with the reason,
as a request for one instance is. An image is given only when:

- the instance was archived through a de-identifying receiver (or a re-run),
  never as received: a series archived as received is refused before any
  picture is asked for, as its metadata is;
- no pixel rule let it through at risk by accepting it as received;
- its archived header is not at risk of burned-in text by the same judgment a
  reception holds images by: Burned In Annotation (0028,0301) YES, a secondary
  capture, an ultrasound or another modality or SOP class commonly drawn on
  without Burned In Annotation NO, or a slide's label or overview. An image a
  redact rule or a pixel template filled records Burned In Annotation NO and is
  shown; one a detector filled keeps its header as received, since a detector
  can miss, and is not;
- its Image Type (0008,0008) does not name a picture of a screen or a page
  (SCREEN SAVE, SCREEN CAPTURE, DOSE INFO, DOSE REPORT or REPORT) without
  Burned In Annotation NO. A scanner stores its screen saves and dose pages
  under its own SOP class, with the person's name on them, so this rule is
  stricter than a reception's: such images are still archived and sent as
  before, and only refused to a masked key;
- it is not an image that may show a face and was never defaced. An MR or
  CT image whose Body Part Examined (0018,0015) names the head or the neck,
  a part scanned with the head in view (CSPINE, SPINE, WHOLEBODY), or no part
  nopacs knows, and a rendering of the head (no Modality, or OT
  or SC, with Body Part Examined naming the head or the neck), is drawn
  only when its record says the
  face was removed (code 113102 in De-identification Method Code Sequence
  (0012,0064), which [defacing](defacing.md) writes), or when an
  administrator of the installation set `deface.masked-pictures` to `true`
  for the tenant, which then allows such images on every route. A slice through a head shows a profile, and a sheet of
  slices can be stacked again into the face's shape, which a person can be
  recognized by. A series whose body part names another part (CHEST, KNEE)
  is drawn, unless defacing recorded that a head is, or may be, in it and was
  not defaced. The record is believed as it is archived: a file that
  arrives already carrying code 113102, kept by a profile that keeps that
  sequence, is drawn, as a device's Burned In Annotation NO is believed.

An MR or CT image of another part of the body, or of a head defaced, is
shown, a reconstruction typed `DERIVED\SECONDARY` (an MPR, a MIP) too.
Anything else is refused, the tool
error naming the reason and what an administrator can do (fill the text with
a redact rule or a pixel template for the device and run de-identification
of the pixels again, `nopacs deid rerun --pixels`; for a head, turn on
defacing or allow its pictures), and no pixels. An image whose archived header
cannot be read to judge it is refused too. When the
archived header holds no Burned In Annotation at all, because a profile that
keeps only the attributes it names dropped it, the refusal says so and
suggests keeping (0028,0301) in the profile, where the device records NO.

An overlay is a plane of bits a viewer draws over the image, and a device
can write text there. A picture drawn for a masked key leaves every overlay
out. The file as stored keeps it, so a route that hands out the stored
pixels (a retrieve, frames, bulk data, a download, a link, a `ReadFiles`
stream, a package) refuses an instance whose archived header keeps Overlay
Data (60xx,3000), or an overlay embedded in the samples' unused bits. It
also refuses one that holds an Icon Image Sequence (0088,0200), a small copy
of an image with pixels of its own. This holds for an instance with no Pixel
Data too, such as a presentation state or a standalone overlay. The basic
profile removes overlays, and the pipeline removes every icon. A masked
key's metadata leaves out Overlay Data and the Icon Image Sequence, in a
sequence's item too.

A masked key's package is judged again each time a part is fetched, with
the tenant's settings as they are then. A package planned while
`deface.masked-pictures` was on, fetched after it was turned off, is refused
with the reason: its bytes and its list of files were fixed when it was
planned, so a member cannot be dropped from it. Make a new package, which
leaves such instances out and lists them. A link to one instance is judged
at its fetch the same way.

The text of `view_images` in its modes `series`, `instance` and `sheet` holds labels,
positions and technique values, never a UID. `view_images` in mode `attributes` answers every
archived attribute, so it holds the archived UIDs, which the de-identifying
profile replaced (the same values a masked key's DICOMweb metadata answers),
never the UIDs the archive received.

### How much is read

The tools list a series with one search of its instances, which answers only
the few attributes they show (Instance Number, Number of Frames, rows and
columns, slice location and position, and the technique above), so a call
reads a light summary of each instance and no whole header. A multi-frame
instance's header is read whole only for the images a call shows, for its
frames' positions; a header the archive answers as too long for its metadata
(past 1 MiB, as an enhanced file of a few thousand frames is) still gives its
frame count through the search, and its images say that their positions are
not shown. A series is at most 10,000 images, frames of every instance
together: a larger one, or an instance whose Number of Frames claims more, is
refused with the bound before any picture is asked for. An instance whose
frame count the archive's answer does not give is shown as one image, and
the series is then never called complete, with the reason. Pictures are asked
for in batches no larger than a page can deliver, so the server draws, and
records as viewed, only what the assistant is shown; an answer of the server
past 32 MiB is refused with how to ask for less.

## Bringing in a disc

A person with a disc (a CD copied to disk, a USB stick, a folder
`nopacs download --layout media` made) can ask the assistant to bring all of it, or
only some patients, studies or series, into a tenant. The server is started with
the one folder the assistant may read a disc from:

```sh
nopacs mcp --context lab1-assistant --folder /home/you/discs
```

The folder is opened once, when the server starts, and every disc is read
through that open folder: a link or a junction put at its path, or inside it,
later cannot lead out of it. A `path` with `..`, an absolute path, and a `path`
that passes through a symbolic link or a junction are refused, and the refusals
name no path of the computer. The gateway (`--listen`) refuses `--folder`, since
it serves assistants from other machines.

Two tools do it:

| Tool | What it does |
|---|---|
| `dicomdir_tree` | Reads the DICOMDIR of the folder named by `path` (relative to `--folder`) and answers its patients, studies and series: each with its handle (`P1`, `P1.ST2`, `P1.ST2.SE3`), its modality (a defined term of PS3.3 C.7.3.1.1.1, or `other`), how many image records, files and bytes it covers, and counts of what is wrong: files the disc lacks, File IDs PS3.10 8.5 does not allow, links, records not in use or nested too deep, DICOM files the index does not name. Reads only. |
| `upload_selection` | Uploads the disc, or the records `select` names by their handles, through a STOW-RS receiver of the tenant that lists the key and de-identifies. The first call answers the plan (each study by the handles of the disc's studies its files belong to, its modalities, series, files and size, and what is left out, counted by reason) and a token, and sends nothing; the token is bound to each file's path, size and time of change, so a disc changed in between asks for a new preview. The second call, with `confirm_token`, sends and answers how many files the server took and the receptions the upload opened, as they stood just after the send: their ids, steps, counts and, once filed, the patient and study labels. At most 2,000 files and 1 GiB a call: more is the person's to run with `nopacs upload`. |

Neither tool answers a patient name, a patient ID, a description, a UID, a date,
a file name or a path of the disc. A disc is identified data: its index and its
files hold the patient's own values, its original UIDs and dates are what a
masked key is never answered elsewhere, and a field that claims to be a date or
a code can carry a birth date or a record number; what an assistant reads goes
to its model's provider. They answer handles, defined modalities, counts and
sizes. The person, who has the disc, sees the tree with its UIDs and study dates
with `nopacs upload TENANT PATH --tree`. A masked key may upload only through a
receiver that de-identifies, as on the command line
([uploading](uploading.md#a-disc-and-its-dicomdir)).

The flow an assistant is told: `dicomdir_tree`, ask the person which records to
bring in, `upload_selection` for the plan, show it, call again with the token only
after the person approves, then follow each reception it answers: once the
archive has filed it, `study_completion` with its patient and study labels reads
its arrivals (`list_studies` lists the studies once filed).

## Taking data to this computer

`download_data` copies archived DICOM files, byte for byte, into a new
subfolder of the same folder `--folder` names (the folder is opened once at
start, as for a disc). It does what `nopacs dataset download` does for the key
it runs as: a masked key downloads the instances archived de-identified, and
every file is checked against the SHA-256 the archive announced as it arrives.

- **The set** is `refs` (`patient`, `patient/study`, `patient/study/series` or an
  instance, by label), or `search` (a condition, with `level`), never both;
  `exclude` takes parts out. `layout` is `plain` (the default), `bagit`,
  `media` (a DICOM file-set with its DICOMDIR) or `bagit,media`.
- **Two calls.** The first answers the plan (patients, studies, series, files,
  bytes, the new subfolder's name) and a single-use token, and writes nothing.
  The second, with `confirm_token` and the same arguments, downloads. The
  token is bound to the tenant, the subfolder's name, the layout and the set
  as asked; the plan it showed (each file's place and announced SHA-256, the
  counts and bytes, and a search's rows) is kept with it, and the second call
  lists the set once and downloads only if it is that plan again. A set that
  changed in between is refused before any file is kept, and asks for a new
  plan. Without `name`, the plan picks one with a random part, so the same
  set asked for twice gets two names; leave `name` out of the second call too.
- **Bounds.** At most 2,000 files and 1 GiB a call, in at most 10 minutes
  (whatever `--timeout` says); a search is read no further than its 2,001st
  row. When the host asks for progress (MCP's `progressToken`), the call sends
  `notifications/progress` about once a second, bytes done against the plan's.
  More is the person's to run with `nopacs dataset download`, which resumes and
  shows progress.
- **Where it writes.** The subfolder must not exist (a symbolic link put at its
  name is refused, before and after the plan). The files are fetched and
  checked into a hidden folder, `.nopacs-download-` and a random part, made
  inside the folder through the folder opened at start, then renamed to the
  subfolder's name only once every file is whole: a subfolder made here is
  whole or absent, for every layout. On any failure (a file that does not
  match, a stop, a DICOMDIR that cannot be made) the hidden folder is removed,
  nothing is kept, and the answer says how many files failed. A hidden folder
  left by a server that was killed is removed by the next call once it is
  older than the 10 minutes a call may run. Names are 1 to 64 letters, digits,
  `.`, `_` and `-`, beginning and ending with a letter or digit, and never a
  device name of Windows (`CON`, `NUL`, `COM1` and the like, with any
  extension), on every system. A search's frozen-set file is not kept.
- **What the answer holds.** The subfolder's name inside the folder, the counts
  (files, and the files and bytes written), and what to tell the person: never
  a path of the computer, a file name or an instance ID; a refusal of the
  file-set's index or a damaged file is said in counts only. Without
  `--folder` the tool answers that it writes no file.

For a link a platform or another person fetches instead of a copy here,
`manage_packages` makes a [download package](packages.md); its link is written
to a private file and never answered.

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
| `manage_retention` | `retention rule create`, `update`, `delete`; `retention clock`; `hold place`, `release` |
| `manage_quarantine` | `quarantine release`, `reject` (one file); `reception retry`, `discard` |
| `manage_corrections` | `correction delete` (one target), `relabel`, `replace`, `undo`, `purge` |
| `manage_packages` | `dataset package create` (previewed with its plan, then made; the link fetches without a key, and is written to a new private file in `--links-dir`, never answered), `revoke`; `show` and `list` |
| `manage_study_links` | `study link create` (previewed with the study it would open, then made; written to a new private file in `--links-dir`, never answered), `revoke`; `show` and `list` ([study links](study-links.md)) |
| `manage_prepared` | `prepared patient` and `prepared study`: `create`, `update`, `remove` (previewed, then made); `show` and `list` ([prepared studies](prepared-studies.md)). No Study Instance UID is given through the assistant: the server makes one and answers it. A masked key sees the records it made |
| `manage_datasets` | `dataset snapshot create` (from a search or UIDs; previewed, then made of what the key may read), `delete`; `show`, `list`, `members` and `resolve` ([dataset snapshots](datasets.md)) |
| `manage_jobs` | `job cancel`, `pause`, `resume`, `retry`, `scrub`, `rebuild`, `import`; `deid check`, `dry-run`; `search backfill` |
| `saved_searches` | `search saved` (list, or show one); `search save`; `search unsave` |
| `add_topics` | `topic add`: put [topics](searching.md#topics) on a patient, study or series (at most 32 names a call, as many as a row holds) |
| `remove_topics` | `topic remove`: take topics off a row |
| `verify_audit` | `audit verify` |

A call names the command's arguments in `args`, in the order of its usage, and
its flags in `flags` by name without the dashes (`{"tenant": "lab1",
"quiet-period": "2m"}`); `command_help` answers a command's whole help. A
profile document or a routing rule set is given as text in `document`, never as
a file: no manage_ tool reads or writes a file of the assistant's computer, its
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
down. Where the server's two steps are the command's own (`replica
switch`), a call without `--confirm` answers the server's preview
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

Where the client can ask the person itself (elicitation: a 2026-07-28
client that declares it, or an earlier one over stdio that declared it at
initialize), every tool that changes something (it writes a file, sends data
or changes the archive or this computer's settings) also asks them in the
client's own window, with its plan in counts as the message and a yes or no,
before it acts; the question holds no path, label or value the mask withholds.
A decline or a cancel changes nothing and spends the token. A client that cannot ask keeps the token
alone.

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
