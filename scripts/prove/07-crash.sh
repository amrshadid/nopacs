# SPDX-License-Identifier: Apache-2.0
# Sourced by scripts/prove/run.sh, in the order it gives: the checks of
# section "7. nothing half-made after a crash".
# It uses the runner's variables and helpers (result, ok, fail, skip, api,
# cli, the work directory) and sets what later sections read.
# shellcheck shell=bash

section "7. nothing half-made after a crash"
# A separate installation, so the kills lose nothing the audit check of
# section 8 counts on (a killed server may lose the batched entries of its
# last moment, as the contract says).
crash=$work/k
"$sbin" init --data-dir "$crash" > /dev/null
start_server "$work/crash.log" "$crash" || { fail "7.1 after each kill the tenant is whole or absent" "the server did not start" "$(tail -20 "$work/crash.log")"; }
crash_pid=$SERVER_PID
want_pg_tables=$(printf '%s' "$pg_tables" | wc -w | tr -d ' ')
: > "$work/crash.tsv"
lo=0
hi=200
odd=""
retried=""
bad_integrity=""
crash_wait=75
# crash_state NAME: the state the crash installation's server shows for the
# tenant NAME, in after ("absent" when it is not listed), with its reason in
# after_reason; the first reading after a restart is kept in first_after.
crash_state() {
	cli "$crash" "" "" --json tenant list
	after=$("$PYTHON" -c 'import json, sys; t = [t for t in json.load(open(sys.argv[1]))["tenants"] if t["name"] == sys.argv[2]]; print(t[0]["state"] if t else "absent")' "$work/cli.out" "$1" 2> /dev/null || echo "unreadable")
	after_reason=$("$PYTHON" -c 'import json, sys; t = [t for t in json.load(open(sys.argv[1]))["tenants"] if t["name"] == sys.argv[2]]; print(t[0].get("stateReason", "") if t else "")' "$work/cli.out" "$1" 2> /dev/null || true)
	[ "$waited" -gt 0 ] || first_after="$after${after_reason:+ ($after_reason)}"
}
for i in $(seq 1 "$CRASHES"); do
	db=nopacs_proof_crash_$i
	psql_su -c "create database $db owner nopacs_proof" > /dev/null
	# Two connections a tenant, the fewest the driver takes (Migrate holds
	# its lock on one and works on the other), instead of the default four:
	# every restart opens all the tenants made so far, and at four each the
	# last kills held about 96 connections, the whole of Postgres's default
	# max_connections (100, 3 of them kept for superusers), with the main
	# server's beside them. A restart that came before Postgres had let go
	# of the killed server's sessions was then refused ("sorry, too many
	# clients already") and showed the newest tenant unreachable. The limit
	# is not what this section proves.
	NOPACS_PROOF_CRASH="$(pg_dsn "$db")&pool_max_conns=2"
	secret "$NOPACS_PROOF_CRASH" search
	# The first kills are spread over 0 to 120 ms after the command starts;
	# the rest aim between the latest kill that came before the creation
	# and the earliest that came after it, where a kill lands inside it.
	if [ "$i" -le 8 ] || [ $((hi - lo)) -le 2 ]; then
		ms=$((RANDOM % 121))
	else
		ms=$((lo + 1 + RANDOM % (hi - lo - 1)))
	fi
	NOPACS_PROOF_CRASH=$NOPACS_PROOF_CRASH NOPACS_DATA_DIR=$crash "$bin" tenant create "c$i" --db-env NOPACS_PROOF_CRASH > /dev/null 2>&1 &
	cpid=$!
	sleep "$(printf '%d.%03d' $((ms / 1000)) $((ms % 1000)))"
	kill -KILL "$crash_pid" 2> /dev/null || true
	wait "$crash_pid" 2> /dev/null || true
	untrack "$crash_pid"
	wait "$cpid" 2> /dev/null || true
	row=$("$SQLITE3" "$crash/master.db" "select state from tenants where name = 'c$i'")
	integrity=$("$SQLITE3" "$crash/master.db" 'PRAGMA integrity_check' | tr '\n' ' ')
	tables=$(psql_su -d "$db" -c "select count(*) from pg_tables where schemaname = 'public'")
	case $row in
		"") class=before; [ "$ms" -gt "$lo" ] && lo=$ms ;;
		upgrading) class=mid ;;
		ready) class=after; [ "$ms" -lt "$hi" ] && hi=$ms ;;
		*) class="odd:$row" ;;
	esac
	[ "$integrity" = "ok " ] || bad_integrity="$bad_integrity kill $i: $integrity;"
	if start_server "$work/crash.log" "$crash"; then
		crash_pid=$SERVER_PID
		# The start ends once every tenant has been opened once; a tenant
		# whose database refused that open (busy, or out of connections) is
		# unreachable and opened again by the server's own check, every 30
		# s. So a state other than ready or absent is read again for up to
		# crash_wait seconds, two checks and a margin: a tenant the server
		# finishes on its own passes, one that stays unreachable, upgrading
		# or failed does not.
		waited=0
		while :; do
			crash_state "c$i"
			case $after in TENANT_STATE_READY | absent | TENANT_STATE_FAILED) break ;; esac
			[ "$waited" -lt "$crash_wait" ] || break
			sleep 2
			waited=$((waited + 2))
		done
		if [ "$waited" -gt 0 ]; then
			retried="$retried kill $i: $after after ${waited} s (first $first_after);"
		fi
		rows_after=$("$SQLITE3" "$crash/master.db" "select count(*) from tenants where name = 'c$i'")
		tables_after=$(psql_su -d "$db" -c "select count(*) from pg_tables where schemaname = 'public'")
		case $after in
			TENANT_STATE_READY)
				cli "$crash" "" "" setting list --tenant "c$i"
				[ "$CLI_STATUS" = 0 ] && [ "$tables_after" = "$want_pg_tables" ] || odd="$odd kill $i: ready but setting list exit $CLI_STATUS, $tables_after tables;"
				# The master records the creation finished too: the server
				# shows a state a moment before its write to the master
				# commits, so the row is read again for a few seconds.
				for _ in 1 2 3 4 5 6 7 8 9 10; do
					state_after=$("$SQLITE3" "$crash/master.db" "select state from tenants where name = 'c$i'")
					[ "$state_after" != ready ] || break
					sleep 0.5
				done
				[ "$state_after" = ready ] || odd="$odd kill $i: ready, but the master row says $state_after;"
				;;
			absent) [ "$rows_after" = 0 ] || odd="$odd kill $i: not listed but $rows_after master rows;" ;;
			*) odd="$odd kill $i: $after${after_reason:+ ($after_reason)} ${waited} s after the restart (first $first_after);" ;;
		esac
	else
		after="no restart"
		odd="$odd kill $i: the server did not start again: $(tail -3 "$work/crash.log" | tr '\n' ' ');"
		break
	fi
	case $class in odd:*) odd="$odd kill $i: master row state $row right after the kill;" ;; esac
	printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$i" "$ms" "$class" "$tables" "$after" "$integrity" "${waited:-0}" >> "$work/crash.tsv"
