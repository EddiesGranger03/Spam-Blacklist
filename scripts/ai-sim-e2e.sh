#!/usr/bin/env bash
# Kiểm chứng đường AI từ đầu đến cuối bằng HTTP thật: dựng stack (deploy/docker-compose.multi.yml, project riêng
# "vsfaisim", cổng 82xx khác multi-test.sh), tạo key scope check+ai_write qua admin, chạy cmd/ai-sim với
# cmd/ai-sim/testdata/urls.txt ở server A, rồi check từng URL ở server C:
#   - URL bị đánh độc phải bị chặn; URL sạch / nghi ngờ không bị chặn; URL homoglyph phải có lookalike_of;
#   - /admin/ai đếm đúng số thông báo ("AI đã thêm" = số created, "AI nghi ngờ" = số needs_review);
#   - chạy lại cùng dữ liệu: không tạo/sửa gì (idempotent).
# Log: docs/data/ai-sim-e2e-<time>.txt. Dọn dẹp: xóa container + volume (KEEP=1 để giữ stack).
#
#   scripts/ai-sim-e2e.sh
#   KEEP=1 scripts/ai-sim-e2e.sh
set -euo pipefail

cd "$(dirname "$0")/.."

export SERVER_IMAGE="${SERVER_IMAGE:-vsf-server:multi}"
export METRICS_TOKEN="${METRICS_TOKEN:-multi-metrics-token-0123}"
export FILTER_SNAPSHOT_POLL="${FILTER_SNAPSHOT_POLL:-5s}"
export MULTI_PORT_A="${MULTI_PORT_A:-8211}" MULTI_PORT_B="${MULTI_PORT_B:-8212}" MULTI_PORT_C="${MULTI_PORT_C:-8213}"
export MULTI_PG_PORT="${MULTI_PG_PORT:-5556}" MULTI_REDIS_PORT="${MULTI_REDIS_PORT:-6402}"
A="http://127.0.0.1:$MULTI_PORT_A"
B="http://127.0.0.1:$MULTI_PORT_B"
C="http://127.0.0.1:$MULTI_PORT_C"
COMPOSE="docker compose -p vsfaisim -f deploy/docker-compose.multi.yml"
BIN="${BIN:-.multi-bin}"
DATA=cmd/ai-sim/testdata/urls.txt
stamp=$(date +%Y%m%d-%H%M%S)
LOG="docs/data/ai-sim-e2e-$stamp.txt"
mkdir -p docs/data "$BIN"
exec > >(tee "$LOG") 2>&1

cleanup() {
	if [ -z "${KEEP:-}" ]; then
		$COMPOSE down --volumes --remove-orphans >/dev/null 2>&1 || true
		rm -f "$BIN/ai-sim" "$BIN/ai-sim-results.jsonl" "$BIN/ai-sim-results2.jsonl"
	fi
}
trap cleanup EXIT

wait_ready() {
	for u in "$@"; do
		ok=
		for _ in $(seq 1 120); do curl -fs "$u/readyz" >/dev/null 2>&1 && ok=1 && break; sleep 1; done
		[ -n "$ok" ] || { echo "FAIL: $u not ready"; exit 1; }
	done
}

echo "== build ai-sim"
go build -o "$BIN/ai-sim" ./cmd/ai-sim
SIM="$BIN/ai-sim"

echo "== up stack ($(date +%T))"
$COMPOSE up -d --build postgres redis
$COMPOSE up -d --build server-a
wait_ready "$A"
$COMPOSE up -d server-b server-c
wait_ready "$A" "$B" "$C"

echo "== create key (scopes check+ai_write)"
KEY=$("$SIM" setup -node "$A" -email admin@multi.test)
echo "key created (prefix ${KEY:0:12}...)"

urls=$(grep -vc '^\s*\(#\|$\)' "$DATA")
echo "== run ai-sim: $urls URLs -> $A"
t0=$SECONDS
"$SIM" run -in "$DATA" -url "$A" -key "$KEY" -batch 50 -rps 0 -out "$BIN/ai-sim-results.jsonl" | tee "$BIN/ai-sim-run1.txt"
echo "elapsed: $((SECONDS - t0)) s"

echo "== verify on other server ($C) + /admin/ai on $A"
"$SIM" verify -check-node "$C" -key "$KEY" -in "$DATA" -results "$BIN/ai-sim-results.jsonl" -admin-node "$A" -email admin@multi.test

echo "== replay the same input (must be idempotent)"
"$SIM" run -in "$DATA" -url "$B" -key "$KEY" -batch 50 -rps 0 -out "$BIN/ai-sim-results2.jsonl" | tee "$BIN/ai-sim-run2.txt"
grep -q 'created=0 updated=0' "$BIN/ai-sim-run2.txt" || { echo "FAIL: replay created/updated something"; exit 1; }

echo "== an unknown key must be rejected (401/403)"
code=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$A/v1/ai/verdicts" -H 'Content-Type: application/json' \
	-H 'X-API-Key: vsf_00000000_00000000000000000000000000000000' -d '{"items":[{"url":"x.test","verdict":"scam","confidence":0.9}]}')
[ "$code" = 401 ] || [ "$code" = 403 ] || { echo "FAIL: bogus key got $code"; exit 1; }
echo "bogus key -> HTTP $code (ok)"

echo "== PASS ($LOG)"
