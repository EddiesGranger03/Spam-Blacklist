#!/usr/bin/env bash
# Đo năng lực đường check URL (so với SĐT) trên stack 3 server thật (deploy/docker-compose.multi.yml, project "vsfmulti").
# Bench chạy CHUNG máy với server nên số liệu là cận dưới cho server, cận trên cho độ trễ. Xem docs/SCALE_TEST.md.
#
#   scripts/url-load-test.sh up            # dựng stack + seed N entry (SEED_N, mặc định 1.000.000; 75% URL domain/prefix/exact)
#   scripts/url-load-test.sh capacity      # (a) rps tối đa / server theo số kết nối: SĐT vs URL
#   scripts/url-load-test.sh sustain       # (b) 6.000 rps tổng qua 3 server (SUSTAIN_SECS, mặc định 300) + CPU/RAM
#   scripts/url-load-test.sh batch         # (c) /v1/check/batch với URL
#   scripts/url-load-test.sh ai            # (d) check ở B,C trong lúc ghi lô 1.000 URL vào /v1/ai/verdicts ở A
#   scripts/url-load-test.sh limits        # kiểm tra bảo vệ đầu vào, rate limit, quota
#   scripts/url-load-test.sh all           # up + capacity + sustain + batch + ai + limits, ghi docs/data/url-load-100M.txt
#   scripts/url-load-test.sh clean         # xóa container + volume + binary tạm
set -euo pipefail

cd "$(dirname "$0")/.."

cmd="${1:-all}"
export SERVER_IMAGE="${SERVER_IMAGE:-vsf-server:multi}"
export METRICS_TOKEN="${METRICS_TOKEN:-multi-metrics-token-0123}"
A=http://127.0.0.1:${MULTI_PORT_A:-8201}
B=http://127.0.0.1:${MULTI_PORT_B:-8202}
C=http://127.0.0.1:${MULTI_PORT_C:-8203}
COMPOSE="docker compose -f deploy/docker-compose.multi.yml"
BIN="${BIN:-.multi-bin}"
LOG="${LOG:-docs/data/url-load-100M.txt}"
SEED_N="${SEED_N:-1000000}"
PGX="docker exec vsfmulti-postgres-1 psql -U vsf -d vsf -Atc"
mkdir -p docs/data "$BIN"

build() { for t in bench gencsv risktest; do [ -x "$BIN/$t" ] || go build -o "$BIN/$t" "./cmd/$t"; done; }
ready() { for u in "$@"; do for _ in $(seq 1 120); do curl -fs "$u/readyz" >/dev/null 2>&1 && break; sleep 1; done; done; }
newkey() { "$BIN/risktest" setup -node "$A" -email admin@multi.test; } # prints a fresh key (rps 1e6, no quota)
bench() { "$BIN/bench" "$@" 2>&1 | grep -v '^20[0-9][0-9]/'; }
hr() { echo; echo "=== $* ($(date +%T)) ==="; }

# sample_stats <out>: docker stats mỗi 5 s cho tới khi file $out.stop xuất hiện.
sample_stats() {
	(while [ ! -e "$1.stop" ]; do
		docker stats --no-stream --format '{{.Name}} {{.CPUPerc}} {{.MemUsage}}' >>"$1"
		sleep 4
	done) &
	SAMPLER=$!
}
# summarize_stats <file>: CPU% trung bình/đỉnh và RAM đỉnh theo container (CPU% của docker: 100% = 1 core).
summarize_stats() {
	awk '{n=$1; c=$2; sub("%","",c); m=$3; u=m; sub("MiB","",u); sub("GiB","",u); if (m ~ /GiB/) u*=1024;
	      s[n]+=c; k[n]++; if (c>mx[n]) mx[n]=c; if (u>mm[n]) mm[n]=u}
	     END {for (n in s) printf "  %-24s cpu_avg=%6.0f%% cpu_max=%6.0f%% (100%%=1 core) mem_max=%5.0f MiB\n", n, s[n]/k[n], mx[n], mm[n]}' "$1" | sort
}
pg_counters() { $PGX "select xact_commit, tup_returned, blks_read from pg_stat_database where datname='vsf'"; }

