#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# shellcheck disable=SC2086
# (DOCKER is a command and may carry arguments, and the id lists hold one name
# per line: both are split into words on purpose.)
# The systemd recipe of docs/start/install.md ("Run it as a service on Linux")
# run as written, on a clean machine that is a container with systemd as its
# first process, from nothing to one study sent by a DICOM sender and read
# back through DICOMweb with a key:
#
#   1. a Debian container made for systemd (built here, removed afterward)
#   2. the two programs, built for the container's architecture, in
#      /usr/local/bin; the user, the data directory, the TLS files and the
#      storage root made with the page's own commands
#   3. the unit itself, taken out of the page (not retyped here), checked by
#      systemd-analyze verify, then started with systemctl
#   4. a tenant, a storage, a receiver and a key; one study sent by storescu
#      and read back over HTTPS with the key
#   5. the unit's hardening lines held: the server worked under them, and
#      `systemd-analyze security` shows the exposure the unit leaves
#   6. a restart keeps the study; a stop is clean (exit status 0, inside
#      TimeoutStopSec)
#
# Everything this run makes carries the name prefix nopacs-install-<run> and
# is removed at the end, whatever happens.
#
# The caller may set DOCKER, PYTHON, STORESCU, CORPUS and FILE as
# install-container.sh does, and GO (default go).
#
#   make check-install-systemd PYTHON=/path/to/python
set -euo pipefail

DOCKER=${DOCKER:-docker}
GO=${GO:-go}
PYTHON=${PYTHON:-python3}
STORESCU=${STORESCU:-storescu}
CORPUS=${CORPUS:-$HOME/Downloads/go-dicom/.vscode/refrance/pydicom-main/src/pydicom/data/test_files}
FILE=${FILE:-$CORPUS/CT_small.dcm}
root=$(cd "$(dirname "$0")/../.." && pwd)
run=$(date +%s)-$$
P=nopacs-install-$run
work=$(mktemp -d "${TMPDIR:-/tmp}/nopacs-install.XXXXXX")
image=$P-img:1
C=$P-host

fail() {
	echo "FAIL: $*" >&2
	$DOCKER exec "$C" journalctl -u nopacs --no-pager -n 12 >&2 2> /dev/null || true
	exit 1
}
ok() { echo "ok   $*"; }

cleanup() {
	set +e
	local ids
	ids=$($DOCKER ps -aq --filter "name=^/$P-")
	[ -z "$ids" ] || $DOCKER rm -f -v $ids > /dev/null
	$DOCKER rmi "$image" > /dev/null 2>&1
	rm -rf "$work"
}
trap cleanup EXIT

free_port() {
	"$PYTHON" -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])'
}
# box runs a command in the machine; as_nopacs runs it as the service's user.
box() { $DOCKER exec "$C" "$@"; }
as_nopacs() { box runuser -u nopacs -- "$@"; }
nopacs() { as_nopacs /usr/local/bin/nopacs --data-dir /var/lib/nopacs "$@"; }

[ -f "$FILE" ] || fail "no DICOM file at $FILE"
command -v "$STORESCU" > /dev/null || fail "storescu (dcmtk) is not on the path"
command -v jq > /dev/null || fail "jq is needed"

