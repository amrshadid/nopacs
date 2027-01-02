# The quality gates, one word each, run locally before each push.
#
#   make gates   the gates before each push; never the scale tests
#   make check   every gate below but test-scale, which runs on its own
#   make check-comments  no comment, document or script refers to a note
#                that is not in the repository (scripts/check/comments.py)
#   make fmt     gofmt -s; fails on any file it would change
#   make vet     go vet on 64 bits, on 32 bits and for Windows
#   make lint    golangci-lint with .golangci.yml
#   make vuln    govulncheck
#   make test    go test -race
#   make test-scale  the registry at 1,000 tenants, without the race detector
#   make build   static binaries for every target in bin/: nopacs (the command
#                line, an API client) and nopacs-server (the server and the
#                commands that touch the data directory with it stopped)
#   make size    the size of each binary make build left in bin/, both
#                programs, as a Markdown table
#
# Two more checks, which CI runs as steps of their own and make check does
# not, because each needs more than Go:
#
#   make check-seal  the sealed-secret format against Python's cryptography
#                    package (PYTHON=... names an interpreter that has it)
#   make fuzz        each fuzz target for FUZZTIME (10s unless given)
#   make check-master-sqlite  the SQLite master database read back by the
#                    sqlite3 tool (SQLITE3=... names one)
#   make check-e2e   the real program end to end, init to restart, with the
#                    real commands as processes
#   make check-tenant-sqlite  a tenant's SQLite database, created by the
#                    registry, read back by the sqlite3 tool
#   make check-master-postgres  the Postgres master database read back by
#                    psql and pg_dump (PSQL=... PG_DUMP=... name them; needs
#                    NOPACS_TEST_POSTGRES, the URL of a scratch database)
#   make check-tenant-postgres  a tenant on Postgres, created by the registry,
#                    read back by psql and pg_dump (same variables)
#   make test-386    the tests as linux/386 binaries, on a Linux x86-64 host
#   make prove-reception  the reception proven from outside: dcmtk and
#                    pynetdicom send, dcmdump, pydicom and sqlite3 check, kills
#                    at each step (DCMTK=dir; PROVE_S3=url adds a bucket)
#   make bench-gate  reception's speed against BENCH_BASE (origin/develop),
#                    failing on a slowdown past BENCH_MARGIN percent
#
# And everything CI runs, on one machine (the last section of this file):
#
#   make ci          every job of .github/workflows/checks.yml in one run, in
#                    an order that fails fast, ending with make prove. Needs
#                    docker (Postgres, S3, the proof), sqlite3, curl, openssl
#                    and python3; the pinned Go tools, grpcurl and the Python
#                    packages are installed into bin/ on first use. It runs on
#                    Linux and macOS, removes every container it started
#                    however it ends, and lists at the end what it could not
#                    run on this machine (on a Mac: the 32-bit tests, which
#                    are built and vetted instead, and the second-user test)
#   make outside     every outside check that needs a tool that is not Go;
#                    the two Postgres ones when a Postgres is up
#   make tools-python  the Python environment the outside checks need, in
#                    bin/python, from the hashed requirement files; once it
#                    exists, PYTHON defaults to its interpreter
#   make pg-up / pg-down  a throwaway Postgres in docker (PG_VERSION, on
#                    127.0.0.1:PG_PORT); pg-up prints NOPACS_TEST_POSTGRES
#   make s3-up / s3-down  the two S3 servers CI tests against, in docker;
#                    s3-up prints each one's NOPACS_TEST_S3
#   make test-postgres  the database drivers' tests, and the reception end to
#                    end, against that Postgres (or NOPACS_TEST_POSTGRES),
#                    failing if there is none
#   make test-s3     the S3 driver's tests, and the reception end to end,
#                    against each S3 server, failing if one is not up
#   make check-static  bin/nopacs-linux-amd64 and bin/nopacs-server-linux-amd64
#                    are static binaries built with CGO_ENABLED=0
#
# A target that needs docker fails with exit status 2, saying so, when the
# docker command does not answer.

GO      ?= go
BIN     := bin
MODULE  := github.com/amrshadid/nopacs

# Pinned, so a gate does not change under a pull request that changed nothing.
# golangci-lint's version is also in checks.yml; the two move together.
GOLANGCI_LINT_VERSION := v2.15.0
GOVULNCHECK_VERSION   := v1.10.0

# The tools are installed into bin/tools in this checkout, not into GOPATH, so
# the pinned versions never replace the ones a person has installed. Each is in
# a directory named for its version, so changing the pin installs the new one.
# CI passes GOLANGCI_LINT=golangci-lint to use the binary its action installs.
TOOLS         := $(CURDIR)/$(BIN)/tools
GOLANGCI_LINT ?= $(TOOLS)/golangci-lint-$(GOLANGCI_LINT_VERSION)/golangci-lint
GOVULNCHECK   ?= $(TOOLS)/govulncheck-$(GOVULNCHECK_VERSION)/govulncheck

# The Go files gofmt checks: all of them, except under directories whose names
# start with a dot (which the go command ignores too) and the build output.
GOFILES = $(shell find . -path './.*' -prune -o -path './$(BIN)' -prune -o -name '*.go' -print)

# The targets a release ships. Each is built with CGO_ENABLED=0: the binary must
# start on any system of its kind without a C library beside it. linux/386 is
# here because int is 32 bits there, and an overflow that fits everywhere else
# fails to build or misbehaves.
PLATFORMS := linux/amd64 linux/386 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64

# VERSION=v1.2.3 stamps a version over the one in the build information.
VERSION ?=
LDFLAGS := -s -w $(if $(VERSION),-X $(MODULE)/internal/version.Version=$(VERSION))

.DEFAULT_GOAL := check
.PHONY: check check-comments fmt vet lint vuln test test-memory test-memory-files test-scale bench-events build size check-seal fuzz check-fuzz-list

check: check-comments fmt vet lint vuln test build size

.PHONY: check-quick
# The check before a push, the same as a pull request's checks: the
# comments, gofmt, go vet on 64 bits, linux/386 and windows, lint, and the
# race tests of the packages the branch's change can affect since BASE
# (scripts/lib/sh/affected.sh), uncommitted files included. A few minutes;
# the full suite runs on GitHub when the pull request is merged.
BASE ?= origin/develop
check-quick: check-comments fmt vet lint
	@pkgs="$$(scripts/lib/sh/affected.sh $(BASE))"; \
	if [ -z "$$pkgs" ]; then echo "check-quick: no Go package is affected by the change"; exit 0; fi; \
	echo "check-quick: race tests of"; echo "$$pkgs"; \
	NOPACS_TEST_SCALE= NOPACS_TEST_ALL_SEEDS= NOPACS_SCALE_INSTANCES= $(GO) test -race -count=1 -timeout 30m $$pkgs

.PHONY: gates
# The gates before each push, and never a scale test: the comments, gofmt,
# go vet on 64 bits, linux/386 and windows, lint, and the race tests of every
# package. The scale variables are emptied, so a value left in the shell does
# not turn a scale test on.
gates: check-comments check-docs check-doc-links check-doc-wording check-versions check-doc-snippets check-licenses check-spdx fmt vet lint
	NOPACS_TEST_SCALE= NOPACS_TEST_ALL_SEEDS= NOPACS_SCALE_INSTANCES= $(GO) test -race -count=1 -timeout 30m ./...

# The reference pages of docs/reference are written from the code that defines
# what they list, so they cannot say what the programs do not do. check-docs
# writes nothing and fails, naming the page, when a committed page differs; the
# metrics page starts a throwaway server on a short path under /tmp.
# The documentation site, built from docs/ and CONFORMANCE.md into website/out
# (Node 22 or later); site-check adds its type check and checks that every
# link of llms.txt and llms-full.txt names a file of the built site. The build
# itself fails on a page without a summary for search engines.
.PHONY: site site-check
site:
	cd website && npm ci --no-audit --no-fund && npm run build

site-check: site
	cd website && npm run types:check && node scripts/check-llms.mjs

.PHONY: docs check-docs check-doc-links check-doc-wording check-versions
docs:
	$(GO) run ./internal/testkit/cmd/refdocs

check-docs:
	$(GO) run ./internal/testkit/cmd/refdocs -check

# Every relative link and anchor in README.md and docs/ resolves; the checker is
# tried first on a tree of its own with known good and bad links.
check-doc-links:
	@command -v "$(PYTHON)" > /dev/null || { echo "check-doc-links: no interpreter $(PYTHON)" >&2; exit 1; }
	$(PYTHON) -I scripts/check/doc-links.py --self-test
	$(PYTHON) -I scripts/check/doc-links.py

# No public page, the README or the site claims more than nopacs does
# ("HIPAA-compliant", "anonymized", "never leaves your site" and the like);
# the checker is tried first on a tree of its own with planted phrases.
check-doc-wording:
	@command -v "$(PYTHON)" > /dev/null || { echo "check-doc-wording: no interpreter $(PYTHON)" >&2; exit 1; }
	$(PYTHON) -I scripts/check/doc-wording.py --self-test
	$(PYTHON) -I scripts/check/doc-wording.py

# Every place in the public text that names the newest release (an image tag,
# a release's address, "the newest release", the version nopacs prints) names
# VERSION, and the changelog's first section is [Unreleased] or VERSION's;
# RELEASE=1 (the pull request that publishes a release) requires VERSION's
# section, dated, and no [Unreleased] left. The checker is tried first on a
# tree of its own.
check-versions:
	@command -v "$(PYTHON)" > /dev/null || { echo "check-versions: no interpreter $(PYTHON)" >&2; exit 1; }
	$(PYTHON) -I scripts/check/versions.py --self-test
	$(PYTHON) -I scripts/check/versions.py $(if $(RELEASE),--release)

# Every nopacs name a code sample in the client guides and the feature pages
# uses exists in the clients, and a copy of an example is the example's lines;
# the checker is tried first on samples of its own.
.PHONY: check-doc-snippets
check-doc-snippets:
	@command -v "$(PYTHON)" > /dev/null || { echo "check-doc-snippets: no interpreter $(PYTHON)" >&2; exit 1; }
	$(PYTHON) -I scripts/check/doc-snippets.py --self-test
	$(PYTHON) -I scripts/check/doc-snippets.py

# Every comment, document and script message says its reason itself; one that
# points at a note a reader of the repository cannot see explains nothing. The
# forms such a pointer takes are listed in the script, which reads every
# tracked file but gen/ and go.sum, with Python's standard library only.
# PYTHON is defined with proto-python below.
check-comments:
	@command -v "$(PYTHON)" > /dev/null || { echo "check-comments: no interpreter $(PYTHON)" >&2; exit 1; }
	$(PYTHON) -I scripts/check/comments.py

# Every module either binary links (any system, cgo off) has a license on the
# allow list in scripts/lib/nopacs_scripts/licenses.py, and
# internal/notices/third_party.txt is what those modules produce. Needs the
# modules in the module cache.
.PHONY: check-licenses notices check-spdx
check-licenses:
	@command -v "$(PYTHON)" > /dev/null || { echo "check-licenses: no interpreter $(PYTHON)" >&2; exit 1; }
	$(PYTHON) -I scripts/check/licenses.py

# Rewrites the embedded third-party notices after a dependency change.
notices:
	@command -v "$(PYTHON)" > /dev/null || { echo "notices: no interpreter $(PYTHON)" >&2; exit 1; }
	$(PYTHON) -I scripts/check/licenses.py --write

# Every hand-written source file carries its SPDX line (scripts/tools/spdx.py
# adds it); the tool is tried first on a tree of its own.
check-spdx:
	@command -v "$(PYTHON)" > /dev/null || { echo "check-spdx: no interpreter $(PYTHON)" >&2; exit 1; }
	$(PYTHON) -I scripts/tools/spdx.py --self-test
	$(PYTHON) -I scripts/tools/spdx.py --check

# The contract's lists of renamed names (api/renamed.txt,
# api/renamed-methods.txt) may not gain a line after a stable release; the
# check passes by itself before the first one.
.PHONY: check-renamed-frozen
check-renamed-frozen:
	@command -v "$(PYTHON)" > /dev/null || { echo "check-renamed-frozen: no interpreter $(PYTHON)" >&2; exit 1; }
	$(PYTHON) -I scripts/check/renamed-frozen.py --self-test
	$(PYTHON) -I scripts/check/renamed-frozen.py

# gofmt's exit status is checked as well as its list: a file that does not
# parse is reported on standard error with status 2 and is not in the list, so
# looking at the list alone would pass it.
fmt:
	@files="$$(gofmt -s -l $(GOFILES))" || { echo "gofmt -s failed: a file above does not parse"; exit 1; }; \
	if [ -n "$$files" ]; then \
		echo "gofmt -s would change these files:"; echo "$$files"; \
		gofmt -s -d $$files; exit 1; \
	fi; \
	echo "gofmt -s: all $(words $(GOFILES)) Go files are formatted"

# GOOS=linux with GOARCH=386, because there is no 32-bit macOS: on a Mac the
# 386 vet would otherwise fail before it looked at the code.
vet:
	$(GO) vet ./...
	GOOS=linux GOARCH=386 $(GO) vet ./...
	GOOS=windows $(GO) vet ./...

# Linted once per system, because a file built only for one system
# (perm_windows.go, acl_darwin.go) is invisible to a run for another; CI runs
# this on Linux, so without the GOOS runs those files would never be linted.
lint: $(filter $(TOOLS)/%,$(GOLANGCI_LINT))
	$(GOLANGCI_LINT) version
	$(GOLANGCI_LINT) config verify
	$(GOLANGCI_LINT) run ./...
	GOOS=windows $(GOLANGCI_LINT) run ./...
	GOOS=darwin $(GOLANGCI_LINT) run ./...
	$(GOLANGCI_LINT) run --build-tags interrupt ./internal/interrupt/... ./internal/correct/... ./internal/rebuild/... ./internal/replicate/... ./internal/storageswitch/... ./internal/repair/... ./internal/holds/... ./internal/keyrotate/... ./internal/servecmd/... ./internal/testkit/...
	$(GOLANGCI_LINT) run --build-tags clock ./internal/clock/...

vuln: $(filter $(TOOLS)/%,$(GOVULNCHECK))
	$(GOVULNCHECK) -version
	$(GOVULNCHECK) ./...

# -count=1: the tests always run. CI restores Go's build cache, which also
# holds test results, and without it every package whose code did not change
# reports "(cached)": a race or a timing fault in it would never be looked
# for again. Compiled code still comes from the cache.
test:
	$(GO) test -race -count=1 -timeout 30m ./...

# The tests the race tests leave out because they need a tool no Go test
# brings (dcmtk, a Python with pydicom and pynetdicom, djxl, ffmpeg, 7-Zip,
# openssl), pydicom's public test files, or a run without the race detector:
# the ones scripts/lib/nopacs_scripts/test_skips.json gives to this target.
# One that skips fails it, so a tool that is missing is seen. PYTHON needs
# scripts/requirements/prove-kinds.txt, prove-downloads.txt and
# check-seal.txt; SMALL_VOLUME is a directory on a volume of a few megabytes,
# which a test fills.
SMALL_VOLUME ?=
.PHONY: test-left-out
test-left-out:
	@test -n "$(PYDICOM_CORPUS)" || { echo "test-left-out: PYDICOM_CORPUS names pydicom's test files" >&2; exit 1; }
	@test -n "$(SMALL_VOLUME)" || { echo "test-left-out: SMALL_VOLUME names a directory on a volume of a few megabytes" >&2; exit 1; }
	NOPACS_PYTHON="$(PYTHON)" NOPACS_DCMTK="$(DCMTK)" NOPACS_REQUIRE_DCMTK=1 NOPACS_PYDICOM_CORPUS="$(PYDICOM_CORPUS)" \
		NOPACS_CHECK_DEID_PYTHON="$(PYTHON)" NOPACS_CHECK_DEFACE_PYTHON="$(PYTHON)" NOPACS_CHECK_EDIT_PYTHON="$(PYTHON)" NOPACS_CHECK_BACKUP_PYTHON="$(PYTHON)" NOPACS_CHECK_REBUILD_PYTHON="$(PYTHON)" \
		NOPACS_CHECK_AUDIT_EXPORT_PYTHON="$(PYTHON)" NOPACS_PACK_BAGIT_PYTHON="$(PYTHON)" NOPACS_BLOB_SMALL_VOLUME="$(SMALL_VOLUME)" \
		python3 scripts/check/test-parts.py --go "$(GO)" --left-out --at-once 3 -- -timeout 20m

# The scale tests, which the everyday run skips unless NOPACS_TEST_SCALE is
# set: the registry at 1,000 tenants (TestScaleThousandTenants), the
# drivers' tests at scale, and the pipeline model under every seed
# (NOPACS_TEST_ALL_SEEDS). Without the race detector, which these tests
# skip: under it they measured the detector. -v so their numbers are in
# the log.
test-memory:
	NOPACS_TEST_SCALE=1 $(GO) test -count=1 -v -timeout 10m -run '^(TestScaleLargeFileInBoundedMemory|TestScaleManyFilesKeepTheHeapFlat)$$' ./internal/receive