# redis_tune: compose đã đặt maxmemory + allkeys-lru (U1, REDIS_MAXMEMORY, mặc định 256mb); ở đây chỉ in cấu hình
# đang chạy và flushall để lượt đo bắt đầu với cache rỗng.
redis_tune() {
	docker start vsfmulti-redis-1 >/dev/null 2>&1 || true
	for _ in $(seq 1 20); do docker exec vsfmulti-redis-1 redis-cli ping >/dev/null 2>&1 && break; sleep 1; done
	docker exec vsfmulti-redis-1 redis-cli flushall >/dev/null
	echo "redis: $(docker exec vsfmulti-redis-1 redis-cli config get maxmemory | tr -d '\r' | paste -sd' ') $(docker exec vsfmulti-redis-1 redis-cli config get maxmemory-policy | tr -d '\r' | paste -sd' ') (flushall)"
}

redis_info() { echo "redis $1: $(docker exec vsfmulti-redis-1 redis-cli info memory | tr -d '\r' | grep -E '^used_memory_human' ) $(docker exec vsfmulti-redis-1 redis-cli dbsize) keys evicted=$(docker exec vsfmulti-redis-1 redis-cli info stats | tr -d '\r' | grep ^evicted_keys)"; }

do_up() {
	build
	$COMPOSE up -d --build postgres redis
	$COMPOSE up -d --build server-a
	ready "$A"
	$COMPOSE up -d server-b server-c
	ready "$A" "$B" "$C"
	redis_tune
	"$BIN/gencsv" -n "$SEED_N" -url 0.75 -url-shapes -out "$BIN/hits.csv" 2>&1 | tail -1
	"$BIN/risktest" setup -node "$A" -email admin@multi.test -csv "$BIN/hits.csv" >"$BIN/key"
	echo "seeding $SEED_N rows (import runs in the background)..."
	local last=-1 cur
	for _ in $(seq 1 120); do
		sleep 5
		cur=$($PGX "select count(*) from blacklist_entries")
		[ "$cur" = "$last" ] && [ "$cur" -gt 0 ] && break
		last=$cur
	done
	sleep 15 # filter delta/rebuild + propagation to B, C
	echo "entries: $($PGX "select type||'='||count(*) from blacklist_entries group by type" | tr '\n' ' ')"
	"$BIN/risktest" setup -node "$A" -email admin@multi.test >"$BIN/key"
}

do_capacity() {
	redis_info "trước"
	hr "(a) capacity per server (server A, hit=0.1, 8 s per step)"
	local key; key=$(cat "$BIN/key")
	for spec in "phone 0.1 uniform" "url 0.1 uniform" "url 0.5 uniform" "url 0.1 zipf"; do
		set -- $spec
		for c in 8 16 32 64 128; do
			printf '%-6s hit=%s %-7s c=%-3s ' "$1" "$2" "$3" "$c"
			bench -url "$A" -key "$key" -file "$BIN/hits.csv" -kind "$1" -hit "$2" -dist "$3" -c "$c" -d 8s -metrics-url "$A/metrics" -metrics-token "$METRICS_TOKEN" |
				awk '/^requests/{printf "rps=%s ", substr($3,5)} /^latency/{printf "%s %s %s ", $2,$4,$5} /^status/{printf "%s ", $1} /^layers/{for(i=1;i<=NF;i++) if ($i ~ /^cache_hit_ratio|^db=|^share/) printf "%s ", $i} END{print ""}'
		done
	done
}

do_sustain() {
	local secs="${SUSTAIN_SECS:-300}" rate="${RATE_EACH:-2000}" key; key=$(cat "$BIN/key")
	hr "(b) sustain $((rate * 3)) rps over 3 servers for ${secs}s (mixed 50% URL / 50% phone, hit 0.1, uniform)"
	local st="$BIN/stats.txt"; rm -f "$st" "$st.stop"
	local before after; before=$(pg_counters)
	sample_stats "$st"
	local pids=() i=0
	for u in "$A" "$B" "$C"; do
		bench -url "$u" -key "$key" -file "$BIN/hits.csv" -kind mixed -url-ratio 0.5 -hit 0.1 -c 32 -rate "$rate" -d "${secs}s" \
			-window 60s -metrics-url "$u/metrics" -metrics-token "$METRICS_TOKEN" >"$BIN/sus$i.txt" &
		pids+=($!); i=$((i + 1))
	done
	wait "${pids[@]}"
	touch "$st.stop"; wait "$SAMPLER" 2>/dev/null || true
	after=$(pg_counters)
	for i in 0 1 2; do echo "-- server $((i + 1))"; cat "$BIN/sus$i.txt"; done
	echo "-- docker stats (mẫu mỗi ~5 s)"; summarize_stats "$st"; redis_info "sau sustain"
	echo "-- postgres counters before: $before | after: $after  (xact_commit|tup_returned|blks_read)"
	rm -f "$st" "$st.stop"
}