# 1. A machine with systemd.
mkdir "$work/img"
cat > "$work/img/Dockerfile" << 'EOF'
FROM debian:bookworm-slim
RUN apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends systemd systemd-sysv ca-certificates > /dev/null && rm -rf /var/lib/apt/lists/*
STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]
EOF
$DOCKER build -q -t "$image" "$work/img" > /dev/null || fail "the systemd image did not build"
api_port=$(free_port)
dicom_port=$(free_port)
$DOCKER run -d --name "$C" --privileged --cgroupns=host -v /sys/fs/cgroup:/sys/fs/cgroup:rw \
	--tmpfs /run --tmpfs /run/lock \
	-p "127.0.0.1:$api_port:8443" -p "127.0.0.1:$dicom_port:11112" "$image" > /dev/null
for _ in $(seq 1 30); do
	state=$(box systemctl is-system-running 2> /dev/null || true)
	case $state in running | degraded) break ;; esac
	sleep 1
done
case $state in running | degraded) ok "systemd runs as the first process ($state)" ;; *) fail "systemd is $state" ;; esac

# 2. The programs, for the machine's own architecture.
case $($DOCKER info --format '{{.Architecture}}') in
aarch64 | arm64) arch=arm64 ;;
x86_64 | amd64) arch=amd64 ;;
*) fail "an architecture this script does not build for" ;;
esac
for prog in nopacs nopacs-server; do
	(cd "$root" && CGO_ENABLED=0 GOOS=linux GOARCH=$arch "$GO" build -trimpath -o "$work/$prog" "./cmd/$prog") ||
		fail "$prog did not build"
	$DOCKER cp "$work/$prog" "$C:/usr/local/bin/$prog"
done
box chmod 755 /usr/local/bin/nopacs /usr/local/bin/nopacs-server

# The page's own commands, with sudo -u as runuser (the machine has no sudo).
box useradd --system --home-dir /var/lib/nopacs --shell /usr/sbin/nologin nopacs
box install -d -o nopacs -g nopacs -m 0700 /var/lib/nopacs
as_nopacs /usr/local/bin/nopacs-server init --data-dir /var/lib/nopacs --json > "$work/init.json" || fail "init failed"
[ "$(jq -r .keyFile "$work/init.json")" = /var/lib/nopacs/key ] || fail "init --json: $(cat "$work/init.json")"
ok "init --json as the service's user"
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 1 \
	-subj /CN=nopacs-install -addext subjectAltName=IP:127.0.0.1 \
	-keyout "$work/key.pem" -out "$work/cert.pem" 2> /dev/null
box install -d -o root -g nopacs -m 0750 /etc/nopacs
$DOCKER cp "$work/cert.pem" "$C:/tmp/cert.pem"
$DOCKER cp "$work/key.pem" "$C:/tmp/key.pem"
box install -o root -g nopacs -m 0640 /tmp/cert.pem /tmp/key.pem /etc/nopacs/
box rm /tmp/cert.pem /tmp/key.pem
box install -d -o nopacs -g nopacs -m 0750 /srv/archive

# 3. The unit, as the page prints it.
awk '/^`\/etc\/systemd\/system\/nopacs.service`:/{f=1} f&&/^```ini/{g=1;next} g&&/^```/{exit} g' "$root/docs/start/install.md" > "$work/nopacs.service"
[ "$(wc -l < "$work/nopacs.service")" -gt 20 ] || fail "the unit was not found in docs/start/install.md"
$DOCKER cp "$work/nopacs.service" "$C:/etc/systemd/system/nopacs.service"
box systemd-analyze verify /etc/systemd/system/nopacs.service 2> "$work/verify.txt" || fail "systemd-analyze verify: $(cat "$work/verify.txt")"
[ ! -s "$work/verify.txt" ] || fail "systemd-analyze verify said: $(cat "$work/verify.txt")"
ok "systemd-analyze verify: the unit is accepted without a word"
box systemctl daemon-reload
box systemctl enable --now nopacs > /dev/null 2>&1 || fail "systemctl enable --now nopacs"
status=
for _ in $(seq 1 30); do
	if nopacs health > /dev/null 2>&1; then
		status=ok
		break
	fi
	sleep 1
done
[ "$status" = ok ] || fail "nopacs health never answered; unit is $(box systemctl is-active nopacs || true)"
[ "$(box systemctl is-active nopacs)" = active ] || fail "the unit is not active"
ok "the unit is active and nopacs health answers"

# 4. A tenant, a storage, a receiver, a key; one study; read back.
nopacs tenant create lab1 > /dev/null
nopacs setting set storage.directory-roots fast=/srv/archive > /dev/null
nopacs setting set receiver.ports 11112 --tenant lab1 > /dev/null
nopacs setting set receiver.allow-as-received true --tenant lab1 > /dev/null
nopacs storage create lab1 main --type dir --root fast --path main > /dev/null
nopacs storage test lab1 main > /dev/null || fail "the storage did not test under the unit's ReadWritePaths"
nopacs receiver create lab1 scanner1 --storage main --port 11112 --aet NOPACS \
	--any-caller --quiet-period 5s --enabled > /dev/null
key=$(nopacs key create --holder "install check" --no-expiry 2> /dev/null | head -1)
case $key in nopacs_*) ;; *) fail "key create did not answer a key" ;; esac
key_id=$(printf '%s' "$key" | cut -d _ -f 2)
nopacs grant set "$key_id" --role admin --installation > /dev/null
nopacs grant set "$key_id" --role admin --tenant lab1 > /dev/null
ok "tenant, storage, receiver and key made"
"$STORESCU" -aec NOPACS 127.0.0.1 "$dicom_port" "$FILE" > "$work/storescu.log" 2>&1 ||
	fail "storescu: $(tail -5 "$work/storescu.log")"
ok "storescu sent $(basename "$FILE")"
wait_for_study() {
	for _ in $(seq 1 60); do
		if nopacs catalog studies lab1 --json 2> /dev/null | jq -e '(.studies // []) | length >= 1' > /dev/null 2>&1; then
			return 0
		fi
		sleep 2
	done
	return 1
}
wait_for_study || fail "the study was not archived within two minutes"
ok "the study is in the catalog"
NOPACS_KEY=$key "$PYTHON" -I "$root/scripts/check/install-readback.py" \
	--url "https://127.0.0.1:$api_port/tenants/lab1/dicom-web" --ca "$work/cert.pem" --sent "$FILE" ||
	fail "the instance read back is not the one sent"
ok "read back over DICOMweb, pixels identical to the file sent"

# 5. The hardening the unit asks for.
box systemd-analyze security nopacs.service --no-pager 2> /dev/null | tail -1 | sed 's/^/     /'
# What the unit denies is denied to the running process: seen from inside its
# own mount namespace, even root cannot write under /usr (ProtectSystem=strict)
# but can under the storage root (ReadWritePaths).
pid=$(box systemctl show nopacs -p MainPID --value)
if box nsenter -t "$pid" -m -- touch /usr/local/bin/nopacs-probe 2> /dev/null; then
	fail "the service's view of /usr is writable"
fi
box nsenter -t "$pid" -m -- touch /srv/archive/.probe || fail "the service's view of /srv/archive is not writable"
box nsenter -t "$pid" -m -- rm /srv/archive/.probe
ok "in the service's mount namespace /usr is read-only and /srv/archive is writable"

# 6. A restart keeps the data; a stop is clean.
box systemctl restart nopacs
for _ in $(seq 1 30); do nopacs health > /dev/null 2>&1 && break; sleep 1; done
wait_for_study || fail "the study is gone after a restart"
ok "after a restart the study is still in the catalog"
start=$(date +%s)
box systemctl stop nopacs
result=$(box systemctl show nopacs -p Result --value)
[ "$result" = success ] || fail "the stop's result is $result"
ok "systemctl stop: result success in $(($(date +%s) - start)) seconds"
echo "PASS: install-systemd"