# The shorter of the two, about 16 seconds, for a pull request that touches
# the reception.
test-memory-files:
	NOPACS_TEST_SCALE=1 $(GO) test -count=1 -v -timeout 10m -run '^TestScaleManyFilesKeepTheHeapFlat$$' ./internal/receive

test-scale:
	NOPACS_TEST_SCALE=1 $(GO) test -count=1 -v -run '^TestScaleThousandTenants$$' ./internal/registry
	NOPACS_TEST_SCALE=1 NOPACS_TEST_ALL_SEEDS=1 $(GO) test -count=1 -v -timeout 30m -run '^(TestScale|TestPipelineModelAllSeeds$$)' ./internal/driver/sqlite
	NOPACS_TEST_SCALE=1 $(GO) test -count=1 -v -run '^TestScalePipelinePlans$$' ./internal/driver/postgres
	NOPACS_TEST_SCALE=1 $(GO) test -count=1 -v -timeout 30m -run '^TestScale' ./internal/receive

# Reception's speed held against a base commit (scripts/check/bench-gate.py):
# files a second from landing to verified for small slices on SQLite and a
# directory, the base's tree and this one measured in turns on the same
# machine; it fails when this one is slower by more than BENCH_MARGIN
# percent, the median of BENCH_COUNT turns each. BENCH_BASE is the commit to
# compare with. It cannot see a loss under the margin, a cost that grows
# with the rows a tenant holds, or anything off the reception's path.
BENCH_BASE   ?= origin/develop
BENCH_MARGIN ?= 30
BENCH_COUNT  ?= 11
.PHONY: bench-gate
bench-gate:
	python3 scripts/check/bench-gate.py --go "$(GO)" --base "$(BENCH_BASE)" --count $(BENCH_COUNT) --margin $(BENCH_MARGIN)

# The event feed's speed: a step with its event, a page read from a feed of
# ten million events (built once, about a minute), and what waking the
# watches costs. Not part of `check`: it takes minutes.
bench-events:
	$(GO) test -count=1 -run '^$$' -bench '^(BenchmarkReadEventsPage|BenchmarkReceptionStepEvent)$$' -benchtime 2s -timeout 30m ./internal/driver/sqlite
	$(GO) test -count=1 -run '^$$' -bench '^BenchmarkWake$$' ./internal/events

build:
	@set -e; for platform in $(PLATFORMS); do \
		os=$${platform%/*}; arch=$${platform#*/}; \
		for prog in nopacs nopacs-server; do \
			out=$(BIN)/$$prog-$$os-$$arch; \
			if [ "$$os" = windows ]; then out=$$out.exe; fi; \
			echo "CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) build -trimpath -ldflags \"$(LDFLAGS)\" -o $$out ./cmd/$$prog"; \
			CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $$out ./cmd/$$prog; \
		done; \
	done

# image builds the server's container image for this machine's architecture
# from the root Dockerfile, tagged nopacs:dev (IMAGE=name:tag to change it),
# with the version and commit stamped as a release's image is.
.PHONY: image
IMAGE ?= nopacs:dev
image:
	docker build -t $(IMAGE) \
		--build-arg VERSION=$(VERSION) \
		--build-arg COMMIT=$$(git rev-parse --short=12 HEAD) \
		--build-arg BUILD_TIME=$$(date -u +%Y-%m-%dT%H:%M:%SZ) .

# size reads what build made and does not depend on it: CI writes this target's
# output to the job summary, and a rebuild here would put build commands there
# in front of the table.
size:
	@ls $(BIN)/nopacs-* > /dev/null 2>&1 || { echo "no binaries in $(BIN)/; run make build first" >&2; exit 1; }
	@echo "| Binary | Bytes | MiB |"
	@echo "|---|---:|---:|"
	@for f in $(BIN)/nopacs-*; do \
		bytes=$$(wc -c < "$$f" | tr -d ' '); \
		echo "| $${f#$(BIN)/} | $$bytes | $$(awk "BEGIN { printf \"%.2f\", $$bytes / 1048576 }") |"; \
	done

# The outside check of internal/secret: scripts/check/seal.py opens what Go
# sealed and seals what Go then opens, and opens a value a key rotation
# sealed again. -count=1 so a cached pass is never
# reported for a Python that changed. The test skips only when the variable is
# unset; this target always sets it, so here the check runs or fails, and an
# empty PYTHON or an interpreter that is not there fails before the test.
# PYTHON is the same variable proto-python uses, defined with it below.
check-seal:
	@test -n "$(PYTHON)" || { echo "check-seal: PYTHON is empty; name an interpreter that has the cryptography package" >&2; exit 1; }
	@command -v "$(PYTHON)" > /dev/null || { echo "check-seal: no interpreter $(PYTHON)" >&2; exit 1; }
	NOPACS_CHECK_SEAL_PYTHON="$(PYTHON)" $(GO) test -count=1 -v -run '^TestSealOpensInPython$$' ./internal/secret
	NOPACS_CHECK_SEAL_PYTHON="$(PYTHON)" $(GO) test -count=1 -v -run '^TestResealedValueOpensInPython$$' ./internal/keyrotate

# The outside check of internal/secret's backup format:
# scripts/check/backup-cipher.py derives the keys with hmac and hashlib,
# opens a backup Go wrote with the cryptography package, refuses it cut,
# reordered, changed and extended, and writes one that Go then opens.
.PHONY: check-audit-dicom check-backup-cipher check-auditchain check-record-mac check-webhook-signature check-edit
check-backup-cipher:
	@test -n "$(PYTHON)" || { echo "check-backup-cipher: PYTHON is empty; name an interpreter that has the cryptography package" >&2; exit 1; }
	@command -v "$(PYTHON)" > /dev/null || { echo "check-backup-cipher: no interpreter $(PYTHON)" >&2; exit 1; }
	NOPACS_CHECK_BACKUP_PYTHON="$(PYTHON)" $(GO) test -count=1 -v -run '^TestBackupOpensInPython$$' ./internal/secret

# The outside check of the correction record's MAC: scripts/check/record-mac.py
# derives the key with hmac and hashlib and computes the MAC of a record Go
# wrote, and refuses it for another tenant, changed, and without its MAC.
check-record-mac:
	@test -n "$(PYTHON)" || { echo "check-record-mac: PYTHON is empty; name a Python interpreter" >&2; exit 1; }
	@command -v "$(PYTHON)" > /dev/null || { echo "check-record-mac: no interpreter $(PYTHON)" >&2; exit 1; }
	NOPACS_CHECK_RECORD_MAC_PYTHON="$(PYTHON)" $(GO) test -count=1 -v -run '^Test(Hold|Manifest)?(Record)?MACInPython$$' ./internal/core/record

# The outside check of a webhook's signature: scripts/check/webhook-signature.py
# signs a fixed delivery with the Standard Webhooks reference library and finds
# Go's signature, and verifies with each secret alone a delivery Go signed under
# two. PYTHON names an interpreter with scripts/requirements/check-webhook.txt.
check-webhook-signature:
	@test -n "$(PYTHON)" || { echo "check-webhook-signature: PYTHON is empty; name an interpreter that has the standardwebhooks package" >&2; exit 1; }
	@command -v "$(PYTHON)" > /dev/null || { echo "check-webhook-signature: no interpreter $(PYTHON)" >&2; exit 1; }
	NOPACS_CHECK_WEBHOOK_PYTHON="$(PYTHON)" $(GO) test -count=1 -v -run '^TestWebhookSignatureInPython$$' ./internal/secret

# The outside check of an edit of header values: scripts/check/edit-pydicom.py
# reads each new revision an edit wrote with pydicom and finds it equal to the
# revision it superseded but for the edit's changes (every element as pydicom
# decodes it, Pixel Data byte for byte, the transfer syntax), on the primary
# and a replica, and the old value again after an undo. PYTHON needs pydicom.
check-edit:
	@test -n "$(PYTHON)" || { echo "check-edit: PYTHON is empty; name an interpreter that has pydicom" >&2; exit 1; }
	@command -v "$(PYTHON)" > /dev/null || { echo "check-edit: no interpreter $(PYTHON)" >&2; exit 1; }
	NOPACS_CHECK_EDIT_PYTHON="$(PYTHON)" $(GO) test -count=1 -v -run '^TestEdit(MakesNewRevisionsOnEveryCopy|PurgeRemovesTheSupersededRevisionEverywhere)$$' ./internal/correct

# The outside check of internal/core/auditchain: scripts/check/auditchain.py
# recomputes the entry encoding and the chain with hashlib and has openssl
# verify each checkpoint's Ed25519 signature with pkeyutl -rawin. OPENSSL
# must be OpenSSL 3.0 or later; the macOS system LibreSSL has no Ed25519.
OPENSSL ?= openssl
check-auditchain:
	@test -n "$(PYTHON)" || { echo "check-auditchain: PYTHON is empty; name a Python interpreter" >&2; exit 1; }
	@command -v "$(PYTHON)" > /dev/null || { echo "check-auditchain: no interpreter $(PYTHON)" >&2; exit 1; }
	@command -v "$(OPENSSL)" > /dev/null || { echo "check-auditchain: no openssl $(OPENSSL)" >&2; exit 1; }
	NOPACS_CHECK_AUDITCHAIN_PYTHON="$(PYTHON)" NOPACS_CHECK_AUDITCHAIN_OPENSSL="$(OPENSSL)" $(GO) test -count=1 -v -run '^TestChainChecksInPython$$' ./internal/core/auditchain
	NOPACS_CHECK_AUDITCHAIN_PYTHON="$(PYTHON)" NOPACS_CHECK_AUDITCHAIN_OPENSSL="$(OPENSSL)" $(GO) test -count=1 -v -run '^TestSealChecksOutside$$' ./internal/auditseal

# The audit export in DICOM's format, checked outside nopacs: every Audit
# Trail Message the converter writes is validated with jing and with xmllint
# against the RELAX NG schema of PS3.15 A.5.1.1 (fetched from
# dicom.nema.org and cached), and searched for the original values planted
# in the entries. JING and TRANG are the commands of the jingtrang package.
JING ?= pyjing
TRANG ?= pytrang
XMLLINT ?= xmllint
check-audit-dicom:
	@test -n "$(PYTHON)" || { echo "check-audit-dicom: PYTHON is empty; name a Python interpreter" >&2; exit 1; }
	@command -v "$(PYTHON)" > /dev/null || { echo "check-audit-dicom: no interpreter $(PYTHON)" >&2; exit 1; }
	@command -v "$(JING)" > /dev/null || { echo "check-audit-dicom: no jing $(JING) (pip install jingtrang: pyjing)" >&2; exit 1; }
	@command -v "$(TRANG)" > /dev/null || { echo "check-audit-dicom: no trang $(TRANG) (pip install jingtrang: pytrang)" >&2; exit 1; }
	@command -v "$(XMLLINT)" > /dev/null || { echo "check-audit-dicom: no xmllint $(XMLLINT)" >&2; exit 1; }
	NOPACS_CHECK_AUDIT_DICOM_PYTHON="$(PYTHON)" NOPACS_CHECK_AUDIT_DICOM_JING="$(JING)" NOPACS_CHECK_AUDIT_DICOM_TRANG="$(TRANG)" NOPACS_CHECK_AUDIT_DICOM_XMLLINT="$(XMLLINT)" $(GO) test -count=1 -v -run '^TestMessagesValidateAgainstTheStandard$$' ./internal/auditmsg

# The outside checks of reading the archive, each the Go test that runs a
# script of scripts/check against what the server answers: the Metadata
# service against pydicom's to_json_dict, the Catalog service against what
# pydicom reads of the received files, each file's frame table against the
# fragments pydicom divides it into, QIDO-RS and WADO-RS from dicomweb-client
# against pydicom, and STOW-RS from dicomweb-client in a real server process.
# As for check-seal, -count=1 so a cached pass is never reported, and the
# variable is always set, so the check runs or fails. PYTHON needs pydicom,
# and for check-dicomweb and check-stow dicomweb-client too
# (docs/develop/testing.md). PYDICOM_CORPUS=<pydicom's test_files directory> adds
# that corpus's files where the test takes them.
PYDICOM_CORPUS ?=
CHECK_READING_ENV = $(if $(PYDICOM_CORPUS),NOPACS_PYDICOM_CORPUS="$(PYDICOM_CORPUS)")

.PHONY: check-metadata check-catalog check-frames check-dicomweb check-stow check-prepared check-deid check-j2k check-send check-leaks

check-metadata:
	@test -n "$(PYTHON)" || { echo "check-metadata: PYTHON is empty; name an interpreter that has pydicom" >&2; exit 1; }
	@command -v "$(PYTHON)" > /dev/null || { echo "check-metadata: no interpreter $(PYTHON)" >&2; exit 1; }
	NOPACS_CHECK_METADATA_PYTHON="$(PYTHON)" $(CHECK_READING_ENV) $(GO) test -count=1 -v -run '^TestMetadataEqualsPydicom$$' ./internal/api

check-catalog:
	@test -n "$(PYTHON)" || { echo "check-catalog: PYTHON is empty; name an interpreter that has pydicom" >&2; exit 1; }
	@command -v "$(PYTHON)" > /dev/null || { echo "check-catalog: no interpreter $(PYTHON)" >&2; exit 1; }
	NOPACS_CHECK_CATALOG_PYTHON="$(PYTHON)" $(CHECK_READING_ENV) $(GO) test -count=1 -v -run '^TestCatalogEqualsPydicom$$' ./internal/api

check-frames:
	@test -n "$(PYTHON)" || { echo "check-frames: PYTHON is empty; name an interpreter that has pydicom" >&2; exit 1; }
	@command -v "$(PYTHON)" > /dev/null || { echo "check-frames: no interpreter $(PYTHON)" >&2; exit 1; }
	NOPACS_CHECK_FRAMES_PYTHON="$(PYTHON)" $(CHECK_READING_ENV) $(GO) test -count=1 -v -run '^TestTableEqualsPydicom$$' ./internal/receive/frames

check-dicomweb:
	@test -n "$(PYTHON)" || { echo "check-dicomweb: PYTHON is empty; name an interpreter that has dicomweb-client and pydicom" >&2; exit 1; }
	@command -v "$(PYTHON)" > /dev/null || { echo "check-dicomweb: no interpreter $(PYTHON)" >&2; exit 1; }
	NOPACS_CHECK_DICOMWEB_PYTHON="$(PYTHON)" $(CHECK_READING_ENV) $(GO) test -count=1 -v -run '^(TestDICOMwebWithDicomwebClient|TestDICOMwebPicturesWithDicomwebClient)$$' ./internal/api

# Search against tools that are not nopacs. check-search runs Search over a
# tenant of synthetic files archived by reception and compares its rows, counts
# and facets with a reference filter over the same files read with pydicom
# (PYTHON needs pydicom). check-search-dicomweb makes QIDO-RS searches of studies
# and series from dicomweb-client against a real server process whose tenant
# holds files sent by dcmtk's storescu, and compares them with `nopacs search`
# (PYTHON needs dicomweb-client; DCMTK=dir names dcmtk's programs).
.PHONY: check-search check-search-dicomweb
check-search:
	@test -n "$(PYTHON)" || { echo "check-search: PYTHON is empty; name an interpreter that has pydicom" >&2; exit 1; }
	@command -v "$(PYTHON)" > /dev/null || { echo "check-search: no interpreter $(PYTHON)" >&2; exit 1; }
	NOPACS_CHECK_SEARCH_PYTHON="$(PYTHON)" $(GO) test -count=1 -v -run '^TestSearchEqualsPydicom$$' ./internal/api

check-search-dicomweb:
	@test -n "$(PYTHON)" || { echo "check-search-dicomweb: PYTHON is empty; name an interpreter that has dicomweb-client" >&2; exit 1; }
	@command -v "$(PYTHON)" > /dev/null || { echo "check-search-dicomweb: no interpreter $(PYTHON)" >&2; exit 1; }
	NOPACS_REQUIRE_DCMTK=1 NOPACS_DCMTK="$(DCMTK)" NOPACS_CHECK_SEARCH_DICOMWEB_PYTHON="$(PYTHON)" $(GO) test -count=1 -v -run '^TestSearchWithDicomwebClient$$' ./internal/servecmd

# Query/Retrieve against tools that are not nopacs: a real server process whose
# tenant is sent public corpus files (PYDICOM_CORPUS) and synthetic ones made
# from them, unchanged, then queried by dcmtk's findscu and by pynetdicom in both
# models and compared with a reference filter over the same files; a study moved
# by movescu and every study got by pynetdicom must come back byte for byte;
# refusals, a cancel, the jobs and the audit are checked (PYTHON needs pynetdicom
# and pydicom; DCMTK=dir names dcmtk's programs).
.PHONY: check-transcode
# Lossless transcoding checked outside nopacs: pynetdicom peers that accept
# only Explicit VR Little Endian, a STOW-RS peer that takes only JPEG-LS
# lossless, and dcmtk getscu with its defaults receive every corpus
# instance with samples equal to pydicom's decoding of the stored file; with
# transcode never each is refused; dicomweb-client reads decoded, stored and
# refused (406) answers. PYTHON needs the prove-kinds requirements (pydicom,
# pynetdicom, dicomweb-client and the pylibjpeg, pyjpegls decoders).
check-transcode:
	@test -n "$(PYTHON)" || { echo "check-transcode: PYTHON is empty; name an interpreter with the prove-kinds requirements" >&2; exit 1; }
	@test -n "$(PYDICOM_CORPUS)" || { echo "check-transcode: PYDICOM_CORPUS is empty; name pydicom's test_files directory" >&2; exit 1; }
	NOPACS_REQUIRE_DCMTK=1 NOPACS_DCMTK="$(DCMTK)" NOPACS_CHECK_TRANSCODE_PYTHON="$(PYTHON)" NOPACS_PYDICOM_CORPUS="$(PYDICOM_CORPUS)" $(GO) test -count=1 -v -run '^TestTranscodingWithOutsideTools$$' ./internal/servecmd
	NOPACS_CHECK_TRANSCODE_PYTHON="$(PYTHON)" NOPACS_PYDICOM_CORPUS="$(PYDICOM_CORPUS)" $(GO) test -count=1 -v -run '^TestTranscodedReadsWithDicomwebClient$$' ./internal/api

