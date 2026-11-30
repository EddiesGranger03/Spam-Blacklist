#!/usr/bin/env bash
# Kiểm chứng rủi ro (b) Redis treo không đóng kết nối và (d) replica thật có độ trễ giả lập, trên stack 3 server thật
# (deploy/docker-compose.multi.yml, project riêng "vsfrisk-multi", cổng 8211-8213 / 5571-5572 / 6396). Kết quả ghi vào
# docs/data/risk-<b|d>-*.txt|csv. Xem docs/SCALE_TEST.md mục 11.
#
#   scripts/risk-multi-test.sh up            # dựng Postgres + Redis + 3 server (không replica)
#   scripts/risk-multi-test.sh b             # (b) docker pause Redis 60 s rồi unpause, bench nền trên server-b
#   scripts/risk-multi-test.sh replica       # dựng replica + chạy lại 3 server đọc qua replica (READ_DATABASE_URL)
#   DELAYS="0s 500ms 1s 2s" scripts/risk-multi-test.sh d   # (d) recovery_min_apply_delay trên replica, update ở A -> check ngay
#   scripts/risk-multi-test.sh clean         # xóa container + volume + image của project này
#
# Cần: docker, go (build cmd/bench + cmd/risktest + cmd/gencsv vào $BIN, mặc định ./.risk-bin).
set -euo pipefail

cd "$(dirname "$0")/.."

PROJECT=vsfrisk-multi
export SERVER_IMAGE=${SERVER_IMAGE:-vsf-server:risks}
export MULTI_PORT_A=${MULTI_PORT_A:-8211} MULTI_PORT_B=${MULTI_PORT_B:-8212} MULTI_PORT_C=${MULTI_PORT_C:-8213}
export MULTI_PG_PORT=${MULTI_PG_PORT:-5571} MULTI_PG_REPLICA_PORT=${MULTI_PG_REPLICA_PORT:-5572} MULTI_REDIS_PORT=${MULTI_REDIS_PORT:-6396}
export METRICS_TOKEN=${METRICS_TOKEN:-multi-metrics-token-0123}
export FILTER_SNAPSHOT_POLL=${FILTER_SNAPSHOT_POLL:-5s}
BIN=${BIN:-.risk-bin}
STATE=$BIN/state
COMPOSE="docker compose -p $PROJECT -f deploy/docker-compose.multi.yml"
A=http://127.0.0.1:$MULTI_PORT_A B=http://127.0.0.1:$MULTI_PORT_B C=http://127.0.0.1:$MULTI_PORT_C
mkdir -p "$BIN" docs/data "$STATE"
stamp=$(date +%Y%m%d-%H%M%S)

build() {
	for t in bench risktest gencsv; do
		[ -x "$BIN/$t" ] || [ -x "$BIN/$t.exe" ] || go build -o "$BIN/$t" ./cmd/$t
	done
}
tool() { if [ -x "$BIN/$1.exe" ]; then echo "$BIN/$1.exe"; else echo "$BIN/$1"; fi; }

wait_ready() {
	for u in "$A" "$B" "$C"; do
		for _ in $(seq 1 120); do curl -fs "$u/readyz" >/dev/null 2>&1 && break; sleep 1; done
	done
}

setup_key() {
	if [ ! -s "$STATE/key" ]; then
		"$(tool gencsv)" -n 20000 -url 0 -out "$STATE/hits.csv" >/dev/null 2>&1
		"$(tool risktest)" setup -node "$A" -email admin@multi.test -csv "$STATE/hits.csv" >"$STATE/key"
		sleep 5 # import runs in the background; give it time to commit and propagate
	fi
}

case "${1:-}" in
up)
	build
	$COMPOSE up -d --build postgres redis
	$COMPOSE up -d --build server-a
	for _ in $(seq 1 120); do curl -fs "$A/readyz" >/dev/null 2>&1 && break; sleep 1; done
	$COMPOSE up -d server-b server-c
	wait_ready
	setup_key
	echo "stack up; key in $STATE/key"
	;;

