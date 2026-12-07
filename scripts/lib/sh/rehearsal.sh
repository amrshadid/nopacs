# SPDX-License-Identifier: Apache-2.0
# The steps of a restore rehearsal on an isolated network, in containers:
# docs/operate/backup.md, "Rehearse a restore on an isolated network", runs
# the same commands. scripts/prove/restore-rehearsal.sh sources this file and
# calls the steps in order.
#
# Two sites stand on one Docker host. The live one has a network of its own
# with PostgreSQL (alias postgres), an S3 server over TLS (alias s3) and a
# NoPACs server; it imports synthetic studies, seals its audit log and is
# backed up. The rehearsal has an internal network (no route out, no
# published port) with fresh PostgreSQL and S3 services under the same
# aliases, the bucket copied into its S3 server and the S3 identities
# imported from an export of the live server's; the backup is verified,
# dry-run, restored and served there, and checked against what was kept
# from the live site. The sites share nothing: what the rehearsal needs (the
# backup, the key file, the CA's public certificate, the bucket's objects
# and the identity export) passes through a directory on the host, as it
# would through a copy between two machines.
#
# The caller sets: DOCKER (the docker command), IMAGE (the NoPACs image),
# PG_IMAGE, S3_IMAGE, TOOL_IMAGE (any image with a POSIX shell, for chown and
# chmod on volumes), RUN (a suffix that makes every name this run's own),
# WORK (a private directory on the host), ROOT (the repository), PYTHON
# (with pydicom) and CORPUS (pydicom's test files).
# shellcheck shell=bash
# DOCKER is a command and may carry arguments, so it is never quoted; the
# variables a step sets are read by the script that sources this file.
# shellcheck disable=SC2086,SC2034

# names sets the names of everything a run makes, every container, volume
# and network starting with $P so cleanup removes exactly this run's, and
# the run's secrets: synthetic, made fresh, kept only in variables and in
# $WORK.
names() {
	P=nopacs-rehearsal-$RUN
	LIVE_NET=$P-live
	NET=$P-isolated
	PG_PASSWORD=$(openssl rand -hex 16)
	LAB_PASSWORD=$(openssl rand -hex 16)
	LIVE_S3_ROOT=$(openssl rand -hex 16)
	COPY_S3_ROOT=$(openssl rand -hex 16)
	S3_LAB_SECRET=$(openssl rand -hex 20)
	MASTER_DB="postgres://nopacs:$PG_PASSWORD@postgres:5432/nopacs?sslmode=disable"
	LAB_DB="postgres://lab1:$LAB_PASSWORD@postgres:5432/lab1?sslmode=disable"
}

# cleanup removes every container, volume and network of the run, and
# $WORK (which holds the key copy and the S3 identities). It runs as the
# EXIT trap, under set -e: errexit is turned off first so a failing step
# never skips the ones after it.
cleanup() {
	set +e
	local ids
	ids=$($DOCKER ps -aq --filter "name=^/$P-")
	[ -z "$ids" ] || $DOCKER rm -f $ids > /dev/null
	ids=$($DOCKER volume ls -q --filter "name=^$P-")
	[ -z "$ids" ] || $DOCKER volume rm $ids > /dev/null
	ids=$($DOCKER network ls -q --filter "name=^$P-")
	[ -z "$ids" ] || $DOCKER network rm $ids > /dev/null
	rm -rf "$WORK"
}

# step prints a heading for what follows.
step() { printf '\n== %s\n' "$*"; }

# check NAME COMMAND...: runs the command and prints "ok NAME" or "FAIL
# NAME", counting failures in FAILS; it never stops the run.
FAILS=0
check() {
	local name=$1
	shift
	if "$@"; then
		echo "ok   $name"
	else
		echo "FAIL $name"
		FAILS=$((FAILS + 1))
	fi
}

# wait_for WHAT TRIES COMMAND...: runs the command every two seconds until
# it succeeds, up to TRIES times.
wait_for() {
	local what=$1 tries=$2 i=0
	shift 2
	until "$@" > /dev/null 2>&1; do
		i=$((i + 1))
		if [ "$i" -ge "$tries" ]; then
			echo "rehearsal: $what did not happen within $tries tries" >&2
			return 1
		fi
		sleep 2
	done
}