.PHONY: check-media
# DICOM media checked outside nopacs: a file-set that "download --layout
# media" writes is read by pydicom's FileSet and dcmtk's dcmdump (and by
# dcm4che's dcmdir -l when DCM4CHE names its bin directory), appended to
# by dcmmkdir +A, and, with --media-syntax explicit, indexed whole by
# dcmmkdir -Pgp (the same files as stored claim no profile and dcmmkdir
# refuses them); file-sets made by dcmmkdir and pydicom's dicomdirtests (the
# index and its variants without offsets, reordered, implicit, big-endian and
# with invalid patient records) import through the dicomdir layout. PYTHON
# needs pydicom.
check-media:
	@test -n "$(PYTHON)" || { echo "check-media: PYTHON is empty; name an interpreter with pydicom" >&2; exit 1; }
	@test -n "$(PYDICOM_CORPUS)" || { echo "check-media: PYDICOM_CORPUS is empty; name pydicom's test_files directory" >&2; exit 1; }
	NOPACS_REQUIRE_DCMTK=1 NOPACS_CHECK_MEDIA_PYTHON="$(PYTHON)" NOPACS_DCMTK="$(DCMTK)" $(if $(DCM4CHE),NOPACS_DCM4CHE="$(DCM4CHE)") NOPACS_PYDICOM_CORPUS="$(PYDICOM_CORPUS)" $(GO) test -count=1 -v -run '^(TestMediaSetsWithOutsideTools|TestExplicitMediaSetIsAcceptedByTheGeneralPurposeProfile)$$' ./internal/cli/download
	NOPACS_REQUIRE_DCMTK=1 NOPACS_DCMTK="$(DCMTK)" NOPACS_PYDICOM_CORPUS="$(PYDICOM_CORPUS)" $(GO) test -count=1 -v -run '^TestFileSetsMadeByOutsideToolsImport$$' ./internal/dirimport

.PHONY: check-qr
check-qr:
	@test -n "$(PYTHON)" || { echo "check-qr: PYTHON is empty; name an interpreter that has pynetdicom and pydicom" >&2; exit 1; }
	@command -v "$(PYTHON)" > /dev/null || { echo "check-qr: no interpreter $(PYTHON)" >&2; exit 1; }
	@test -n "$(PYDICOM_CORPUS)" || { echo "check-qr: PYDICOM_CORPUS is empty; name pydicom's test_files directory" >&2; exit 1; }
	NOPACS_REQUIRE_DCMTK=1 NOPACS_DCMTK="$(DCMTK)" NOPACS_CHECK_QR_PYTHON="$(PYTHON)" NOPACS_PYDICOM_CORPUS="$(PYDICOM_CORPUS)" $(GO) test -count=1 -v -run '^TestQueryRetrieveWithDcmtk$$' ./internal/servecmd

# The tools of "nopacs mcp" against a real server with a masked admin key:
# previews, confirm tokens, a refused forward, a held file rejected, the
# audit log, and the reading and file tools (search, download, upload of a
# folder and of a disc) against the command line, pydicom and dcmtk (PYTHON
# with pydicom; DCMTK names dcmtk's programs; PYDICOM_CORPUS names pydicom's
# test_files).
.PHONY: check-mcp
check-mcp:
	$(PYTHON) scripts/check/mcp-changes.py "$(GO)" "$(DCMTK)" "$(PYDICOM_CORPUS)"

# The FHIR ImagingStudy webhook against HAPI FHIR in a container made for the
# run and removed after: a CT study sent by dcmtk's storescu through a
# receiver that de-identifies, in two arrivals, must leave one ImagingStudy on
# the server, created then updated, matching the catalog and with no error
# from the server's $validate. Needs docker (DOCKER_HOST); DCMTK=dir names
# dcmtk's programs. HAPI needs about 1.5 GB of the container host's memory.
.PHONY: check-fhir
check-fhir:
	@set -e; name="nopacs-fhir-$$$$"; port=$$((18000 + $$$$ % 1000)); \
	trap 'docker rm -f "$$name" > /dev/null 2>&1' EXIT; \
	docker run -d --rm --name "$$name" -p 127.0.0.1:$$port:8080 hapiproject/hapi:v9.0.0-1 > /dev/null; \
	for i in $$(seq 1 120); do curl -sf "http://127.0.0.1:$$port/fhir/metadata" > /dev/null && break; sleep 2; done; \
	NOPACS_REQUIRE_DCMTK=1 NOPACS_DCMTK="$(DCMTK)" NOPACS_CHECK_FHIR_URL="http://127.0.0.1:$$port/fhir" \
	$(GO) test -count=1 -v -run '^TestFHIRWithHAPI$$' ./internal/servecmd

# The worklist and MPPS against pynetdicom and dcmtk on a real server process:
# a synthetic worklist queried by pynetdicom and by findscu -W, compared with
# dcmtk's wlmscpfs serving the same steps; MPPS with every status; the steps
# following their MPPS; study_completed once the images arrive; the join
# through de-identification searched for originals (DCMTK=dir names dcmtk's programs).
.PHONY: check-worklist
check-worklist:
	@test -n "$(PYTHON)" || { echo "check-worklist: PYTHON is empty; name an interpreter that has pynetdicom and pydicom" >&2; exit 1; }
	@command -v "$(PYTHON)" > /dev/null || { echo "check-worklist: no interpreter $(PYTHON)" >&2; exit 1; }
	@test -n "$(PYDICOM_CORPUS)" || { echo "check-worklist: PYDICOM_CORPUS is empty; name pydicom's test_files directory" >&2; exit 1; }
	NOPACS_REQUIRE_DCMTK=1 NOPACS_DCMTK="$(DCMTK)" NOPACS_CHECK_WORKLIST_PYTHON="$(PYTHON)" NOPACS_PYDICOM_CORPUS="$(PYDICOM_CORPUS)" $(GO) test -count=1 -v -run '^TestWorklistWithPynetdicom$$' ./internal/servecmd

# Download links against a real server process: links made by a reader's key
# fetched with no key by net/http and curl and compared with the files on the
# storage; expired, revoked, masked and misused links refused. With
# NOPACS_TEST_S3 set it also checks the redirect to a presigned S3 URL; the
# bucket must exist (check-links-s3 makes it).
.PHONY: check-links
check-links:
	NOPACS_DCMTK="$(DCMTK)" $(GO) test -count=1 -v -run '^TestDownloadLinksThroughServe$$' ./internal/servecmd

# The install recipes of the container and systemd pages, run on clean storage
# from install to one study received and read back. They need Docker, dcmtk's
# storescu, jq and a Python with pydicom; each removes what it made.
.PHONY: check-install-container check-install-systemd
check-install-container:
	@command -v "$(PYTHON)" > /dev/null || { echo "check-install-container: no interpreter $(PYTHON)" >&2; exit 1; }
	PYTHON=$(PYTHON) scripts/check/install-container.sh

check-install-systemd:
	@command -v "$(PYTHON)" > /dev/null || { echo "check-install-systemd: no interpreter $(PYTHON)" >&2; exit 1; }
	PYTHON=$(PYTHON) scripts/check/install-systemd.sh

# An upgrade of a whole installation, from the version tagged UPGRADE_FROM to
# this tree (scripts/check/upgrade.py): the old version built from its tag,
# its installation upgraded and compared by sqlite3, psql, shasum and
# pydicom, a server killed while it migrates, a migration that fails, and the
# way back, with a second tenant holding a storage and its replica.
# PROVE_POSTGRES with PROVE_PSQL adds the same on Postgres; UPGRADE_S3
# (http://KEY:SECRET@HOST:PORT/BUCKET, such as a test server of s3-up) adds
# an S3 storage. Needs dcmtk, curl, shasum and the tag in this
# clone.
# UPGRADE_FROM is the newest stable release below VERSION, the version most
# sites run, read from this clone's tags: written here by hand, it stayed at
# v1.0.0 when v1.1.0 was out.
UPGRADE_FROM ?= $(shell git tag -l 'v*' | $(PYTHON) scripts/check/release-gate.py before "$$(cat VERSION)")
.PHONY: check-upgrade check-upgrade-stable check-upgrade-first
check-upgrade:
	@command -v "$(PYTHON)" > /dev/null || { echo "check-upgrade: no interpreter $(PYTHON)" >&2; exit 1; }
	"$(PYTHON)" scripts/check/upgrade.py --go "$(GO)" --dcmtk "$(DCMTK)" --tag "$(UPGRADE_FROM)" \
		$(if $(PROVE_POSTGRES),--postgres "$(PROVE_POSTGRES)" --psql "$(PROVE_PSQL)") \
		$(if $(UPGRADE_S3),--s3 "$(UPGRADE_S3)")

# The same upgrade from the first stable release, skipping those between.
UPGRADE_STABLE ?= v1.0.0
check-upgrade-stable:
	@$(MAKE) --no-print-directory check-upgrade UPGRADE_FROM="$(UPGRADE_STABLE)"

# The same upgrade from the first published version, which a site may still
# run: its schema is older than the latest one's, so it takes more migrations.
UPGRADE_FIRST ?= v0.1.0-rc.1
check-upgrade-first:
	@$(MAKE) --no-print-directory check-upgrade UPGRADE_FROM="$(UPGRADE_FIRST)"

# A second server that takes over an installation on Postgres whose host is
# lost (scripts/check/standby.py): two Postgres servers of its own in Docker,
# one streaming to the other, the first host killed in the middle of a send,
# every acknowledged file counted as archived, held or lost, and the first
# server started again by mistake. STANDBY_CASES runs some cases only, such as
# "synchronous,shared behind,lost"; needs Docker, dcmtk, curl, openssl, shasum.
STANDBY_CASES ?=
.PHONY: check-standby
check-standby:
	@command -v "$(PYTHON)" > /dev/null || { echo "check-standby: no interpreter $(PYTHON)" >&2; exit 1; }
	"$(PYTHON)" scripts/check/standby.py --go "$(GO)" --dcmtk "$(DCMTK)" --docker "$(DOCKER)" \
		$(foreach c,$(STANDBY_CASES),--case "$(c)")

# nopacs beside other DICOM products (scripts/check/compatibility.py): the same
# public files moved in and out with dcmtk, pynetdicom, dicomweb-client, Orthanc
# and dcm4chee-arc, the last two in Docker, each compared by pydicom, and the
# tables of docs/reference/compatibility.md compared with the run.
# COMPATIBILITY_WRITE=1 writes them there. Needs make fetch-corpus, Docker,
# dcmtk, curl and a PYTHON with scripts/requirements/prove-kinds.txt.
COMPATIBILITY_WRITE ?=
.PHONY: check-compatibility
check-compatibility:
	@command -v "$(PYTHON)" > /dev/null || { echo "check-compatibility: no interpreter $(PYTHON)" >&2; exit 1; }
	"$(PYTHON)" scripts/check/compatibility.py --go "$(GO)" --dcmtk "$(DCMTK)" --docker "$(DOCKER)" $(if $(COMPATIBILITY_WRITE),--write)

# The runbooks of docs/operate/runbooks, run as they are written
# (scripts/check/runbooks.py): each marked block taken from its page, each
# check compared with what the page shows. Needs Docker, jq, curl, openssl,
# dcmtk, the tag UPGRADE_FROM in this clone, and a PYTHON with pydicom.
.PHONY: check-runbooks
check-runbooks:
	@command -v "$(PYTHON)" > /dev/null || { echo "check-runbooks: no interpreter $(PYTHON)" >&2; exit 1; }
	"$(PYTHON)" scripts/check/runbooks.py --go "$(GO)" --dcmtk "$(DCMTK)" --docker "$(DOCKER)" --tag "$(UPGRADE_FROM)" \
		--s3-image "$(S3_RUSTFS_IMAGE)" $(if $(PYDICOM_CORPUS),--corpus "$(PYDICOM_CORPUS)")

# Download links and the reading proof against each S3 server s3-up started.
# The bucket is made first with curl's SigV4 (a server never makes one).
.PHONY: check-links-s3 prove-reading-s3
check-links-s3:
	@$(docker-answers)
	@set -e; $(s3-port); for s in $(S3_SERVERS); do \
		port=$$(s3port $$s); \
		[ -n "$$($(DOCKER) ps -q --filter "name=^/nopacs-test-$$s$(TEST_RUN)\$$")" ] || { echo "check-links-s3: $$s is not running; run make s3-up" >&2; exit 2; }; \
		curl -sS -o /dev/null -X PUT --aws-sigv4 "aws:amz:us-east-1:s3" --user $(S3_KEY):$(S3_SECRET) http://127.0.0.1:$$port/nopacs-test; \
		echo "check-links-s3: $$s"; \
		NOPACS_TEST_S3="http://$(S3_KEY):$(S3_SECRET)@127.0.0.1:$$port/nopacs-test" NOPACS_REQUIRE_S3=1 \
			NOPACS_DCMTK="$(DCMTK)" $(GO) test -count=1 -v -run '^TestDownloadLinksThroughServe$$' ./internal/servecmd; \
	done
prove-reading-s3:
	@$(docker-answers)
	@set -e; $(s3-port); for s in $(S3_SERVERS); do \
		port=$$(s3port $$s); \
		[ -n "$$($(DOCKER) ps -q --filter "name=^/nopacs-test-$$s$(TEST_RUN)\$$")" ] || { echo "prove-reading-s3: $$s is not running; run make s3-up" >&2; exit 2; }; \
		curl -sS -o /dev/null -X PUT --aws-sigv4 "aws:amz:us-east-1:s3" --user $(S3_KEY):$(S3_SECRET) http://127.0.0.1:$$port/nopacs-test; \
		echo "prove-reading-s3: $$s"; \
		NOPACS_PROVE_ONLY=reading NOPACS_PROVE_S3="http://$(S3_KEY):$(S3_SECRET)@127.0.0.1:$$port/nopacs-test" \
			GO="$(GO)" PYTHON="$(PYTHON)" GRPCURL="$(GRPCURL)" SQLITE3="$(SQLITE3)" DCMTK="$(DCMTK)" bash scripts/prove/run.sh; \
	done

# The restore rehearsal docs/operate/backup.md walks through, run whole
# (scripts/prove/restore-rehearsal.sh): a live site in containers
# (PostgreSQL, the S3 server below over TLS with a private authority and a
# bucket-scoped identity, nopacs from IMAGE) imports 48 synthetic instances
# made from PYDICOM_CORPUS and is backed up; the backup is verified, dry-run
# (once with the authority's certificate unreadable by the image's user),
# restored and served on an internal network into fresh services under the
# saved names, and checked: every series, the restore's scrub, every
# object's SHA-256, both audit logs against the checkpoints kept before the
# backup, and which bucket the restore wrote. Needs docker, openssl, jq,
# IMAGE built (make image) and a PYTHON with pydicom. Every container,
# volume and network it makes is removed after.
.PHONY: prove-restore-rehearsal
prove-restore-rehearsal:
	@$(docker-answers)
	@test -n "$(PYDICOM_CORPUS)" || { echo "prove-restore-rehearsal: set PYDICOM_CORPUS to pydicom's data/test_files" >&2; exit 2; }
	DOCKER="$(DOCKER)" IMAGE="$(IMAGE)" S3_IMAGE="$(S3_SILO_IMAGE)" PYTHON="$(PYTHON)" CORPUS="$(PYDICOM_CORPUS)" \
		$(if $(TEST_RUN),RUN="$(TEST_RUN)") bash scripts/prove/restore-rehearsal.sh

# Download packages against curl, tar, unzip, shasum, bagit.py and dcmdump on a
# real server process (scripts/check/download-package.py).
.PHONY: check-download-package
check-download-package:
	@test -n "$(PYTHON)" || { echo "check-download-package: PYTHON is empty; name an interpreter that has bagit.py" >&2; exit 1; }
	@command -v "$(PYTHON)" > /dev/null || { echo "check-download-package: no interpreter $(PYTHON)" >&2; exit 1; }
	NOPACS_REQUIRE_DCMTK=1 NOPACS_DCMTK="$(DCMTK)" NOPACS_CHECK_PACKAGE_PYTHON="$(PYTHON)" $(GO) test -count=1 -v -timeout 10m -run '^Test(Download(Packages|PreparedPackages)|DatasetSnapshots)WithOutsideTools$$' ./internal/servecmd

