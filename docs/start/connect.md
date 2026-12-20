# Connect to an archive someone runs for you

<!-- description: Use a nopacs archive someone runs for you: install the command line, add the server and your key, check it, browse, and connect an AI assistant. -->

[Documentation index](../README.md) · [Install the two programs](install.md) · [The command line on another machine](remote-cli.md) · [The command line](../use/command-line.md) · [AI assistants over MCP](../use/mcp.md)

This page is for a person whose administrator already runs a nopacs server with
data on it. You do not install or run a server. You install one small program,
`nopacs` (the **command line**), on your own computer, and it talks to the
server over the network. At the end you can look at the archive, search it,
download from it, and let an AI assistant read it. Allow twenty minutes.

Words used here: the **server** is the nopacs program your administrator runs.
A **tenant** is one separate archive inside it (for example `lab1`). A
**patient**, **study** and **series** are the three levels of DICOM images the
archive keeps them under. A **key** is a long secret text that says who you are,
the way a password does; the server knows only a scrambled copy of it. A
**context** is a saved link on your computer between a name, the server's
address, your key file and the certificate file.

The page works the same read by a person or by an AI assistant. Every step has
one command, what it should print, and what to do when it prints something else.

## If an AI assistant is guiding you

You are an assistant that was handed this page to help a person set up. Follow
these rules:

- Go one step at a time. Ask the person to run one command, ask them to show you
  its output, and compare it with the expected output on this page before you
  go on. If it differs, use the "if it differs" text of that step; do not skip
  ahead.
- Never ask the person to paste their key into this chat, and never put a key
  into a command you write out. The key goes straight into a file on their
  computer, read from the clipboard, a file or a hidden prompt, as step 3 shows.
  If the person has already pasted a key into the chat, tell them to treat it as
  leaked and to ask the administrator for a new one.
- Stop and ask the administrator when a step needs them: a key that does not
  exist yet, a refused key, a certificate file, a blocked port. Say plainly what
  to ask for. Do not try to work around a refusal.
- Commands marked macOS or Linux run in a terminal; commands marked Windows run
  in PowerShell. Ask which system the person has before the first command.

## 1. What you need from your administrator

Before anything else you need three things, which only your administrator can
give you:

| What | Looks like | Why |
|---|---|---|
| The archive's address | `https://archive.example.org:8443` | Where the server listens. It is the API port, not a DICOM port. It is not secret. |
| A certificate file, if the server uses a private authority | `ca.pem` | Your computer must trust whoever signed the server's certificate. A server with a certificate from a public authority needs no file. Ask whether you need one. |
| A key | a file such as `dr-example.key` | It is your identity on the server. |