# on_volume VOLUME COMMAND: runs a shell command as root on a volume mounted
# at /v, for the ownership and modes the image's user (65532) needs.
on_volume() {
	$DOCKER run --rm -v "$1:/v" "$TOOL_IMAGE" sh -c "$2"
}

# put VOLUME PATH: copies a host file or directory into a volume's top. The
# helper container is named under $P, so cleanup finds it if the copy fails
# and it is left behind holding the volume.
put() {
	local c=$P-tmp-$RANDOM$RANDOM
	$DOCKER create --name "$c" -v "$1:/v" "$TOOL_IMAGE" true > /dev/null
	$DOCKER cp "$2" "$c:/v/" > /dev/null
	$DOCKER rm "$c" > /dev/null
}

# get VOLUME NAME DIR: copies NAME out of a volume into a host directory,
# through a helper container named as put's.
get() {
	local c=$P-tmp-$RANDOM$RANDOM
	$DOCKER create --name "$c" -v "$1:/v" "$TOOL_IMAGE" true > /dev/null
	$DOCKER cp "$c:/v/$2" "$3/" > /dev/null
	$DOCKER rm "$c" > /dev/null
}

# certificates makes a private CA and, for each S3 server, a certificate for
# the name s3. The CA's key stays in $WORK/pki; only its public certificate
# goes to the rehearsal.
certificates() {
	local d=$WORK/pki side
	mkdir -p "$d/live" "$d/copy"
	openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 2 \
		-subj "/CN=rehearsal CA" -keyout "$d/ca.key" -out "$d/ca.crt" 2> /dev/null
	for side in live copy; do
		openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj "/CN=s3" \
			-keyout "$d/$side/private.key" -out "$d/$side.csr" 2> /dev/null
		printf 'subjectAltName=DNS:s3\nextendedKeyUsage=serverAuth\n' > "$d/$side.ext"
		openssl x509 -req -in "$d/$side.csr" -CA "$d/ca.crt" -CAkey "$d/ca.key" -CAcreateserial -days 2 \
			-extfile "$d/$side.ext" -out "$d/$side/public.crt" 2> /dev/null
	done
}

# ca_volume VOLUME: a volume holding the CA's public certificate, owned by
# root and readable by everyone (the image's user among them).
ca_volume() {
	$DOCKER volume create "$1" > /dev/null
	put "$1" "$WORK/pki/ca.crt"
	on_volume "$1" 'chown 0:0 /v/ca.crt && chmod 0444 /v/ca.crt'
}

# s3_server NETWORK NAME SIDE ROOT_PASSWORD: starts an S3 server over TLS on
# NETWORK with the alias s3, on port 443, with SIDE's certificate.
s3_server() {
	$DOCKER volume create "$2-certs" > /dev/null
	put "$2-certs" "$WORK/pki/$3/public.crt"
	put "$2-certs" "$WORK/pki/$3/private.key"
	$DOCKER run -d --name "$2" --network "$1" --network-alias s3 \
		-e MINIO_ROOT_USER=rehearsal-root -e MINIO_ROOT_PASSWORD="$4" \
		-v "$2-certs:/certs:ro" -v "$2-data:/data" "$S3_IMAGE" server /data --address :443 --certs-dir /certs > /dev/null
}

# mc_live and mc_copy ARGS...: the S3 server's own client, on the live or
# the isolated network, trusting the CA, with the alias s3 for that
# server's root identity and the site's transfer volume at /transfer.
mc_live() {
	$DOCKER run --rm --network "$LIVE_NET" -w /transfer -e SSL_CERT_FILE=/ca/ca.crt \
		-e MC_HOST_s3="https://rehearsal-root:$LIVE_S3_ROOT@s3" \
		-v "$P-live-ca:/ca:ro" -v "$P-live-transfer:/transfer" --entrypoint mc "$S3_IMAGE" "$@"
}
mc_copy() {
	$DOCKER run --rm --network "$NET" -w /transfer -e SSL_CERT_FILE=/ca/ca.crt \
		-e MC_HOST_s3="https://rehearsal-root:$COPY_S3_ROOT@s3" \
		-v "$P-ca:/ca:ro" -v "$P-transfer:/transfer" --entrypoint mc "$S3_IMAGE" "$@"
}