# Study links against curl, pydicom and dicomweb-client on a real server
# process (scripts/check/study-link.py).
.PHONY: check-study-link
check-study-link:
	@test -n "$(PYTHON)" || { echo "check-study-link: PYTHON is empty; name an interpreter with pydicom and dicomweb-client" >&2; exit 1; }
	@command -v "$(PYTHON)" > /dev/null || { echo "check-study-link: no interpreter $(PYTHON)" >&2; exit 1; }
	NOPACS_CHECK_STUDY_LINK_PYTHON="$(PYTHON)" $(GO) test -count=1 -v -timeout 10m -run '^TestStudyLinksWithOutsideTools$$' ./internal/servecmd

# A disc uploaded from its DICOMDIR, whole and by a selection, against dcmtk's
# dcmmkdir and dcmdump, pydicom and shasum, on a real server process
# (scripts/check/disc-instances.py).
.PHONY: check-disc-upload
check-disc-upload:
	@test -n "$(PYTHON)" || { echo "check-disc-upload: PYTHON is empty; name an interpreter with pydicom" >&2; exit 1; }
	@command -v "$(PYTHON)" > /dev/null || { echo "check-disc-upload: no interpreter $(PYTHON)" >&2; exit 1; }
	NOPACS_REQUIRE_DCMTK=1 NOPACS_DCMTK="$(DCMTK)" NOPACS_CHECK_DISC_PYTHON="$(PYTHON)" $(GO) test -count=1 -v -timeout 10m -run '^TestUploadADiscWithOutsideTools$$' ./internal/servecmd

# Storage commitment against pynetdicom on a real server process: stored
# instances reported committed on a new association, a UID never received
# failed after commitment.timeout, a receiver that de-identifies answered on
# the association with the requestor's own UIDs and none of them kept, and an
# instance a rule of the receiver dropped failed (this one stores with dcmtk's
# storescu too).
.PHONY: check-commitment
check-commitment:
	@test -n "$(PYTHON)" || { echo "check-commitment: PYTHON is empty; name an interpreter that has pynetdicom and pydicom" >&2; exit 1; }
	@command -v "$(PYTHON)" > /dev/null || { echo "check-commitment: no interpreter $(PYTHON)" >&2; exit 1; }
	@test -n "$(PYDICOM_CORPUS)" || { echo "check-commitment: PYDICOM_CORPUS is empty; name pydicom's test_files directory" >&2; exit 1; }
	NOPACS_CHECK_COMMIT_PYTHON="$(PYTHON)" NOPACS_PYDICOM_CORPUS="$(PYDICOM_CORPUS)" $(GO) test -count=1 -v -run '^(TestStorageCommitmentWithPynetdicom|TestACommitmentFailsADroppedInstance)$$' ./internal/servecmd

# Defacing at reception on real public head scans (scripts/check/deface.py):
# the real program built, served and given each series by dcmtk's storescu at
# three tenants (deface off, on, required); what it archived is compared with
# pydeface's result on the same volume, a brain mask from HD-BET, and the skin
# surface rendered before and after and given to deepface's face detector. The
# scans are public downloads the caller makes (docs/develop/testing.md, "Head
# scans for the defacing check"): IXI_DIR, CQ500_DIR and OPENNEURO_DIR name
# them (IXI_DIR may be a parent holding both T1 and T2 folders);
# DEFACE_TOOLS is the bin directory of the environment that has pydeface,
# hd-bet and deepface, DEFACE_FSL a directory with flirt in its bin, and
# DEFACE_CACHE where each series' results and rendered views are kept (outside
# the repository). DEFACE_ARGS passes more, such as --only NAME,NAME,
# --table-only or --hdbet-device mps. A run takes a few hours on an Apple
# silicon laptop.
IXI_DIR       ?=
CQ500_DIR     ?=
OPENNEURO_DIR ?=
DEFACE_TOOLS  ?=
DEFACE_FSL    ?=
DEFACE_CACHE  ?=
DEFACE_ARGS   ?=
.PHONY: check-deface
check-deface:
	@test -n "$(DEFACE_TOOLS)" || { echo "check-deface: DEFACE_TOOLS is empty; name the bin directory of the environment that has pydeface, hd-bet and deepface" >&2; exit 1; }
	@test -x "$(DEFACE_TOOLS)/python" || { echo "check-deface: no $(DEFACE_TOOLS)/python" >&2; exit 1; }
	@test -n "$(DEFACE_FSL)" || { echo "check-deface: DEFACE_FSL is empty; name a directory that has flirt in its bin" >&2; exit 1; }
	@test -n "$(DEFACE_CACHE)" || { echo "check-deface: DEFACE_CACHE is empty; name a directory outside the repository for the results" >&2; exit 1; }
	@test -n "$(IXI_DIR)$(CQ500_DIR)$(OPENNEURO_DIR)" || { echo "check-deface: name at least one of IXI_DIR, CQ500_DIR and OPENNEURO_DIR" >&2; exit 1; }
	@set -e; bin=$$(mktemp -d /tmp/nopacs-deface.XXXXXX); trap 'rm -rf "$${bin:?}"' EXIT; \
		$(GO) build -o "$$bin/nopacs" ./cmd/nopacs; $(GO) build -o "$$bin/nopacs-server" ./cmd/nopacs-server; \
		"$(DEFACE_TOOLS)/python" -I scripts/check/deface.py --server "$$bin/nopacs-server" --nopacs "$$bin/nopacs" \
			--dcmtk "$(DCMTK)" --tools "$(DEFACE_TOOLS)" --fsl "$(DEFACE_FSL)" --cache "$(DEFACE_CACHE)" \
			$(if $(IXI_DIR),--ixi "$(IXI_DIR)") $(if $(CQ500_DIR),--cq500 "$(CQ500_DIR)") $(if $(OPENNEURO_DIR),--openneuro "$(OPENNEURO_DIR)") $(DEFACE_ARGS)

# Rejection notes (IHE IOCM) against highdicom, pynetdicom, dicomweb-client and
# dcmtk's findscu on a real server process (scripts/check/rejections.py).
.PHONY: check-rejections
check-rejections:
	@test -n "$(PYTHON)" || { echo "check-rejections: PYTHON is empty; name an interpreter that has highdicom, pynetdicom, pydicom and dicomweb-client" >&2; exit 1; }
	@command -v "$(PYTHON)" > /dev/null || { echo "check-rejections: no interpreter $(PYTHON)" >&2; exit 1; }
	@test -n "$(PYDICOM_CORPUS)" || { echo "check-rejections: PYDICOM_CORPUS is empty; name pydicom's test_files directory" >&2; exit 1; }
	NOPACS_REQUIRE_DCMTK=1 NOPACS_DCMTK="$(DCMTK)" NOPACS_CHECK_REJECTION_PYTHON="$(PYTHON)" NOPACS_PYDICOM_CORPUS="$(PYDICOM_CORPUS)" $(GO) test -count=1 -v -timeout 25m -run '^TestRejectionNotesWithHighdicom$$' ./internal/servecmd

# Pulling studies from other nodes, against Orthanc in a container made for the
# run and removed after: Orthanc is loaded with the public corpus (PYDICOM_CORPUS)
# and synthetic files, then a tenant queries it and retrieves by C-MOVE, C-GET and
# DICOMweb, and each study's report is compared with what Orthanc was loaded with.
# Needs docker (DOCKER_HOST) and RETRIEVE_HOST, the address Orthanc reaches this
# machine by (192.168.5.2 under colima).
.PHONY: check-retrieve
check-retrieve:
	@test -n "$(PYDICOM_CORPUS)" || { echo "check-retrieve: PYDICOM_CORPUS is empty; name pydicom's test_files directory" >&2; exit 1; }
	@set -e; name="nopacs-retrieve-$$$$"; rest=$$((20000 + $$$$ % 10000)); dimse=$$((30000 + $$$$ % 10000)); \
	trap 'docker rm -f "$$name" > /dev/null 2>&1' EXIT; \
	docker run -d --rm --name "$$name" -p 127.0.0.1:$$rest:8042 -p 127.0.0.1:$$dimse:4242 \
		-e DICOM_WEB_PLUGIN_ENABLED=true -e ORTHANC__AUTHENTICATION_ENABLED=false -e ORTHANC__DICOM_AET=ORTHANC orthancteam/orthanc > /dev/null; \
	for i in $$(seq 1 60); do curl -sf "http://127.0.0.1:$$rest/system" > /dev/null && break; sleep 1; done; \
	NOPACS_CHECK_RETRIEVE_ORTHANC="http://127.0.0.1:$$rest" NOPACS_CHECK_RETRIEVE_ORTHANC_DIMSE="127.0.0.1:$$dimse" \
	NOPACS_CHECK_RETRIEVE_HOST="$(or $(RETRIEVE_HOST),host.docker.internal)" NOPACS_PYDICOM_CORPUS="$(PYDICOM_CORPUS)" \
	$(GO) test -count=1 -v -run '^TestRetrieveFromOrthanc$$' ./internal/servecmd

# The de-identification engine against pydicom: every file the engine
# de-identifies from the corpus is read by pydicom and searched for each value
# the test profile removes.
check-deid:
	@test -n "$(PYTHON)" || { echo "check-deid: PYTHON is empty; name an interpreter that has pydicom" >&2; exit 1; }
	@command -v "$(PYTHON)" > /dev/null || { echo "check-deid: no interpreter $(PYTHON)" >&2; exit 1; }
	NOPACS_CHECK_DEID_PYTHON="$(PYTHON)" $(CHECK_READING_ENV) $(GO) test -count=1 -v -run '^(TestCorpusFilesAreDeidentified|TestValuePatternsAgreeWithPydicom|TestListCleanAgainstPydicom)$$' ./internal/deid/engine
	NOPACS_CHECK_DEID_PYTHON="$(PYTHON)" $(CHECK_READING_ENV) $(GO) test -count=1 -v -run '^TestAgreesWithPydicom$$' ./internal/deid/check

# The JPEG 2000 walk against OpenJPEG (OPENJPEG=<dir> holding opj_compress,
# opj_decompress and opj_dump): what the walk leaves decodes to the samples
# received, and pydicom decodes the de-identified files alike.
check-j2k:
	@test -n "$(OPENJPEG)" || { echo "check-j2k: OPENJPEG is empty; name the directory holding opj_compress, opj_decompress and opj_dump" >&2; exit 1; }
	NOPACS_CHECK_J2K_OPENJPEG="$(OPENJPEG)" NOPACS_CHECK_DEID_PYTHON="$(PYTHON)" $(CHECK_READING_ENV) $(GO) test -count=1 -v -run '^(TestJ2KRewriteDecodesAlikeWithOpenJPEG|TestJ2KFreeWordsDecodeAlikeWithOpenJPEG)$$' ./internal/deid/engine

check-stow:
	@test -n "$(PYTHON)" || { echo "check-stow: PYTHON is empty; name an interpreter that has dicomweb-client and pydicom" >&2; exit 1; }
	@command -v "$(PYTHON)" > /dev/null || { echo "check-stow: no interpreter $(PYTHON)" >&2; exit 1; }
	NOPACS_CHECK_STOW_PYTHON="$(PYTHON)" $(GO) test -count=1 -v -run '^TestSTOWWithDicomwebClient$$' ./internal/servecmd

# A study prepared before its files: pydicom writes a file under the UID the
# server made and reads the archived one.
check-prepared:
	@command -v "$(PYTHON)" > /dev/null || { echo "check-prepared: PYTHON names no interpreter; name one that has pydicom" >&2; exit 1; }
	NOPACS_CHECK_PREPARED_PYTHON="$$(command -v "$(PYTHON)")" $(GO) test -count=1 -v -run '^TestAMintedUIDIsArchivedForPydicom$$' ./internal/receive

# The senders against dcmtk's storescp (+B) and a pynetdicom peer: each data
# set they write is the archived one, byte for byte (DCMTK=<dir>, PYTHON=...).
check-send:
	@command -v "$(PYTHON)" > /dev/null || { echo "check-send: no interpreter $(PYTHON)" >&2; exit 1; }
	NOPACS_REQUIRE_DCMTK=1 NOPACS_DCMTK="$(DCMTK)" NOPACS_PYTHON="$(PYTHON)" $(GO) test -count=1 -v -run '^TestOutside' ./internal/send

# The seeded-identifier test: a real server built from the tree receives
# synthetic files with unmistakable identifiers; masked keys of every grant
# level drive the API, the DICOMweb and download routes and the command line;
# no original value may appear on any surface (DCMTK=<dir> names dcmtk).
check-leaks:
	NOPACS_REQUIRE_DCMTK=1 NOPACS_DCMTK="$(DCMTK)" $(GO) test -count=1 -timeout 10m -v -run '^TestSeededIdentifiersReachNoSurface$$' ./internal/leaktest

# The outside check of the SQLite master database: the driver writes the
# contract suite's sample, and the sqlite3 tool (SQLITE3=... names one) reads
# it back, checks it, and searches it for the sample key's secret.
SQLITE3 ?= sqlite3

.PHONY: check-master-sqlite test-386
check-master-sqlite:
	SQLITE3="$(SQLITE3)" GO="$(GO)" bash scripts/check/master-sqlite.sh

# Key requests against the built server, with curl and the command line:
# the uniform 401 with the feature off, a request, its code, an approval,
# slow_down, five wrong codes, the per-address bound, and a search of the
# log, the audit and the event feed for the secret, its hash and the code.
# The script builds both programs; CHECK_CLI and CHECK_SERVER_BIN name ready
# ones. About 25 seconds (it waits out the settings cache and one poll interval).
.PHONY: check-key-request
check-key-request:
	GO="$(GO)" $(PYTHON) -I scripts/check/key-request.py

# The outside check of the server: curl, grpcurl (GRPCURL=... names one) and
# Python's grpcio (PYTHON=... names an interpreter with
# scripts/requirements/check-server.txt) against a real server process with
# the stand-in handlers and against the real program with the real handlers,
# over TLS on loopback and over the local socket.
GRPCURL ?= grpcurl

.PHONY: check-server
check-server:
	GO="$(GO)" PYTHON="$(PYTHON)" GRPCURL="$(GRPCURL)" bash scripts/check/server.sh

# The real program end to end: init, serve with the local socket and TLS,
# and the real commands as processes, a stop by signal and a restart
# (TestRealServerEndToEnd). It starts some fifty processes, so it runs here
# and in CI's server job, not in every go test.
.PHONY: check-e2e
check-e2e:
	NOPACS_E2E=1 $(GO) test -race -count=1 -v -run '^TestRealServerEndToEnd$$' ./cmd/nopacs-server

# The proof of this version (scripts/prove/run.sh): the binary built as make
# build builds it, started for real, and every claim of this version shown by
# tools that are not nopacs (curl, grpcurl, openssl, sqlite3, psql and
# pg_dump in a Postgres container, Python's grpcio, and for reading the
# archive dcmtk's storescu, pydicom and dicomweb-client), each as a named
# check, with a table of the results and what they measured. It needs docker
# for Postgres, DCMTK= naming dcmtk's directory, and a PYTHON with
# scripts/requirements/check-server.txt and prove-reading.txt (pydicom 3, so
# not the environment of prove-reception, which pins pydicom 2). CI runs it
# on Linux with NOPACS_PROVE_STRICT=1, where a skipped check fails.
.PHONY: prove
prove:
	GO="$(GO)" PYTHON="$(PYTHON)" GRPCURL="$(GRPCURL)" SQLITE3="$(SQLITE3)" DCMTK="$(DCMTK)" bash scripts/prove/run.sh

# The proof of reception (scripts/prove/reception.py): the real program
# built, served and set up with its own commands; dcmtk's storescu and
# pynetdicom send public studies split, sent again, corrected, cut short and
# from strangers; dcmdump, pydicom, hashlib and sqlite3 check what was
# archived, quarantined and counted; the server is killed with signal 9 while
# receiving, in the quiet period and while archiving, and nothing is lost or
# archived twice; a storage nearly full, the status and the event stream over
# HTTPS, and streams that stop reading. Needs dcmtk (DCMTK=dir, since
# pynetdicom installs programs of the same names), openssl, and a PYTHON with
# scripts/requirements/prove-reception.txt. PROVE_CRASH_ROUNDS kills per step.
# PROVE_S3, a URL as make s3-up prints it, adds a tenant on that S3 server,
# read back by GETs the proof signs itself; PROVE_POSTGRES (a server's
# address whose login may make databases) with PROVE_PSQL (the psql command
# that reaches it) adds a tenant on Postgres whose catalog psql reads.
# Without them those checks skip.
DCMTK              ?=
OPENJPEG           ?=
PROVE_CRASH_ROUNDS ?= 2
PROVE_S3           ?=
PROVE_POSTGRES     ?=
PROVE_PSQL         ?=
.PHONY: prove-reception
# PROVE_RECEPTION_ONLY (steps: arrives two-parts corrected broken strangers
# crash s3 postgres released full numbers slow) runs a part.
PROVE_RECEPTION_ONLY ?=
prove-reception:
	"$(PYTHON)" scripts/prove/reception.py --go "$(GO)" --dcmtk "$(DCMTK)" --crash-rounds $(PROVE_CRASH_ROUNDS) \
		--s3 "$(PROVE_S3)" --postgres "$(PROVE_POSTGRES)" --psql "$(PROVE_PSQL)" \
		$(if $(PROVE_RECEPTION_ONLY),--only "$(PROVE_RECEPTION_ONLY)")

