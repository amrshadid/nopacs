#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# The proof of the restore rehearsal in docs/operate/backup.md ("Rehearse a
# restore on an isolated network"): a live site in containers (PostgreSQL,
# an S3 server over TLS with a bucket-scoped identity, NoPACs) imports a few
# dozen synthetic instances and is backed up; the backup is restored on an
# internal network into fresh PostgreSQL and S3 services under the saved
# names, served, and held to what was kept from the live site. The steps
# are in scripts/lib/sh/rehearsal.sh; this file runs them in order and
# exits 1 when a check failed.
#
#   IMAGE=nopacs:dev PYTHON=python3 CORPUS=.../pydicom/data/test_files \
#     scripts/prove/restore-rehearsal.sh
#
# Needs docker, openssl, jq, and a PYTHON with pydicom. IMAGE is the NoPACs
# image to rehearse with (make image); PG_IMAGE, S3_IMAGE and TOOL_IMAGE
# name the others. Every container, volume and network it makes is named
# nopacs-rehearsal-RUN-... and removed at the end, also on failure, unless
# REHEARSAL_KEEP=1.
set -uo pipefail

ROOT=$(cd "$(dirname "$0")/../.." && pwd)
DOCKER=${DOCKER:-docker}
IMAGE=${IMAGE:-nopacs:dev}
PG_IMAGE=${PG_IMAGE:-postgres:17}
S3_IMAGE=${S3_IMAGE:?S3_IMAGE: name the S3 server image (make s3-up uses S3_SILO_IMAGE)}
TOOL_IMAGE=${TOOL_IMAGE:-alpine:3.20}
PYTHON=${PYTHON:-python3}
CORPUS=${CORPUS:?CORPUS: name pydicom test_files, which holds CT_small.dcm and MR_small.dcm}
RUN=${RUN:-$$}
WORK=$(mktemp -d "${TMPDIR:-/tmp}/nopacs-rehearsal.XXXXXX")
chmod 700 "$WORK"

# shellcheck source=scripts/lib/sh/rehearsal.sh
. "$ROOT/scripts/lib/sh/rehearsal.sh"
names
if [ "${REHEARSAL_KEEP:-}" != 1 ]; then
	trap cleanup EXIT
fi
set -e

step "images"
for i in "$IMAGE" "$PG_IMAGE" "$S3_IMAGE" "$TOOL_IMAGE"; do
	$DOCKER image inspect "$i" > /dev/null 2>&1 || $DOCKER pull -q "$i" > /dev/null
	$DOCKER image inspect -f "{{.Id}} {{.Os}}/{{.Architecture}} $i" "$i"
done

step "the live site: PostgreSQL, S3 over TLS, NoPACs, lab1 and its studies"
certificates
live_site
live_tenant
step "kept outside the installation before the backup"
live_keep
step "the backup, the key file, the bucket and the S3 identities, copied out"
live_backup

step "the isolated network"
isolated_site
isolated_files
set +e
check "the network is internal, holds only the rehearsal and publishes no port" network_closed
check "the name s3 inside the network answers with the copy's marker" marker_read
check "lab1's S3 identity, imported, may use its bucket and no other" identity_scoped

step "verify, as the image's user, with the key file kept apart"
rehearse backup verify /backup/nopacs.backup --key-file /keys/nopacs.key > "$WORK/verify.out" 2>&1
check "backup verify: the file is whole" grep -q 'is whole' "$WORK/verify.out"
cat "$WORK/verify.out"

step "dry run with the CA unreadable by the image's user"
on_volume "$P-ca" 'chmod 0400 /v/ca.crt'
rehearse "${restore_args[@]}" --dry-run > "$WORK/dry-unreadable.out" 2>&1
grep -E 'answers|SSL_CERT_FILE|REFUSE' "$WORK/dry-unreadable.out"
check "the dry run names the CA file and the user that cannot read it" \
	grep -q 'SSL_CERT_FILE /ca/ca.crt cannot be read by user 65532: permission denied' "$WORK/dry-unreadable.out"
on_volume "$P-ca" 'chmod 0444 /v/ca.crt'

step "dry run"
rehearse "${restore_args[@]}" --dry-run > "$WORK/dry.out" 2>&1
check "the dry run would proceed" grep -q 'The restore would proceed' "$WORK/dry.out"
cat "$WORK/dry.out"

step "restore"
rehearse "${restore_args[@]}" > "$WORK/restore.out" 2>&1
restore_status=$?
cat "$WORK/restore.out"
check "the restore exits 0" test "$restore_status" = 0

step "serve, and the checks"
isolated_serve
check "the restored and the live server are the same version" test "$(copy version | head -1)" = "$LIVE_VERSION"
check "lab1 is ready on PostgreSQL" tenant_ready
copy catalog series lab1 --all --json > "$WORK/after-series.json"
check "every series equal by labels, UID, instances, bytes and manifest SHA-256" \
	"$PYTHON" -I "$ROOT/scripts/prove/rehearsal.py" series "$WORK/keep/series.json" "$WORK/after-series.json"
check "the scrub the restore queued has run" wait_for "the restore's scrub done" 60 scrub_done
jq -r '.jobs[] | select(.id | startswith("restore-scrub-")) | "  \(.id): \(.state), \(.counts.instances) instances read, \(.counts.instancesWarned) warned, \(.counts.instancesRefused) refused"' "$WORK/jobs.json"
check "the scrub read every instance with no warning" scrub_whole
check "the scrub found nothing" no_findings
copy dataset download lab1 --receiver tree --layout bagit --out /tmp/after-bag --quiet
$DOCKER cp "$P-nopacs:/tmp/after-bag" "$WORK/after-bag" > /dev/null
check "every instance equal by SHA-256 to the live site's" \
	"$PYTHON" -I "$ROOT/scripts/prove/rehearsal.py" manifests "$WORK/keep/before-bag/manifest-sha256.txt" "$WORK/after-bag/manifest-sha256.txt"
for p in $(jq -r '[.series[].patientLabel] | unique | .[]' "$WORK/keep/series.json"); do
	f=$(cd "$WORK/keep/before-bag" && find "data/$p" -name '*.dcm' | LC_ALL=C sort | head -1)
	check "one object of $p byte for byte" cmp "$WORK/keep/before-bag/$f" "$WORK/after-bag/$f"
done
copy audit verify --tenant lab1 --expect-seq "$LAB_SEQ" --expect-digest "$LAB_DIGEST" > "$WORK/audit-lab1.out" 2>&1
check "lab1's audit log verified to the checkpoint kept before the backup" verified "$WORK/audit-lab1.out"
cat "$WORK/audit-lab1.out"
copy audit verify --expect-seq "$INST_SEQ" --expect-digest "$INST_DIGEST" > "$WORK/audit-installation.out" 2>&1
check "the installation's audit log verified to its checkpoint kept before the backup" verified "$WORK/audit-installation.out"
cat "$WORK/audit-installation.out"
check "the restore took over the copy's owner record" copy_taken
check "the live bucket was not written by the restore" live_untouched

step "result"
if [ "$FAILS" -gt 0 ]; then
	echo "restore-rehearsal: $FAILS checks FAILED"
	exit 1
fi
echo "restore-rehearsal: every check passed"