# postgres NETWORK NAME: starts PostgreSQL on NETWORK with the alias
# postgres, and the master's and lab1's databases, each with its owner, at
# the passwords the installation's addresses hold.
postgres() {
	$DOCKER run -d --name "$2" --network "$1" --network-alias postgres \
		-e POSTGRES_PASSWORD="$(openssl rand -hex 16)" "$PG_IMAGE" > /dev/null
	wait_for "PostgreSQL $2 answering" 60 $DOCKER exec "$2" pg_isready -U postgres -h 127.0.0.1
	$DOCKER exec -i "$2" psql -q -v ON_ERROR_STOP=1 -U postgres -h 127.0.0.1 <<- SQL
		CREATE ROLE nopacs LOGIN PASSWORD '$PG_PASSWORD';
		CREATE DATABASE nopacs OWNER nopacs;
		CREATE ROLE lab1 LOGIN PASSWORD '$LAB_PASSWORD';
		CREATE DATABASE lab1 OWNER lab1;
	SQL
}

# policy writes the policy of lab1's S3 identity: its own bucket and nothing
# else.
policy() {
	cat > "$WORK/nopacs-lab1.json" <<- 'JSON'
		{"Version": "2012-10-17", "Statement": [
		 {"Effect": "Allow", "Action": ["s3:ListBucket", "s3:GetBucketLocation", "s3:GetBucketVersioning", "s3:ListBucketMultipartUploads"],
		  "Resource": ["arn:aws:s3:::nopacs-lab1"]},
		 {"Effect": "Allow", "Action": ["s3:GetObject", "s3:PutObject", "s3:DeleteObject", "s3:GetObjectVersion", "s3:DeleteObjectVersion",
		  "s3:AbortMultipartUpload", "s3:ListMultipartUploadParts"],
		  "Resource": ["arn:aws:s3:::nopacs-lab1/*"]}]}
	JSON
}

# live CMD...: the command line inside the live server's container, on its
# local socket.
live() { $DOCKER exec "$P-live" nopacs "$@"; }

# live_site starts the live site: its network, PostgreSQL, the S3 server
# with the bucket nopacs-lab1 and the identity lab1-writer that may use only
# that bucket, and NoPACs with its master on PostgreSQL.
live_site() {
	$DOCKER network create "$LIVE_NET" > /dev/null
	ca_volume "$P-live-ca"
	$DOCKER volume create "$P-live-transfer" > /dev/null
	postgres "$LIVE_NET" "$P-live-pg"
	s3_server "$LIVE_NET" "$P-live-s3" live "$LIVE_S3_ROOT"
	wait_for "the live S3 server answering" 30 mc_live ls s3
	policy
	put "$P-live-transfer" "$WORK/nopacs-lab1.json"
	mc_live mb s3/nopacs-lab1 > /dev/null
	mc_live admin policy create s3 nopacs-lab1 nopacs-lab1.json > /dev/null
	mc_live admin user add s3 lab1-writer "$S3_LAB_SECRET" > /dev/null
	mc_live admin policy attach s3 nopacs-lab1 --user lab1-writer > /dev/null

	$DOCKER volume create "$P-live-data" > /dev/null
	$DOCKER volume create "$P-live-import" > /dev/null
	$DOCKER run --rm --network "$LIVE_NET" -e MASTER_DB="$MASTER_DB" -v "$P-live-data:/var/lib/nopacs" \
		"$IMAGE" init --master-env MASTER_DB > /dev/null
	$DOCKER run -d --name "$P-live" --network "$LIVE_NET" -e MASTER_DB="$MASTER_DB" -e SSL_CERT_FILE=/ca/ca.crt \
		-v "$P-live-data:/var/lib/nopacs" -v "$P-live-ca:/ca:ro" -v "$P-live-import:/srv/import:ro" \
		"$IMAGE" serve --master-env MASTER_DB > /dev/null
	wait_for "the live server answering" 30 live health
}