b)
	build
	key=$(cat "$STATE/key")
	out=docs/data/risk-b-redis-freeze-$stamp
	cid=$($COMPOSE ps -q redis)
	(
		echo "# before"; for u in "$A" "$B"; do curl -s -H "Authorization: Bearer $METRICS_TOKEN" "$u/metrics" | grep -E '^vsf_(sync_subscribed|sync_fallback_total|sync_published_total|cache_errors_total|ratelimit_backend_errors_total|apikey_requests_total)' | sed "s#^#$u #"; done
	) >"$out.metrics-before.txt" || true
	# background load on server-b: 3 baseline windows, then windows until the freeze ends, then 3 after
	BENCH=$(tool bench) scripts/risk-bench-windows.sh "$B" "$key" "$STATE/hits.csv" 3 10 16 "$out.windows.csv" baseline
	( BENCH=$(tool bench) scripts/risk-bench-windows.sh "$B" "$key" "$STATE/hits.csv" 14 10 16 "$out.windows.csv" freeze_and_after ) &
	benchpid=$!
	sleep 3
	"$(tool risktest)" redis -writer "$A" -reader "$B" -key "$key" -container "$cid" -freeze 60s -email admin@multi.test \
		-metrics-token "$METRICS_TOKEN" | tee "$out.txt"
	wait $benchpid || true
	(
		echo "# after"; for u in "$A" "$B"; do curl -s -H "Authorization: Bearer $METRICS_TOKEN" "$u/metrics" | grep -E '^vsf_(sync_subscribed|sync_fallback_total|sync_published_total|cache_errors_total|ratelimit_backend_errors_total|apikey_requests_total)' | sed "s#^#$u #"; done
		echo "# server-a log (warnings)"; $COMPOSE logs --no-color --since 10m server-a | grep -E 'WARN|ERROR' | tail -20
		echo "# server-b log (warnings)"; $COMPOSE logs --no-color --since 10m server-b | grep -E 'WARN|ERROR' | tail -20
	) >"$out.metrics-after.txt" || true
	echo "results: $out.*"
	;;

replica)
	build
	export READ_DATABASE_URL=postgres://vsf:vsf@postgres-replica:5432/vsf?sslmode=disable
	$COMPOSE --profile replica up -d postgres-replica
	for _ in $(seq 1 60); do docker exec "$($COMPOSE ps -q postgres-replica)" pg_isready -U vsf >/dev/null 2>&1 && break; sleep 2; done
	$COMPOSE --profile replica up -d --force-recreate server-a server-b server-c
	wait_ready
	echo "servers now read through the replica"
	;;

d)
	build
	key=$(cat "$STATE/key")
	rep=$($COMPOSE ps -q postgres-replica)
	out=docs/data/risk-d-replica-lag-$stamp.txt
	: >"$out"
	for d in ${DELAYS:-0s 500ms 1s 2s}; do
		docker exec "$rep" psql -U vsf -d vsf -c "ALTER SYSTEM SET recovery_min_apply_delay = '$d'" -c "SELECT pg_reload_conf()" >/dev/null
		sleep 2
		echo "=== recovery_min_apply_delay=$d (readers: A itself, B, C; all read through the replica) ===" | tee -a "$out"
		docker exec "$rep" psql -U vsf -d vsf -tA -c "SHOW recovery_min_apply_delay" | sed 's/^/  setting: /' | tee -a "$out"
		"$(tool risktest)" fresh -writer "$A" -readers "$A,$B,$C" -key "$key" -rounds "${ROUNDS:-20}" -interval 10ms -timeout 60s \
			-email admin@multi.test | tee -a "$out"
		for u in "$A" "$B" "$C"; do
			curl -s -H "Authorization: Bearer $METRICS_TOKEN" "$u/metrics" | grep -E '^vsf_(sync_replica_behind_total|sync_catchup_total|check_negative_uncached_total|bloom_false_negative_total)' | sed "s#^#  $u #" | tee -a "$out"
		done
	done
	docker exec "$rep" psql -U vsf -d vsf -c "ALTER SYSTEM RESET recovery_min_apply_delay" -c "SELECT pg_reload_conf()" >/dev/null
	echo "results: $out"
	;;

clean)
	$COMPOSE --profile replica down --volumes --remove-orphans
	docker image rm "$SERVER_IMAGE" 2>/dev/null || true
	;;

*)
	sed -n '2,13p' "$0"
	exit 2
	;;
esac
