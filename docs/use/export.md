# Exporting a tenant's metadata

<!-- description: Export a tenant's catalog metadata as CSV or JSON Lines in one request, for notebooks, statistics packages, spreadsheets and databases. -->

[Documentation index](../README.md) · [The command line](command-line.md) · [Searching a tenant](searching.md) · [Reading the archive](reading.md) · [The API](../api/overview.md)

This page is for analysts and platform developers who want a table of what a
tenant holds (a notebook, a statistics package, a spreadsheet, a database)
without paging through the API a thousand rows at a time. The export writes the rows of a [search](searching.md) as CSV or
JSON Lines in one request, with the labels that place each row, its counts and
the header values the search tables hold (a text of one value as its first 256
bytes, as a search keeps it). It reads only the tenant's database, never a
file from a storage, and it needs the reader role on the tenant.

```sh
nopacs search export lab1 'Modality == "MR" and SliceThickness < 1.5' --out thin-mr.csv
nopacs search export lab1 --level study --format jsonl --out studies.jsonl
```

## What a row holds

`--level` chooses what a row is: a `series` (the default), a `study`, a
`patient` or an `instance` (one file). The condition is the one `nopacs search` takes, and the rows are the
ones a search of the same level finds for it.

Every row starts with the columns of its level:

| Level | Columns |
|---|---|
| patient | `patient`, `patient_id`, `studies`, `instances`, `bytes`, `created`, `updated`, `topics` |
| study | `patient`, `study`, `patient_id`, `study_id`, `study_uid`, `modalities`, `series`, `instances`, `bytes`, `created`, `updated`, `topics` |
| series | `patient`, `study`, `series`, `patient_id`, `study_id`, `series_id`, `series_uid`, `instances`, `bytes`, `created`, `updated`, `topics` |
| instance | `patient`, `study`, `series`, `patient_id`, `study_id`, `series_id`, `series_uid`, `sop_instance_uid`, `sop_class_uid`, `instance_number`, `bytes`, `archived` |

`topics` holds the row's own topics in order of name, joined by `\` in CSV and as an array in JSON Lines; empty for a row with none.

`patient`, `study` and `series` are the labels of the row and of the rows above
it; `patient_id`, `study_id` and `series_id` are the archive's own ids of the same
rows (`pat_…`, `stu_…`, `ser_…`, what `--verbose` shows), which stay the same
when a label is changed. `patient_id` is not the DICOM Patient ID: that is the
search field `PatientID`, among the fields below.