# live_tenant makes lab1 on PostgreSQL with its storage in the bucket, and
# imports the synthetic studies through an import receiver that
# de-identifies them.
live_tenant() {
	live setting set audit.seal-interval 1m > /dev/null
	$DOCKER exec -e LAB_DB="$LAB_DB" "$P-live" nopacs tenant create lab1 --db-env LAB_DB > /dev/null
	live setting set storage.s3-endpoints "https://s3 private-address" > /dev/null
	$DOCKER exec -e S3_SECRET="$S3_LAB_SECRET" "$P-live" nopacs storage create lab1 main --type s3 \
		--endpoint https://s3 --region us-east-1 --bucket nopacs-lab1 --path-style \
		--access-key-id lab1-writer --credential-env S3_SECRET > /dev/null
	"$PYTHON" -I "$ROOT/scripts/prove/rehearsal.py" studies "$WORK/studies" --corpus "$CORPUS"
	put "$P-live-import" "$WORK/studies"
	on_volume "$P-live-import" 'chown -R 65532:65532 /v && chmod -R go-rwx /v'
	live setting set import.roots "studies=/srv/import" > /dev/null
	live setting set import.allowed-roots studies --tenant lab1 > /dev/null
	live profile create lab1 research --base annex-e/basic:2026d > /dev/null
	live receiver create lab1 tree --type import --storage main --root studies --layout plain \
		--profile research@1 --enabled > /dev/null
	live job import lab1 tree studies --wait > "$WORK/import.out"
	grep -E '^(State|Archived):' "$WORK/import.out"
}

# live_keep keeps, outside the installation, what the rehearsal is judged
# against: the catalog's series, every instance with its SHA-256 (a BagIt
# download), and the newest checkpoint of each audit log, once lab1's log is
# sealed (audit.seal-interval is a minute here).
live_keep() {
	local keep=$WORK/keep
	mkdir -p "$keep"
	wait_for "lab1's audit log sealed" 90 sh -c "$DOCKER exec $P-live nopacs audit verify --tenant lab1 | grep -q '^Status: *verified'"
	live catalog series lab1 --all --json > "$keep/series.json"
	live dataset download lab1 --receiver tree --layout bagit --out /tmp/before-bag --quiet
	$DOCKER cp "$P-live:/tmp/before-bag" "$keep/before-bag" > /dev/null
	live audit checkpoints --tenant lab1 --limit 1 --json > "$keep/cp-lab1.json"
	live audit checkpoints --limit 1 --json > "$keep/cp-installation.json"
	read -r LAB_SEQ LAB_DIGEST <<< "$("$PYTHON" -I "$ROOT/scripts/prove/rehearsal.py" checkpoint "$keep/cp-lab1.json")"
	read -r INST_SEQ INST_DIGEST <<< "$("$PYTHON" -I "$ROOT/scripts/prove/rehearsal.py" checkpoint "$keep/cp-installation.json")"
	echo "kept: $(jq '.series | length' "$keep/series.json") series, $(wc -l < "$keep/before-bag/manifest-sha256.txt" | tr -d ' ') instances;" \
		"lab1's log sealed to seq $LAB_SEQ, the installation's to seq $INST_SEQ"
}

# live_backup makes the backup on the live server and copies it, the key
# file, the bucket's objects and the S3 identities out to the host. The key
# file is kept apart from the backup, as on two machines; the identity
# export holds the secret keys of the S3 identities, so it is a secret too.
live_backup() {
	local out=$WORK/transfer
	mkdir -p "$out/key" "$out/backup"
	live backup create --out /var/lib/nopacs/nopacs.backup
	$DOCKER cp "$P-live:/var/lib/nopacs/nopacs.backup" "$out/backup/nopacs.backup" > /dev/null
	$DOCKER cp "$P-live:/var/lib/nopacs/key" "$out/key/nopacs.key" > /dev/null
	chmod 600 "$out/key/nopacs.key"
	mc_live mirror --quiet s3/nopacs-lab1 nopacs-lab1 > /dev/null
	mc_live admin cluster iam export s3 > /dev/null
	get "$P-live-transfer" nopacs-lab1 "$out"
	get "$P-live-transfer" s3-iam-info.zip "$out"
	LIVE_VERSION=$(live version | head -1)
	echo "backup: $(wc -c < "$out/backup/nopacs.backup" | tr -d ' ') bytes, SHA-256 $(shasum -a 256 "$out/backup/nopacs.backup" | cut -d' ' -f1);" \
		"bucket copy: $(find "$out/nopacs-lab1" -type f | wc -l | tr -d ' ') objects"
}