# The proof of sending (scripts/prove/sending.py): the real program built,
# served and set up with its own commands; public and synthetic studies
# archived from dcmtk's storescu are sent to an Orthanc by DIMSE and by
# STOW-RS, and Orthanc's REST API and pydicom check each instance against the
# archived file; the server stopped by SIGTERM and by SIGKILL midway, a job
# canceled and retried, a receiver's forward-to, a pynetdicom peer refusing
# some instances, and a de-identifying receiver whose data reaches Orthanc
# with no original value; then instances per second by each way. Needs an
# Orthanc with its DICOMweb plugin that holds nothing (PROVE_ORTHANC its REST
# API, PROVE_ORTHANC_DIMSE its AET@HOST:PORT), dcmtk (DCMTK=dir), and a PYTHON
# with scripts/requirements/prove-reception.txt. PROVE_ORTHANC_LOGS, a command
# that prints Orthanc's log, counts what was sent twice; without it that
# check skips. PROVE_SEND_MANY is the size of the study stopped midway.
PROVE_ORTHANC       ?= http://127.0.0.1:8042
PROVE_ORTHANC_DIMSE ?= ORTHANC@127.0.0.1:4242
PROVE_ORTHANC_LOGS  ?=
PROVE_SEND_MANY     ?= 400
.PHONY: prove-sending
# PROVE_SENDING_ONLY (steps: whole bench restart forwarding refusal cancel
# deidentified tls down damaged resources bearer secrets refusals identified
# postgres) runs a part.
PROVE_SENDING_ONLY ?=
prove-sending:
	"$(PYTHON)" scripts/prove/sending.py --go "$(GO)" --dcmtk "$(DCMTK)" --orthanc "$(PROVE_ORTHANC)" \
		--orthanc-dimse "$(PROVE_ORTHANC_DIMSE)" --orthanc-logs "$(PROVE_ORTHANC_LOGS)" --many $(PROVE_SEND_MANY) \
		$(if $(PROVE_POSTGRES),--postgres "$(PROVE_POSTGRES)" --psql "$(PROVE_PSQL)") \
		$(if $(PROVE_SENDING_ONLY),--only "$(PROVE_SENDING_ONLY)")

# The proof of de-identification (scripts/prove/deid.py): the real program
# built, served and set up with its own commands; public corpus files and
# files built with pydicom, with identifying values planted where they hide
# (names in every script, dates written many ways, private elements, JPEG
# and JPEG 2000 comments, burned-in pixels), go through de-identifying
# receivers. pydicom, dcmdump, dcmdjpeg, sqlite3 and a byte search check that
# none survives, that every failure holds the file with its reason, that
# releases archive it, and that the server killed with signal 9 loses
# nothing. PYDICOM_CORPUS names pydicom's whole test_files directory (the
# installed pydicom lacks some files). The whole proof runs several minutes;
# PROVE_DEID_ONLY (groups: faults rules trial check crash numbers more memory
# forward nowhere) runs a part. PROVE_DEID_ORTHANC=1 adds the last step, a
# study read back from the empty Orthanc of PROVE_ORTHANC.
PROVE_DEID_ONLY    ?=
PROVE_DEID_ORTHANC ?=
.PHONY: prove-deid
prove-deid:
	"$(PYTHON)" scripts/prove/deid.py --go "$(GO)" --dcmtk "$(DCMTK)" --only "$(PROVE_DEID_ONLY)" \
		$(if $(PYDICOM_CORPUS),--pydicom-corpus "$(PYDICOM_CORPUS)") \
		$(if $(PROVE_DEID_ORTHANC),--orthanc "$(PROVE_ORTHANC)" --orthanc-dimse "$(PROVE_ORTHANC_DIMSE)")

# The viewer harness (scripts/prove/viewer.py): the real program built, served
# and set up with its own commands, public studies (CT, MR, multi-frame, JPEG
# baseline, JPEG 2000, RLE) archived from dcmtk's storescu; OHIF Viewer (the
# ohif/app image, pinned) and headless Chromium (the Playwright image, pinned)
# run in containers, open each study, and the script prints whether each
# picture is blank, every request that failed (path, status, Accept) and the
# most reads the viewer kept open at once. Needs Docker (PROVE_DOCKER_HOST, a
# DOCKER_HOST value), dcmtk (DCMTK=dir), and a PYTHON with
# scripts/requirements/prove-reading.txt. PROVE_VIEWER_SHOTS names a directory
# for the screenshots and result.json.
PROVE_DOCKER_HOST   ?=
PROVE_VIEWER_SHOTS  ?=
.PHONY: prove-viewer
prove-viewer:
	"$(PYTHON)" scripts/prove/viewer.py --go "$(GO)" --dcmtk "$(DCMTK)" \
		$(if $(PROVE_DOCKER_HOST),--docker-host "$(PROVE_DOCKER_HOST)") \
		$(if $(PROVE_VIEWER_SHOTS),--keep-shots "$(PROVE_VIEWER_SHOTS)") \
		$(if $(PROVE_VIEWER_STUDY_LINK),--study-link)

# The public files the proof of each kind of imaging uses
# (scripts/tools/fetch-corpus.py): each fetched from its source and checked
# against the SHA-256 in scripts/lib/nopacs_scripts/corpus_manifest.json, the
# rest built from them; nothing binary is kept in the repository. The cache is
# NOPACS_KINDS_CORPUS, by default ~/.cache/nopacs/kinds.
.PHONY: fetch-corpus
fetch-corpus:
	"$(PYTHON)" -I scripts/tools/fetch-corpus.py

# The proof of each kind of imaging (scripts/prove/kinds.py): CT, MR, CR, DX,
# MG, NM, PET, XA, ultrasound, enhanced multi-frame, breast tomosynthesis, SR,
# PDF, key objects, presentation states, RT, segmentations, video and
# whole-slide images, each received at several de-identifying receivers and
# over STOW-RS, then judged by tools that are not nopacs (pydicom, highdicom,
# dicomweb-client, dcmtk, ffprobe, pynetdicom peers): de-identified, cataloged,
# read back, sent, deleted and purged. Needs make fetch-corpus, DCMTK=dir,
# ffprobe, and a PYTHON with scripts/requirements/prove-kinds.txt.
# PROVE_KINDS_ONLY names kinds, comma-separated.
FFPROBE          ?= ffprobe
PROVE_KINDS_ONLY ?=
.PHONY: prove-kinds
prove-kinds:
	"$(PYTHON)" -I scripts/prove/kinds.py --go "$(GO)" --dcmtk "$(DCMTK)" --ffprobe "$(FFPROBE)" \
		$(if $(PROVE_KINDS_ONLY),--only "$(PROVE_KINDS_ONLY)")

# The proof of importing a directory (scripts/prove/importing.py): the real
# program built, served and set up with its own commands; trees of two layouts
# built from the public corpus with traps planted (a link, two names of one
# file, files that are not DICOM, a folder wider than import.max-dir-entries, a
# path over 2048 bytes, a folder named "ct:9", a file outside the layout, an
# unmapped study, a file over the largest file, an instance in two folders)
# are imported through the job commands; the counts and both identities, every
# skip listed, the archive read back with pydicom and SHA-256 equal to the
# tree, the tree unchanged, a second run that holds everything, roots refused,
# a reader that sees no path, a de-identifying receiver whose archive carries
# no value of the tree with an SR's references resolving after it, and a
# server killed with signal 9 midway ending as an uninterrupted import does.
# No container and no dcmtk; PROVE_IMPORT_ONLY (groups: tree deid kill) runs
# a part.
PROVE_IMPORT_ONLY ?=
.PHONY: prove-import
prove-import:
	"$(PYTHON)" scripts/prove/importing.py --go "$(GO)" --only "$(PROVE_IMPORT_ONLY)" \
		$(if $(PYDICOM_CORPUS),--pydicom-corpus "$(PYDICOM_CORPUS)")

# The proof of searching and changing by topic (scripts/prove/search.py): the
# real program built, served and set up with its own commands; eight series of
# the public corpus imported, topics put on some with topic add, and the
# search by topic (==, =, in, prefix, like, present, has, facet) and the
# change by search (topic change --yes --wait) compared with what pydicom reads
# from the same files, and a CSV export's topics column read with Python's csv
# module. No container and no dcmtk; a PYTHON with pydicom.
.PHONY: prove-search
prove-search:
	"$(PYTHON)" scripts/prove/search.py --go "$(GO)" \
		$(if $(PYDICOM_CORPUS),--pydicom-corpus "$(PYDICOM_CORPUS)")

# The proof of download packages (scripts/prove/downloads.py): the real
# program built, served and set up with its own commands; public-corpus
# studies imported (two as received, one de-identified); a series, a study and
# a search result each made into a package, fetched with curl, cut and resumed
# with curl -C -, extracted with the system's tar readers (the run says which)
# and checked with sha256sum -c and bagit.py --validate; a ZIP read by unzip,
# Python's zipfile and 7-Zip when installed; revoked, expired and purged
# packages refused; masked-key and template refusals. A member over 4 GiB is
# not made (internal/pack's tests cover it). It waits about a minute for a
# package to expire. PYTHON needs pydicom; BAGIT_PYTHON needs bagit.
.PHONY: prove-downloads
prove-downloads:
	"$(PYTHON)" scripts/prove/downloads.py --go "$(GO)" --python "$(or $(BAGIT_PYTHON),$(PYTHON))" \
		$(if $(PYDICOM_CORPUS),--pydicom-corpus "$(PYDICOM_CORPUS)")

# The proof that the archive is kept whole (scripts/prove/whole.py): the real
# program built, served and set up with its own commands; studies built from
# the public corpus archived with dcmtk's storescu (as received and through a
# de-identifying receiver); a relabel and a replace checked on the storage
# directory (keys moved, SHA-256 equal, old keys gone after the purge, the
# .r2.dcm object read by pydicom, the ETag changed under curl) and the catalog
# made again from the storages by a restore compared with catalog_dump.py
# (diff); a stored byte flipped, an object removed and one added, found by a
# scrub that changes nothing, with curl refused the damaged instance; a deleted
# patient gone from the storage and the catalog, its audit entry, a re-send
# quarantined as was_deleted and arriving again once allowed; a backup restored
# into a destroyed data directory (a changed backup restores nothing, keys
# suspended, a later delete held as unresolved); a correction record written by
# hand not applied by a rebuild. Later groups: purge dispositions on versioned
# and object-locked buckets, a restore onto a fresh host and its time, the event
# history after a restore, one writer per storage across a move, a send meeting
# corrections, ResolveInstances, references after corrections, provenance of
# received bytes, what a client sees of a damaged instance, objects not online
# and the purge clock. PROVE_WHOLE_ONLY (groups: rebuild scrub delete restore
# records versions fresh cursor writer jobs resolve references provenance client
# room moves templates) runs a part. versions and room start an S3 server (S3_SILO_IMAGE) in a
# container named for the run and remove it after. Needs dcmtk (DCMTK=dir),
# openssl, docker for those two, and a PYTHON with
# scripts/requirements/prove-whole.txt.
PROVE_WHOLE_ONLY ?=
.PHONY: prove-whole
prove-whole:
	"$(PYTHON)" scripts/prove/whole.py --go "$(GO)" --dcmtk "$(DCMTK)" --python "$(PYTHON)" --only "$(PROVE_WHOLE_ONLY)" \
		--docker "$(DOCKER)" --s3-image "$(S3_SILO_IMAGE)" $(if $(PYDICOM_CORPUS),--pydicom-corpus "$(PYDICOM_CORPUS)")

# The interruption harness: the server built with the build tag "interrupt"
# killed at each named durable step of a correction (delete, relabel, replace,
# their purges and an undo) and of a rebuild (replace and compare), with
# downloads, an If-Range resume, DICOMweb, ReadFiles, catalog reads and a send
# to a pynetdicom peer running across the kills, judged after each restart by
# curl, hashlib, sqlite3, pydicom and catalog_dump.py
# (scripts/prove/interrupt.py). No container. PROVE_INTERRUPT_ONLY (groups:
# replace relabel rebuild delete replica) runs a part.
PROVE_INTERRUPT_ONLY ?=
# Crash tests inside the packages whose durable steps have no outside proof:
# each runs its own test binary again as a child told to exit at a step
# (status 86), reopens the same stores and checks the recovery. Built only
# with the tag, so the untagged race run never compiles them.
.PHONY: test-interrupt
test-interrupt:
	$(GO) test -tags interrupt -race -count=1 -timeout 30m ./internal/interrupt/... ./internal/replicate/... ./internal/storageswitch/... ./internal/repair/... ./internal/holds/... ./internal/keyrotate/...
	$(GO) test -tags interrupt -race -count=1 -timeout 30m -run Crash ./internal/servecmd/

.PHONY: prove-interrupt
prove-interrupt:
	"$(PYTHON)" scripts/prove/interrupt.py --go "$(GO)" --dcmtk "$(DCMTK)" --python "$(PYTHON)" --only "$(PROVE_INTERRUPT_ONLY)" \
		$(if $(PYDICOM_CORPUS),--pydicom-corpus "$(PYDICOM_CORPUS)")

# The outside check of an audit export through the real program: a server
# seals its logs, the commands export them and write the public key, and
# scripts/prove/audit_verify.py (hashlib and openssl, nothing of nopacs')
# accepts each export and refuses a changed one, naming the seq.
.PHONY: check-audit-export
check-audit-export:
	@test -n "$(PYTHON)" || { echo "check-audit-export: PYTHON is empty; name a Python interpreter" >&2; exit 1; }
	@command -v "$(PYTHON)" > /dev/null || { echo "check-audit-export: no interpreter $(PYTHON)" >&2; exit 1; }
	@command -v "$(OPENSSL)" > /dev/null || { echo "check-audit-export: no openssl $(OPENSSL)" >&2; exit 1; }
	NOPACS_CHECK_AUDIT_EXPORT_PYTHON="$(PYTHON)" NOPACS_CHECK_AUDIT_EXPORT_OPENSSL="$(OPENSSL)" $(GO) test -count=1 -v -run '^TestAuditExportChecksOutside$$' ./cmd/nopacs-server

# The proof's outside tools check themselves against audit exports, catalogs
# and backups they build and then break: audit_verify (an exported audit log's
# chain and signatures, against public keys the auditor gives; OPENSSL 3.0 or
# later), backup_open (a backup opened with the key file, plaintext staged
# until every chunk opens; PYTHON with the cryptography package) and
# catalog_dump (a tenant catalog as canonical JSON; with NOPACS_TEST_POSTGRES
# and PSQL it also compares a Postgres catalog with SQLite's).
.PHONY: check-prove-tools
check-prove-tools:
	OPENSSL="$(OPENSSL)" "$(PYTHON)" scripts/prove/audit_verify.py --self-test
	"$(PYTHON)" scripts/prove/backup_open.py --self-test
	"$(PYTHON)" scripts/prove/catalog_dump.py --self-test
	"$(PYTHON)" scripts/prove/s3_stub.py --self-test
	"$(PYTHON)" scripts/prove/tree_compare.py --self-test
	GO="$(GO)" "$(PYTHON)" scripts/prove/clock_offset.py --self-test

# Sending's speed: a series of 64 small instances to an in-process DIMSE and
# STOW-RS peer, three runs of twenty jobs each.
.PHONY: bench-send
bench-send:
	$(GO) test -count=3 -run '^$$' -bench '^BenchmarkSendScan$$' -benchtime 20x ./internal/send


# The outside check of a tenant's SQLite database: the registry creates a
# tenant on SQLite, and the sqlite3 tool reads its file and the master's row.
.PHONY: check-tenant-sqlite
check-tenant-sqlite:
	SQLITE3="$(SQLITE3)" GO="$(GO)" bash scripts/check/tenant-sqlite.sh

# The outside check of the Postgres master database: the driver writes the
# contract suite's sample into a schema of the database NOPACS_TEST_POSTGRES
# names, and psql and pg_dump (the commands in PSQL and PG_DUMP, which may run
# in a container so their version equals the server's) read it back.
PSQL    ?= psql
PG_DUMP ?= pg_dump

.PHONY: check-master-postgres check-tenant-postgres
check-master-postgres:
	PSQL="$(PSQL)" PG_DUMP="$(PG_DUMP)" GO="$(GO)" bash scripts/check/master-postgres.sh

# The same for a tenant on Postgres: the registry creates it, the tenant
# suite's sample is written, and psql and pg_dump read the tenant's schema and
# the master's.
check-tenant-postgres:
	PSQL="$(PSQL)" PG_DUMP="$(PG_DUMP)" GO="$(GO)" bash scripts/check/tenant-postgres.sh

# The tests on 32 bits, where int is 32 bits and the SQLite library is a
# different translation of SQLite's C. Without -race, which 386 lacks. It runs
# natively on a Linux x86-64 machine (CI); macOS cannot run 386 binaries. The
# time is a package's: the reception tests took over go test's own limit of
# ten minutes on a slow runner.
test-386:
	GOOS=linux GOARCH=386 CGO_ENABLED=0 $(GO) test -count=1 -timeout 40m ./...