Times are RFC 3339 in UTC. After them come the search fields, named as a
condition names them. With no `--fields`, a row holds every indexed attribute of
its level and of the levels above it: for a study `study.date`,
`study.receiver`, `calling_ae` and `called_ae`; for a series those and every
[attribute the search tables hold](searching.md#what-a-search-can-name). A patient
has none besides its label. `--fields Modality,study.date` names the ones
wanted (a field held below the level, such as `Modality` on a study, is
refused). A field a series' files do not hold is an empty cell.

In CSV a field with several values (`ImageType`, `OperatorsName`, a study's
`modalities`) is one cell with its values joined by a backslash, as DICOM
joins them, in the order the series' file wrote them (`ORIGINAL\PRIMARY\M\ND`
stays so: Image Type's first value says whether the images are original). An
empty value between two others keeps its place (`Roe^Ann\\Doe^Jo`). A person's
name stays one value with its component groups joined by `=`, as DICOM writes
it (`Yamada^Tarou=山田^太郎=やまだ^たろう`). In JSON Lines it is an array, in the
same order (an empty array when a series has none); a field with one value is a
string or, for a number, a number, and a missing one is `null`. A time keeps its fraction of a second (`StudyTime`
`101500.25`), without the zeros at its end; a time or date is written in the
form the search tables hold it (`HHMMSS`, `YYYYMMDD`), which is not always the
text the file held (`1015` is `101500`).

## The two formats

**CSV** is RFC 4180: a header line, records ended by CRLF, a field with a comma,
a quote or a line break quoted with its quotes doubled, and a line break inside a field
written as it was archived. The type is `text/csv; charset=utf-8; header=present`.

**JSON Lines** (`application/jsonl`) is one JSON object a line, then a last line
`{"_end": true, "rows": N}`. A reader that stops at that line has every row.

`--spreadsheet-safe` (CSV only) writes a cell that starts with `=`, `+`, `-`,
`@`, a tab or a carriage return with a leading apostrophe, so a spreadsheet
shows it as text instead of running it as a formula (OWASP, "CSV Injection").
It changes exactly those cells, a negative number among them (`-1.5` is written
`'-1.5`); leave it off when the file is for a program.

`--limit N` has the server stop after N rows. The export is still whole: it ends
with its trailers, and in JSON Lines with its end line, which then says
`"more": true` when rows that match were left out (`{"_end": true, "rows": N,
"more": true}`); the trailer `Nopacs-More` says the same in both formats, and
`nopacs search export` prints a line on standard error. The audit entry records the
limit and the rows written.

`--order` sorts the rows as `nopacs search --order` does (`--order 'study.date
desc, calling_ae'`): up to three fields, each ascending or descending, a row
without a value last. An order the database must sort is refused before any byte
when more rows match than `search.sort-rows` ([Searching](searching.md#ordering)).

## Knowing the export is whole

An export is a long answer, and a server that stops in the middle of one leaves a
file that looks fine and is short. So the end is proved: after the last byte the
server sends the HTTP trailers `Nopacs-Rows` (how many rows it wrote) and
`Nopacs-Complete: true`, and JSON Lines also ends with the line above. A stream
without them is not whole. `nopacs search export` checks them: when they are missing, or
the connection broke, or the JSON Lines end line disagrees with the trailer, the
command says so, exits with an error and does not keep the file named by `--out`
(it is written beside its name and renamed only once the end is proved). A file
already named by `--out` is refused (exit 5) unless you add `--force`. Without
`--out` the rows go to standard output, where what was written cannot be taken back.

## What it is made of, and what it is not

The export is read in pages of 1,000 rows, each its own read of the database,
and written as it comes: its memory does not grow with the tenant, and it holds one of the
caller's open reads while it runs. Because the pages are separate reads, a row
archived, moved or deleted while the export runs may appear twice or not at all; run
it when the tenant is quiet, or compare `Nopacs-Rows` with a search count.

A key that may not learn original values is exported what its search finds: no
series or study archived as received, and nothing that says how many there are.
A patient whose studies are all archived as received is not listed, and one
with some is listed with the `studies`, `instances` and `bytes` of the studies
the key may see alone. A series archived de-identified in a study that also holds
a series archived as received is listed, but its study's values (`study.date`,
`study.receiver`, `calling_ae`, `called_ae`) are empty cells, as the catalog
withholds them; its `patient.label` stays.

An export is audited as a read: the level, the format, the fields the condition
compares, the order's fields and directions and the number of rows, never a value.

There is no Parquet: write it from CSV or JSON Lines with the tool the platform
already has, for instance `duckdb -c "COPY (SELECT * FROM read_csv('thin-mr.csv')) TO 'thin-mr.parquet'"`.

## From a platform

The route is `GET /tenants/<tenant>/export` with the parameters `q` (the
condition), `level`, `order` (written as `--order` is, `study.date desc,
SeriesNumber`), `format` (`csv` or `jsonl`), `fields` (comma separated; a
tag in parentheses may hold a comma), `spreadsheet_safe=true` and `limit` (1 to
1,000,000,000), each given once. The key is sent as for every call. The Python
and TypeScript clients' export takes `limit` too.

```sh
curl -sS --raw -i -H "Authorization: Bearer $NOPACS_KEY" \
  --get "https://nopacs.example.org/tenants/lab1/export" \
  --data-urlencode 'q=Modality == "MR"' --data-urlencode 'fields=Modality,SliceThickness'
```

`-i --raw` shows the chunked body and, after its last chunk, the trailers:

```
Trailer: Nopacs-Rows, Nopacs-Complete, Nopacs-More
...
0
Nopacs-Complete: true
Nopacs-More: false
Nopacs-Rows: 1
```

A request that is refused (no key, no grant, an invalid condition) is answered with
a status and a JSON error before any row.

Python, with the standard library, checking the trailers:

```python
import csv, http.client, io, json

conn = http.client.HTTPSConnection("nopacs.example.org")
conn.request("GET", "/tenants/lab1/export?format=jsonl&level=study",
             headers={"Authorization": "Bearer " + key})
res = conn.getresponse()
lines = res.read().decode().splitlines()      # reading to the end gathers the trailers
end = json.loads(lines[-1])
assert end.get("_end") is True and end["rows"] == len(lines) - 1, "the export is not whole"
studies = [json.loads(l) for l in lines[:-1]]
```

Python's `http.client` does not hand trailers to the caller, which is why the end
line is there: for CSV, use `nopacs search export`, or `curl -D headers.txt` and read the
trailers from that file. Reading a CSV is `csv.DictReader(io.StringIO(text))`.

DuckDB reads the file `nopacs search export` wrote:

```sql
SELECT Modality, count(*) FROM read_csv('thin-mr.csv', header = true) GROUP BY Modality;
SELECT count(*) FROM read_json('studies.jsonl', format = 'newline_delimited') WHERE _end IS NULL;
```

## From Python and TypeScript

The route `nopacs search export` reads is the one the clients call, and each checks the server's proof that the export is whole after the last row. In both blocks `client` is made as the guides' [connect](../api/python.md#connect) section ([in TypeScript](../api/typescript.md#connect)) shows, from the variables of the command line. The full task is in the guides: [Python](../api/python.md#export-rows), [TypeScript](../api/typescript.md#export-rows).

### Python

```python
for row in client.export("lab1", 'Modality == "MR"', level="series",
                         fields=["Modality", "SliceThickness"], format="jsonl"):
    print(row["patient"], row["study"], row["series"], row["Modality"])
```

### TypeScript

```ts
import { exportRows } from "nopacs/node";

for await (const row of exportRows({
  client, tenant: "lab1", query: 'Modality == "MR"', level: "series",
  fields: ["Modality", "SliceThickness"], format: "jsonl",
})) {
  console.log(row.patient, row.study, row.series, row.Modality);
}
```