# isolated_site starts the rehearsal's services on an internal network,
# checked before anything runs on it: PostgreSQL with the master's and
# lab1's empty databases at the saved addresses and the scratch schema, and
# an S3 server over TLS for the saved name s3, the bucket copied in and the
# identities imported.
isolated_site() {
	$DOCKER network create --internal "$NET" > /dev/null
	ca_volume "$P-ca"
	$DOCKER volume create "$P-transfer" > /dev/null
	postgres "$NET" "$P-pg"
	$DOCKER exec "$P-pg" psql -q -v ON_ERROR_STOP=1 -U lab1 -h 127.0.0.1 -d lab1 -c "CREATE SCHEMA rebuild"
	s3_server "$NET" "$P-s3" copy "$COPY_S3_ROOT"
	wait_for "the copy's S3 server answering" 30 mc_copy ls s3
	put "$P-transfer" "$WORK/transfer/nopacs-lab1"
	put "$P-transfer" "$WORK/transfer/s3-iam-info.zip"
	mc_copy mb s3/nopacs-lab1 > /dev/null
	mc_copy mirror --quiet nopacs-lab1 s3/nopacs-lab1 > /dev/null
	mc_copy admin cluster iam import s3 s3-iam-info.zip > /dev/null
	# A marker that only the copy holds, in a bucket of its own, read back
	# below through the name s3 from inside the network.
	mc_copy mb s3/rehearsal-marker > /dev/null
	echo "the copy, made $(date -u +%Y-%m-%dT%H:%M:%SZ)" > "$WORK/marker.txt"
	put "$P-transfer" "$WORK/marker.txt"
	mc_copy cp --quiet marker.txt s3/rehearsal-marker/marker.txt > /dev/null
}

# isolated_files puts the key file, the backup and nothing else on the
# rehearsal's volumes: the key directory and the key owned by 65532 and
# private to it, the backup readable by it.
isolated_files() {
	$DOCKER volume create "$P-keys" > /dev/null
	$DOCKER volume create "$P-backup" > /dev/null
	$DOCKER volume create "$P-data" > /dev/null
	put "$P-keys" "$WORK/transfer/key/nopacs.key"
	on_volume "$P-keys" 'chown -R 65532:65532 /v && chmod 0700 /v && chmod 0400 /v/nopacs.key'
	put "$P-backup" "$WORK/transfer/backup/nopacs.backup"
	on_volume "$P-backup" 'chown 65532:65532 /v/nopacs.backup && chmod 0400 /v/nopacs.backup'
}

# rehearse ARGS...: nopacs-server in a container of its own on the isolated
# network, with the CA, the key directory and the backup mounted read-only
# and the empty data volume.
rehearse() {
	$DOCKER run --rm --network "$NET" -e MASTER_DB="$MASTER_DB" -e SSL_CERT_FILE=/ca/ca.crt \
		-v "$P-ca:/ca:ro" -v "$P-keys:/keys:ro" -v "$P-backup:/backup:ro" -v "$P-data:/var/lib/nopacs" \
		"$IMAGE" "$@"
}

# restore_args are the restore's flags, the same for the dry run.
restore_args=(backup restore /backup/nopacs.backup --data-dir /var/lib/nopacs --key-file /keys/nopacs.key
	--master-env MASTER_DB --scratch-schema rebuild)

# copy CMD...: the command line inside the restored server's container.
copy() { $DOCKER exec "$P-nopacs" nopacs "$@"; }

# isolated_serve starts the restored server on the isolated network.
isolated_serve() {
	$DOCKER run -d --name "$P-nopacs" --network "$NET" -e MASTER_DB="$MASTER_DB" -e SSL_CERT_FILE=/ca/ca.crt \
		-v "$P-ca:/ca:ro" -v "$P-data:/var/lib/nopacs" "$IMAGE" serve --master-env MASTER_DB > /dev/null
	wait_for "the restored server answering" 30 copy health
}