# Every fuzz target, as package:function. go test fuzzes one target at a
# time, so each is a run of its own; -run '^$$' keeps the other tests out.
FUZZTIME     ?= 10s
FUZZ_TARGETS := \
	internal/access:FuzzCheck \
	internal/access:FuzzCheckSQLite \
	internal/secret:FuzzOpen \
	internal/secret:FuzzBackupReader \
	internal/core/importpath:FuzzCompare \
	internal/core/importpath:FuzzCheck \
	internal/core/importpath:FuzzResolve \
	internal/dirimport/mapping:FuzzParse \
	internal/secret:FuzzParseAPIKey \
	internal/secret:FuzzParseKeyFile \
	internal/core/settings:FuzzParsePorts \
	internal/core/settings:FuzzParseSize \
	internal/core/settings:FuzzParseReserve \
	internal/core/settings:FuzzParseDirectoryRoots \
	internal/core/settings:FuzzParseS3Endpoints \
	internal/core/settings:FuzzParseBindAddresses \
	internal/core/settings:FuzzParseHeaderLimit \
	internal/core/label:FuzzCheck \
	internal/core/layout:FuzzParse \
	internal/core/manifest:FuzzDecode \
	internal/core/naming:FuzzPattern \
	internal/core/naming:FuzzSeriesTemplate \
	internal/core/naming:FuzzTemplate \
	internal/core/record:FuzzDecode \
	internal/core/uid:FuzzCheck \
	internal/deid/check:FuzzCheck \
	internal/deid/engine:FuzzDates \
	internal/query:FuzzFold \
	internal/query:FuzzParse

# The list above against the fuzz targets in the code: a target written and
# never listed is never fuzzed, and twelve once went unfuzzed that way.
check-fuzz-list:
	@bash scripts/check/fuzz-list.sh $(FUZZ_TARGETS)

fuzz:
	@set -e; for target in $(FUZZ_TARGETS); do \
		pkg=$${target%%:*}; fn=$${target#*:}; \
		echo "$(GO) test -run '^$$' -fuzz ^$$fn\$$ -fuzztime $(FUZZTIME) ./$$pkg"; \
		$(GO) test -run '^$$' -fuzz "^$$fn\$$" -fuzztime $(FUZZTIME) ./$$pkg; \
	done

# govulncheck needs a newer Go to build than this module needs, so the installs
# may fetch that toolchain (GOTOOLCHAIN=auto). The scan itself runs under the go
# command on PATH, whose standard library is the one checked.
$(TOOLS)/golangci-lint-$(GOLANGCI_LINT_VERSION)/golangci-lint:
	GOBIN=$(@D) GOTOOLCHAIN=auto $(GO) install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

$(TOOLS)/govulncheck-$(GOVULNCHECK_VERSION)/govulncheck:
	GOBIN=$(@D) GOTOOLCHAIN=auto $(GO) install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)

# ---------------------------------------------------------------------------
# The API contract: the protobuf files in api/proto and the Go code generated
# from them into gen/.
#
#   make proto           regenerate gen/ from api/proto
#   make proto-lint      buf lint with the rules in buf.yaml
#   make proto-breaking  buf breaking against the commit where HEAD and
#                        PROTO_BASE (a git revision) meet
#   make proto-check     regenerate into a scratch directory and fail on any
#                        difference from the committed gen/
#   make proto-python    compile the proto files with Python's grpcio-tools,
#                        a second toolchain, and list the services; needs a
#                        PYTHON with scripts/requirements/proto.txt installed,
#                        so it is not part of make check
#
# buf and both plugins are pinned and installed into bin/tools like the tools
# above. buf is the release binary, checked against the SHA-256 committed in
# scripts/tools/buf.sha256 (building it from source took minutes in CI); the
# plugins are small and built with go install. buf runs with local plugins
# only: no Buf Schema Registry account, no remote plugin, no network at
# generation time.
BUF_VERSION                   := v1.75.0
PROTOC_GEN_GO_VERSION         := v1.36.12
PROTOC_GEN_CONNECT_GO_VERSION := v2.0.2

BUF                   := $(TOOLS)/buf-$(BUF_VERSION)/buf
PROTOC_GEN_GO         := $(TOOLS)/protoc-gen-go-$(PROTOC_GEN_GO_VERSION)/protoc-gen-go
PROTOC_GEN_CONNECT_GO := $(TOOLS)/protoc-gen-connect-go-$(PROTOC_GEN_CONNECT_GO_VERSION)/protoc-gen-connect-go

# buf.gen.yaml names the plugins without a path; the pinned ones are put first
# on PATH, so a plugin of another version installed elsewhere is never used.
PROTO_PATH := $(dir $(PROTOC_GEN_GO)):$(dir $(PROTOC_GEN_CONNECT_GO)):$(PATH)

# The branch the contract is compared with. The check compares with the commit
# where HEAD and this branch meet, not with its tip, so a branch that is behind
# does not see what was added since as deleted. CI passes the pull request's
# base branch, or the commit before a push.
PROTO_BASE ?= origin/develop

# Scratch space for the base's files and for regenerated code. Its name starts
# with "_", so the go command ignores it: regenerated Go code left here would
# otherwise be a package of the module, built and tested by ./... It is
# removed after each use.
PROTO_TMP := $(BIN)/_proto

# The interpreter of the outside checks: the one make tools-python made, once
# it has, so a check never runs with packages other than the pinned ones;
# otherwise python3 from PATH, as before that environment existed.
PYTHON ?= $(if $(wildcard $(PYTHON_STAMP)),$(PYTHON_ENV_PYTHON),python3)

.PHONY: proto proto-lint proto-breaking proto-check proto-python

check: proto-lint proto-breaking proto-check

proto-python:
	$(PYTHON) scripts/check/proto-python.py api/proto

# The generated Python client: its checked-in code must equal a fresh
# generation from the contract, and its tests run it against the real server.
# PYTHON needs scripts/requirements/client-python.txt installed, and the client
# installed with: pip install --no-deps --no-build-isolation ./clients/python
.PHONY: client-python-check client-python-test
client-python-check:
	$(PYTHON) clients/python/generate.py --check

client-python-test:
	$(PYTHON) -m pytest clients/python/tests

# The version of both client packages is the file VERSION's: client-versions
# writes it, client-versions-check fails when one carries another.
.PHONY: client-versions client-versions-check
client-versions:
	python3 scripts/tools/client-versions.py

client-versions-check:
	python3 scripts/tools/client-versions.py --check

# Both client packages as a person gets them: built into CLIENT_PACKAGES (a new
# folder), what they hold looked at, installed outside the repository, and
# used against this tree's server. PYTHON needs the packages of
# scripts/requirements/client-python.txt.
CLIENT_PACKAGES ?= bin/client-packages
.PHONY: check-client-packages
check-client-packages:
	$(PYTHON) scripts/check/client-packages.py --out "$(CLIENT_PACKAGES)"

# The generated TypeScript client, the same two checks. Its packages come from
# its own lockfile, so each target installs them with npm ci first, without
# running any package's install script. The tests build and start the server,
# so they need Go; the TLS test needs openssl. The advisory audit
# (client-ts-audit) depends on the advisory database of the day, so it is not
# part of the check.
.PHONY: client-ts client-ts-check client-ts-test client-ts-audit
client-ts:
	cd clients/typescript && npm ci --ignore-scripts --no-audit --no-fund && npm run generate

client-ts-check:
	cd clients/typescript && npm ci --ignore-scripts --no-audit --no-fund && npm run generate:check && npm run typecheck

client-ts-test:
	cd clients/typescript && npm ci --ignore-scripts --no-audit --no-fund && npm test

client-ts-audit:
	cd clients/typescript && npm audit --omit=dev

proto: $(BUF) $(PROTOC_GEN_GO) $(PROTOC_GEN_CONNECT_GO)
	@echo "buf generate (protoc-gen-go $(PROTOC_GEN_GO_VERSION), protoc-gen-connect-go $(PROTOC_GEN_CONNECT_GO_VERSION))"
	@PATH="$(PROTO_PATH)" $(BUF) generate

proto-lint: $(BUF)
	$(BUF) --version
	$(BUF) lint

