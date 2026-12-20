#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# shellcheck disable=SC2086
# (DOCKER is a command and may carry arguments, and the id lists hold one name
# per line: both are split into words on purpose.)
# The container recipe of docs/operate/containerization.md, run as written on
# clean storage, from nothing to one study sent by a DICOM sender and read
# back through DICOMweb with a key:
#
#   1. two new volumes, then `init --json` in a container of its own
#   2. the server started with the documented options (read-only root, no
#      capabilities, a stop timeout) and a TLS certificate made for this run
#   3. wait until the image's own health check says healthy
#   4. a tenant, a storage, a receiver and a key, by `docker exec nopacs ...`
#   5. one synthetic study sent with storescu (dcmtk)
#   6. the study found in the catalog, then read back over HTTPS with the key
#      and compared (pixel data) with the file that was sent, using pydicom
#   7. a stop: the container must exit 0 within its stop timeout
#
# Everything this run makes carries the name prefix nopacs-install-<run>, and
# is removed at the end, whatever happens; nothing else is touched.
#
# The caller may set:
#   DOCKER    the docker command (default docker)
#   IMAGE     an image to test; unset, one is built from the Dockerfile and
#             removed afterward
#   PYTHON    a Python with pydicom (default python3)
#   STORESCU  dcmtk's storescu (default storescu)
#   CORPUS    a directory of pydicom's test files (default: next to go-dicom)
#   FILE      the DICOM file to send (default CT_small.dcm of CORPUS)
#
#   make check-install-container PYTHON=/path/to/python
set -euo pipefail

DOCKER=${DOCKER:-docker}
PYTHON=${PYTHON:-python3}
STORESCU=${STORESCU:-storescu}
CORPUS=${CORPUS:-$HOME/Downloads/go-dicom/.vscode/refrance/pydicom-main/src/pydicom/data/test_files}
FILE=${FILE:-$CORPUS/CT_small.dcm}
root=$(cd "$(dirname "$0")/../.." && pwd)
run=$(date +%s)-$$
P=nopacs-install-$run
work=$(mktemp -d "${TMPDIR:-/tmp}/nopacs-install.XXXXXX")
built=

fail() {
	echo "FAIL: $*" >&2
	$DOCKER logs --tail 12 "$P-server" >&2 2> /dev/null || true
	exit 1
}
ok() { echo "ok   $*"; }

cleanup() {
	set +e
	local ids
	ids=$($DOCKER ps -aq --filter "name=^/$P-")
	[ -z "$ids" ] || $DOCKER rm -f -v $ids > /dev/null
	ids=$($DOCKER volume ls -q --filter "name=^$P-")
	[ -z "$ids" ] || $DOCKER volume rm $ids > /dev/null
	[ -z "$built" ] || $DOCKER rmi "$built" > /dev/null 2>&1
	rm -rf "$work"
}
trap cleanup EXIT

# A free TCP port, asked of the system.
free_port() {
	"$PYTHON" -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])'
}

[ -f "$FILE" ] || fail "no DICOM file at $FILE"
command -v "$STORESCU" > /dev/null || fail "storescu (dcmtk) is not on the path"
command -v jq > /dev/null || fail "jq is needed"

if [ -z "${IMAGE:-}" ]; then
	IMAGE=nopacs-install-img:$run
	built=$IMAGE
	$DOCKER build -q -t "$IMAGE" "$root" > /dev/null || fail "the image did not build"
	ok "image built from the Dockerfile"
fi

api_port=$(free_port)
dicom_port=$(free_port)

# A certificate for 127.0.0.1, made for this run only, and given to a volume
# of its own: a path outside what the container runtime shares (a Mac's
# /tmp) would be mounted empty.
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 1 \
	-subj /CN=nopacs-install -addext subjectAltName=IP:127.0.0.1 \
	-keyout "$work/key.pem" -out "$work/cert.pem" 2> /dev/null
chmod 644 "$work/key.pem" "$work/cert.pem" # user 65532 must read the key
$DOCKER volume create "$P-tls" > /dev/null
$DOCKER create --name "$P-tlsload" -v "$P-tls:/etc/nopacs" "$IMAGE" > /dev/null
$DOCKER cp "$work/cert.pem" "$P-tlsload:/etc/nopacs/cert.pem"
$DOCKER cp "$work/key.pem" "$P-tlsload:/etc/nopacs/key.pem"
$DOCKER rm -v "$P-tlsload" > /dev/null

