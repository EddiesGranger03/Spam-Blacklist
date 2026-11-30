#!/usr/bin/env bash
# Chạy cmd/bench theo các cửa sổ ngắn liên tiếp và ghi mỗi cửa sổ một dòng CSV (kèm thời điểm bắt đầu/kết thúc), để đối
# chiếu p50/p99 với một sự kiện xảy ra giữa chừng (leader dựng snapshot, Redis bị đóng băng, ...). Dùng trong docs/SCALE_TEST.md mục 11.
#
#   scripts/risk-bench-windows.sh <url> <api-key> <hits.csv> <số cửa sổ> <giây mỗi cửa sổ> <concurrency> <out.csv> [nhãn]
#
# Cần bench đã build: go build -o "$BENCH" ./cmd/bench (mặc định tìm $BENCH hoặc ./bench.exe, ./bench).
set -euo pipefail

url=$1 key=$2 hits=$3 n=$4 secs=$5 conc=$6 out=$7 label=${8:-window}
bench=${BENCH:-}
if [ -z "$bench" ]; then
	for c in ./bench.exe ./bench; do [ -x "$c" ] && bench=$c && break; done
fi
[ -n "$bench" ] || { echo "set BENCH to the cmd/bench binary" >&2; exit 2; }

[ -s "$out" ] || echo "label,start_epoch,end_epoch,requests,rps,p50,p95,p99,max,status" >"$out"

for _ in $(seq 1 "$n"); do
	s=$(date +%s.%N | cut -c1-14)
	r=$("$bench" -url "$url" -key "$key" -file "$hits" -c "$conc" -d "${secs}s" -hit 0.1 2>&1 || true)
	e=$(date +%s.%N | cut -c1-14)
	req=$(echo "$r" | sed -n 's/.*requests=\([0-9]*\).*/\1/p')
	rps=$(echo "$r" | sed -n 's/.*rps=\([0-9]*\).*/\1/p')
	p50=$(echo "$r" | sed -n 's/.*p50=\([^ ]*\) .*/\1/p')
	p95=$(echo "$r" | sed -n 's/.*p95=\([^ ]*\) .*/\1/p')
	p99=$(echo "$r" | sed -n 's/.*p99=\([^ ]*\) .*/\1/p')
	mx=$(echo "$r" | sed -n 's/.*max=\([^ ]*\)$/\1/p')
	st=$(echo "$r" | sed -n 's/^status=\(.*\)/\1/p' | sed 's/;blacklisted.*//' | tr ' ' ';')
	echo "$label,$s,$e,$req,$rps,$p50,$p95,$p99,$mx,$st" | tee -a "$out"
done