do_batch() {
	hr "(c) /v1/check/batch, URL (server A, hit=0.1, 15 s)"
	local key; key=$(cat "$BIN/key")
	for spec in "url 100 8" "url 100 16" "url 100 32" "url 20 32" "phone 100 16"; do
		set -- $spec
		printf '%-6s batch=%-3s c=%-3s ' "$1" "$2" "$3"
		bench -url "$A" -key "$key" -file "$BIN/hits.csv" -mode batch -kind "$1" -batch "$2" -c "$3" -d 15s |
			awk '/^requests/{printf "req/s=%s ", substr($3,5)} /^items/{printf "%s ", $2} /^latency/{printf "p50=%s p99=%s max=%s ", substr($2,5), substr($4,5), substr($5,5)} /^status/{printf "%s ", $1} END{print ""}'
	done
	echo "-- URL đắt nhất (batch 100 x URL dài ~1,8 KB / 12-20 tầng / ~1.000 tầng "ultra" / homoglyph), c=16, 15 s"
	for sh in "long=1" "deep=1" "ultra=1" "homoglyph=1" "short=1"; do
		printf 'shape=%-10s ' "$sh"
		bench -url "$A" -key "$key" -file "$BIN/hits.csv" -mode batch -kind url -hit 0 -shapes "$sh" -batch 100 -c 16 -d 15s |
			awk '/^items/{printf "%s ", $2} /^latency/{printf "p50=%s p99=%s ", substr($2,5), substr($4,5)} /^status/{printf "%s ", $1} END{print ""}'
	done
}

do_ai() {
	hr "(d) check ở B,C (2 x 1.500 rps) trong lúc ghi lô 1.000 URL vào /v1/ai/verdicts ở A: 0-60 s nền, 60-120 s có ghi, 120-180 s sau"
	local key aikey; key=$(cat "$BIN/key")
	[ -x "$BIN/ai-sim" ] || go build -o "$BIN/ai-sim" ./cmd/ai-sim
	aikey=$("$BIN/ai-sim" setup -node "$A" -email admin@multi.test)
	bench -url "$B" -key "$key" -file "$BIN/hits.csv" -kind mixed -hit 0.1 -c 24 -rate 1500 -d 180s -window 20s >"$BIN/aiB.txt" &
	local pb=$!
	bench -url "$C" -key "$key" -file "$BIN/hits.csv" -kind mixed -hit 0.1 -c 24 -rate 1500 -d 180s -window 20s >"$BIN/aiC.txt" &
	local pc=$!
	local smp="$BIN/aismp.txt"; : >"$smp"
	(for _ in $(seq 1 36); do
		echo "$(date +%T) pool_in_use A=$(curl -s -H "Authorization: Bearer $METRICS_TOKEN" "$A/metrics" | awk '/^vsf_db_pool_in_use/{print $2}') B=$(curl -s -H "Authorization: Bearer $METRICS_TOKEN" "$B/metrics" | awk '/^vsf_db_pool_in_use/{print $2}') pg_active=$($PGX "select count(*) filter (where state='active'), count(*) filter (where wait_event_type='Lock'), count(*) from pg_stat_activity where datname='vsf'")" >>"$smp"
		sleep 5
	done) &
	local ps=$!
	sleep 60
	local n0; n0=$($PGX "select count(*) from ai_entries")
	bench -url "$A" -key "$aikey" -mode ai -batch 1000 -c "${AI_C:-2}" -d 60s >"$BIN/aiW.txt"
	local n1; n1=$($PGX "select count(*) from ai_entries")
	wait "$pb" "$pc" "$ps"
	echo "-- mẫu mỗi 5 s (pool_in_use theo server, pg_active|lock_wait|tổng kết nối); ghi vào A từ giây 60 tới 120"; cat "$smp"
	echo "-- check @B"; cat "$BIN/aiB.txt"; echo "-- check @C"; cat "$BIN/aiC.txt"
	echo "-- writer @A (lô 1.000 URL)"; cat "$BIN/aiW.txt"; echo "ai_entries: $n0 -> $n1"
	for u in "$A" "$B" "$C"; do
		curl -s -H "Authorization: Bearer $METRICS_TOKEN" "$u/metrics" | grep -E '^vsf_filter_(delta|rebuild)' | sed "s#^#$u #" | head -4
	done
}