done
# The table as evidence, 20 rows a piece: the runner shows the first 20 lines
# of each piece of evidence, so one piece would hide every kill past the 20th.
crash_table=()
for from in $(seq 1 20 "$(wc -l < "$work/crash.tsv")"); do
	crash_table+=("$(sed -n "${from},$((from + 19))p" "$work/crash.tsv")")
done
n_retried=$(awk -F '\t' '$7 > 0' "$work/crash.tsv" | wc -l | tr -d ' ')
max_wait=$(awk -F '\t' '$7 > m { m = $7 } END { print m + 0 }' "$work/crash.tsv")
kills=$(wc -l < "$work/crash.tsv" | tr -d ' ')
n_before=$(awk -F '\t' '$3 == "before"' "$work/crash.tsv" | wc -l | tr -d ' ')
n_mid=$(awk -F '\t' '$3 == "mid"' "$work/crash.tsv" | wc -l | tr -d ' ')
n_after=$(awk -F '\t' '$3 == "after"' "$work/crash.tsv" | wc -l | tr -d ' ')
mid_delays=$(awk -F '\t' '$3 == "mid" { printf "%s%s", sep, $2; sep = "," }' "$work/crash.tsv")
mid_ready=$(awk -F '\t' '$3 == "mid" && $5 == "TENANT_STATE_READY"' "$work/crash.tsv" | wc -l | tr -d ' ')
mid_partial=$(awk -F '\t' '$3 == "mid" && $4 > 0' "$work/crash.tsv" | wc -l | tr -d ' ')
if [ -z "$odd" ] && [ "$kills" -ge 20 ]; then
	ok "7.1 after each kill -9 during tenant create the tenant is whole and ready, or absent" "$kills kills, $kills restarts: $(awk -F '\t' '$5 == "TENANT_STATE_READY"' "$work/crash.tsv" | wc -l | tr -d ' ') ready (setting list answers, $want_pg_tables tables, master row ready), $(awk -F '\t' '$5 == "absent"' "$work/crash.tsv" | wc -l | tr -d ' ') absent (no master row), 0 other; $n_retried settled only at a later check of the server (longest wait $max_wait s of $crash_wait)${retried:+:$retried}"
else
	fail "7.1 after each kill -9 during tenant create the tenant is whole and ready, or absent" "$kills kills" "$odd" "${crash_table[@]+"${crash_table[@]}"}"
fi
if [ -z "$bad_integrity" ] && [ "$kills" -ge 20 ]; then
	ok "7.2 the master passes PRAGMA integrity_check after every kill" "$kills of $kills: ok (sqlite3, before each restart)"
else
	fail "7.2 the master passes PRAGMA integrity_check after every kill" "$bad_integrity"
fi
if [ "$n_mid" -gt 0 ]; then
	ok "7.3 kills landed inside the creation" "$n_mid of $kills kills found the tenant's row upgrading (at $mid_delays ms; $mid_partial with some of its tables made), $mid_ready of them finished ready by the next start or the server's next checks; $n_before before the row, $n_after after it was ready"
else
	fail "7.3 kills landed inside the creation" "none of $kills kills found the row upgrading: $n_before before, $n_after after; the check proved nothing" "${crash_table[@]+"${crash_table[@]}"}"
fi
stop_server "$crash_pid"

# 7.4 to 7.8: the promise to a sender, that it may delete its copy once the
# receiver answers success. A server of its own is killed with signal 9 the
# moment dcmtk's storescu has the last C-STORE success, and again the moment
# curl has a STOW-RS answer listing the instances kept; each time it is
# started again and what was answered success is read from outside. The part
# starts and ends its server itself (scripts/prove/crash.py).
if [ -n "$reading_lacks" ]; then
	skip "7.4-7.8 kills during C-STORE and STOW-RS" "$reading_lacks"
else
	openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 1 \
		-subj /CN=nopacs-crash-proof -addext subjectAltName=IP:127.0.0.1 \
		-keyout "$work/kr-key.pem" -out "$work/kr-cert.pem" 2> /dev/null
	"$PYTHON" "$root/scripts/prove/crash.py" --work "$work" --bin "$bin" --sbin "$sbin" --storescu "$STORESCU" \
		--port "$(free_port)" --cert "$work/kr-cert.pem" --key "$work/kr-key.pem" || fail "7.4 kills during C-STORE and STOW-RS: the part ran" "crash.py exited with status $?"
fi