# 1. The installation: the documented command, with --json, in a container
# of its own that is removed afterward.
$DOCKER volume create "$P-data" > /dev/null
$DOCKER volume create "$P-archive" > /dev/null
$DOCKER run --rm -v "$P-data:/var/lib/nopacs" "$IMAGE" init --json > "$work/init.json" ||
	fail "init failed"
[ "$(jq -r .keyFile "$work/init.json")" = /var/lib/nopacs/key ] || fail "init --json names no key file: $(cat "$work/init.json")"
[ "$(jq -r .master.kind "$work/init.json")" = sqlite ] || fail "init --json: master kind"
ok "init --json: $(jq -c . "$work/init.json")"
if $DOCKER run --rm -v "$P-data:/var/lib/nopacs" "$IMAGE" init --json > /dev/null 2>&1; then
	fail "a second init on the same volume was accepted"
fi
ok "a second init is refused"

# 2. The server, with the options of the recipe.
$DOCKER run -d --name "$P-server" \
	--read-only --cap-drop ALL --security-opt no-new-privileges \
	--stop-timeout 150 --ulimit nofile=65536:65536 \
	-v "$P-data:/var/lib/nopacs" -v "$P-archive:/srv/archive" -v "$P-tls:/etc/nopacs:ro" \
	-p "127.0.0.1:$api_port:8443" -p "127.0.0.1:$dicom_port:11112" \
	"$IMAGE" serve --listen 0.0.0.0:8443 \
	--tls-cert /etc/nopacs/cert.pem --tls-key /etc/nopacs/key.pem > /dev/null

# 3. The image's own health check.
status=
for _ in $(seq 1 60); do
	status=$($DOCKER inspect -f '{{.State.Health.Status}}' "$P-server")
	[ "$status" = healthy ] && break
	sleep 2
done
[ "$status" = healthy ] || fail "the server is $status, not healthy"
ok "the server is healthy"

# 4. Administration inside the container, over the local socket.
n() { $DOCKER exec "$P-server" nopacs "$@"; }
n tenant create lab1 > /dev/null
n setting set storage.directory-roots fast=/srv/archive > /dev/null
n setting set receiver.ports 11112 --tenant lab1 > /dev/null
n setting set receiver.allow-as-received true --tenant lab1 > /dev/null
n storage create lab1 main --type dir --root fast --path main > /dev/null
n storage test lab1 main > /dev/null || fail "the storage did not test"
n receiver create lab1 scanner1 --storage main --port 11112 --aet NOPACS \
	--any-caller --quiet-period 5s --enabled > /dev/null
key=$(n key create --holder "install check" --no-expiry | head -1)
case $key in nopacs_*) ;; *) fail "key create did not answer a key" ;; esac
key_id=$(printf '%s' "$key" | cut -d _ -f 2)
n grant set "$key_id" --role admin --installation > /dev/null
n grant set "$key_id" --role admin --tenant lab1 > /dev/null
ok "tenant, storage, receiver and key made"

# 5. One study from outside, by a DICOM sender that is not nopacs.
"$STORESCU" -aec NOPACS 127.0.0.1 "$dicom_port" "$FILE" > "$work/storescu.log" 2>&1 ||
	fail "storescu: $(tail -5 "$work/storescu.log")"
ok "storescu sent $(basename "$FILE")"

# 6. Read back: first the catalog, then DICOMweb with the key.
found=
for _ in $(seq 1 60); do
	if n catalog studies lab1 --json 2> /dev/null | jq -e '(.studies // []) | length >= 1' > /dev/null 2>&1; then
		found=1
		break
	fi
	sleep 2
done
[ -n "$found" ] || fail "the study was not archived within two minutes"
ok "the study is in the catalog"

api=https://127.0.0.1:$api_port/tenants/lab1/dicom-web
NOPACS_KEY=$key "$PYTHON" -I "$root/scripts/check/install-readback.py" --url "$api" --ca "$work/cert.pem" --sent "$FILE" ||
	fail "the instance read back is not the one sent"
ok "read back over DICOMweb, pixels identical to the file sent"

# 7. A stop is clean: exit status 0 inside the stop timeout.
start=$(date +%s)
$DOCKER stop "$P-server" > /dev/null
code=$($DOCKER inspect -f '{{.State.ExitCode}}' "$P-server")
[ "$code" = 0 ] || fail "the server stopped with exit code $code"
ok "the server stopped with exit 0 in $(($(date +%s) - start)) seconds"
echo "PASS: install-container"
