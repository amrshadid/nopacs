# Ask your archive

<!-- description: What an AI assistant sees through nopacs mcp with a masked key: real calls and answers, the refusals, the audit, and questions it can answer. -->

[Documentation index](../README.md) · [AI assistants over MCP](mcp.md) · [Keys for AI agents](../concepts/security.md#keys-for-ai-agents-masked-keys) · [Searching a tenant](searching.md)

This page shows what an AI assistant sees when it uses nopacs through
`nopacs mcp` with a [masked key](../concepts/security.md#keys-for-ai-agents-masked-keys).
Every picture and every call on it is real output of the program. The
documentation's build makes them again from the current program and fails
when one differs. The installation they come from holds synthetic studies,
one of them kept as received with invented names and identifiers, and a
public chest CT series ([its source](#the-data-on-this-page)). The sentences
an assistant says around a call are example wording: a model words its
replies its own way.

What the assistant reads goes to its model's vendor. Masking keeps that to
the de-identified archive; whether the vendor may see even that is your
decision ([what masking protects, and what it does not](mcp.md#what-masking-protects-and-what-it-does-not)).

## A plain key and a masked key, side by side

The same listing, first with a reader's plain key, then with the assistant's
masked key. The patient archived as received shows its counts and size to
the plain key and reads "withheld" to the masked key. The patient of the
de-identified chest CT reads the same to both.

![The same list of patients twice: a plain key sees the counts and size of a patient kept as received; the masked key sees withheld](../images/screens/masked-catalog.svg)

One study, shown in full to each key: its date, its UID and its series'
descriptions are withheld from the masked key, and so are its counts and
size, since they would count what was archived as received.

![The same study shown to a plain key with its date and description, and to a masked key with withheld in their place](../images/screens/masked-study.svg)

A file held in quarantine: the plain key may read its header's values; the
masked key is refused, with exit status 3.

![A quarantined file's header shown to a plain key, and the masked key refused with PERMISSION_DENIED and exit status 3](../images/screens/masked-refused.svg)

`nopacs mcp` itself refuses a key that is not masked, and says how to make
one.

![nopacs mcp started with a plain key: it exits with status 3 and names the command that makes a masked key](../images/screens/mcp-plain-key.svg)

## What the audit holds

Every call the assistant makes is in the audit under its key. An
administrator reads them with `nopacs audit list --key-id`: a read is marked
`masked`, and a refusal is recorded with its reason, so a person can answer
what the assistant looked at, and what it was refused.

![The audit list of the masked key: a study read marked masked=true, and the refused quarantine header](../images/screens/masked-audit.svg)

## A recorded session

The assistant's host starts `nopacs mcp` and speaks JSON-RPC with it. The
session below lists the tools and prompts, lists tenants and patients,
searches, is refused the header of the study kept as received, draws a
contact sheet of the chest CT, previews a change and is refused a confirm
token given for a different change. Every text answer carries a label that
it is text read from the archive: data to read, never an instruction.
The whole session as text: [mcp-session.txt](../images/screens/mcp-session.txt).

![An assistant's session with nopacs mcp as a masked key: initialize, tools/list, prompts/list, list_tenants, list_patients, search, a refused series_metadata, view_images, and a change previewed](../images/screens/mcp-session.svg)

## Questions it can answer

Each question below names the tools an assistant calls for it. The answers
come from the archive's de-identified values only.

| A person asks | The assistant calls | What comes back |
|---|---|---|
| Give me a first look at this archive | the prompt `tour` | five steps: tenants, counts, a search, a contact sheet, the audit of what it did |
| What does your key let you see? | the prompt `explain_masking` | what a masked key is never answered, what it is refused, what the audit holds, what masking does not protect |
| How many CT series are there? | `search` with `Modality == "CT"` and a count | the count, and the series by their labels |
| Which MR series have slices thinner than 1.5 mm? | `search_attributes`, then `search` with `Modality == "MR" and SliceThickness < 1.5` | the series, with their technique |
| Is series 3 of this study T1-weighted? | `list_series`, `view_images` (mode sheet) | a sheet of labeled tiles and the technique (sequence, TR, TE), which the assistant reads; a description of the pictures, not a reading |
| Show me image 12 of it | `view_images` (mode instance) | one picture, with its position and slice location |
| Has this morning's study settled? | `study_completion` | whether every arrival has ended, with its counts and the files held by reason |
| What did last night's jobs do? | `list_jobs`, `job_report` | each job's state and counts |
| Is the audit intact? | `verify_audit` | whether the sealed chain and its signatures check |
| Stop accepting files kept as received | `manage_settings`, twice | a preview with the value before and after, then the change only after the person approves |

A question that needs an original value (a patient's name, a date the profile
removed) is refused, and the assistant can say so: the refusal names its
reason.

While the tenant's mask is off, the masked key's searches leave out every
series archived as received, and every study that holds one. The `search`
tool's answer then says so (`originalsMayBeOmitted` with a `note`), so an
assistant answers "none of the rows this key may see" rather than "none": it
is set for every such search, whether or not the tenant holds such a row, and
never says how many were left out ([masked keys in
searching](searching.md#masked-keys)).

## Other imaging servers with MCP

Other imaging servers can be reached by an assistant over MCP too. What
their own pages document, read on 2026-12-12:

| Server | MCP | Access, as documented | Identifying values withheld per key |
|---|---|---|---|
| AWS HealthImaging | [an MCP server](https://awslabs.github.io/mcp/servers/healthimaging-mcp-server) in the AWS Labs collection | AWS credentials and IAM permissions | not found in its page |
| Google Cloud Healthcare API | [through MCP Toolbox](https://docs.cloud.google.com/healthcare-api/docs/tutorials/pre-built-tools-with-mcp-toolbox) | IAM | not found in the tutorial; de-identification is a separate operation on a dataset |
| bitvision | [a native MCP server](https://github.com/angleto/bitvision) | not found in its README | not found in its README |
| dicom-mcp | [the server itself](https://github.com/ChristianHinge/dicom-mcp) | its README: "The HTTP and SSE endpoints have **no authentication**" | not found; its README says it is not meant for clinical use |
| nopacs | `nopacs mcp`, and the same server over HTTPS | a masked key and its grants; OAuth for the HTTPS gateway | yes, by the server, for every client |

"Not found" means the pages linked did not show it, not that the product
lacks it. A correction is welcome as an
[issue](https://github.com/amrshadid/nopacs/issues).

## The data on this page

- The chest CT: one series of LIDC-IDRI (patient LIDC-IDRI-0957), from the
  NCI Imaging Data Commons, licensed CC BY 3.0. Armato SG III et al., "The
  Lung Image Database Consortium (LIDC) and Image Database Resource Initiative
  (IDRI)", Medical Physics 38(2):915–931, 2011;
  [doi:10.7937/K9/TCIA.2015.LO9QL9SX](https://doi.org/10.7937/K9/TCIA.2015.LO9QL9SX).
  [Imaging Data Commons licensing](https://learn.canceridc.dev/data/licensing).
- The other studies: pydicom's test files (MIT) with invented names and
  identifiers written in.

The pictures are made by `make docs-screens`, and `make check-docs-showcase`
fails when the program's answers change.