code() { curl -s -o /dev/null -w '%{http_code}' "$@"; }

do_limits() {
	hr "bảo vệ đầu vào (server A)"
	local key aikey t; key=$(cat "$BIN/key"); t="$BIN/limits.tmp"
	[ -x "$BIN/ai-sim" ] || go build -o "$BIN/ai-sim" ./cmd/ai-sim
	aikey=$("$BIN/ai-sim" setup -node "$A" -email admin@multi.test)
	local H=(-H "X-API-Key: $key" -H 'Content-Type: application/json')
	local u2048 u2049 big
	u2048=$(python -c "print('https://a.test/' + 'x'*(2048-len('https://a.test/')))")
	u2049=$(python -c "print('https://a.test/' + 'x'*(2049-len('https://a.test/')))")
	echo "GET url dài 2048 B                       -> $(code "${H[@]}" "$A/v1/check?type=url&value=$u2048")  (mong đợi 200)"
	echo "GET url dài 2049 B                       -> $(code "${H[@]}" "$A/v1/check?type=url&value=$u2049")  (mong đợi 400)"
	echo "GET url 1.000 tầng path (~2 KB)          -> $(code "${H[@]}" "$A/v1/check?type=url&value=https://a.test$(python -c "print('/a'*1000)")")  (mong đợi 400 hoặc 200, không 5xx)"
	echo "GET query 100 KB                         -> $(python -c "print('x'*100000)" >"$t"; code "${H[@]}" -G --data-urlencode "value@$t" "$A/v1/check?type=url")  (mong đợi 400)"
	python -c "print('x'*1500000)" >"$t"
	cat >"$BIN/big431.py" <<'PY'
import socket, sys
h, p = sys.argv[1].split(":")
s = socket.create_connection((h, int(p)))
s.sendall(b"GET /v1/check?type=url&value=" + b"x" * 1500000 + b" HTTP/1.1\r\nHost: a\r\n\r\n")
print(s.recv(64).split(b" ")[1].decode())
PY
	echo "GET query 1,5 MB (vượt MaxHeaderBytes)   -> $(python "$BIN/big431.py" "${A#http://}")  (mong đợi 431)"
	python - "$t" <<'EOF'
import json, sys
open(sys.argv[1], "w").write(json.dumps({"items": [{"type": "url", "value": "https://a.test/" + "y" * 2000}] * 100}))
EOF
	echo "POST batch 100 URL 2 KB (~200 KB)        -> $(code "${H[@]}" --data-binary @"$t" "$A/v1/check/batch")  (mong đợi 200)"
	python - "$t" <<'EOF'
import json, sys
open(sys.argv[1], "w").write(json.dumps({"items": [{"type": "url", "value": "https://a.test/x"}] * 101}))
EOF
	echo "POST batch 101 mục                       -> $(code "${H[@]}" --data-binary @"$t" "$A/v1/check/batch")  (mong đợi 400)"
	python - "$t" <<'EOF'
import json, sys
open(sys.argv[1], "w").write(json.dumps({"items": [{"type": "url", "value": "https://a.test/x"}] * 100, "pad": "z" * 1100000}))
EOF
	echo "POST batch body 1,1 MB                   -> $(code "${H[@]}" --data-binary @"$t" "$A/v1/check/batch")  (mong đợi 4xx; nay trả 400 thay vì 413)"
	echo "POST batch body {} / rỗng / không phải JSON -> $(code "${H[@]}" -d '{}' "$A/v1/check/batch") / $(code "${H[@]}" -d '' "$A/v1/check/batch") / $(code "${H[@]}" -d 'xx' "$A/v1/check/batch")  (mong đợi 400)"
	python - "$t" <<'EOF'
import json, sys
open(sys.argv[1], "w").write(json.dumps({"items": [{"url": "https://b%d.example-ai.test/x" % i, "verdict": "scam", "confidence": .9} for i in range(1001)]}))
EOF
	echo "POST ai/verdicts 1.001 mục (trần 1.000)  -> $(code -H "X-API-Key: $aikey" -H 'Content-Type: application/json' --data-binary @"$t" "$A/v1/ai/verdicts")  (mong đợi 4xx)"
	python -c "print('{\"items\":[{\"url\":\"a.test\",\"verdict\":\"scam\",\"confidence\":0.9,\"reason\":\"' + 'r'*9000000 + '\"}]}')" >"$t"
	echo "POST ai/verdicts body 9 MB (trần 8 MiB)  -> $(code -H "X-API-Key: $aikey" -H 'Content-Type: application/json' --data-binary @"$t" "$A/v1/ai/verdicts")  (mong đợi 413)"
	echo "POST ai/verdicts bằng key chỉ scope check -> $(code "${H[@]}" -d '{"items":[]}' "$A/v1/ai/verdicts")  (mong đợi 403)"
	echo "check bằng key sai / thiếu key           -> $(code -H 'X-API-Key: vsf_00000000_00000000000000000000000000000000' "$A/v1/check?type=url&value=a.test") / $(code "$A/v1/check?type=url&value=a.test")  (mong đợi 401)"
	rm -f "$t"

	hr "rate limit & quota theo key (key mới: rps_limit=100, quota 20000/ngày; sửa trực tiếp trong DB trước lần dùng đầu)"
	local k2; k2=$(newkey)
	$PGX "update api_keys set rps_limit=100, daily_quota=20000 where id=(select max(id) from api_keys)" >/dev/null
	echo "-- 32 kết nối chạy hết tốc độ trong 6 s vào A (mong đợi ~100 rps trả 200, phần còn lại 429, KHÔNG có 5xx)"
	bench -url "$A" -key "$k2" -file "$BIN/hits.csv" -kind url -c 32 -d 6s | grep -E '^(requests|latency|status)'
	echo "-- cùng key vào B và C cùng lúc (giới hạn dùng chung qua Redis: tổng vẫn ~100 rps)"
	(bench -url "$B" -key "$k2" -kind url -c 16 -d 6s | grep -E '^status' | sed 's/^/B /') &
	bench -url "$C" -key "$k2" -kind url -c 16 -d 6s | grep -E '^status' | sed 's/^/C /'; wait
	echo "-- batch 100 mục với rps_limit=100 (burst=100): lô đầu qua, rồi chờ nạp lại"
	bench -url "$A" -key "$k2" -mode batch -kind url -batch 100 -c 4 -d 5s | grep -E '^(items|status)'
	echo "-- vượt quota ngày (20000): Retry-After phải là 3600"
	$PGX "update api_keys set rps_limit=100000, daily_quota=300 where id=(select max(id) from api_keys)" >/dev/null
	sleep 31 # cache key 30 s
	for _ in $(seq 1 305); do curl -s -o /dev/null -H "X-API-Key: $k2" "$A/v1/check?type=url&value=https%3A%2F%2Fq.test%2F"; done
	curl -s -D - -o /dev/null -H "X-API-Key: $k2" "$A/v1/check?type=url&value=https%3A%2F%2Fq.test%2F" | grep -iE '^(HTTP|retry-after)'

	hr "flood key sai (32 kết nối, 6 s, mỗi request một key lạ có prefix khác nhau)"
	bench -url "$A" -key x -rand-key -kind url -c 32 -d 6s | grep -E '^(requests|latency|status)'
	echo "-- sau flood, key thật vẫn dùng được: $(code -H "X-API-Key: $key" "$A/v1/check?type=url&value=a.test")"
}

do_clean() { $COMPOSE --profile replica down --volumes --remove-orphans; docker image rm "$SERVER_IMAGE" 2>/dev/null || true; rm -rf "$BIN"; }

case "$cmd" in
up) do_up ;;
capacity) do_capacity ;;
sustain) do_sustain ;;
batch) do_batch ;;
ai) do_ai ;;
limits) do_limits ;;
redis-tune) redis_tune ;;
clean) do_clean ;;
all)
	exec > >(tee "$LOG") 2>&1
	echo "# Tải URL 100M request/ngày — $(date -u +%FT%TZ)"
	do_up; do_capacity; do_sustain; do_batch; do_ai; do_limits
	echo; echo "log: $LOG"
	;;
*) sed -n '2,15p' "$0"; exit 2 ;;
esac
