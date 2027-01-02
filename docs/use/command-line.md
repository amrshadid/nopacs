# The command line and the interactive program

[Documentation index](../README.md) · [Running nopacs](../operate/running.md) · [Settings](../operate/settings.md)

Two programs, built and released together, with one version. `nopacs` is the
command line; `nopacs-server` is the server and the commands that touch the data
directory while the server is stopped.

`nopacs <noun> <verb> [name] [flags]`. Typed alone in a terminal, `nopacs`
opens [the interactive program](#the-interactive-program); in a script or a pipe
it prints the usage and exits 2. `nopacs --help` lists the commands,
`nopacs <noun> <verb> --help` gives each one's flags with examples, and
`nopacs completion bash` (also `zsh`, `fish`, `powershell`) writes the shell
completion. The commands are clients of the API and can do nothing it does not
([internal/cli](../../internal/cli/doc.go)); the program links no database or
storage driver, so it can run on a machine that holds none of the server's data.

`nopacs-server <command>` (`nopacs-server --help` lists them) holds what must
run on the server's machine, some with the server stopped
([internal/servecmd](../../internal/servecmd/doc.go)): `init`, `serve`, `backup`
and `tenant import`, and its own `version`. Typed to `nopacs`, one of these
(`backup verify` and `backup restore` among them) exits 2 with one line naming
the `nopacs-server` command to run instead; `nopacs backup create` is the
backup over the API, while the server runs. Both
programs take the data directory as `--data-dir` or `NOPACS_DATA_DIR`.

## Finding your way

`nopacs help` shows the map: how the things fit together, with the commands grouped
by task. `nopacs help connecting`, `nopacs help roles` and `nopacs help exit-codes`
explain the rest, and `nopacs help NAME` for a name that is not a topic exits 2 with
the list of topics. `nopacs NOUN --help` shows what a thing needs, what uses it and an
example. `nopacs tenant status TENANT` shows whether the tenant can receive data and,
when it cannot, what it still needs, with the command that makes each; a receiver
counts as ready only when it admits at least one caller. `storage show`,
`profile show` and `sender show` say what uses them, and a command that makes
something prints the command to run next. A refusal is followed by the command that
mends it, and a missing thing by the command that lists what exists.

`receiver show` and `tenant status` show the last caller a receiver turned away and
the `--allow-aet-from` line that admits it; `receiver update` replaces the whole
caller list.

## The commands

This table says what each command is for. Every command and every flag, with its type and default, is in [the command reference](../reference/commands.md), which is made from the programs themselves.

| Command | Verbs and what they do |
|---|---|
| `nopacs-server init`, `nopacs-server serve` | Make an installation; run its server. See [Running nopacs](../operate/running.md) |
| `nopacs context` | `add <name> --server URL --key-file PATH [--ca-file PATH] [--tls-client-cert PATH --tls-client-key PATH] [--tenant NAME] [--replace]`, `list [--check]`, `show <name>`, `use <name>`, `remove <name>`. See [Contexts](#contexts) |
| `nopacs health [--service NAME]` | Whether the server serves, from its health service: sends no key and no client certificate; prints `serving` or `not serving`; exit 0 only when serving, 1 when not serving or unreachable (see [Is the server up](../operate/health.md#ask-it-with-the-command-line)) |
| `nopacs version`, `nopacs whoami` | The build; who the server takes the caller to be and what it may do, with the server's version (a warning on standard error when it differs from the program's, see [Contexts](#contexts)) |
| `nopacs agent-guide` | Every command with its usage and flags, the shape of `--json`, the exit codes and what a masked key is refused, for an AI agent to read (`--json` for one document); made from the command tree, no server needed |
| `nopacs mcp` | Serve the archive to an AI assistant over the Model Context Protocol, read-only and only with a masked key ([AI assistants over MCP](mcp.md)); `mcp config --format servers-json\|entry-json\|toml\|command --context NAME` prints the entry that starts it in the shape a host's settings take, with this program's path, and writes no file |
| `nopacs tenant` | `create <name> [--db-env VAR \| --db-file PATH]`, `list`, `show`, `status <name>` (its receivers, storages, jobs in progress and senders with their health), `delete <name> [--yes \| --dry-run]` (unregisters it and removes its keys' grants; its database, incoming area, TLS files and storage files stay), `restore <name> [--tenant-id ID] [--db-env VAR \| --db-file PATH] [--preview \| --yes]` (registers a deleted tenant again from the database it left, under the id it had, after showing what it found: id, database, schema version and each storage; refuses an older copy of the database than the removal left; `--tenant-id` picks an older removal of a name removed more than once; admin on the installation; grant its keys again after. See [Bringing back a deleted tenant](../operate/backup.md#bringing-back-a-deleted-tenant)) |
| `nopacs key` | `create --holder TEXT [--masked] [--expires 90d \| --no-expiry] [--network CIDR]... [--client-cert FILE \| --client-cert-sha256 HEX]`, `list`, `show`, `rotate <id> [--overlap 24h]`, `set <id>` (networks, client certificate), `revoke <id> [--with-successors] [--yes \| --dry-run]`, `reinstate (--all \| <id>...)` (local operator only: lets keys a restore suspended work again; see [Backup](../operate/backup.md#keys-come-back-suspended)) |
| `nopacs grant` | `set <key-id> --role reader\|writer\|operator\|admin (--tenant NAME \| --installation)`, `list (<key-id> \| --tenant NAME \| --installation)` (`--key-id ID` is the older form of the argument), `unset <key-id> (--tenant NAME \| --installation) [--yes \| --dry-run]` |
| `nopacs setting` | `get`, `set <name> <value>`, `unset`, `list`, each with `[--tenant NAME]`. The names are in [Settings](../operate/settings.md) |
| `nopacs audit` | `list` (filters `--tenant`, `--key-id`, `--outcome done\|refused\|failed`, `--since`, `--until`, `--request-id`, `--exclude-reads`, `--object PATIENT[/STUDY[/SERIES]]` (with `--tenant`; whole labels, so `pat-1` never matches `pat-10`), `--method NAME` (a full name or `Service/Method`); see [Audit and sealing](../concepts/security.md#audit-and-sealing)); `verify [--tenant NAME] [--from-seq SEQ] [--to-seq SEQ] [--expect-seq N] [--expect-digest HEX]` (recomputes the hash chain and checks each signed checkpoint, calling again until the range is done; exits 1 with each problem listed when the log does not verify); `checkpoints [--tenant NAME]` (newest first, with each digest); `export [--tenant NAME] [--from-seq SEQ] [--to-seq SEQ] [--out FILE]` (JSON lines that `scripts/prove/audit_verify.py` checks with hashlib and openssl; with `--out` written to a new temporary beside `FILE`, mode 0600, and given the name `FILE` when whole, never replacing a file, one that appeared meanwhile included (exit 5), then a summary with the last digest to keep); `public-key [--version N [--installation ID]]` (the PEM of the key that checks the signatures, to keep outside the installation; `--json` lists every key; `--installation` names another installation's key, but this installation holds only its own keys, so another id is not found). See [Running nopacs](../operate/running.md#check-that-the-audit-log-was-not-changed) |
| `nopacs storage` | `create <tenant> <name> --type dir\|s3 ...`, `list`, `show`, `update`, `delete [--yes \| --dry-run]`, `test` |
| `nopacs receiver` | `create <tenant> <name> [--type dimse\|stow\|import] ...` (an import receiver: `--root ROOT --layout plain\|pattern\|dicomdir [--pattern RE --unit-depth N] [--map-file PATH --map-key-column C... --map-key-part P... --map-value-column C --map-gives PART]`, see [Importing a directory](importing.md)), `list`, `show`, `update`, `delete [--yes \| --dry-run]`; `--forward-to SENDER` (repeat for more) sends each reception on when it is archived; `--profile NAME@VERSION` de-identifies by that version, `--as-received` archives as received ([Running nopacs](../operate/running.md)); `--qr-find --qr-move --qr-get --qr-caller TITLE@CIDR --qr-destination SENDER` (and `--no-qr` on set; `+to:SENDER` and `+max:N` after a caller give it its own destinations and limit) set the receiver's Query/Retrieve block whole ([Query/Retrieve](query-retrieve.md)); `--commit-caller TITLE@CIDR --commit-destination SENDER --commit-wait 20s --commit-protected` (and `--no-commit` on set) set its storage commitment block whole ([Storage commitment](commitment.md)) |
| `nopacs route` | `create <tenant> <receiver> FILE\|- [--activate] [--comment TEXT]` makes the receiver's next rule set version, `get`, `list`, `activate <tenant> <receiver> <version>` (0 for none; a version with [discard rules](routing.md#drop-files-with-a-rule), here and with `create --activate`, shows what they would have dropped and asks for the receiver's name, unless `--yes`), `export [--version N] [--out FILE]`, `explain (--file F --calling-aet AE \| --instance PATIENT/STUDY/SERIES[/UID]) [--show-values]`, `dry-run [--version N] [--studies N]`, `hits [--version N] [--study PATIENT/STUDY]` ([Routing studies with rule sets](routing.md)) |
| `nopacs profile` | `create <tenant> <name> (--document\|--from) FILE\|- [--expect-latest N]`, `edit <tenant> <name> [--note TEXT] [--yes]` (the latest document in `$VISUAL` or `$EDITOR`, checked on save with the editor reopened on a problem, compared line by line, stored as the next version on confirmation), `get <tenant> <name>[@<version>]`, `list`, `bases` (every base a document may name, such as `annex-e/basic:2026d`, whether it is available and what it does; any key), `versions <tenant> <name>`, `export <tenant> <name>[@<version>] [--out FILE]`, `validate <tenant> --document FILE\|-`, `describe <tenant> (<name>[@<version>] \| --document FILE\|-) [--no-rules]` (what each class of element gets, in plain words, the method record a Conformance Statement needs: the PS3.16 CID 7050 codes and the (0012,0063) text; then every rule), `try <tenant> (--profile NAME[@VERSION] \| --document FILE\|-) [FILE\|DIR ...] [--record ID ...] [--changed-only] [--fail-on-held] [--show-values]` (no value shown without `--show-values`, which the server audits and refuses to a masked key; `--record`, here and in `explain`, is refused to a masked key too), `try --local --document FILE\|- FILE\|DIR ...` (the same trial in the command itself, with no server: a document or a version's export, keys made for the run, nothing sent), `explain <tenant> (--profile ... \| --document ...) (FILE \| --record ID)`, `diff <tenant> <name>[@<version>] <name>[@<version>]`, `lookup import <tenant> <table> FILE` (a CSV of value,code; all or nothing, conflicts answered by their count only; 10 an hour a key; admin), `lookup list <tenant>` (each table's count, no value). A document with a problem exits 2 with each problem listed; `try --fail-on-held` exits 5 when a file would be held. See [Running nopacs](../operate/running.md) |
| `nopacs sender` | `create <tenant> <name> --type dimse --host H --port N --called-aet T --calling-aet T`, or `--type stow --url URL --authentication none\|basic\|bearer\|header` with the credential from `--credential-file`, `--credential-stdin` or `--credential-env`; `list`, `show`, `update`, `delete [--yes \| --dry-run] [--cancel-jobs]`, `test` (exits 9 when the peer refused the connection or did not answer in time, and says which; 5 when the installation's `sender.destinations` does not allow the peer's address; 1 when it answered wrongly or the TLS handshake failed). See [Sending data on](sending.md) |
| `nopacs worklist` | `create <tenant> --file STEP.json\|-` (a scheduled procedure step as DICOM JSON; prints its Study Instance UID), `update <tenant> <step> --file ...`, `cancel`, `list [--status S]` (no values), `show` (the step's values: operator, never a masked key). A DIMSE receiver answers the worklist and MPPS with `receiver update --wl-find --wl-mpps --wl-caller TITLE@CIDR=STATIONS` (and `--no-wl`). See [Worklist and MPPS](worklist.md) |
| `nopacs webhook` | `create <tenant> <name> <url> [--type TYPE]...` (the secret alone on standard output, the one time it is shown), `list`, `show`, `update [--url URL] [--type TYPE]... [--all-types]`, `rotate [--overlap SPAN]` (the next secret, shown once), `pause`, `resume [--from-now]`, `skip [--yes \| --dry-run]` (past the one event the platform refuses), `test` (exits 9 when the platform refused the connection or did not answer in time, and says which; 5 when `webhook.destinations` does not allow the endpoint's address; 1 for any other answer that is not 2xx), `deliveries <tenant> <name>` (the recent delivery attempts, newest first: the platform's answer or why none came, and how long each took; the newest 200 are kept), `delete [--yes \| --dry-run]`; every change refused to a masked key. See [Webhooks](webhooks.md) |
| `nopacs job` | `create <tenant> --sender NAME (<patient>[/<study>[/<series>]] \| --file LIST \| --from-search CONDITION [--level LEVEL]) [--wait]` (`--wait` follows the job as `watch` does, with its exit codes; `--file` and `--from-search` make one send job per target, all or none, at most `job.send-batch-max`), `show` (also `get`), `list` (filters `--state`, `--in-progress`, `--sender`, `--since`, `--until`), `watch` (follows the event feed until the job ends, across the streams the server ends; exits 0 for done, 11 for partial, 1 for failed or canceled), `cancel`, `pause` and `resume` (a send job or a batch delete job; a batch delete's resume needs admin and is refused to a masked key, which resumes a send job only to a sender `mask.send-to` lists), `retry` (a send job sends what was not sent; an import job walks again the units that failed, were canceled, lost a file or skipped one as unreadable, too large or in a directory too wide), `failures [--warnings]` (a DICOM status in hexadecimal, an HTTP status in decimal after `HTTP`); `import <tenant> <receiver> [<path>] [--map-file PATH \| --map-csv FILE] [--map-key-column C... --map-key-part P... --map-value-column C --map-gives PART] [--retention-start TIME] [--wait]` makes an import job (`--retention-start`, admin only, sets when retention counts from), `files <tenant> <id> [--kind KIND]... [--unit ID]` lists its files that did not reach the archive by path and why, `units <tenant> <id> [--state STATE]...` its units with their counts (both operator only, since they answer paths). See [Importing a directory](importing.md) |
| `nopacs deid` | `check <tenant> [<patient>[/<study>[/<series>]]] [--wait]` (verify archived instances against the profile version each records), `dry-run <tenant> (<profile>[@<version>] \| --own) [<target>] [--wait]` (what a version would archive and hold, and why); these two make a job of the kind deid that changes nothing, which `job show` (with its counts per rule and reason), `watch`, `failures`, `cancel` and `retry` work on. `code <tenant> (--patient-id VALUE\|- \| --attribute NAME --value VALUE\|-)` is the forward lookup, for a withdrawal of consent: the keyed hash of the value, the patient label each receiver gives it and whether the catalog holds it, and each lookup table's code; admin only, 60 a minute a key and 60 a minute a tenant (exit 7 past either), audited before the answer without the value; `-` reads the value from standard input |
| `nopacs tenant watch` | `<tenant> [--type TYPE]... [--cursor CURSOR] [--count N]`: the tenant's events as they happen, following on when the server ends a stream, until interrupted or after N events; `--type reception-progress` keeps a reception's counts while it receives or archives, one line at most every 5 seconds a reception (`reception rc-… scanner1 #1: 812 received, 790 archived, 2 quarantined (receiving)`) |
| `nopacs reception` | `list` (filters `--receiver`, `--step`, `--in-progress`, `--since`, `--until`, `--study-uid`), `show`, `retry [--wait]` (`--wait` follows the new reception until it is done, exit 0, or ends quarantined or failed, exit 1), `discard --reason TEXT` |
| `nopacs patient` | `show <tenant> <patient>`: a patient with its studies, instances, size and times |
| `nopacs study` | `show <tenant> <patient>/<study>`: a study with its UID and date, modalities, series, instances, size, storage and receiver (the study's values withheld from a masked key); `ingest <tenant> <patient>/<study>`: every arrival of the study with its step, counts, the series it archived into and the files it quarantined by reason; the same facts the `study_settled` event carries. See [Knowing a study has arrived](study-complete.md) |
| `nopacs quarantine` | `list` (filters `--state`, `--quarantine-reason`, `--from-receiver`, `--reception`, `--sop-uid`, `--study-uid`, `--since`, `--until`), `show [--header [--show-values]]` (ends with a `Next:` line: what to do with the file for its reason, with the exact command and what must change first; the header without values unless asked; refused to a masked key), `release [--storage NAME] [--profile NAME@VERSION]`, `reject --reason TEXT`; both take `--all` in place of an id, with the filters of `list` (`--state`, held by default; `--quarantine-reason`, `--from-receiver`, `--reception`, `--since`, `--until`, `--study-uid`, `--sop-uid`) and `--yes`: the files are listed, counted by reason, the tenant's name is typed (the confirmation words the chosen state: only held files are removed or released; a decision on a state that does not apply is refused file by file), the server decides the held files a thousand a call, a preview then its confirm (a release naming a storage or a profile version, or a state other than held, is one call a file), and a summary says how many were done, refused (and why) and failed; it stops on a server that does not answer or a tenant that was moved or fenced (exit 5 when a file was refused) |
| `nopacs transfer` | `create <tenant> <patient>[/<study>] --to TENANT --reason TEXT [--move] [--via RECEIVER] [--preview] [--yes] [--wait]` (copies, or with `--move` moves, a patient or a study into another tenant through its receiver of type job, as a job of the source; shows the preview first, a move then asks for the source's name to be typed unless `--yes`; `--wait` follows the job as `job watch` does; refused to a masked key), `show <tenant> <id>`, `list <tenant>`. See [Copying and moving data between tenants](transferring.md) |
| `nopacs correction` | `delete <tenant> <patient>[/<study>[/<series>]] [--instance ID] --reason TEXT [--preview] [--yes]` (shows what the delete would remove first, then asks for the target to be typed again unless `--yes`; `--preview` stops after it), `delete-batch <tenant> (--file LIST \| --from-search QUERY) --reason TEXT [--preview] [--yes]` (many targets with one reason, made a job of kind delete_batch once the preview is confirmed; refused to a masked key), `batch-targets <tenant> <job>` (what became of each target of a batch), `relabel <tenant> <patient>[/<study>[/<series>]] --label LABEL --reason TEXT [--wait]`, `replace <tenant> <quarantined-file-id> --reason TEXT`, `edit <tenant> <patient>[/<study>[/<series>]] [--instance ID] (--set Tag=Value \| --remove Tag)... --reason TEXT [--preview] [--show-values]` (shows the preview first, values hidden unless `--show-values`, then edits with its token; refused to a masked key), `move <tenant> <patient>/<study> --to PATIENT --reason TEXT [--preview] [--rewrite-identity]` and `merge <tenant> <patient> --into PATIENT --reason TEXT [--preview] [--rewrite-identity]` (show the preview first, then move with its token; refused to a masked key), `list <tenant> [--kind KIND] [--state STATE]`, `show <tenant> <id>` (with what each storage did with each purged object, and the values a delete holds), `undo <tenant> <id> --reason TEXT`, `purge <tenant> <id> [--wait] [--yes]`, `allow <tenant> <id> (--patient LABEL \| --study UID \| --series UID \| --instance UID) --reason TEXT`. See [Correcting archived data](correcting.md) |
| `nopacs backup` | `create --out FILE` (admin on the installation): a backup of the running installation over the API, encrypted by the server, written beside `FILE` and named when whole and its SHA-256 is the summary's, never replacing a file (exit 5); one backup or export at a time (exit 7 for another); `--json` prints the summary |
| `nopacs-server backup` | `create --out FILE [--master-env VAR]`, `verify FILE [--key-file PATH]`, `restore FILE [--key-file PATH] [--master-env VAR] [--scratch-schema NAME] [--take-over]`: commands of `nopacs-server` that take `--data-dir`; create and restore need the server stopped. `nopacs tenant export <name> --out FILE --key-out FILE` (admin, `nopacs`), `nopacs-server tenant import FILE --transfer-key FILE [--db-env VAR] [--master-env VAR] [--scratch-schema NAME] [--drop-unopened-values] [--take-over]` (on the server's machine, server stopped) and `nopacs tenant reclaim <name>` (local operator only, `nopacs`) move a tenant. See [Backup, restore and moving a tenant](../operate/backup.md) |
| `nopacs catalog` | `patients <tenant>`, `studies <tenant> [<patient>]`, `series <tenant> [<patient>[/<study>]]`, with filters and `--order` |
| `nopacs search` | `<tenant> [<condition>] [--level series\|study\|patient] [--count] [--facet FIELD] [--limit N \| --all]`: the series, studies or patients whose files hold the values a condition names, counted and faceted on request; a key that may not see original values is never shown a row archived as received; `attributes <tenant>` lists the fields a search can name with their kind, an example and what each holds. See [Searching a tenant](searching.md) |
| `nopacs series show` | `<tenant> <patient>/<study>/<series> [--metadata] [--instance ID]`: a series, and the DICOM header of every instance, or of the one `--instance` names, as a table of name (`Patient ID`), keyword (`PatientID`), tag, VR and value; a private (vendor) element is named from the private dictionary under its creator, or `private (CREATOR)` when the dictionary does not know it, and a creator element is `Private Creator` (`--json` has the DICOM JSON) |
| `nopacs dataset download` | `<tenant> [<patient>[/<study>[/<series>[/<instance>]]]...] --out DIR [--exclude REF]... [--plan] [--refs-file FILE] [--modality M] [--description-prefix P] [--receiver R] [--since T] [--until T] [--parallel N] [--limit-rate RATE] [--selection FILE] [--layout plain\|bagit\|media\|bagit,media] [--media-syntax stored\|explicit] [--media-max-instances N] [--progress auto\|text\|json\|none] [--quiet]`: a chosen set, several files at a time, checked as they arrive. See [Downloading a set](#downloading-a-set) |
| `nopacs series link` | `<tenant> <patient>/<study>/<series> [--instance ID] [--lifetime 10m]`: download links, URLs that fetch each file without a key for a few minutes, checked as the key's at every fetch (needs `--server` and a key). See [Download links](links.md) |
| `nopacs dataset snapshot` | `create <tenant> [<uid>...] [--search COND [--level LEVEL]] [--uids-file FILE] [--description TEXT]` (writes down which instances a set is now, each with its SHA-256, under one digest; copies no file), `list`, `show <tenant> <id>`, `members <tenant> <id> [--lines]` (with `--lines` the list whose SHA-256 is the digest), `resolve <tenant> <id> [--catalog-only] [--counts]` (what became of each instance; exits 1 when one is not current), `delete <tenant> <id> [--yes \| --dry-run]`. See [Dataset snapshots](datasets.md) |
| `nopacs dataset` | `check <tenant> <manifest>`: reads a bag's `manifest-sha256.txt` (or the bag's directory) that `download --layout bagit` wrote and asks the tenant, a thousand files a call, what became of each file: present (the same bytes are served; a relabel since is said), changed (a replace made other bytes current) or missing (deleted, or never held); exits 1 when any file is not present. The files on disk are not read: a BagIt tool checks them against the manifest |

A command that removes, revokes or skips something for good (`tenant`,
`storage`, `receiver` and `sender delete`, `webhook delete` and `skip`, `key
revoke`, `grant unset`, and the data commands that delete, discard, reject or
purge) works one way. On a terminal it asks for the name or id to be typed
again and goes on only for the same text. `--yes` skips that question; without a
terminal (a script, a pipe) `--yes` is required, and the command exits 2 and
sends nothing without it. `--dry-run`, where the command has it, says what the
command would do and sends nothing; it cannot be given with `--yes`.

A delete confirmed after the data changed is refused with exit 5: the command shows
the new preview and deletes nothing. Run it again after reading the preview; `--yes`
never repeats a refused delete by itself.

### Four flags that show first

Four flags each ask something different before a change is made, and none
stands in for another:

| Flag | Where | What it asks |
|---|---|---|
| `--plan` | `dataset download` | what a download would fetch (patients, studies, series, files, bytes, what is excluded or already whole); nothing is fetched or written |
| `--preview` | corrections, transfers, retention disposal, de-identification re-runs | the server's own preview of the change, with the token that confirms it; the change is made by a second call that gives the token, so what runs is exactly what was shown |
| `--test-only` | `create` and `update` of storages, receivers, senders, nodes and the like | the server checks the create or change (a port free, a file readable, a peer reached) and stores nothing |
| `--dry-run` | the deletes | what the delete would remove, and nothing is removed |

### Scrub and rebuild

```
nopacs job scrub <tenant> [--storage NAME] [--wait]
nopacs job rebuild <tenant> --mode compare|replace [--from-storage NAME] [--scratch-schema NAME] [--yes] [--wait]
nopacs job findings <tenant> [--kind missing|orphan|damaged|disagreeing|manifest-damaged]... [--storage NAME] [--cleared] [--limit N | --all]
nopacs job finding <tenant> <id>
```

- **`job scrub`** reads every stored object again and compares its length and
  SHA-256 with the catalog and the manifests. It reports and marks, and never
  changes a stored byte. Operator role. Exit 5 while another scrub of that storage
  is queued or running.
- **`job rebuild`** builds a shadow catalog from the storages. `compare` tallies the
  differences from the catalog in use and drops the shadow. `--from-storage NAME`, a
  compare only (a replace that names one is exit 2, a storage the tenant lacks exit 5),
  builds the shadow from that one storage alone, as if the tenant had no other, and
  compares it with the catalog's series on that storage, or, for a replica, on its
  primary: an empty tally shows the storage alone could stand for the catalog, the
  check before a switch. `replace` (admin role, needs `--yes`; on a terminal the
  tenant's name is typed again) makes the shadow the catalog in use. Until the job
  ends, receivers refuse new data, corrections and purges are refused, and series the
  build leaves out are removed from the catalog in use (their files stay on the
  storage). Run a compare first. `--scratch-schema` is for Postgres only.
- **`job findings`** and **`job finding`** list and show what scrubs found (reader
  role). Held findings are listed by default; `--cleared` adds those a later scrub
  read good. The table never shows an object's key; `--json` does. A replace rebuild
  does not rewrite stored objects, so a finding holds after it until the object
  reads good again.

Scrubbing a replica, and what coverage says about how far scrubs keep up, are on
[the scrub coverage page](../operate/scrub-coverage.md); moving a tenant to another storage uses a
compare from one storage ([moving off a storage](../operate/moving-off-a-storage.md)).

`job watch` and `--wait` follow these jobs like any job, and exit 11 when a scrub
ends partial (it found something). `job list` shows the columns ID, KIND, ON, STATE,
DONE, OK, NOT OK, REMAINING and CREATED.

## How a command behaves

- **Where it connects.** By default the local socket `run/nopacs.sock` in the
  data directory (`--data-dir` or `NOPACS_DATA_DIR`), as the user that runs the
  server, with no key. With `--server https://host:port` (or `NOPACS_SERVER`) it
  connects over TLS with the key from `NOPACS_KEY` or the file named by
  `--key-file`. `http://` is accepted only for loopback hosts. A call is
  bounded by `--timeout` (30 seconds).
- **Contexts.** `--context NAME` (or `NOPACS_CONTEXT`, or the current context)
  takes the server, the key file and the TLS files from a saved context; see
  [Contexts](#contexts).
- **A secret is never an argument.** No flag takes a key, a password or a
  database address: a tenant's Postgres address is read from the variable named
  by `--db-env` or the file named by `--db-file`, an S3 storage's secret access
  key from `--credential-env` or `--credential-file`, a server's master database
  address from `--master-env`. Filters that take a key's public id are
  `--key-id`; a whole key given where an id goes is refused. `--key-file` must
  name a file only you can open (`chmod 600`).
- **TLS.** TLS 1.2 or later. `--ca-file` (or `NOPACS_CA_FILE`) names the
  certificate authorities to trust for `--server` instead of the system's. A server
  whose certificate is not trusted is refused before any key is sent, with exit 5
  (a state to change first, as the other refusals of 5: the trust), and a line
  that names `--ca-file`; trying again alone reaches the same certificate. A key
  that works only with a TLS client certificate is used with `--tls-client-cert`
  and `--tls-client-key` (or `NOPACS_TLS_CLIENT_CERT` and `NOPACS_TLS_CLIENT_KEY`).
- **Output.** A table, or with `--json` one document that starts with
  `"schemaVersion": 2` ([internal/cli/output](../../internal/cli/output/doc.go)).
  Times are shown in the local zone with their offset; there is no color when
  `NO_COLOR` is set or the output is not a terminal.
- **Errors** are one line on standard error with the server's message and its
  request id. Exit codes: 0 done, 1 failed, 2 wrong usage, 3 refused
  (unauthenticated or denied), 4 not found, 5 a state that forbids the change (a
  storage that holds files, a port not allotted, an etag another change made
  stale), 6 a position that can no longer
  be answered (an event cursor too old), 7 a bound of the server reached, 8
  already exists (safe to skip), 9 unavailable (the server, or a database or
  storage it needs, does not answer: a retry may help), 10 data loss (archived
  data missing or damaged: a person mends it, a retry does not), 11 a followed job
  that ended partial (`job watch`, `--wait`: some was done, the rest refused or
  failed). A sender test, a node echo, a webhook test or a storage test whose
  peer cannot be reached exits 9 and says whether the connection was refused or
  timed out; a peer that answers wrongly exits 1, as does a failed TLS handshake;
  a destination the installation's rules do not allow is a refusal of the
  change, exit 5. With
  `--json` the line is one JSON object, `{"schemaVersion":2,"error":{...}}`, with
  the message, the exit code, the API code, the `reason` to branch on (`HELD`,
  `NOT_ONLINE`, `NOT_FOUND`, ...), its `metadata`, `retryAfterSeconds` and the
  request id ([reasons and retry delays](../api/errors.md#how-the-command-line-shows-them)).
- **Lists** fetch up to `--limit` (100) items and say when more exist; `--all`
  fetches every item.
- **Running a create again.** Every command that makes something (`storage`,
  `receiver`, `sender`, `node`, `webhook`, `tenant`, `key`, `job`, `transfer` and
  `worklist create`, `route create`, `retention rule create`, `hold place`,
  `dataset snapshot create`, `deid template create` and `import`) takes `--idempotency-key KEY` (1 to 64 of
  `A-Z a-z 0-9 . _ : -`, of your choosing). Run again with the same key from the
  same caller within a day, after a lost answer or a timeout, the command answers
  what the first run made instead of making it twice. A key's or a webhook's
  secret is shown only by the first run: run again, `key create` says which key
  the idempotency key made, to revoke. `job create`, `transfer create`, `key
  create` and `worklist create` also take the flag's earlier name, `--request-id`;
  `audit list --request-id` filters by the id the server gives each request. The
  API's field is `idempotency_key` ([idempotency keys](../api/overview.md#idempotency-keys)).
- **Running a provisioning script again.** `tenant`, `storage`, `receiver`,
  `sender`, `node`, `webhook`, `retention rule` and `deid template create` take
  `--exists-ok`: when the name is taken, the command reads what holds it and
  compares it with what was asked, after the server's own normalization of the
  values (a case, a default it fills). The same values exit 0 and print it as it
  is (a webhook's secret is not shown again); other values exit 8 naming the
  flags that differ. Every value the command controls is compared, those its flags
  leave out included, with the defaults the server fills: a receiver made again
  without `--enabled`, `--any-caller`, `--forward-to` or its TLS files is not the
  one that has them, and one made with `--bind-address` or `--sop-class` is not
  one that follows the installation's settings. What the server alone sets
  (times, etags, health) is not compared, nor what it chooses when left to it (a
  free port); a secret (a tenant's database address, a storage's or sender's
  credential) cannot be read back, so it is never compared. Only a name taken is
  read back: a refusal by a setting or a moved tenant stays a refusal (exit 5).
  `profile create --exists-ok` answers the latest version when it holds the same
  document, even past `--expect-latest` (another document past it is exit 5); `route create --exists-ok` makes no
  version when the receiver's latest holds the same rules and comment (and, with
  `--activate`, is the one it runs); `worklist create --exists-ok` asks the server for the steps of the Study
  Instance UID the file names only (an operator's filter on `ListSteps`) and
  answers the open step (scheduled or in progress) when its attributes are the
  same; a step canceled, discontinued or
  completed is not matched, so the order is placed again. `key create` has no `--exists-ok`: each run makes a new secret, so a key
  made again is never the same key; use `--idempotency-key` to retry one.
- **Changing what another may change too.** Every `update` (`storage`,
  `receiver`, `sender`, `node`, `webhook`, `retention rule`, `deid template`,
  `worklist`) takes `--if-match ETAG`, the etag a `show` printed (`deid template
  list --json` for a template): the change is made only on that version, and is
  refused, exit 5 with the reason `STALE_ETAG`, when another change came since
  ([concurrent changes](../api/overview.md#concurrent-changes)).
- **The catalog** serves only the combinations of filter and order an index
  answers, and the server names them when it refuses one: newest first by
  default; a label prefix with `--order label`, a study date range with
  `--order study-date`, a description prefix with `--order series-description`.
  `catalog series` of a patient named alone lists by label. `catalog studies
  --since` keeps the studies first archived since a time; `--changed-since`
  keeps those that changed since it (a series added later included), most
  recently changed first, and comes with no other filter.
- **Downloads** are laid out `<dir>/<patient>/<study>/<series>/<instance>.dcm`,
  each written as `.part` and renamed only once its SHA-256 matches the one the
  server announced. Run again, a download skips what is complete and resumes a
  `.part` by range ([internal/cli/download](../../internal/cli/download/doc.go)).
  A set of many series is described under [Downloading a set](#downloading-a-set).

## Downloading a set

`nopacs dataset download` fetches a chosen set, not only one patient. The set is any
mix of these, and a file two of them name is fetched once:

- References after the tenant: a patient, `patient/study`,
  `patient/study/series`, or `patient/study/series/instance` for one instance
  by its id (the instances named of one series are listed together, once).
- `--refs-file FILE` (`-` for standard input): one reference a line; a line
  `!REF` takes that part out (below); blank lines and lines starting with `#`
  are ignored; a line that is not a reference stops the command, naming its
  number. A search writes this form with `--refs`, so its rows pipe into a
  download: `nopacs search lab1 'Modality == "CT"' --all --refs | nopacs
  dataset download lab1 --refs-file - --out ./ct`.
- The series a filter of `catalog series` selects, over the whole tenant:
  `--modality`, `--description-prefix`, `--receiver`, `--since`,
  `--until`. A filter and references together are refused (exit 2); a
  filter that matches nothing exits 4.
- With `--selection FILE`, no reference at all: the set the file was made for,
  its exclusions with it.

**Exclusions.** `--exclude REF` (repeated), or a line `!REF` of the file,
takes what `REF` names, at any of the four levels, out of the set the
references make: "these three patients but not that study" is three references
and one exclusion. An exclusion alone names nothing (exit 2); exclusions that
take out every file are refused (exit 2); an exclusion that takes nothing out
is named on standard error (`the exclusion REF took nothing out of the set`),
since it is most often a mistyped label. A batch list (`correction
delete-batch --file`, `job create --file`) refuses an exclusion and an
instance, which it would otherwise drop.

**The plan.** The command lists what each reference holds (announcements only,
no file bytes) and, before the first byte, shows what the set holds on
standard error: `plan: 2 patients, 3 studies, 5 series, 120 files (1.2 GiB);
10 files (100 MiB) excluded; 20 files (200 MiB) already whole`. `--plan`
shows it as the result, as labeled values (or a JSON document with `--json`:
`tenant`, `directory`, `patients`, `studies`, `series`, `files`, `bytes`,
`whole` and `excluded` each with `files` and `bytes`, and
`unmatchedExclusions`), and stops: nothing is fetched, no directory is made
and no selection file written.

The command then skips the files already whole, and fetches the rest with
`--parallel N` streams (default 4, at most 16), each stream a run of
consecutive files of one series, so one large series is spread over several. A set
is what the archive held when the listing ran; run the command again for what
was archived since.

**The server's bound.** The server lets one caller hold a limited number of
open reads (the setting `read.per-caller`, 16 by default) and refuses one past
it, with exit 7 for a command that does not wait; it never queues. `download`
treats that refusal as "too many", not as a failure: it waits (half a second,
doubling to 30 seconds, or the `Retry-After` the server names), holds one fewer
stream, tries one more after 30 quiet seconds, and gives up only after ten
minutes of refusals without a byte of progress. `--limit-rate 10MiB` bounds
the bytes per second of all streams together (`MiB/s` is also read).

**Damaged files.** A file whose bytes do not match the length and SHA-256 the
server announced, or that the archive refuses as missing or damaged on its
storage (data loss), is removed (its `.part` and the record beside it with
it), counted as failed and named on standard error and in `failed` of the
`--json` result, and the run goes on: every other file of the set is still
fetched and checked. When the run is done the command exits 10 (data loss). A
`--layout bagit` bag is written only when no file failed, and a selection
file never records a failed file. A lost connection, a refused key or a stop
still ends the run at once, keeping the files already whole. The archive does
not mend the file by being read; see `nopacs job scrub` and `nopacs replica
repair`.

**Resuming.** Run the same command again after a stop. With
`--selection FILE`, every file that is whole and checked is recorded in `FILE`
(name, length, SHA-256 and modification time, in JSON; replaced atomically, so a
stop leaves the old file or the new one, at least every five seconds and at
the end). A rerun skips a recorded file without reading it while its size and
modification time are as recorded; a file that differs is read and checked
as it would be without the record, so the record saves time and never
vouches for a file that changed in the usual ways. A file changed with its size and
modification time put back is not noticed; run without `--selection` to
check every file by its bytes. The file's `format` is
`nopacs-download-selection/1`; one made for another tenant or layout is
refused, never overwritten.

The summary line counts what the run did, in the words and order of the
`--json` fields `resumed`, `skipped` and `failed`: a file continued from a
`.part` is `resumed` (and counted in the files and bytes downloaded, which are
only what this run fetched), a file already whole is `already complete`. A
download of 40 files stopped with Ctrl-C after 14 were whole and one partly
written:

```text
nopacs: the download was interrupted; 14 files are complete in ./out, and running the same download again continues
```

Run the same command again:

```sh
nopacs dataset download lab1 pat-3f9a --out ./out --quiet
```

```text
downloaded 26 files (50.0 MiB) to ./out: 1 resumed, 14 already complete, 0 failed
```

The 26 files are the one finished from its `.part` and the 25 not yet started;
the bytes are those of the rest only. Run it once more and it says
`downloaded 0 files (0 B) to ./out: 0 resumed, 40 already complete, 0 failed`.

**Progress.** On a terminal, standard error shows one line: files settled of
the total, bytes of the total, the rate over the last ten seconds and the time
left at that rate. `--progress text` shows it anywhere, `--progress none` or
`--quiet` never. `--progress json` writes one JSON document per line to
standard error, at most one a second and one at each change of phase; the
result stays on standard output, as `--json` writes it (`--json` alone writes
nothing to standard error). A line has `schemaVersion` (2) and `event`:

| `event` | Fields |
|---|---|
| `plan` | `plan`: what the set holds, with the fields of the `--plan --json` document but `tenant` and `directory`; written once, when the listing ends and before the first byte |
| `progress` | `phase` (`listing`, `downloading`, `done`); `files`: `done` (fetched, skipped and failed together, so it reaches `total`), `total`, `fetched`, `skipped`, `failed`; `bytes`: `received` (this run), `total` (what this run has to receive for the files that were not whole, less what partial copies hold); `rateBytesPerSecond` (over ten seconds); `remainingSeconds` (absent while unknown); `elapsedSeconds` |
| `throttled` | `waitSeconds`, `streams`: the server refused a stream; the download waits that long and holds at most that many streams afterward |
| `failed` | `message`: a file was removed because it did not match what the server announced, or the server refused it as missing or damaged |

A field may be added in a later version; none is renamed or removed within
`schemaVersion` 2. The result document of `--json` gains `total`, `seconds`, `plan`
(as the `plan` line), and, when given, `selection` and `layout`.

**BagIt.** `--layout bagit` makes `--out` a bag of
[RFC 8493](https://www.rfc-editor.org/rfc/rfc8493): the files under `data/`
(`data/<patient>/<study>/<series>/<instance>.dcm`), `bagit.txt`,
`bag-info.txt` (`Bagging-Date`, `Payload-Oxum`, `Bag-Software-Agent`,
`External-Description`), `manifest-sha256.txt` (the SHA-256 the server
announced and the command checked, a line each) and
`tagmanifest-sha256.txt`. They are written only when every file of the set is
whole, so a bag is complete exactly when its tag manifest is there; a download
with a failed file writes none. Validate it with any BagIt tool, for example
`bagit.py --validate DIR` from the Python `bagit` package. A selection file kept
beside the bag is not part of it: leave it out when handing the bag on.

**DICOM media.** `--layout media` makes `--out` a DICOM file-set
(PS3.10 8 and 9), the layout of a disc or a USB stick that a viewer or a
modality opens: the files under `DICOM/` at File IDs of the form
`DICOM/<2 characters>/<8 characters>` (at most 8 components of at most 8
characters, from `A` to `Z`, `0` to `9` and `_`, numbered in the order the
archive lists the set) and a `DICOMDIR` beside them with a patient, study,
series and instance record for each file. Files are the bytes the archive
holds, as archived; the `DICOMDIR` is written last, atomically, and only when
every file is whole, so a set is complete exactly when its `DICOMDIR` is there
(a rerun after a failure removes an old one first, and a resumed download keeps
each file at the File ID it had). The File-set ID is the name of `--out`,
upper-cased and cut to what the standard allows. `--layout bagit,media` makes
the same directory a bag as well, with the `DICOMDIR` listed in the manifest.
`--media-max-instances` (default 100,000) refuses a larger set before any byte
is fetched, since the index is built whole in memory.

A file-set meets the transfer syntax rule of the general-purpose media
profile (PS3.11 STD-GEN-CD) only when every instance is in Explicit VR Little
Endian; instances archived in another syntax (compressed, or implicit VR) keep it unless converted.
`--media-syntax explicit` asks the server for each instance in that syntax
through WADO-RS (`transfer-syntax`, PS3.18 8.7.3.5): an instance already in it
is taken as stored, one the server can convert without loss is replaced by the
converted copy (checked: same SOP Instance UID, the syntax asked for), and one
it cannot (a lossy source, a size over the server's bound) stays as stored
and is named in the result. The request names the UIDs in the instance's own header, which are the ones
the archive answers by even at a tenant that de-identifies (the receiver
replaced them before the file was archived). A few
instances are converted at a time, and a rerun keeps the copies already made
and asks only for the rest. The set claims the profile (`Profile` in the `--json` `media`
document) only when every instance ended in Explicit VR Little Endian;
otherwise the result lists the syntaxes it holds and claims none. The
`DICOMDIR` is checked against dcmtk's `dcmmkdir` and pydicom's `FileSet`,
which read it, and an import receiver with `--layout dicomdir` reads it back ([importing](importing.md#layouts-how-a-path-becomes-labels)).

## Contexts

A context names one way to reach one installation: the server's address, the
file that holds a key, the certificate authorities and client certificate files
for it, and optionally a default tenant. Contexts are kept in
`$XDG_CONFIG_HOME/nopacs/contexts.json` (`~/.config/nopacs/contexts.json` when that
is unset, on macOS too; `%AppData%\nopacs\contexts.json` on Windows), or in the
file named by `NOPACS_CONFIG`. The file holds paths, never a key or any other
secret, and a file with a field this program does not know is refused.

The same steps for a person who was given a key, and what each failure means: [the command line on another machine](../start/remote-cli.md) and [the archive by role](by-role.md).

- **The file is private.** On Unix it is read only when its mode is 0600 and it
  is yours, as `--key-file` is, and when its directory is yours, not writable by
  others and without a macOS access list entry; the default directory, which
  `nopacs` makes 0700, must also not be readable by others. A `NOPACS_CONFIG` file
  must be in a private directory of your own, not a shared one such as `/tmp`. On
  Windows the file's owner and access list are checked (the directory's are not):
  only you, SYSTEM and the Administrators group may own it or be granted
  access, as Windows OpenSSH requires of a private key; a grant to Users,
  Everyone or another account is refused with the `icacls` commands that
  remove it.
  It is written whole to a private temporary file in the same directory, flushed
  and renamed over the old one, and a save is refused (exit 5) when the file
  changed since the command read it.
- **A hand-edited file cannot leak.** Loading refuses a server with a user name or
  password, a path that is not absolute, a value that is a key (starting
  `nopacs_k`), an invalid tenant name and a field it does not know, and no message
  quotes a value.
- **`add`** takes the flags every command takes (`--server`, `--key-file`,
  `--ca-file`, `--tls-client-cert`, `--tls-client-key`) and `--tenant` for the
  default tenant. Only those flags are used, not the environment, so what is
  checked with a `WhoAmI` call is what is saved. A name that exists is refused
  (exit 5) unless `--replace` is given; the first context saved becomes the
  current one. Paths are saved as absolute paths.
- **Which context.** `--context NAME`, else `NOPACS_CONTEXT`, else the current
  context (`context use`). A name that is not in the file is exit 4, naming the
  context and the file. A context and a server named another way do not mix:
  `--context` or `NOPACS_CONTEXT` together with `--server`, `--data-dir`,
  `NOPACS_SERVER` or `NOPACS_DATA_DIR` is a usage error (exit 2) naming both. The
  current context applies only when none of those is given; with no context and
  none of those, a command is a usage error as before.
- **The key.** A context's key file is sent only to the context's own server.
  `--key-file` overrides it. When `NOPACS_KEY` is set, a command that uses a context
  is refused (exit 2), so an exported key never travels to whichever context is
  current. `--ca-file`, `--tls-client-cert` and `--tls-client-key` and their
  variables override the context's files.
- **The default tenant** stands in for the tenant of every command that can take
  it, and the command says which tenant it used on standard error ("using tenant
  lab1 from context prod"), so a person never acts on a tenant unknowingly. A
  tenant named on the command line always wins, and then nothing is said.
  - Where `--tenant` is optional (`setting get`, `set`, `unset` and `list`, and
    `audit list`, `verify`, `checkpoints` and `export`) it fills `--tenant` when
    the flag is absent. Those act on the installation without a tenant, so with
    a default tenant they act on the tenant instead; `--installation` says the
    installation, and an empty `--tenant ""` is refused.
  - Where the tenant is the first argument (`storage list <tenant>`, `job show
    <tenant> <id>`, `tenant show <name>`, `catalog patients <tenant>`) it is filled
    when the arguments given are not a whole set and become one with the tenant
    put in front: `nopacs storage show main` is `storage show <default> main`.
    When the arguments given are already a whole set they are read as they
    always were, so a command with an optional argument after the tenant
    (`catalog studies <tenant> [<patient>]`, `search <tenant> [<condition>]`)
    reads its one argument as the tenant, and needs the tenant named to take no
    patient or condition. Giving the tenant is always right.
  - A command that removes something or changes archived data never takes the
    default: `remove`, `delete`, `delete-batch`, `purge`, `cancel`, `discard`,
    `reject`, `detach`, `rebuild`, `dispose`, `switch`, `edit`, `move`, `merge`,
    `relabel`, `replace`, `undo`, `allow`, `rerun` and `release`, and any command
    with `--yes` or `--confirm`
    (`transfer create` among them) keep requiring the tenant to be named, and
    refuse with exit 2 when it is not.
  - Commands that name a tenant with `--tenant` to choose between it and the
    installation or a key (`grant`, `key list`) are not filled.
- **`list --check`** asks every context's server whether it is up, then who
  its key is, up to 8 servers at a time and each for at most 5 seconds in all,
  one deadline shared by both questions (`--timeout` changes that). It first
  asks the server's health service, which needs no key and no TLS client
  certificate and is sent neither (see [Is the server up](../operate/health.md)),
  and only a server that says it serves is asked `WhoAmI` with the context's
  key. Each context shows one state:

  | State | Meaning | What to do |
  |---|---|---|
  | `up` | The server serves and took the key. The key's id and holder, when it expires, its grants and the server's version follow. | Nothing. |
  | `not serving` | The server answered that it is not serving: a stop signal came and it is draining. | Wait a moment and check again. |
  | `down: <reason>` | The server did not answer: nothing listens, the connection or its certificate failed, the address is not a nopacs server (the reason says it has no health service), or something in front of it refused the health call. | Check the address, the network and `--ca-file`. |
  | `key refused: <reason>` | The server serves but did not take the key (unknown, expired, revoked, outside its network rules), or the key file or the TLS client certificate file cannot be read. | Make a new key and `context add --replace`, or fix the file the reason names. |

  A context that is not up never stops the others. A key is read from its
  context's own file only, never from `NOPACS_KEY`, and no reason shows a key.
  The exit code is 0 when every context is `up` and 1 when any is not, with one
  line on standard error saying how many; `--json` gives the same as one
  document (`contexts`, each with `state` (`up`, `not_serving`, `down` or
  `key_refused`), `reachable` (true only for `up`), `error`, `keyId`, `holder`,
  `expireTime`, `grants`, `serverVersion`, `serverCommit` and `versionDiffers`,
  and the counts `reachable` and `failed`). In the interactive program the
  contexts screen shows the same states in its STATE column when "check servers" is chosen from
  its actions (`c`); it asks no server anything before that, and until then the
  column reads "not checked", which the line under the table explains.
- **The server's version.** `whoami` shows the server's version and commit, and
  `whoami`, `context add` and `context list --check` warn, with one line on
  standard error and no change to the exit code, when it differs from the
  program's: when both are releases (`vMAJOR.MINOR.PATCH`) the warning is for a
  different major or minor number, since a patch release changes nothing a
  client relies on; when either is a development build (a pseudo-version, a
  pre-release, a build with changes, or `unknown`) there is no number to trust,
  so it is for any difference, the commit included. A server too old to report a
  version is never warned about. The version is the one `nopacs-server version`
  prints.

```sh
nopacs context add lab1 --server https://archive.example.org:8443 \
    --key-file ~/.nopacs/lab1.key --ca-file ~/.nopacs/ca.pem --tenant lab1
nopacs context list
nopacs context list --check
nopacs --context lab1 storage list
nopacs --context lab1 tenant list
```

## The interactive program

`nopacs` with no arguments, when standard input and output are both a terminal,
opens a program with a menu, lists that scroll and detail screens: tenants (with
each tenant's grants, settings and audit log, its status that follows its events,
and its storages, receivers, senders with their health and a test of the peer,
jobs with a progress bar that follows the events, a job's failures, with cancel
and retry, receptions and quarantine, where a held file is released or
rejected, replicas with their repair and switch, retention rules with the studies
due and a disposal, holds, corrections with their previews, scrub findings, profiles
and a receiver's routes, and the audit seal's verification), the patients,
studies and series of a tenant with a series' headers and a download of what is
shown, keys, settings and the audit log. The screens that change the archive
follow the commands of the same names and show a preview before anything is
changed: editing the headers of a patient, study, series or instance (values hidden
unless asked for, which is audited), moving a study and merging a patient (with
the state of the identity rewrite, a refusal included), a batch delete from rows
marked in the catalog or from a catalog filter, with each target's outcome and the
job's pause, resume and cancel, a transfer of a patient or a study into another
tenant, copy or move, with its steps, a receiver's rule set versions (view,
make the next from the one under the cursor by adding, changing, moving and removing
its archive rules, or from a JSON file; try it on the latest studies and run it with the
receiver's name typed, force an activation with a reason, run none, explain a file or an
archived instance, hit counts), a tenant's
storage quota and its warning, a sender's allow-identified mark, and a replica's
attach (with its tier and recall settings), backfill, a recall from an archive
tier and a sample to verify. A rule set's forward rules are kept as they are when a
version is made from another; a JSON file changes them. It also has the tenant's de-identification screens: the
coverage report of the elements no rule named, with a refresh as a job; the
pixel templates, added from a JSON or CSV file and removed; a profile's versions
with where each is in force and what each does in plain words; a new version from
the rules editor (`e` on a version) or `$VISUAL`/`$EDITOR` (the action "open its
document in your editor"), checked at each change and
stored after the comparison and a note; a trial on a file here, a held file or an
archived instance, against the version before (values only when asked for); its
explanation, the comparison of any two versions, putting a version in force on a
receiver (the action "put it in force on a receiver"), and the re-run of a version over archived data (a preview first,
or a run with a reason); and a
header search with its attributes, a condition, a level, a count, a facet and
pages of rows. A storage and a receiver are added and changed as trials: the
type, then its fields (a directory's root and a bucket's endpoint are picked from
the installation's lists, a receiver's storage and profile version from the
tenant's; the profile is picked first, and archiving as received stays a choice
where the tenant allows it), then a test the server runs without saving (`--test-only` on the
command line shown: write, read, compare and remove for a storage; the port bound
for a moment, the TLS files and the profile version for a receiver, with a sample
file to try the profile on), and only then the save, with the etag the thing was
read with, so a change made by someone else meanwhile says so and offers to read
again. After a receiver is added the program says what the sender must set: the
AE title, the port, the host and the callers allowed; the host is the
installation's `server.public-url` when it is set, and otherwise the host the
program reached the server at. A new tenant (`a` on the Tenants list) ends on a list
of next steps (a storage, a receiver, access, the tenant's own screen). Every
change asks first. Retention shows the clock of every
tenant and confirms the time for all that are paused; Contexts lists the
command line's contexts and switches to one without leaving the program, with
the server's version in the header and a warning when it differs from the
program's, as `nopacs whoami` warns. The menu and the keys of each screen
are built from the caller's grants (a reader sees no Keys or Settings, and a
tenant's screens offer only what its role on the tenant allows, and a masked
key is offered none of what writes into archived files, deletes in bulk or chooses
where data goes); the server
checks every call whatever the menu offers. It
finds the server with the same flags and environment as the commands and is a
client of the same API ([internal/tui](../../internal/tui/doc.go)). With any
argument, or with either end not a terminal, `nopacs` prints the usage line and
exits 2.

**First run and contexts.** When nothing names a server (no flag, no variable and
no current context), the program opens on "Connect to a server" instead of
ending. It asks for the server's address, and for the key as a file: the path of
a file that holds it, or a key pasted into the screen, which the program writes
to a new file only you can read (the writer of `key create --out`, never over a
file that exists) and never keeps anywhere else. A CA file is asked for only for
a private authority. When a local socket is found in `/var/lib/nopacs`, where the
server's container image and documentation put it, "this computer" is offered as
a choice: it needs no key and saves nothing. The key is checked with the server
(who it is) before anything is saved; a server that refuses it leaves no context
and no pasted key file behind. Then the context is saved as `nopacs context add`
saves it and home opens. On the Contexts screen the same form adds a context
(`a`), and `d` removes the one under the cursor after its name is typed: only the
entry in the file goes, never the key file, and the program stays connected when
the one in use is removed. "make default" (`m`) makes the context under the cursor the default,
as `nopacs context use` does: every command, `nopacs mcp` started without
`--context`, and the next start of the program use it when none is named. The
program stays connected where it is; `enter` is what switches it.

**Keys.** The screen that shows a new key once offers `tab` to save it to a new
file (private, the same writer as `key create --out`, never over a file that is
there). A key's holder renews it from "Renew my key" (`r` on the Contexts screen,
or `/` and "renew my key"): the key in use makes its successor, which is written
to the key file of the context in use, replaced whole by a rename only after the
new key is complete and only when that file holds the key in use, or to a new file
of your choosing; the old key keeps working for the overlap. If the successor
cannot be saved it is shown once, as a new key is.

**Handing a tenant off and checking a bag.** On a tenant, "Check a bag" asks the
tenant what became of each file of a downloaded bag (present, changed, missing),
as `nopacs dataset check`; "Take back" returns a handed-off tenant to ready, as
`nopacs tenant reclaim` (offered to the local operator only, after its name is
typed). "Hand off" is commands only: it explains the hand-off and shows
`nopacs tenant export NAME --out FILE --key-out FILE`, and runs nothing, because
the transfer key is answered once, kept by nobody and written to a file of its
own that travels apart from the export. `nopacs tenant restore` is also commands
only: it takes a database address, a secret that is never typed into a screen.

The program is worked by the arrows and enter. The pictures below are made by a
script from a real server holding synthetic data, so they show what the program
draws (`make docs-screens` makes them again, and `make check-docs-screens` fails
when a screen no longer shows the words its picture does); the labels, times and
ports differ from one run to the next. The page [Screens of the interactive
program](../reference/screens.md) lists every screen, not only these.

![The program's home screen: the title card, what each tenant holds, and the numbered menu](../images/screens/home.svg)

The home screen, where `nopacs` opens. Up and down choose a line and enter opens it; `1` to `9` open a line by its number.

![A tenant's screen: what it holds, its space, its receivers and what waits, and its places in groups](../images/screens/tenant.svg)

A tenant's screen: from the home screen, enter on Tenants and enter on the tenant. Up and down choose a place, left and right move between the groups, enter opens it; the line above the keys is the `nopacs` command that does the same.

![The catalog's patients, with the selected patient's card under the list](../images/screens/catalog-patients.svg)

The catalog's patients: on the tenant's screen, choose catalog and press enter. Enter on a patient lists its studies, then its series, then its instances.

![The bar open on a tenant's screen, offering the quarantine place for what was typed](../images/screens/bar.svg)

The bar: `/` on any screen, then the start of a place, a name or an action; up and down choose among the completions, tab completes and enter goes there.

![The home screen's help page: what the screen is, its keys and the same on the command line](../images/screens/help.svg)

Help: `?` on any screen opens a page about it, with its keys and the commands that do the same.

- **Reading a screen.** The program opens on a home screen: the server and its
  version (with a warning when it differs from the program's), who is connected and
  what that caller may do, what the installation holds (for each tenant the
  patients, studies, series and instances, how many receivers are up, and how many
  quarantined files wait for a decision, read with the caller's own grants), and the
  menu. The first line of every screen is the path to it (`nopacs › Tenants › lab1 ›
  catalog › sub-… › ses-…`) with the server at the right; the line above the keys
  is the `nopacs` command that does the same (`$ nopacs catalog studies lab1
  sub-…`), so the screens teach the command line; and the last line lists the keys
  that fit the width, the most useful first, ending in `? more` when others do not
  fit (`?` lists them all). Counts are written with thousands separators, sizes in
  binary units, times in the local zone as date, time to the second and offset
  (2026-11-17 15:00:05 +03:00), states by a word that is colored by its
  meaning (the word is always there), and use against a bound as a bar with its
  percentage and numbers beside it.
- **The title card.** The home screen opens with the name drawn in large block
  characters (beside the card on 100 columns or more, above it when the height
  allows, the plain word in the card's title below 60 columns), and a small
  bordered card with what nopacs is, the server and its version, who is connected
  and what that caller may do. The server's address is on the home screen only: on
  every other screen the path in the first line is never cut for it.
- **Help on every screen.** `?` opens a page about the feature on the screen: what
  it is and why a person uses it, each key with what it changes and whether it asks
  first (only the keys the caller has), the `nopacs` commands that do the same, each
  with a line of what it does, and the page of these docs that goes further.
  Up, down and page keys scroll it; any other key closes it. A form takes text, so
  `?` is a letter there and `ctrl+g` opens the page instead; the screen it was opened
  from has the page.
- **What a screen is for.** Every screen draws a line under its title that says what
  the screen is for and what to do on it (at most two rows, left out below 20 rows),
  and a form begins with its own introduction. A flow ends on its result: a backfill,
  a disposal, a re-run, a check and a dry run of de-identification land on their job's
  screen, where the job's progress and next step are, rather than on a line saying it
  was queued. [Screens of the interactive program](../reference/screens.md) lists
  every screen with its purpose, who may open it, its keys, the API methods it calls,
  its command and what can be undone; it is made from the same table the program is
  built on.
- **Names are checked before anything is sent.** A form checks what was typed in a
  field of a known kind with the server's own parser before it calls the server: an AE
  title (at most 16 characters, PS3.5 6.2), a UID (PS3.5 9.1), a duration, a size such
  as `256MiB`, a retention period or start, and a catalog filter. The cursor goes to
  the first wrong field and the form says what is wrong and what is allowed, so a
  refusal does not arrive after the call. The AE titles of this server, on a node and
  on a new sender, are picked from the receivers' titles; a title that is not in the
  list can still be typed, and it is checked.
- **Live screens.** A screen about things that change by themselves refreshes while
  it is open: from the tenant's event stream where the server sends events
  (receptions, quarantine, jobs, a tenant's status), else every few seconds
  (tenants, receivers and senders, nodes, the home summary). The first line says
  `● live` with the time of the last answer; `ctrl+p` pauses every live screen
  (`○ paused`) and resumes it, with a fresh read. With no key for 5 minutes they
  refresh once a minute (`● live (slow)`), and with none for 15 the program pauses
  them by itself (`○ paused (idle)`), so a window left open stops reading the
  server; the next key reads at once and brings them back to their pace. A refresh keeps the selected row
  and its place on the screen when rows are added or move. Screens about things
  that do not change on their own have no timer.
- **States.** Each state has a dot before its word: a filled dot for up, ready,
  active, done, starting, waiting, down or failed, a hollow one for disabled,
  paused or not yet known, and the color (green, orange, red, gray) follows the
  meaning. The word is always beside the dot; with no color the shapes and the
  words remain.
- **Tables.** Every table runs down to the footer, whose last line says which row
  the cursor is on and of how many (`row 12 of 340`; `340+` while the server has
  more). Page up and down move a page, home and end go to the first and last row,
  `/` filters, enter opens, and under the table a pane gives the selected row whole
  (every cell, uncut) or what its feature says about it.
- **DICOM nodes.** On a tenant, the DICOM nodes place opens the receivers (who may send in) and the
  senders (where it sends out) as one table: direction, name, AE title, address,
  health and last activity, with the pane saying who may call a receiver or where a
  sender sends. `t` tries a sender's peer step by step and `a` adds a node in two
  steps (the direction and name, then what that direction needs; a node is added
  switched off); the row's actions (tab) switch a node on or off after its name is
  typed, and open the receptions of a receiver or the jobs of a sender narrowed to
  it.
- **A tenant's settings.** On a tenant, choose settings and press enter to open
  them in areas
  (receiving, de-identification, storage and space, retention, sending, quotas and
  warnings, search, other), each setting with its value, whether it is the tenant's
  own or inherited and from where, and a line of what it means; enter changes the
  one under the cursor, `d` removes the tenant's own value, and the actions (tab)
  show the plain list. Storages and the tenant's own screen show space as a bar of used against
  capacity or quota, with the numbers beside it.
- **Exploring the archive.** On a tenant, choose catalog and press enter: patients, then
  with enter a patient's studies, a study's series and a series' instances, esc
  going back one level. Each level has the columns a person needs (series in series
  order, instances in instance number order with the name of their SOP class) and
  says under the table what the selected row holds and where it came from; the
  row's actions (tab) show a series' record and checksum ("record") and download
  what the row stands for ("download"), and enter on an instance shows its header.
- **Searching.** On a tenant, choose search and press enter for a guided search. The attributes it can
  search on are listed with what each means and an example (every attribute has one);
  enter adds a condition
  on the selected one in steps (how to match, then the value in its expected form;
  for a text attribute the archive's own values are offered as a list, and a value
  typed that is none of them is still taken; a time is written `09:30:00`), the
  screen says the condition in words and as the `nopacs search` command. The `$` line
  above the keys quotes the real condition for the shell, so it pastes as shown.
  The screen's actions (tab) run it and count the rows ("run and count"), change the level,
  remove the last condition, offer worked examples and type a condition by hand. On
  the rows found, `v` asks for a field and lists the values the rows hold of it, with
  how many rows have each.
  The order of the rows is chosen there too: up to three fields, picked from those the
  server marks sortable at the level searched (`a` adds one, `d` removes one, left and
  right choose the direction). The order shows beside the conditions, in the command
  the screen prints, in the results and in an export, and a typed search carries it;
  changing the level clears it, since each level sorts by its own fields. It is
  `nopacs search --order` on the command line.
- **Keys and their expiry.** The key list shows when each key stops as a date and
  as how far off ("in 12 days", "expired 3 days ago"), when it was last used and
  the roles each key holds (the server sends them with the list; `nopacs key list`
  shows them too); choosing extend gives a key more time as it is (30 days, 90 days, a year or until a date, by
  `nopacs key extend`: its secret does not change); the sort action on the patient
  and study lists steps through the orders the server answers (newest first, by name, and for
  studies by study date); the instance level shows each file's size; renew makes
  a key's successor with the same holder and roles while the old key works
  on for an overlap you choose; revoke asks for the id first.
- **Key requests.** A person who holds no key can ask for one (`nopacs key request`);
  an installation administrator whose own key is not masked decides in the Keys area,
  "pending key requests" (`p`; `nopacs key requests` on the command line). The panel
  lists each request with its tenant, the role asked, whether the key is masked, and
  what the asker wrote, marked as their claim. Approve takes the code the asker reads
  out, with the role (never above the one asked, never admin), the life and the masked
  flag picked and the asker's choices preset; it warns that an unmasked key sees
  original patient values. Refuse takes a reason, and refuse all asks the server for
  the count first, for every tenant or for one. Each ends on a summary before anything
  is sent, and then on its result.
- **Making a key** (choose new on the key list) is one guided flow: the holder, the
  expiry (30 days, 90 days, a year, a date or never, bounded by the installation's
  longest key lifetime; a typed date lasts whole days, rounded up; never is offered
  to an administrator of the installation while `key.max-lifetime` is not lowered), masked or
  not, and the roles. A summary shows what will be made before anything is; one
  request makes the key with its grants. The secret is shown once, alone, and
  leaving that screen asks once more.
- **Picking instead of typing.** What exists is chosen from the server's list: a
  key, a tenant, a scope, a setting, a profile version or a catalog entry. Enter
  opens the list, typing narrows it, and the command line under the screen shows
  the choice at once. A whole key typed into a key field is hidden and refused.
  Adding or changing a configured thing runs the server's test first and shows
  each step with its outcome; it is saved only from there, and a step that
  failed can still be saved after a question that names it. A change sends only
  the fields changed and is refused if the thing changed meanwhile. A setting is
  set by picking its name, with the value fitted to its kind; a role is set by
  picking the key and the role, or the scope, from a key.
- **The `/` bar and the places.** Every screen is a place with its path, its
  title and its command line. `/` opens a bar on any screen: it filters a list as
  you type, or goes to a place, to a thing already shown, or to an action named
  by the start of its words (`create tenant` and `new key` find what is called
  otherwise on the screens); tab completes, and the last places are offered
  first. Arrows and enter reach everything: on the home screen and a tenant's
  screen the places are an arrow list (up and down choose, left and right move
  between groups, enter opens), a detail screen lists its actions the same way
  (when they are below the end of a short terminal, a line says so and the first
  enter shows them),
  and tab opens the menu of a list's actions. Only a few letters work as
  shortcuts, because they mean the same everywhere: `a` add, `e` change, `d`
  remove, `t` test and `u` undo, and space marks. No other letter opens a
  screen. Every table cell, numbers included, starts at the left of its column.
- **Marking and downloading.** Space marks a patient, study, series or instance in
  the catalog and in search results, per tenant, with the signs `[x]` (marked),
  `(x)` (inside a marked branch, so taken with it), `[-]` (left out of a marked
  branch) and `[~]` (something under it is marked).
  Marking inside a marked branch leaves that part out of it. Tab opens the
  list's actions; "view the selection" opens it as a tree with counts and sizes,
  each file counted once (a series marked and then its study is the study's files
  once, and a part left out is taken off once; the plan, which lists the archive,
  is the exact count),
  and its actions download it (with a plan first), show examples, send it,
  transfer it (admin) and batch-delete it (admin). A download shows its plan first
  (patients, studies, series, files, bytes, what is already whole, what an
  exclusion left out) and fetches nothing until chosen, with the command shown and
  a references file offered past six; "export" on search results does what
  `nopacs search export` does. Send, transfer and batch delete refuse a selection
  that holds exclusions where the command takes none.
- **Adding a receiver** checks before it calls: the name (1 to 63 lowercase letters,
  digits and hyphens, starting with a letter), the AE title and the other fields
  are checked here first, and the cursor moves to the first wrong field with what is
  allowed. A DICOM receiver's port is picked from the ports the installation
  allotted to the tenant: those no receiver holds (the first 50 are listed), then
  those it can share with the receivers named beside them; another allotted port can
  be typed; with none left the form says so and names the setting,
  `receiver.ports`, an administrator changes. The command line shown is quoted
  for the shell. Esc asks before it drops typed values.
- **Receivers, senders, nodes and storages** are added as trials: a receiver,
  sender or node on `a`, a try on `t`, a change on `e`, removal on `d`; turning
  it on or off, a receiver's routes, a node's query and retrieve, its receptions
  or jobs, and allow-identified are actions chosen from its screen. A
  sender or node is tried by the server without saving anything (a DICOM echo,
  then for a node a one-study C-FIND that asks for nothing that names a patient),
  each step shown with the peer's own words and time; a destination the
  installation refuses is shown as the refusal. After a receiver or node is
  added a panel says what the other side must set or list (the AE title, the
  port, the host, the callers). A sender is removed with its name typed and can
  cancel its queued and running jobs in the same step. A query's rows appear
  while the node is still answering.
- **Moving a tenant to another storage.** A storage's screen names the next step of
  moving off it, worked out from what the server holds (the storage's replicas, the
  series still pending or copying, and whether a switch is running), so the move can
  be left and picked up at any step with nothing kept by the program. "Move to another
  storage" lists the five steps: attach an empty storage as a replica, copy what the
  replica lacks (backfill), wait until the replica is in step, preview the switch, and
  confirm it. The screen says what the current step is for, what the choice does and
  what comes next. Nothing is sent before a summary is confirmed, the switch is tried
  as a validate-only call before the real one, and the attach is undone from the same
  screen while no switch runs. The commands are `nopacs replica attach`, `replica
  backfill` and `replica switch`. The screen reads the server when it opens and at the
  wait and switch steps, so after a backfill finishes it may still show the copy step
  until it is left and opened again.
- **Retention, holds and corrections.** Retention shows the forecast by month and
  the studies due within 30, 90 and 365 days; a rule is added or changed in steps
  and saved only after the server's check, and a removal shows what becomes due.
  A hold is placed from a target picked in the catalog after a summary and
  released on the hold's own screen. Correction forms pick their targets from the
  catalog and show their command; a relabel shows its before and after. A batch
  delete is paused and resumed from its screen. Check and dry-run de-identification
  jobs start with a version picker.
- **Quarantine, templates and codes.** A pixel template is guided: start from a held
  file, an archived instance or a file, read the device and size from the sample,
  place rectangles with live checks, see a preview on samples, then a preview of
  releasing the held files of that device. The quarantine list filters by reason,
  cause, receiver and device, and deciding then covers only the filtered set;
  its actions import lookup codes from a CSV file, find the codes of a value
  without keeping it, and open the coverage report.
- **Webhooks, settings, audit, backup and the worklist.** A webhook is added or
  changed as a trial: the event types chosen by group and preset (at most 16, or
  every type), a test delivery before anything is saved, and the signing secret
  shown once. A setting or a grant that is changed shows a summary and offers an
  undo (none for a secret setting). The audit filter and the checkpoints under the
  seal pick the key from a list. A backup of the installation is made from Home to
  a new file only its owner can read, never replacing one, and the screen shows its
  size and SHA-256. A worklist step is made from a form whose stations come from
  the callers the receivers' worklist blocks name.
- **Moving about.** Arrows, page up and down, enter to open, esc to go
  back (or to cancel a call that is waiting), `/` for the bar, `?` for the keys of
  the screen, `q` to quit; a letter never moves the cursor. A list loads 100 rows
  and the next 100 when the cursor nears the end. In a form, esc asks before it
  drops what was typed: esc again leaves, any other key keeps the form.
- **Lists that fail, and narrow terminals.** A list that cannot be loaded shows the
  server's own reason and says whether trying again can help. At 80 columns a table
  drops columns from the right before it cuts a time or a label, and the full row
  is in the pane under the table.
- **A masked key and what was archived as received.** A key made `--masked` is
  never answered an original value. On a series archived as received the program
  says so instead of opening an empty list: the series has no instances list and no
  download for that key, while its labels, counts, sizes and times are shown (see
  [masked keys](../concepts/security.md#keys-for-ai-agents-masked-keys)).
- **Nothing destructive happens on one key.** Revoking a key and removing a
  grant, a setting override or a tenant need its id or name typed; so do
  deleting, relabeling, replacing, editing, moving, merging, transferring,
  recalling and undoing and purging data (each shows its preview first; a batch
  delete asks for the tenant's name), detaching a replica, repairing a primary, removing a rule,
  releasing a hold and disposing of studies. A switch is confirmed by typing the
  first characters of the token its preview showed, or the primary's name.
- **Terminal.** It fits 80 by 24 and redraws on resize; at that size the home screen
  keeps its whole menu and gives way in the tenant summary above it, dropping the line
  that counts more tenants, then the held-files line, then tenant rows down to one,
  and the server card loses its box last, so no menu line is ever cut; there is no color when
  `NO_COLOR` is set, with `TERM=dumb`, or on Windows. The terminal is restored
  on quit, on SIGTERM and SIGINT, and on a panic.