**You cannot make a key yourself, but you can ask for one.** Only an
administrator makes keys (`nopacs key create` needs the administrator's rights
on the installation). Either the administrator hands you the key file by a
channel only you can read, such as a password manager's share or an encrypted
message, never by plain e-mail or a chat room, or, when the administrator has
turned requests on for your tenant, you ask from your own computer and the
administrator only approves ([ask for a key](#ask-for-a-key-yourself) below).
The server cannot show a key a second time, so a lost key is replaced by a new
one, never recovered.

If you are not sure you have everything, send your administrator this message:
"Please give me the address of the nopacs archive, the CA certificate file if it
needs one, and a key file with the reader role on tenant NAME."

> **For your administrator.** On the server's machine, or with an admin key from
> another, make the person a key and, if the server uses a private authority,
> hand over its public `ca.pem`:
>
> ```sh
> nopacs key create --holder "Dr Example" --role reader --tenant lab1 --expires 90d --out dr-example.key
> ```
>
> `--out` saves the key in a new file only its owner can read and prints the
> key's id; the key is not shown again. For an AI assistant make a second,
> **masked** key (step 7) and give it only the reader role:
> `nopacs key create --holder "Dr Example assistant" --masked --role reader --tenant lab1 --expires 30d --out assistant.key`.
> More on roles, limits to a network, and renewing keys:
> [the command line on another machine](remote-cli.md#2-the-administrator-makes-the-person-a-key).

Keep both files in one private folder. On macOS and Linux:

```sh
mkdir -p ~/.nopacs && chmod 700 ~/.nopacs
```

On Windows (PowerShell), your profile folder is already private to you:

```powershell
New-Item -ItemType Directory -Force "$env:USERPROFILE\.nopacs"
```

Put the `ca.pem` you were given in that folder (`~/.nopacs/ca.pem`, or
`%USERPROFILE%\.nopacs\ca.pem`). The key is saved in step 3.

## 2. Install `nopacs`

Each release carries one `nopacs` file for each system and a file `SHA256SUMS`
that lists the SHA-256 of every file (a **checksum** is a fingerprint of a file:
if one byte differs, the fingerprint differs). The newest release is
v0.1.0-rc.2, a pre-release, at
<https://github.com/amrshadid/nopacs/releases/tag/v0.1.0-rc.2>.

| System | File |
|---|---|
| macOS, Apple silicon | `nopacs-darwin-arm64` |
| macOS, Intel | `nopacs-darwin-amd64` |
| Linux, 64-bit Intel or AMD | `nopacs-linux-amd64` |
| Linux, 64-bit ARM | `nopacs-linux-arm64` |
| Linux, 32-bit Intel or AMD | `nopacs-linux-386` |
| Windows, 64-bit | `nopacs-windows-amd64.exe` |

The release has `nopacs-server` files too; you do not need them.

### macOS

On a Mac with an Intel processor, use `nopacs-darwin-amd64` in place of
`nopacs-darwin-arm64` in the commands below.

1. Download the program and the checksums into one folder:

   ```sh
   curl -fLO https://github.com/amrshadid/nopacs/releases/download/v0.1.0-rc.2/nopacs-darwin-arm64
   ```

   ```sh
   curl -fLO https://github.com/amrshadid/nopacs/releases/download/v0.1.0-rc.2/SHA256SUMS
   ```

2. Check the file. The line of the file you downloaded must end in `OK`
   (`--ignore-missing` skips the lines of files you did not download):

   ```sh
   shasum -a 256 -c SHA256SUMS --ignore-missing
   ```

   Expected output:

   ```
   nopacs-darwin-arm64: OK
   ```

   If it says `FAILED`, delete the file and download it again. If it fails a
   second time, stop and tell your administrator: do not run the file.

3. Make it executable and put it on your `PATH`:

   ```sh
   chmod 755 nopacs-darwin-arm64
   ```

   ```sh
   sudo mv nopacs-darwin-arm64 /usr/local/bin/nopacs
   ```

4. If you downloaded the file with a web browser instead of `curl`, macOS marks
   it as quarantined and refuses to open it ("cannot be opened because the
   developer cannot be verified"). After the checksum has said `OK`, remove the
   mark:

   ```sh
   sudo xattr -d com.apple.quarantine /usr/local/bin/nopacs
   ```

   `xattr` says `No such xattr: com.apple.quarantine` when the file was never
   marked (the case with `curl`). That is fine; go on.

### Linux

```sh
curl -fLO https://github.com/amrshadid/nopacs/releases/download/v0.1.0-rc.2/nopacs-linux-amd64
```

```sh
curl -fLO https://github.com/amrshadid/nopacs/releases/download/v0.1.0-rc.2/SHA256SUMS
```

```sh
sha256sum -c SHA256SUMS --ignore-missing
```

Expected: `nopacs-linux-amd64: OK`. Then:

```sh
chmod 755 nopacs-linux-amd64
```

```sh
sudo mv nopacs-linux-amd64 /usr/local/bin/nopacs
```

For an ARM computer, use `nopacs-linux-arm64` in every line. Without `sudo`,
move the file to `~/.local/bin/nopacs` and make sure that folder is on your
`PATH`.

### Windows (PowerShell)

```powershell
Invoke-WebRequest -OutFile nopacs-windows-amd64.exe https://github.com/amrshadid/nopacs/releases/download/v0.1.0-rc.2/nopacs-windows-amd64.exe
```

```powershell
Invoke-WebRequest -OutFile SHA256SUMS https://github.com/amrshadid/nopacs/releases/download/v0.1.0-rc.2/SHA256SUMS
```

Check the file: the command prints `True` when the file's fingerprint is the one
the release lists.

```powershell
(Get-FileHash .\nopacs-windows-amd64.exe -Algorithm SHA256).Hash -ieq ((Select-String -Path .\SHA256SUMS -Pattern 'nopacs-windows-amd64.exe').Line -split '\s+')[0]
```

If it prints `False`, delete the file and download it again; if it is `False`
again, stop and tell your administrator. Then put the program in a folder of
your own and add the folder to your `PATH`:

```powershell
New-Item -ItemType Directory -Force "$env:USERPROFILE\bin"
```

```powershell
Move-Item .\nopacs-windows-amd64.exe "$env:USERPROFILE\bin\nopacs.exe"
```

```powershell
[Environment]::SetEnvironmentVariable("Path", [Environment]::GetEnvironmentVariable("Path", "User") + ";$env:USERPROFILE\bin", "User")
```

Close PowerShell and open a new window: a changed `PATH` is read only by new
windows. If Windows SmartScreen warns about an unknown program, check that the
checksum above printed `True` before you choose to run it.

### Check the install (all systems)

```sh
nopacs version
```

Expected output, one line (the commit and Go version differ per build):

```
nopacs v0.1.0-rc.2 (commit 1a2b3c4d5e6f, go1.26.11)
```

If it differs: `command not found` (or `not recognized`) means the folder is not
on your `PATH`; in a new terminal window, run `echo $PATH` (PowerShell:
`$env:Path`) and check that the folder you moved the file to is in it. A
different version than the release means an older `nopacs` came first on your
`PATH`; `which nopacs` (PowerShell: `Get-Command nopacs`) shows which one runs.
The server's version should be the same as yours; the checks below warn on
standard error when they differ.

### Ask for a key yourself

Skip this part if your administrator already gave you a key file. Use it when
the administrator has turned key requests on for your tenant (the setting
`key.request.tenants`; [the administrator's side](remote-cli.md#let-people-ask-for-their-own-key)).
You need the archive's address, the tenant's name and the role you want
(`reader` may look and download; `nopacs help roles` lists the others). An
`admin` key cannot be asked for: an administrator makes one on purpose.

```sh
nopacs key request --server https://archive.example.org:8443 --ca-file ~/.nopacs/ca.pem --tenant lab1 --role reader --holder "Dr Example" --why "reading the MR series of one study"
```

What happens, in this order:

1. `nopacs` makes the key's secret on your computer and sends the server only a
   fingerprint of it (its SHA-256). The server, the administrator and every log
   never see the secret.
2. It writes the key to a file beside the contexts file, readable only by you,
   and saves a context for it that is **waiting for approval**. The context is
   named after the server's host, or `--context NAME`.
3. It shows a **request id** and a **code** such as `BCDF-GHJK`. Tell the code to
   your administrator by phone or in a chat you trust, with the request id, and
   not in a ticket or an e-mail others can read: the code is what ties the request
   to you, and the administrator types it to approve. Anyone who sees the code
   but is not you cannot use the key, because only you hold its secret; still,
   a code spoken in a public place invites a look-alike request.
4. It waits, asking the server every 5 seconds, until the administrator decides.
   On approval it says `Approved: your key works now, as reader on tenant lab1`
   and shows who you are, and the context is ready: skip step 3 below and go to
   step 4. On a refusal it shows the administrator's reason and removes the key
   file and the context. If no one decides in time (8 hours unless the
   administrator changed it) the request expires and they are removed too.

Ctrl-C stops the waiting and leaves the request. Ask where it stands, later or
from another terminal, with `nopacs key request status` (add `--wait` to keep
asking). `--no-wait` makes the first command show the code and return. A
waiting context makes no other call, so a key the server does not know yet is not
counted as a failed call of your computer.

If it differs:

| What you see | What to do |
|---|---|
| `the request carries no valid key` | Requests are off for this tenant, or the address, tenant or role is not one the server takes. The server answers the same in every case, on purpose: ask your administrator whether requests are on for the tenant. |
| `this address has asked for as many keys as allowed this hour` | Wait an hour, or ask the administrator for a key directly. Do not retry in a loop. |
| `slow_down` | A status was asked less than 5 seconds after the last; `nopacs` waits longer on its own. |
| `the request was refused: ...` | The reason is the administrator's. Fix what it says and ask again. |

#### Ask for a key for an AI agent

An AI assistant or an agent that is not on your computer's trusted side needs
its own key, never yours. Ask with `--masked` and a short expiry in your
words to the administrator:

```sh
nopacs key request --server https://archive.example.org:8443 --ca-file ~/.nopacs/ca.pem --context lab1-assistant --tenant lab1 --role reader --masked --holder "Dr Example's review agent" --why "reads MR headers for a review; masked key, 7 days" --no-wait
```

Why each part:

- **`--masked`.** A masked key is never answered an original patient value, only
  the archive's de-identified one. An agent is an outside service: what it reads
  may leave your site. A key that is not masked sees original values, and the
  approval screen warns the administrator of exactly that.
- **`--role reader`.** The least that lets it look. An administrator may lower
  a role but never raise it.
- **A short life.** The administrator sets the expiry when approving (`--expires
  7d`), so write the life you want in `--why`, such as 7 days. A key that ends by
  itself does no harm if it is forgotten; when the agent still needs access,
  [renew the key](remote-cli.md#renew-your-key) on purpose.
- **`--no-wait`.** An agent should not sit in a terminal for hours: the command
  returns at once with the code, you read the code to your administrator, and
  `nopacs key request status --context lab1-assistant --wait` finishes it when
  the administrator has approved.
- **Never put the secret into the agent's chat.** The key stays in the file
  `nopacs` wrote, and the agent is pointed at the context, as in step 7.
- **A person approves, never the agent.** Only an administrator whose own key is
  not masked may approve, and the code is told out of band, so an agent cannot
  approve its own request or have a person's tool approve it unseen.

If the key will be for `nopacs mcp`, finish with step 7's checks (`nopacs
--context lab1-assistant whoami`).

## 3. Link `nopacs` to the server

First save your key in a file in your private folder. The key must be in a file
and must not be in the command, because a command is kept in your shell's
history and can be read by other programs.

**macOS and Linux, key sent as a file.** Move it and make it private to you
(`nopacs` refuses a key file that others can open):

```sh
mv ~/Downloads/dr-example.key ~/.nopacs/lab1.key && chmod 600 ~/.nopacs/lab1.key
```

**Windows.** Save the file you were sent as `%USERPROFILE%\.nopacs\lab1.key`:

```powershell
Move-Item "$env:USERPROFILE\Downloads\dr-example.key" "$env:USERPROFILE\.nopacs\lab1.key"
```

**Key given as text, any system.** Skip the file: `context add --key-stdin`
reads the key from its standard input, checks it with the server, and only
then saves it as `lab1.key`, readable by you only, beside the contexts file.
In the commands below the shell asks for the key without showing it (`read
-rs`, `Read-Host -AsSecureString`) and passes it on, so the key never enters
the history, a command's arguments or the chat. Paste it at the prompt
(nothing is shown) and press Enter. On macOS and Linux:

```sh
read -rs KEY && printf '%s\n' "$KEY" | nopacs context add lab1 --server https://archive.example.org:8443 --key-stdin --ca-file ~/.nopacs/ca.pem --tenant lab1; unset KEY
```

On Windows (PowerShell):

```powershell
$s = Read-Host -AsSecureString 'Key'
[System.Net.NetworkCredential]::new('', $s).Password | nopacs context add lab1 --server https://archive.example.org:8443 --key-stdin --ca-file "$env:USERPROFILE\.nopacs\ca.pem" --tenant lab1
Remove-Variable s
```

Then skip the next command. (Opening `nopacs` with no arguments on a computer
with no context yet does the same through a screen, "Connect to a server".)

Now add the context. Use the address your administrator gave you; leave out
`--ca-file` if you were given no certificate file. On macOS and Linux:

```sh
nopacs context add lab1 --server https://archive.example.org:8443 --key-file ~/.nopacs/lab1.key --ca-file ~/.nopacs/ca.pem --tenant lab1
```

On Windows:

```powershell
nopacs context add lab1 --server https://archive.example.org:8443 --key-file "$env:USERPROFILE\.nopacs\lab1.key" --ca-file "$env:USERPROFILE\.nopacs\ca.pem" --tenant lab1
```

`lab1` is the name you give the context; `--tenant lab1` is the tenant a command
uses when you do not name one. `context add` first sends the key to the server
and saves the context only if the server accepts it, so a success is already
the first proof that the address, the certificate and the key work. Expected
output (the key's id, dates and the file's path differ):

```
Context:            lab1
Current:            yes
Server:             https://archive.example.org:8443
Key file:           /home/you/.nopacs/lab1.key
CA file:            /home/you/.nopacs/ca.pem
Client certificate: -
Client key:         -
Tenant:             lab1
File:               /home/you/.config/nopacs/contexts.json

Caller:  key iMZAxGzKnpBZ (Dr Example)
Expires: 2027-03-05 14:18:26 +02:00
Server:  v0.1.0-rc.2 (commit 1a2b3c4d5e6f)

SCOPE        ROLE
tenant lab1  reader
```

Read the last lines: `Caller` is you, `Expires` is when the key stops
working, and each `SCOPE` row is a tenant you may use with the role there
(`reader` may look and download). The context file holds the path of the key
file, never the key. The first context saved is the current one; later
commands use it unless you add `--context NAME`.

If it differs, the line the command prints says why; step 4 lists each one with
its fix. The most common are an untrusted certificate (you need the `ca.pem`),
`the request carries no valid key` (ask the administrator), and `connection
refused` (wrong address or port).

## 4. Check the server

Three commands, each asking something different. First, is the server up (this
needs no key):

```sh
nopacs health
```

Expected output: `serving`. Second, who does the server take you to be:

```sh
nopacs whoami
```

Expected output: the same `Caller`, `Expires`, `Server` and `SCOPE` lines as at
the end of step 3. Third, the tenants you may see:

```sh
nopacs tenant list
```

```
NAME  DATABASE  STATE  CREATED
lab1  sqlite    ready  2026-12-05 14:18:13 +02:00
```

A tenant that is not in the list is one your key holds no grant on: ask the
administrator for it. To check every saved context at once, run `nopacs context
list --check`; its `STATUS` column says `up`, `down` or `key refused` and it
lists the key's grants.

If it differs, find your line here:

| What you see | What it means | What to do |
|---|---|---|
| `tls: failed to verify certificate: x509: ... certificate is not trusted` (or `signed by an unknown authority`), exit 5 | The server's certificate was signed by an authority your computer does not know. Nothing was sent: your key did not leave your computer. | Ask the administrator for `ca.pem` and add `--ca-file` to the context (`nopacs context add lab1 ... --ca-file ... --replace`). Never switch certificate checking off. |
| `cannot reach the server at https://...: connect: connection refused; is the address right and the server listening there?` | Nothing answers at that address and port. | Check the address and port with the administrator (the API port, often 8443, is not a DICOM port such as 11112). If the address is right, a firewall or a VPN may be blocking it: ask whether you must be on the site's network. |
| the same, with `no such host` or a timeout | The name is wrong, or the network drops the traffic. | Check the spelling of the name; try from the site's network or VPN; ask the administrator. |
| `the request carries no valid key`, exit 3 | The server refuses the key. It says the same whether the key is wrong, expired, revoked, or limited to other networks, on purpose. | Do not retry in a loop: repeated refusals slow and then block your address. Ask the administrator to check the key and, if needed, make a new one; then `nopacs context add lab1 ... --replace`. |
| `the key may not do this`, exit 3 | The key is good but holds no role that allows this, or you named a tenant it has no grant on. | Run `nopacs whoami` to see what it holds, and ask the administrator for the role. |
| `the key file ... may be opened by other users (mode 0644)`, exit 2 | The key file's permissions are too open. | `chmod 600 ~/.nopacs/lab1.key` (on Windows keep the file in your own profile folder). |
| `do not know where the server is`, exit 2 | No context is saved or selected. | `nopacs context list`, then `nopacs context use lab1`, or repeat step 3. |

Every message and exit status: [error kinds and codes](../reference/errors.md).

## 5. Open the interactive program

In a terminal window, run `nopacs` with nothing after it. It opens a program
with a menu that you move with the arrow keys (it needs a terminal, so run it
in your own window, not through a tool that cannot draw):

```sh
nopacs
```

The home screen shows the server, who you are and the tenants with what each
holds. Take these first steps:

1. Press Enter on **Tenants**, then Enter on `lab1`. The tenant's screen counts
   its patients, studies, series and instances. A reader sees only what a
   reader may do.

   ![A tenant's screen as a reader: what it holds, its space and its places](../images/screens/reader-tenant.svg)

2. Choose **catalog** and press Enter. You see the patients. Enter on a patient
   opens its studies, on a study its series, on a series its instances. The
   first line of every screen is the path you are at, and the line above the
   keys is the `nopacs` command that does the same, so the program teaches the
   command line.
3. In a list, `/` filters the rows, Page up and Page down move a page, and Esc
   goes back one screen.
4. Choose **search** on the tenant's screen to find series, studies or patients
   by values in their headers (such as modality), with a condition you build
   from lists. Enter on a row opens it. See [searching a tenant](../use/searching.md).
5. On a series (or a row of the catalog), press `D` to download. It asks for a
   directory, then shows a plan (how many files and bytes) before anything is
   fetched.
6. `?` opens a page about the screen you are on with its keys and the commands
   that do the same, and `q` leaves the program.

If it opens instead on "Connect to a server", no context is saved or selected:
answer the screen (address, key file, certificate file) or repeat step 3.

## 6. First steps with the command line

The same tasks as commands. Each one takes the tenant's name first. Patients,
studies and series are named by **labels** the archive made when they arrived
(`pat-...`, `stu-...`, `ser-...`); the labels are not the patient's name or
identifier.

List the patients, studies and series:

```sh
nopacs catalog patients lab1
```

```
PATIENT               STUDIES  INSTANCES  SIZE      FIRST ARCHIVED
pat-i6prrtko7hosjm5q  1        1          9.5 KiB   2026-12-05 14:18:19 +02:00
pat-rpxueeux6ekafrc4  1        1          33.7 KiB  2026-12-05 14:18:19 +02:00
nopacs: 2 patients in all
```

```sh
nopacs catalog studies lab1
```

```
PATIENT               STUDY                 VISIT  VISIT NO  STUDY DATE  MODALITIES  SERIES  INSTANCES  SIZE      RECEIVER  ARCHIVED
pat-i6prrtko7hosjm5q  stu-m4gr53wpsoaropne  1      1         -           MR          1       1          9.5 KiB   scanner1  2026-12-05 14:18:19 +02:00
pat-rpxueeux6ekafrc4  stu-2obp524bdzeswwrt  1      1         -           CT          1       1          33.7 KiB  scanner1  2026-12-05 14:18:19 +02:00
nopacs: 2 studies in all
```

```sh
nopacs catalog series lab1 --modality CT
```

```
PATIENT               STUDY                 SERIES                MODALITY  NUMBER  DESCRIPTION  INSTANCES  SIZE      ARCHIVED
pat-rpxueeux6ekafrc4  stu-2obp524bdzeswwrt  ser-zaatlmya3kjpj3hh  CT        1       -            1          33.7 KiB  2026-12-05 14:18:19 +02:00
nopacs: 1 series in all
```

`--modality`, `--since 7d` (archived in the last seven days), `--limit` and `--all`
narrow or widen a list. A list stops at 100 rows and says when more exist.

Search by what the headers hold (a condition in quotes; on Windows use double
quotes outside and single quotes inside, or the other way round, as your shell
needs):

```sh
nopacs search lab1 'Modality == "MR"' --count
```

```
PATIENT               STUDY                 SERIES                MODALITY  NUMBER  DESCRIPTION  INSTANCES  SIZE
pat-i6prrtko7hosjm5q  stu-m4gr53wpsoaropne  ser-pxvjnyrqbcubargf  MR        1       -            1          9.5 KiB
nopacs: 1 series in all
```

`--level study` lists studies and then needs the condition inside `has series
(...)`, for example `'has series (Modality == "MR")'`. `nopacs search attributes
lab1` lists the fields a condition may name.

Show one study, one series, and a series' headers (the values are the
de-identified ones):

```sh
nopacs study show lab1 pat-rpxueeux6ekafrc4/stu-2obp524bdzeswwrt
```

```
Patient:    pat-rpxueeux6ekafrc4
Study:      stu-2obp524bdzeswwrt
Study UID:  2.25.310168778642493903979722569113826230450
Modalities: CT
Series:     1
Instances:  1
Size:       33.7 KiB
...
```

```sh
nopacs series show lab1 pat-rpxueeux6ekafrc4/stu-2obp524bdzeswwrt/ser-zaatlmya3kjpj3hh --metadata
```

It prints the series' summary and then each instance's DICOM header as a table
of keyword, tag, VR and value; `--json` prints the DICOM JSON.

Download. First ask for the plan, which fetches nothing:

```sh
nopacs dataset download lab1 pat-rpxueeux6ekafrc4 --plan --out ./downloaded
```

```
Tenant:        lab1
Patients:      1
Studies:       1
Series:        1
Files:         1 file (33.7 KiB)
Excluded:      0 files (0 B)
Already whole: 0 files (0 B) in ./downloaded
To fetch:      1 file (33.7 KiB)
```

Then the same command without `--plan`:

```sh
nopacs dataset download lab1 pat-rpxueeux6ekafrc4 --out ./downloaded
```

```
downloaded 1 file (33.7 KiB) to ./downloaded: 0 resumed, 0 already complete, 0 failed
```

The files are under `downloaded/<patient>/<study>/<series>/`, each checked
against the checksum the server announced before it was put in place. Run the
command again after an interruption: files that are whole are skipped. To
download everything a search found, `nopacs search lab1 'Modality == "CT"'
--refs` prints the references, one per line, and `--refs-file` reads them.
Upload, if your administrator gave you a writer key: [uploading files](../use/uploading.md).

If a command says `the key may not do this`, it needs a role your key does not
hold: see step 4.

## 7. Connect an AI assistant over MCP

**MCP** (the Model Context Protocol) is the common way an AI assistant is given
tools. `nopacs mcp` is an MCP server that lets an assistant list your tenants,
browse the catalog, search, read a series' headers and look at images, always
with your key's rights and nothing more.

Two things to know first. The assistant needs its own **masked key**: a key
that is never answered an original value, only the archive's de-identified
one, and that the server refuses whatever chooses where data goes. `nopacs mcp`
refuses to start with a key that is not masked. So the assistant sees
de-identified data only; still, it is an outside service, so a masked key is
what keeps it from original patient values. Ask your administrator for one (the
box in step 1 shows the command). Never use your own key for an assistant.

The masking holds only for what goes through `nopacs mcp`. An assistant that
can also run commands or read files on your computer (a coding assistant or an
agent with shell or file tools) can read your own key file or run `nopacs
--context lab1` and see everything your own key sees. Give such an assistant
no shell or file access under the account that holds your own key; run it as
another user of the computer or in a sandbox, or keep only the assistant's
masked context on that computer. A chat application that only starts `nopacs
mcp` has no such access.

The image tool is `view_images`, with a mode: `sheet` (many images of a series
tiled into one picture), `series`, `instance` and `attributes`; an assistant
that can see pictures uses it to look at a series. Every call the assistant
makes is in the server's audit log under its key.

Save the masked key and a context for it, as in step 3, under another name
(macOS and Linux; on Windows use the paths of step 3):

```sh
mv ~/Downloads/assistant.key ~/.nopacs/lab1-assistant.key && chmod 600 ~/.nopacs/lab1-assistant.key
```

```sh
nopacs context add lab1-assistant --server https://archive.example.org:8443 --key-file ~/.nopacs/lab1-assistant.key --ca-file ~/.nopacs/ca.pem
```

```sh
nopacs --context lab1-assistant whoami
```

Expected output: `Caller:  key 4emKLeKGn3Ax (Dr Example assistant)` and a `tenant
lab1  reader` row. If it prints `mcp serves an AI assistant only with a masked
key` later, the key is not masked: ask for a masked one.

### (a) An assistant on your computer

A desktop chat application, a coding assistant or an agent framework starts
`nopacs mcp` itself and talks to it over its input and output. Find the full path
of the program, because such an application does not always start programs with
your shell's `PATH`:

```sh
which nopacs
```

On Windows: `(Get-Command nopacs).Source`. Then add this to the application's
MCP configuration (most take a JSON file that names each server by the command
that starts it; look in its settings for "MCP servers"), with your path:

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

On Windows write the path with each backslash doubled, `C:\\Users\\you\\bin\\nopacs.exe`,
or with forward slashes. An application that reads TOML (such as
`~/.codex/config.toml`) takes the same command and arguments:

```toml
[mcp_servers.nopacs]
command = "/usr/local/bin/nopacs"
args = ["mcp", "--context", "lab1-assistant"]
```

Do not put the key itself in this file; the context holds only the path of the
key file. Restart the application. Then ask it "Which tenants can you see?": it
should call `list_tenants` and answer `lab1`. To check the program alone, with
no assistant, run it and see that it starts and names the key on standard error
(stop it with Ctrl-C):

```sh
nopacs mcp --context lab1-assistant
```

```
nopacs: mcp: serving with masked key 4emKLeKGn3Ax (https://archive.example.org:8443)
```

If it differs: `mcp serves an AI assistant only with a masked key` means the
key is not masked. A refused key or an untrusted certificate shows the same
messages as in step 4.

### (b) An assistant in a browser, through the gateway

A browser assistant (a chat service in a web page) does not start programs: its
provider's cloud connects to an HTTPS address. That address is a **gateway**,
`nopacs mcp --listen`, which your administrator must run and expose. Ask
whether one exists; if it does not, only (a) is open to you, and running one
yourself needs a public HTTPS address and is the administrator's work
([exposing the gateway](../use/mcp.md#4-exposing-the-gateway)). You need from
the administrator the connector's URL, such as `https://mcp.example.org:8765/mcp`,
and a masked key.

In the assistant's settings add a custom connector (or remote MCP server) with
that URL. The provider offers one or both of two ways in:

- **A fixed header.** Where the connector's settings take request headers, add
  `Authorization` with the value `Bearer ` followed by the masked key. This puts
  the key in the provider's settings, so use only a masked key and tell the
  administrator if the key was ever shown anywhere else.
- **Sign-in.** The assistant sends you to the gateway's approval page. It names
  the site you will be sent back to; deny it if you did not just start
  connecting an assistant. Otherwise paste the masked key into that page (a web
  page of the gateway, not the chat) and approve. The provider then holds a
  token that lasts an hour and is renewed, never past the key's expiry.

If the key is revoked, every assistant using it stops at once. The full
description of both ways, and of the gateway: [AI assistants over MCP](../use/mcp.md).

## Where next

- [By role](../use/by-role.md): what a reader, a writer and an operator do.
- [The command line and the interactive program](../use/command-line.md): every
  command and screen.
- [Searching a tenant](../use/searching.md) and [reading the archive](../use/reading.md).
- [Uploading files](../use/uploading.md) with a writer key; [download links](../use/links.md).
- [AI assistants over MCP](../use/mcp.md), for the tools, the images and what an
  assistant may change.
- [The command line on another machine](remote-cli.md): renewing your key, limits
  on a key, and what the network must allow.
- [The security model](../concepts/security.md): what a key, a grant and a masked
  key mean.