# The program proto-breaking runs on the base for each line of
# api/renamed-methods.txt, kept out of the recipe: GNU make 4 passes a
# backslash-newline inside quotes to the shell as it is, so Perl read a line
# break of the recipe as a reference operator, while make 3.81 joined the
# lines. Exported, it reaches Perl with its own newlines under both.
define PROTO_RENAME_METHODS_PL
my ($$o, $$n) = ($$ENV{OLD}, $$ENV{NEW}); my @p = split /\./, $$o; my $$last = $$p[-1];
my $$to = (split /\./, $$n)[-1];
if ($$last =~ /^[a-z]/) {
my $$m = $$p[-2];
if ($$n eq "-") { $$hit += s/(^message \Q$$m\E \{\n(?:(?!^\}).)*?)^([ \t]+)(?:repeated |optional )?[\w.]+ \Q$$last\E = (\d+)[^;]*;[^\n]*\n/$$1$$2reserved $$3;\n$$2reserved "$$last";\n/ms; }
else { $$hit += s/(^message \Q$$m\E \{\n(?:(?!^\}).)*?^[ \t]+(?:repeated |optional )?[\w.]+ )\Q$$last\E( = \d+)/$$1$$to$$2/ms; }
} elsif ($$p[-2] =~ /Service$$/) { my $$svc = $$p[-2]; $$hit += s/(^service \Q$$svc\E \{\n(?:(?!^\}).)*?)\brpc \Q$$last\E\(/$$1rpc $$to(/ms; }
else { $$hit += s/\b\Q$$last\E\b/$$to/g; }
END { print "proto-breaking: reading the base's $$ENV{OLD} as ", ($$ENV{NEW} eq "-" ? "a reservation of its number and name" : $$ENV{NEW}), " (api/renamed-methods.txt)\n" if $$hit; }
endef
export PROTO_RENAME_METHODS_PL

# Gives the method NAME of the base, which carries no options, the mark of a
# read, as api/marked-reads.txt says the head does.
define PROTO_MARK_READS_PL
my ($$svc, $$m) = (split /\./, $$ENV{NAME})[-2, -1];
$$hit += s/(^service \Q$$svc\E \{\n(?:(?!^\}).)*?\brpc \Q$$m\E\([\w.]+\) returns \([\w.]+\));/$$1 {\n    option idempotency_level = NO_SIDE_EFFECTS;\n  }/ms;
END { print "proto-breaking: reading the base's $$ENV{NAME} as a read (api/marked-reads.txt)\n" if $$hit; }
endef
export PROTO_MARK_READS_PL

# A base with no proto files has no contract to break; the check says so and
# passes rather than comparing against nothing. The base is read with git
# archive, so the check works the same in a clone, a worktree and CI. Each
# line of api/renamed-methods.txt is applied to the base before it is
# compared: a method is renamed only in the body of the service the line
# names, so a method of the same name in another service is still checked;
# a field listed "-" becomes, in the base, a reservation of its number and of
# its name, so the head must keep both, and the number is never given to
# another field.
proto-breaking: $(BUF)
	@set -e; base="$(PROTO_BASE)"; \
	git rev-parse --verify --quiet "$$base^{commit}" > /dev/null || { echo "proto-breaking: $$base is not a known revision; fetch it first" >&2; exit 1; }; \
	mb="$$(git merge-base HEAD "$$base")" || { echo "proto-breaking: HEAD and $$base have no commit in common" >&2; exit 1; }; \
	echo "proto-breaking: comparing with $$mb, where HEAD and $$base meet"; \
	if ! git ls-tree -r --name-only "$$mb" -- api/proto | grep '\.proto$$' > /dev/null; then \
		echo "proto-breaking: skipped, $$mb has no proto files under api/proto"; exit 0; \
	fi; \
	rm -rf $(PROTO_TMP); mkdir -p $(PROTO_TMP)/base; \
	git archive "$$mb" -- buf.yaml api/proto | tar -x -C $(PROTO_TMP)/base; \
	if [ -f api/renamed.txt ]; then \
		grep -v '^#' api/renamed.txt | while read -r old new; do \
			[ -n "$$old" ] || continue; \
			from="$(PROTO_TMP)/base/api/proto/$$(echo "$$old" | tr . /)"; \
			to="$(PROTO_TMP)/base/api/proto/$$(echo "$$new" | tr . /)"; \
			[ -d "$$from" ] || continue; \
			echo "proto-breaking: reading the base's $$old as $$new (api/renamed.txt)"; \
			mkdir -p "$$(dirname "$$to")"; mv "$$from" "$$to"; \
			OLD="$$old" NEW="$$new" OLDPATH="$$(echo "$$old" | tr . /)" NEWPATH="$$(echo "$$new" | tr . /)" \
				perl -pi -e 's/\b\Q$$ENV{OLD}\E\b/$$ENV{NEW}/g; s{"\Q$$ENV{OLDPATH}\E/}{"$$ENV{NEWPATH}/}g' $$(find "$(PROTO_TMP)/base/api/proto" -name '*.proto'); \
		done; \
	fi; \
	if [ -f api/renamed-methods.txt ]; then \
		grep -v '^#' api/renamed-methods.txt | while read -r old new; do \
			[ -n "$$old" ] || continue; \
			OLD="$$old" NEW="$$new" perl -0777 -pi -e "$$PROTO_RENAME_METHODS_PL" \
				$$(find "$(PROTO_TMP)/base/api/proto" -name '*.proto'); \
		done; \
	fi; \
	if [ -f api/marked-reads.txt ]; then \
		grep -v '^#' api/marked-reads.txt | while read -r name; do \
			[ -n "$$name" ] || continue; \
			NAME="$$name" perl -0777 -pi -e "$$PROTO_MARK_READS_PL" \
				$$(find "$(PROTO_TMP)/base/api/proto" -name '*.proto'); \
		done; \
	fi; \
	status=0; $(BUF) breaking --against $(PROTO_TMP)/base || status=$$?; \
	rm -rf $(PROTO_TMP); \
	if [ $$status -ne 0 ]; then echo "proto-breaking: the contract breaks what $$mb published" >&2; exit $$status; fi; \
	echo "proto-breaking: no breaking change"

proto-check: $(BUF) $(PROTOC_GEN_GO) $(PROTOC_GEN_CONNECT_GO)
	@set -e; rm -rf $(PROTO_TMP); mkdir -p $(PROTO_TMP); \
	PATH="$(PROTO_PATH)" $(BUF) generate -o $(PROTO_TMP); \
	status=0; diff -r gen $(PROTO_TMP)/gen || status=$$?; \
	rm -rf $(PROTO_TMP); \
	if [ $$status -ne 0 ]; then \
		echo "proto-check: gen/ is not what the proto files generate; run make proto and commit the result" >&2; exit 1; \
	fi; \
	echo "proto-check: gen/ matches the proto files"

$(BUF):
	scripts/tools/install-buf.sh $(BUF_VERSION) $@

$(PROTOC_GEN_GO):
	GOBIN=$(@D) GOTOOLCHAIN=auto $(GO) install google.golang.org/protobuf/cmd/protoc-gen-go@$(PROTOC_GEN_GO_VERSION)

$(PROTOC_GEN_CONNECT_GO):
	GOBIN=$(@D) GOTOOLCHAIN=auto $(GO) install connectrpc.com/connect/v2/cmd/protoc-gen-connect-go@$(PROTOC_GEN_CONNECT_GO_VERSION)

# ---------------------------------------------------------------------------
# The command line (internal/cli): two checks by tools that are not nopacs.
#
#   make check-json        every command with --json against the in-process
#                          server, each output parsed by Python's json module
#                          (scripts/check/cli-json.py); needs python3, nothing else
#   make check-completion  the bash completion script the binary generates,
#                          parsed by bash -n
#
# Like check-seal they are steps of their own in CI, not part of make check.
# check-json always sets the variable that makes the Go test write the
# documents, and the script fails when one is missing, so the Go test being
# skipped cannot pass.
.PHONY: check-json check-completion

check-json:
	@command -v "$(PYTHON)" > /dev/null || { echo "check-json: no interpreter $(PYTHON)" >&2; exit 1; }
	@set -e; dir="$$(mktemp -d)"; \
	NOPACS_CHECK_JSON_DIR="$$dir" $(GO) test -count=1 -run '^TestWriteJSONOutputs$$' ./internal/cli; \
	status=0; $(PYTHON) scripts/check/cli-json.py "$$dir" || status=$$?; \
	rm -f "$$dir"/*.json; rmdir "$$dir"; exit $$status

check-completion:
	@command -v bash > /dev/null || { echo "check-completion: bash is not installed" >&2; exit 1; }
	@set -e; out="$$(mktemp)"; \
	$(GO) run ./cmd/nopacs completion bash > "$$out"; \
	status=0; \
	test -s "$$out" || { echo "check-completion: the script is empty" >&2; status=1; }; \
	[ $$status -ne 0 ] || grep -q '_nopacs' "$$out" || { echo "check-completion: the script does not define _nopacs" >&2; status=1; }; \
	[ $$status -ne 0 ] || bash -n "$$out" || status=$$?; \
	[ $$status -ne 0 ] || echo "check-completion: bash -n accepts the completion script ($$(wc -l < "$$out" | tr -d ' ') lines)"; \
	rm -f "$$out"; exit $$status

# ---------------------------------------------------------------------------
# The interactive program (internal/tui): an outside check by Python's pty
# module, which is not nopacs' code.
#
#   make check-tui   builds the binary and a test helper that serves the
#                    in-process fake server on a temporary socket, then runs
#                    the binary under a pseudo-terminal (scripts/check/tui.py):
#                    keys pressed, the screen read, quit, a stop signal, and
#                    the terminal checked to have been restored.
#
# Like check-json it is a step of its own in CI. The helper is built from
# internal/testkit/cmd/ptyserve into a temporary directory: it is test support, it is
# not part of "make build", and it is never in the binary. Linux and macOS only
# (Windows has no pty module).
.PHONY: check-tui

check-tui:
	@command -v "$(PYTHON)" > /dev/null || { echo "check-tui: no interpreter $(PYTHON)" >&2; exit 1; }
	@set -e; dir="$$(mktemp -d)"; \
	CGO_ENABLED=0 $(GO) build -o "$$dir/nopacs" ./cmd/nopacs; \
	CGO_ENABLED=0 $(GO) build -o "$$dir/ptyserve" ./internal/testkit/cmd/ptyserve; \
	status=0; $(PYTHON) scripts/check/tui.py --binary "$$dir/nopacs" --helper "$$dir/ptyserve" || status=$$?; \
	rm -f "$$dir/nopacs" "$$dir/ptyserve"; rmdir "$$dir"; exit $$status

# The interactive program under a pseudo-terminal against a real server:
# the scenarios read what the screen shows and check it with pydicom,
# dcmtk and the catalog's own file. The entry builds both binaries.
.PHONY: check-tui-real

# The documentation's screenshots of the interactive program: one SVG per scene in
# docs/images/screens, from a real server on synthetic data driven under a
# pseudo-terminal (scripts/tools/docs_screens.py). check-docs-screens writes
# nothing and fails, naming the scene and the words its screen lacks. Needs pydicom
# (the interpreter of check-tui-real) and dcmtk's storescu.
.PHONY: docs-screens check-docs-screens

docs-screens:
	@command -v "$(PYTHON)" > /dev/null || { echo "docs-screens: no interpreter $(PYTHON)" >&2; exit 1; }
	@CGO_ENABLED=0 $(PYTHON) scripts/tools/docs_screens.py --go "$(GO)" $(if $(DCMTK),--dcmtk "$(DCMTK)") $(if $(PYDICOM_CORPUS),--pydicom-corpus "$(PYDICOM_CORPUS)")

check-docs-screens:
	@command -v "$(PYTHON)" > /dev/null || { echo "check-docs-screens: no interpreter $(PYTHON)" >&2; exit 1; }
	@CGO_ENABLED=0 $(PYTHON) scripts/tools/docs_screens.py --check --go "$(GO)" $(if $(DCMTK),--dcmtk "$(DCMTK)") $(if $(PYDICOM_CORPUS),--pydicom-corpus "$(PYDICOM_CORPUS)")

# The pictures and the session transcript of the AI assistant features alone
# (masked keys beside plain ones, the audit of a masked key, nopacs mcp
# refusing a plain key, an assistant's session): fetches the public chest CT
# series they show, then fails when one differs from what the program does.
SHOWCASE_SCENES := masked-catalog,masked-study,masked-refused,masked-audit,mcp-plain-key,mcp-session
.PHONY: check-docs-showcase docs-showcase
# docs-showcase makes the AI assistant pictures again into SHOWCASE_OUT (the
# documentation's own folder unless set), as check-docs-showcase compares
# them.
SHOWCASE_OUT ?= docs/images/screens
docs-showcase:
	@command -v "$(PYTHON)" > /dev/null || { echo "docs-showcase: no interpreter $(PYTHON)" >&2; exit 1; }
	"$(PYTHON)" -I scripts/tools/fetch-corpus.py --kind chest-ct
	@CGO_ENABLED=0 $(PYTHON) scripts/tools/docs_screens.py --only $(SHOWCASE_SCENES) --out "$(SHOWCASE_OUT)" --go "$(GO)" $(if $(DCMTK),--dcmtk "$(DCMTK)") $(if $(PYDICOM_CORPUS),--pydicom-corpus "$(PYDICOM_CORPUS)")

check-docs-showcase:
	@command -v "$(PYTHON)" > /dev/null || { echo "check-docs-showcase: no interpreter $(PYTHON)" >&2; exit 1; }
	"$(PYTHON)" -I scripts/tools/fetch-corpus.py --kind chest-ct
	@CGO_ENABLED=0 $(PYTHON) scripts/tools/docs_screens.py --check --only $(SHOWCASE_SCENES) --go "$(GO)" $(if $(DCMTK),--dcmtk "$(DCMTK)") $(if $(PYDICOM_CORPUS),--pydicom-corpus "$(PYDICOM_CORPUS)")

check-tui-real:
	@command -v "$(PYTHON)" > /dev/null || { echo "check-tui-real: no interpreter $(PYTHON)" >&2; exit 1; }
	@CGO_ENABLED=0 $(PYTHON) scripts/check/tui-real.py --go "$(GO)" $(if $(DCMTK),--dcmtk "$(DCMTK)") $(if $(PYDICOM_CORPUS),--pydicom-corpus "$(PYDICOM_CORPUS)")

# ---------------------------------------------------------------------------
# Everything CI runs, on one machine: the Python tools, the services in
# docker, and make ci, which runs each job of .github/workflows/checks.yml in
# turn. The targets are listed at the top of this file.

# The Python environment of the outside checks: a virtual environment (the
# system's Python may refuse pip installs, PEP 668) with every package of the
# requirement files at its pinned version and hash, so a file on the package
# index that changed is refused. Wheels only, as CI installs them. Made once:
# the stamp is named for the list of files and is older than none of them, so
# changing a file or the list makes it again. PYTHON3 is the interpreter that
# makes it.
PYTHON3             ?= python3
PYTHON_ENV          ?= $(BIN)/python
PYTHON_REQUIREMENTS ?= scripts/requirements/check-seal.txt scripts/requirements/check-server.txt scripts/requirements/proto.txt scripts/requirements/prove-reception.txt
PYTHON_ENV_PYTHON   := $(abspath $(PYTHON_ENV))/bin/python
PYTHON_STAMP        := $(PYTHON_ENV)/.installed-$(shell printf '%s' '$(PYTHON_REQUIREMENTS)' | cksum | cut -d ' ' -f 1)

.PHONY: tools-python
tools-python: $(PYTHON_STAMP)

$(PYTHON_STAMP): $(PYTHON_REQUIREMENTS)
	@test -n "$(PYTHON_ENV)" || { echo "tools-python: PYTHON_ENV is empty" >&2; exit 2; }
	@command -v "$(PYTHON3)" > /dev/null || { echo "tools-python: no interpreter $(PYTHON3); PYTHON3=... names one" >&2; exit 2; }
	rm -rf "$(PYTHON_ENV)"
	"$(PYTHON3)" -m venv "$(PYTHON_ENV)"
	"$(PYTHON_ENV)/bin/pip" install --quiet --disable-pip-version-check --require-hashes --only-binary=:all: $(addprefix -r ,$(PYTHON_REQUIREMENTS))
	@"$(PYTHON_ENV)/bin/python" --version
	@touch "$@"

# grpcurl from its release, checked against scripts/tools/grpcurl.sha256, for the
# outside checks of the server when GRPCURL is not given. Keep in step with
# the version checks.yml installs.
GRPCURL_VERSION := v1.9.4
GRPCURL_TOOL    := $(TOOLS)/grpcurl-$(GRPCURL_VERSION)/grpcurl

$(GRPCURL_TOOL):
	bash scripts/tools/install-grpcurl.sh $(GRPCURL_VERSION) $@

# What the outside checks run with: what was given on the command line or in
# the environment, or else the pinned tools above, which are then installed
# first.
CHECK_PYTHON  = $(if $(filter file,$(origin PYTHON)),$(PYTHON_ENV_PYTHON),$(PYTHON))
CHECK_GRPCURL = $(if $(filter file,$(origin GRPCURL)),$(GRPCURL_TOOL),$(GRPCURL))
CHECK_TOOLS   = $(if $(filter file,$(origin PYTHON)),$(PYTHON_STAMP)) $(if $(filter file,$(origin GRPCURL)),$(GRPCURL_TOOL))

# Whatever docker the environment gives: the docker command on PATH (DOCKER
# names another) with its own DOCKER_HOST or context. Nothing here assumes
# where its socket is. A target that needs it checks that it answers first.
DOCKER ?= docker

# TEST_RUN names this run's containers: empty by default, so a run finds the
# containers an earlier one left. Two runs on one machine at once (make ci
# in two checkouts, say) each give their own, with ports of their own, since
# each run removes its containers when it ends:
#
#   make ci TEST_RUN=-b PG_PORT=55433 S3_SILO_PORT=59010 S3_RUSTFS_PORT=59011
TEST_RUN ?=
docker-answers = $(DOCKER) info > /dev/null 2>&1 || { echo "$@: docker does not answer: start it, or point DOCKER_HOST or the docker context at it" >&2; exit 2; }

# A throwaway Postgres, as CI's Postgres jobs have: the server's own image,
# on a port of its own on loopback so it never meets a Postgres the machine
# already runs. Its password is a fixed throwaway, as in CI: the container
# holds nothing and listens on 127.0.0.1 only.
PG_VERSION   ?= 18
PG_PORT      ?= 55432
PG_CONTAINER ?= nopacs-test-postgres$(TEST_RUN)
PG_PASSWORD  := throwaway-password
PG_URL        = postgres://postgres:$(PG_PASSWORD)@127.0.0.1:$(PG_PORT)/nopacs_test?sslmode=disable
# The same database as psql and pg_dump inside the container see it, where
# the server's port is the container's own.
PG_INNER_URL  = postgres://postgres:$(PG_PASSWORD)@127.0.0.1:5432/nopacs_test?sslmode=disable
pg-running    = [ -n "$$($(DOCKER) ps -q --filter 'name=^/$(PG_CONTAINER)$$' 2> /dev/null)" ]

.PHONY: pg-up pg-down test-postgres test-postgres-packages outside-postgres

# Ready means answering on TCP: during its first start the image runs a
# server on its Unix socket only, then restarts it, so pg_isready on the
# socket would answer too early.
pg-up:
	@$(docker-answers)
	@if $(pg-running); then \
		echo "pg-up: $(PG_CONTAINER) is already running"; \
	else \
		$(DOCKER) rm -f $(PG_CONTAINER) > /dev/null 2>&1 || true; \
		echo "pg-up: starting postgres:$(PG_VERSION) as $(PG_CONTAINER) on 127.0.0.1:$(PG_PORT)"; \
		$(DOCKER) run -d --name $(PG_CONTAINER) -p 127.0.0.1:$(PG_PORT):5432 \
			-e POSTGRES_PASSWORD=$(PG_PASSWORD) -e POSTGRES_DB=nopacs_test \
			postgres:$(PG_VERSION) > /dev/null; \
	fi
	@i=0; until $(DOCKER) exec $(PG_CONTAINER) pg_isready -q -h 127.0.0.1 -U postgres -d nopacs_test; do \
		i=$$((i + 1)); \
		if [ $$i -ge 60 ]; then $(DOCKER) logs $(PG_CONTAINER) 2>&1 | tail -20; echo "pg-up: Postgres did not answer within 60 s" >&2; exit 1; fi; \
		sleep 1; \
	done
	@echo "NOPACS_TEST_POSTGRES='$(PG_URL)'"

pg-down:
	@$(docker-answers)
	@$(DOCKER) rm -f $(PG_CONTAINER) > /dev/null 2>&1 || true
	@echo "pg-down: $(PG_CONTAINER) removed"

# The database drivers' tests and the contract suites against a real
# Postgres, as CI's Postgres job runs them: NOPACS_TEST_POSTGRES when it is
# set (CI's service container), or else the container of pg-up.
# NOPACS_REQUIRE_POSTGRES turns a missing database into a failure, so the
# Postgres tests cannot pass by skipping.
# The database drivers but SQLite's, which needs no Postgres and runs
# with the race tests of the whole tree: under the race detector it alone
# took past the default ten minutes of one go test.
test-postgres:
	@set -e; url="$${NOPACS_TEST_POSTGRES:-}"; \
	if [ -z "$$url" ]; then \
		$(docker-answers); \
		$(pg-running) || { echo "test-postgres: no Postgres: run make pg-up, or set NOPACS_TEST_POSTGRES" >&2; exit 2; }; \
		url='$(PG_URL)'; \
	fi; \
	pkgs="$$($(GO) list ./internal/driver/... | grep -v '/driver/sqlite$$')"; \
	echo "NOPACS_REQUIRE_POSTGRES=1 $(GO) test -race -count=1 -timeout 30m -v" $$pkgs; \
	NOPACS_TEST_POSTGRES="$$url" NOPACS_REQUIRE_POSTGRES=1 $(GO) test -race -count=1 -timeout 30m -v $$pkgs; \
	echo "the reception end to end on Postgres: the pipeline, and serve with a study from storescu"; \
	NOPACS_TEST_POSTGRES="$$url" NOPACS_REQUIRE_POSTGRES=1 NOPACS_REQUIRE_DCMTK=1 NOPACS_DCMTK="$(DCMTK)" \
		$(GO) test -race -count=1 -v -run '^(TestStudyIsArchivedOnPostgres|TestAStudyIsArchivedThroughServe)$$' ./internal/receive ./internal/servecmd

# The tests outside the drivers that run on Postgres too when
# NOPACS_TEST_POSTGRES is set: whole packages whose suites run once per
# database (backups, rebuilds, corrections, key rotation, imports, search,
# the audit seal, the leak tests), and the named Postgres tests of the
# reception, of serve and of the API, whose packages are too long to run
# whole twice; the CostsTheSame ones and the transfers' hold what an
# operation costs as the rows grow.
# Without this target they ran nowhere: every other job leaves the address
# unset, so they skipped. No race detector: their SQLite runs are raced in
# the race job, and this run proves the second database, not the scheduling.
POSTGRES_PACKAGES = ./internal/auditseal ./internal/backup ./internal/correct \
	./internal/dirimport ./internal/keyrotate ./internal/leaktest \
	./internal/query ./internal/rebuild ./internal/search
POSTGRES_NAMED = TestALookCostsTheSameHoweverManyRows|TestALookPassesOverTransfersEnded|TestACommitCostsTheSameHoweverManyRows|TestAReceptionCostsTheSameHoweverManyRows|TestARequestCostsTheSameHoweverManyRows|TestGenerateTenant|TestDefaceRuleModeWinsOverTheTenantsAndTheEventCountsIt|TestRestartLeavesALiveSendUnitOnPostgres|TestServeRefusesAnEarlierBuildMaster|$(shell sed -n 's/^func \(Test[A-Za-z0-9_]*\)(t \*testing\.T).*/\1/p' internal/receive/recover_*_test.go | paste -sd'|' -)
test-postgres-packages:
	@set -e; url="$${NOPACS_TEST_POSTGRES:-}"; \
	if [ -z "$$url" ]; then \
		$(docker-answers); \
		$(pg-running) || { echo "test-postgres-packages: no Postgres: run make pg-up, or set NOPACS_TEST_POSTGRES" >&2; exit 2; }; \
		url='$(PG_URL)'; \
	fi; \
	echo "NOPACS_REQUIRE_POSTGRES=1 $(GO) test -count=1 -timeout 45m $(POSTGRES_PACKAGES)"; \
	NOPACS_TEST_POSTGRES="$$url" NOPACS_REQUIRE_POSTGRES=1 NOPACS_REQUIRE_DCMTK=1 NOPACS_DCMTK="$(DCMTK)" \
		$(GO) test -count=1 -timeout 45m -v $(POSTGRES_PACKAGES); \
	echo "the named Postgres tests of the reception, of serve and of the API"; \
	NOPACS_TEST_POSTGRES="$$url" NOPACS_REQUIRE_POSTGRES=1 NOPACS_REQUIRE_DCMTK=1 NOPACS_DCMTK="$(DCMTK)" \
		$(GO) test -count=1 -timeout 30m -v -run '^($(POSTGRES_NAMED))$$' ./internal/api ./internal/receive ./internal/servecmd ./internal/testkit

# The two outside checks of Postgres against the same database. With pg-up's
# container, psql and pg_dump are the ones inside it, so their version is the
# server's (pg_dump refuses a newer server); with NOPACS_TEST_POSTGRES, the
# PSQL and PG_DUMP given.
outside-postgres:
	@set -e; \
	if [ -n "$${NOPACS_TEST_POSTGRES:-}" ]; then \
		$(MAKE) --no-print-directory check-master-postgres; \
		$(MAKE) --no-print-directory check-tenant-postgres; \
	else \
		$(docker-answers); \
		$(pg-running) || { echo "outside-postgres: no Postgres: run make pg-up, or set NOPACS_TEST_POSTGRES" >&2; exit 2; }; \
		export NOPACS_TEST_POSTGRES='$(PG_URL)' PSQL_URL='$(PG_INNER_URL)'; \
		$(MAKE) --no-print-directory check-master-postgres PSQL="$(DOCKER) exec -i $(PG_CONTAINER) psql" PG_DUMP="$(DOCKER) exec -i $(PG_CONTAINER) pg_dump"; \
		$(MAKE) --no-print-directory check-tenant-postgres PSQL="$(DOCKER) exec -i $(PG_CONTAINER) psql" PG_DUMP="$(DOCKER) exec -i $(PG_CONTAINER) pg_dump"; \
	fi

# The two S3 servers of CI's S3 job, at the images it pins by digest: Silo,
# the maintained fork of MinIO, and RustFS, a separate implementation, since
# one server's behavior is not the protocol's. S3_SERVERS picks some; each
# has a port of its own on loopback. Keep the digests in step with
# checks.yml's (it starts the servers with these targets).
S3_SERVERS     ?= silo rustfs
S3_SILO_PORT   ?= 59000
S3_RUSTFS_PORT ?= 59001
S3_KEY         := throwaway-key
S3_SECRET      := throwaway-secret
S3_SILO_IMAGE   := pgsty/silo@sha256:c20d112390b9a9ce8c11b8af95ad35bcaa62f4759663c09c936cd8d2b511f329
# rustfs (1.0.6) gives its worker threads 2 MiB of stack, and one of them
# once overflowed it under the suite's concurrent puts and reads, aborting
# the server mid-run; its own debug builds take 8 MiB, which it is given.
S3_RUSTFS_IMAGE := rustfs/rustfs@sha256:ee717072290bec9b11abfc0365f8310b00df1cd9b3639943edae47bdef05044a

# A shell function for the recipes below: the port of the server named by
# its argument, or a refusal of a name that is not one of the two.
s3-port = s3port() { case "$$1" in silo) echo $(S3_SILO_PORT) ;; rustfs) echo $(S3_RUSTFS_PORT) ;; *) echo "$@: no S3 server named $$1 (silo or rustfs)" >&2; return 2 ;; esac; }

