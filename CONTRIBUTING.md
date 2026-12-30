# Contributing to nopacs

<!-- description: How to send a change to nopacs: patient-data rule, sign-off, commit messages, the checks to run and the rules for the code. -->

This page is for anyone who wants to send a change to nopacs, a medical imaging
archive in Go. It says how to send a change that can be accepted. Questions
about design go in a GitHub issue before the code, so that the work is not
wasted.

## Patient data

Never attach, paste or describe a real patient file, an identifier or a
screenshot of one in an issue, a pull request, a test or a log. Use synthetic
files or files from a public corpus (for example the test files that ship with
pydicom). Security problems are not reported in an issue: see
[SECURITY.md](SECURITY.md).

## Sign-off (DCO), no CLA

nopacs asks for no contributor license agreement. Instead every commit carries
a sign-off line that says you have the right to submit the change under the
project's license, as the [Developer Certificate of Origin](https://developercertificate.org)
states. Add it with:

```sh
git commit -s
```

which appends `Signed-off-by: Your Name <you@example.com>` using your git name
and email. Use an address you are willing to make public; GitHub's no-reply
address works.

## Commit messages

[Conventional Commits](https://www.conventionalcommits.org), lowercase:

```
<type>(<scope>): <the effect, stated plainly>
```

Types: `feat`, `fix`, `docs`, `refactor`, `test`, `ci`, `chore`, `release`.
The scope is a package name. The body says what was missing or wrong, how it
showed, why this shape, and how you checked it (what you ran and what it
showed). `develop` is never rewritten, so a wrong message is answered by a
later commit.

## How a change gets in

One path for every change, from anyone:

1. Branch from `develop`: `feat/<topic>`, `fix/<topic>` or `docs/<topic>`.
   Commit and push to it as you work; the branch never needs `develop`
   merged into it unless the two conflict.
2. Before you open the pull request, run `make check-quick`: the static
   checks and the race tests of the packages your change can affect, in a
   few minutes.
3. Open a pull request into `develop`. Its checks are the fast lane, run
   again on each push to the branch:
   - documentation alone (`docs/`, `website/`, `README.md`,
     `CHANGELOG.md`): the documentation checks;
   - code: the static checks and the race tests of the packages the change
     can affect, on Linux, plus the jobs of the areas it touches (the
     database drivers against Postgres, the storage drivers against S3
     servers, the clients against the contract, the reception proof); a
     change to the module, the workflows, the Makefile or the shared test
     kit runs everything.
4. When `CI Passed` is green and the change is reviewed, it is merged into
   `develop`.

**`develop` runs the full suite by night**, when it moved: every package,
Linux, macOS and Windows, both Go releases, 32-bit, the proofs, fuzzing and
the load tests. A red run there is fixed before other work. **A pull request
into `main`** runs it on the release itself, without the fuzzing and the load
tests, and the release workflow publishes only what passed: a merge past red
checks publishes nothing.

Releases are made by the maintainers:

- **A release** is a pull request from `develop` into `main` that raises
  `VERSION`. Merging it publishes the programs, the container image, the
  GitHub release and the documentation site.
- **A documentation fix** goes live without a release when `develop` holds
  nothing unreleased but documentation: the pull request from `develop` into
  `main` may then keep `VERSION`, and merging it publishes the site alone.
- **A release that turns out broken** is never deleted: the names that move go
  back to the version before, and a patch replaces it
  ([when a release is bad](docs/develop/bad-release.md)).
- After each merge into `main`, `develop` is moved forward to `main`, so the
  two branches start the next change level.
- **A patch of an older line** (1.0.3 once 1.1.0 is out) is made on that
  line's branch, `release/1.0`, cut from its newest tag: the fix comes in
  by a pull request into it that raises `VERSION` there, and merging it
  publishes that patch alone, under the older line's own names
  ([support policy](docs/reference/support-policy.md#what-gets-fixes)). The
  same fix reaches `develop` by its own pull request. `main` never goes
  back to an older version. A branch runs the workflows it holds: cut from a
  tag before v1.1.1, its first pull request also brings `.github`,
  `scripts/check/release-gate.py`, `scripts/lib/nopacs_scripts/release_gate.py`
  and `release_line.py` from `develop`, or nothing checks its patches.

`main` takes pull requests from `develop` only, and neither branch is
rewritten or force-pushed.

## Build and check

nopacs needs Go 1.26 or later and nothing else: it is pure Go.

```sh
CGO_ENABLED=0 go build -o bin/ ./cmd/nopacs ./cmd/nopacs-server
```

Before you send a change, run the gates on your tree. Each is a `make` target
(see [docs/develop/gates.md](docs/develop/gates.md) for what each checks):

```sh
make fmt              # gofmt -s
make vet              # go vet on 64 bits, GOARCH=386 and GOOS=windows
make lint             # golangci-lint, for Linux, Windows and macOS
make check-comments   # no comment refers to a note outside the repository
make test             # go test -race -count=1 ./...
```

`make gates` runs these together with `make check-docs`, `check-doc-links`,
`check-doc-wording`, `check-licenses` and `check-spdx`, then the race tests of
every package.

A change to the documentation also runs `make docs` and `make check-docs` (the
generated reference pages), `make check-doc-links`, `make check-doc-wording` and
`make site-check` (each page placed in a group of the site's navigation, with a
summary of at most 160 characters). A change to a screen of the interactive
program makes its pictures again with `make docs-screens` and checks them with
`make check-docs-screens`. Check the
exit code of each; do not pipe `make` into `tail`, which hides it.

Run the race tests of the packages you change and of those that import them.
Keep tests to a normal size: nothing above 200,000 instances. `make test-scale`
is for a machine meant for it.

Beyond them, by what your change touches:

- **The API contract** (`api/proto`): `make proto-lint proto-breaking proto-check`,
  and `go test ./api`.
- **The clients**: `make client-python-test PYTHON=python3` and
  `make client-ts-test`. They start the real server, so a server rule changed
  under them can break them.
- **Behavior seen from outside**: the proof targets (`make prove-reception`,
  `prove-sending`, `prove-deid`, `prove-import`, `prove-whole`,
  `prove-interrupt`, `prove-viewer`) and the `make check-*` targets run the real
  binary against tools that are not nopacs (dcmtk, pydicom, curl, psql,
  sqlite3). They need those tools and, for some, Docker; the testing and gates
  pages say which.
- **A new dependency**: `make size`, and say why it is not written here.

## Rules for the code

- Pure Go, `CGO_ENABLED=0`; a dependency that needs C is not taken. Few
  dependencies, each with a reason.
- DICOM comes from go-dicom. nopacs does not parse, write, send or receive
  DICOM with its own code; what the library lacks is added to the library.
- A fix comes with a test that fails without it: revert the fix, watch the
  test fail, restore it. Assert on output, never only on an exit code.
- Comments say why: the constraint, the failure it prevents, and the standard
  (`PS3.15 E.1`). A comment stands on its own: it does not refer to anything
  that is not in the repository. `make check-comments`
  enforces this.
- Every exported identifier has a doc comment; every test says what it guards.
  US spelling.
- Errors are handled or returned with context, never dropped.
- A database is reached only through its port and storage only through the
  storage interface; both database drivers and every storage driver pass the
  same contract suite.
- Secrets never appear in a log, an event, an error or an answer.
- Files are named for what they hold; one implementation per job, so look for
  the function that already does it.
- Update `CHANGELOG.md` and the pages in `docs/` that describe the behavior you
  change. The pages in `docs/reference` are generated: run `make docs`.

## Where to read next

- [docs/develop/architecture.md](docs/develop/architecture.md): the parts and
  the rules each is held to.
- [docs/develop/testing.md](docs/develop/testing.md): the kinds of test and
  every `NOPACS_*` environment variable.
- [docs/develop/gates.md](docs/develop/gates.md): every gate and outside check.
- [docs/develop/database.md](docs/develop/database.md): the databases.
- [docs/develop/guides](docs/develop/guides): how to add a driver, a command
  and the like.

## Code of conduct

Taking part means following the [Code of Conduct](CODE_OF_CONDUCT.md).

## License

By contributing you agree that your contribution is licensed under the
[Apache License 2.0](LICENSE), as the rest of the project is.