# network_closed passes when the isolated network is internal, holds only
# this rehearsal's containers, and none of them publishes a port.
network_closed() {
	local internal names c
	internal=$($DOCKER network inspect -f '{{.Internal}}' "$NET")
	names=$($DOCKER network inspect -f '{{range .Containers}}{{.Name}} {{end}}' "$NET")
	echo "  internal: $internal; containers: $names"
	[ "$internal" = true ] || return 1
	for c in $names; do
		case $c in "$P"-*) ;; *) return 1 ;; esac
		[ -z "$($DOCKER port "$c")" ] || return 1
	done
}

# scrub_done passes when the scrub the restore queued has ended done,
# having read every instance, with no warning and no finding.
scrub_done() {
	copy job list lab1 --json > "$WORK/jobs.json" || return 1
	jq -e '[.jobs[] | select(.id | startswith("restore-scrub-"))] | length == 1 and .[0].state == "JOB_STATE_DONE"' "$WORK/jobs.json" > /dev/null
}

# marker_read passes when the name s3, from inside the isolated network,
# answers with the marker only the copy holds: proof of which server
# answered, which the names alone cannot give, since they are the live
# site's.
marker_read() {
	mc_copy cat s3/rehearsal-marker/marker.txt | grep -q 'the copy'
}

# tenant_ready passes when lab1 is ready, on PostgreSQL, in the restored
# installation.
tenant_ready() {
	copy tenant list --json | jq -e '.tenants[] | select(.name == "lab1")
		| .state == "TENANT_STATE_READY" and .databaseType == "DATABASE_TYPE_POSTGRES"' > /dev/null
}

# scrub_whole passes when the restore's scrub read as many instances as the
# kept catalog counts, with none warned or refused.
scrub_whole() {
	local n
	n=$(jq '[.series[].instanceCount | tonumber] | add' "$WORK/keep/series.json")
	jq -e --argjson n "$n" '.jobs[] | select(.id | startswith("restore-scrub-"))
		| (.counts.instances | tonumber) == $n and .counts.instancesWarned == "0" and .counts.instancesRefused == "0"' \
		"$WORK/jobs.json" > /dev/null
}

# no_findings passes when no scrub has a finding in lab1.
no_findings() {
	copy job findings lab1 --json | jq -e '(.findings // []) | length == 0' > /dev/null
}

# verified FILE passes when an audit verify's output says verified with a
# positive count of entries.
verified() {
	grep -qE '^Status: +verified: [1-9][0-9]* entries' "$1"
}

# copy_taken passes when the copy's bucket holds the owner record the
# restore took over (meta/.owner.json at generation 1), and prints it.
copy_taken() {
	mc_copy cat s3/nopacs-lab1/meta/.owner.json > "$WORK/owner-copy.json" || return 1
	echo "  the copy's owner record: generation $(jq .generation "$WORK/owner-copy.json"), written $(jq -r .written "$WORK/owner-copy.json")"
	jq -e '.generation == 1' "$WORK/owner-copy.json" > /dev/null
}

# live_untouched passes when the live bucket still holds no owner record:
# the restore wrote the copy's, never the live one's. It asks the live
# server and requires its answer to be that the object does not exist, so a
# failure to ask (a server down, a refused identity) is no pass.
live_untouched() {
	local out
	if out=$(mc_live stat s3/nopacs-lab1/meta/.owner.json 2>&1); then
		echo "  the live bucket holds an owner record"
		return 1
	fi
	if ! grep -qiE 'does not exist|not found|NoSuchKey' <<< "$out"; then
		echo "  asking the live server failed: $out" | head -3
		return 1
	fi
}

# identity_scoped passes when lab1's identity, imported into the copy, lists
# its own bucket and is refused another (the marker's).
identity_scoped() {
	local as_lab=(run --rm --network "$NET" -e SSL_CERT_FILE=/ca/ca.crt
		-e MC_HOST_lab="https://lab1-writer:$S3_LAB_SECRET@s3" -v "$P-ca:/ca:ro" --entrypoint mc "$S3_IMAGE")
	$DOCKER "${as_lab[@]}" ls lab/nopacs-lab1 > /dev/null 2>&1 &&
		! $DOCKER "${as_lab[@]}" ls lab/rehearsal-marker > /dev/null 2>&1
}