.PHONY: s3-up s3-wait s3-down test-s3

s3-up:
	@$(docker-answers)
	@set -e; $(s3-port); for s in $(S3_SERVERS); do \
		port=$$(s3port $$s); name=nopacs-test-$$s$(TEST_RUN); \
		if [ -n "$$($(DOCKER) ps -q --filter "name=^/$$name\$$")" ]; then echo "s3-up: $$name is already running"; continue; fi; \
		$(DOCKER) rm -f $$name > /dev/null 2>&1 || true; \
		echo "s3-up: starting $$s as $$name on 127.0.0.1:$$port"; \
		case $$s in \
		silo) $(DOCKER) run -d --name $$name -p 127.0.0.1:$$port:9000 \
			-e MINIO_ROOT_USER=$(S3_KEY) -e MINIO_ROOT_PASSWORD=$(S3_SECRET) \
			$(S3_SILO_IMAGE) server /data > /dev/null ;; \
		rustfs) $(DOCKER) run -d --name $$name -p 127.0.0.1:$$port:9000 \
			-e RUSTFS_ACCESS_KEY=$(S3_KEY) -e RUSTFS_SECRET_KEY=$(S3_SECRET) \
			-e RUSTFS_ADDRESS=0.0.0.0:9000 -e RUSTFS_RUNTIME_THREAD_STACK_SIZE=8388608 \
			$(S3_RUSTFS_IMAGE) /data > /dev/null ;; \
		esac; \
	done
	@$(MAKE) --no-print-directory s3-wait

# Either server answers its port before it can serve; the tests create their
# bucket, so a listing that is answered at all is enough.
s3-wait:
	@set -e; $(s3-port); for s in $(S3_SERVERS); do \
		port=$$(s3port $$s); i=0; \
		until curl -sS -o /dev/null http://127.0.0.1:$$port/ 2> /dev/null; do \
			i=$$((i + 1)); \
			if [ $$i -ge 60 ]; then $(DOCKER) logs nopacs-test-$$s$(TEST_RUN) 2>&1 | tail -20; echo "s3-wait: $$s did not answer within 60 s" >&2; exit 1; fi; \
			sleep 1; \
		done; \
		echo "NOPACS_TEST_S3='http://$(S3_KEY):$(S3_SECRET)@127.0.0.1:'$$port'/nopacs-test'   # $$s"; \
	done

s3-down:
	@$(docker-answers)
	@for s in $(S3_SERVERS); do $(DOCKER) rm -f nopacs-test-$$s$(TEST_RUN) > /dev/null 2>&1 || true; echo "s3-down: nopacs-test-$$s$(TEST_RUN) removed"; done

# The S3 driver's tests against each server s3-up started.
# NOPACS_REQUIRE_S3 turns a server that is not there into a failure, so a
# pass means the suite ran.
test-s3:
	@$(docker-answers)
	@set -e; $(s3-port); for s in $(S3_SERVERS); do \
		port=$$(s3port $$s); \
		[ -n "$$($(DOCKER) ps -q --filter "name=^/nopacs-test-$$s$(TEST_RUN)\$$")" ] || { echo "test-s3: $$s is not running; run make s3-up" >&2; exit 2; }; \
		echo "test-s3: $$s on 127.0.0.1:$$port: $(GO) test -race -count=1 -v ./internal/blob/s3/..."; \
		NOPACS_TEST_S3="http://$(S3_KEY):$(S3_SECRET)@127.0.0.1:$$port/nopacs-test" NOPACS_REQUIRE_S3=1 \
			$(GO) test -race -count=1 -v ./internal/blob/s3/...; \
		echo "test-s3: the reception end to end on $$s: the pipeline, and serve with a study from storescu"; \
		NOPACS_TEST_S3="http://$(S3_KEY):$(S3_SECRET)@127.0.0.1:$$port/nopacs-test" NOPACS_REQUIRE_S3=1 \
			NOPACS_REQUIRE_DCMTK=1 NOPACS_DCMTK="$(DCMTK)" \
			$(GO) test -race -count=1 -v -run '^(TestStudyIsArchivedOnS3|TestAStudyIsArchivedThroughServe|TestDownloadLinksThroughServe|TestAnS3PlaceIsReadBeforeItIsSaved|TestBackupIntoABucket|TestALiveServerOnS3IsSeenByARestore)$$' ./internal/receive ./internal/servecmd ./internal/api ./internal/backup; \
	done

# Each binary was built with CGO_ENABLED=0; this shows the Linux one is in
# fact static, so a change that brings in C cannot pass unseen. grep without
# -q: it reads all its input, so the command before it is never cut off by a
# closed pipe. The binary is run only where it can be.
.PHONY: check-static
check-static:
	@set -e; for prog in nopacs nopacs-server; do \
		test -f $(BIN)/$$prog-linux-amd64 || { echo "check-static: no $(BIN)/$$prog-linux-amd64; run make build first" >&2; exit 1; }; \
		echo "file $(BIN)/$$prog-linux-amd64"; file $(BIN)/$$prog-linux-amd64 | grep 'statically linked'; \
		$(GO) version -m $(BIN)/$$prog-linux-amd64 | grep -x "$$(printf '\tbuild\tCGO_ENABLED=0')"; \
		if [ "$$(uname -s)/$$(uname -m)" = Linux/x86_64 ]; then \
			echo "./$(BIN)/$$prog-linux-amd64 version"; ./$(BIN)/$$prog-linux-amd64 version; \
		else \
			echo "check-static: $(BIN)/$$prog-linux-amd64 is not run on $$(uname -s)/$$(uname -m)"; \
		fi; \
	done

# Every outside check that needs a tool that is not Go: Python, sqlite3,
# bash, grpcurl, curl, a pseudo-terminal, and psql and pg_dump when a Postgres
# is up (NOPACS_TEST_POSTGRES, or pg-up's container). OUTSIDE_POSTGRES=no
# leaves the two Postgres checks out, for a caller that runs them itself.
OUTSIDE_POSTGRES ?= auto

.PHONY: outside
outside: $(CHECK_TOOLS)
	@set -e; m() { echo; echo "==> make $$*"; $(MAKE) --no-print-directory "$$@"; }; \
	m check-seal PYTHON="$(CHECK_PYTHON)"; \
	m check-master-sqlite; \
	m check-tenant-sqlite; \
	m check-json PYTHON="$(CHECK_PYTHON)"; \
	m check-completion; \
	m check-tui PYTHON="$(CHECK_PYTHON)"; \
	m check-server PYTHON="$(CHECK_PYTHON)" GRPCURL="$(CHECK_GRPCURL)"; \
	if [ "$(OUTSIDE_POSTGRES)" = no ]; then \
		echo "outside: check-master-postgres and check-tenant-postgres left out (OUTSIDE_POSTGRES=no)"; \
	elif [ -n "$${NOPACS_TEST_POSTGRES:-}" ] || { $(DOCKER) info > /dev/null 2>&1 && $(pg-running); }; then \
		m outside-postgres; \
	else \
		echo "outside: skipped check-master-postgres and check-tenant-postgres: no Postgres (make pg-up, or set NOPACS_TEST_POSTGRES)"; \
	fi

# The outside checks of one service each, one after another, with one
# interpreter (scripts/requirements/prove-kinds.txt, prove-downloads.txt and
# check-webhook.txt): those "outside" leaves out because each needs dcmtk or
# DICOM packages. check-audit-dicom is not among them: it needs Java, and is a proof of its own in release-proof.yml. All
# run, though one fails; the names that failed end it.
SERVICE_CHECKS := check-backup-cipher check-record-mac check-webhook-signature check-edit check-auditchain \
	check-metadata check-catalog check-frames check-dicomweb check-stow check-prepared check-search \
	check-search-dicomweb check-transcode check-media check-qr check-mcp check-fhir check-worklist check-links \
	check-download-package check-study-link check-disc-upload check-commitment check-rejections check-deid \
	check-j2k check-send check-key-request
.PHONY: outside-services
outside-services:
	@failed=""; for check in $(SERVICE_CHECKS); do \
		echo; echo "==> make $$check"; \
		$(MAKE) --no-print-directory $$check PYTHON="$(PYTHON)" DCMTK="$(DCMTK)" OPENJPEG="$(OPENJPEG)" PYDICOM_CORPUS="$(PYDICOM_CORPUS)" || failed="$$failed $$check"; \
	done; \
	[ -z "$$failed" ] || { echo "outside-services: failed:$$failed" >&2; exit 1; }; \
	echo "outside-services: $(words $(SERVICE_CHECKS)) checks passed"

# make ci: every job of checks.yml, one after another, cheapest first so a
# mistake fails in seconds, not after the tests: the comments, formatting,
# vet, lint and the contract; then the tests, the builds, the outside checks,
# the server's checks, reception's speed against origin/develop, Postgres at each version CI tests, both S3 servers,
# the proof as CI's proof job runs it (strict on Linux, where every check can
# run), and the proof of reception last when dcmtk is found. Docker is checked first, since half of it needs docker.
#
# What CI runs that cannot run here is said, and listed again at the end:
# the 32-bit tests need a Linux x86-64 machine (elsewhere their binaries are
# built and vetted, not run); the local socket refused to a second user needs
# that user (NOPACS_TEST_OTHER_USER names one, as CI makes one with sudo);
# the Windows and macOS jobs need those systems (lint and vet run for
# Windows here, and the tests run on whichever system this is); and the
# Linux job's second Go release is CI's alone.
#
# It tests the containers it starts, not a database or server the
# environment names. Every container is removed when the run ends, by
# success, failure or an interrupt (the trap), including the Postgres the
# proof stops and starts; a pg-up container of the same name is replaced.
CI_PG_VERSIONS ?= 16 18

.PHONY: ci
ci:
	@set -e; \
	start=$$(date +%s); os=$$(uname -s); arch=$$(uname -m); skipped=""; \
	skip() { skipped="$$skipped|$$*"; echo "ci: not run here: $$*"; }; \
	step() { echo; echo "==> make $$*"; $(MAKE) --no-print-directory "$$@"; }; \
	$(DOCKER) info > /dev/null 2>&1 || { echo "ci: docker does not answer: Postgres, S3 and the proof need it; start it, or point DOCKER_HOST or the docker context at it" >&2; exit 2; }; \
	trap '$(MAKE) --no-print-directory pg-down s3-down > /dev/null 2>&1 || true' EXIT; \
	trap 'exit 130' INT TERM; \
	unset NOPACS_TEST_POSTGRES PSQL_URL NOPACS_TEST_S3; \
	echo "ci: $$($(GO) version) on $$os/$$arch"; \
	step check-comments; \
	step fmt; \
	step vet; \
	step lint; \
	echo; echo "==> GOOS=windows $(GO) vet ./..."; \
	GOOS=windows $(GO) vet ./...; \
	step proto-lint; \
	step proto-breaking; \
	step proto-check; \
	step tools-python; \
	py="$(CHECK_PYTHON)"; \
	step proto-python PYTHON="$$py"; \
	step vuln; \
	step test; \
	step test-scale; \
	skip "make test-left-out: needs dcmtk, djxl, ffmpeg, a Python with DICOM packages and a small volume"; \
	if [ "$$os/$$arch" = Linux/x86_64 ]; then \
		step test-386; \
	else \
		echo; echo "==> the linux/386 test binaries, built and not run"; \
		GOOS=linux GOARCH=386 CGO_ENABLED=0 $(GO) test -count=1 -exec true ./... > /dev/null; \
		skip "make test-386: 32-bit Linux binaries do not run on $$os/$$arch (built and vetted instead)"; \
	fi; \
	step fuzz FUZZTIME=10s; \
	step build; \
	step size; \
	step check-static; \
	step outside PYTHON="$$py" OUTSIDE_POSTGRES=no; \
	if [ -n "$${NOPACS_TEST_OTHER_USER:-}" ]; then \
		echo; echo "==> the local socket refused to $$NOPACS_TEST_OTHER_USER"; \
		$(GO) test -count=1 -v -run '^TestSocketRefusesOtherUser$$' ./internal/server; \
	else \
		skip "TestSocketRefusesOtherUser: needs a second operating system user, named by NOPACS_TEST_OTHER_USER (CI makes one with sudo)"; \
	fi; \
	step check-e2e; \
	step bench-gate; \
	for v in $(CI_PG_VERSIONS); do \
		step pg-down; \
		step pg-up PG_VERSION=$$v; \
		step test-postgres; \
		if [ "$$os/$$arch" = Linux/x86_64 ] && [ "$$v" = 18 ]; then \
			echo; echo "==> the Postgres driver as linux/386"; \
			NOPACS_TEST_POSTGRES='$(PG_URL)' NOPACS_REQUIRE_POSTGRES=1 GOOS=linux GOARCH=386 CGO_ENABLED=0 $(GO) test -count=1 ./internal/driver/postgres; \
		elif [ "$$v" = 18 ]; then \
			skip "the Postgres driver as linux/386: 32-bit Linux binaries do not run on $$os/$$arch"; \
		fi; \
		echo; echo "==> query plans at millions of rows, Postgres $$v"; \
		NOPACS_TEST_SCALE=1 NOPACS_TEST_POSTGRES='$(PG_URL)' NOPACS_REQUIRE_POSTGRES=1 $(GO) test -count=1 -v -run '^TestScalePipelinePlans$$' ./internal/driver/postgres; \
		step outside-postgres; \
	done; \
	step pg-down; \
	step s3-up; \
	step test-s3; \
	step s3-down; \
	step pg-up PG_VERSION=18; \
	strict=0; [ "$$os" = Linux ] && strict=1; \
	[ "$$strict" = 1 ] || skip "NOPACS_PROVE_STRICT=1: on $$os a check of the proof may be skipped (the second user needs sudo on Linux); the proof says which"; \
	echo; echo "==> make prove (NOPACS_PROVE_STRICT=$$strict)"; \
	NOPACS_PROVE_PG_CONTAINER=$(PG_CONTAINER) NOPACS_PROVE_PG_PORT=$(PG_PORT) NOPACS_PROVE_STRICT=$$strict \
		$(MAKE) --no-print-directory prove PYTHON="$$py" GRPCURL="$(CHECK_GRPCURL)" DCMTK="$(DCMTK)"; \
	dcmtk="$(DCMTK)"; storescu="$${dcmtk:+$$dcmtk/}storescu"; \
	if command -v "$$storescu" > /dev/null && "$$storescu" --version 2> /dev/null | grep -q "^\$$dcmtk:"; then \
		step s3-up S3_SERVERS=silo; \
		step prove-reception PYTHON="$$py" DCMTK="$$dcmtk" PROVE_S3="http://$(S3_KEY):$(S3_SECRET)@127.0.0.1:$(S3_SILO_PORT)/prove-reception" \
			PROVE_POSTGRES="postgres://postgres:$(PG_PASSWORD)@127.0.0.1:$(PG_PORT)/postgres?sslmode=disable" \
			PROVE_PSQL="$(DOCKER) exec -i $(PG_CONTAINER) psql -U postgres"; \
		step s3-down S3_SERVERS=silo; \
	else \
		skip "make prove-reception: no dcmtk storescu (DCMTK=dir names its directory; pynetdicom installs a program of the same name)"; \
	fi; \
	skip "the Windows and macOS jobs and Go releases other than this one run in CI only (lint and vet for Windows ran here)"; \
	echo; echo "ci: passed in $$(( $$(date +%s) - start )) s on $$os/$$arch. Not run here:"; \
	printf '%s\n' "$$skipped" | tr '|' '\n' | sed -n 's/^./  - &/p'
