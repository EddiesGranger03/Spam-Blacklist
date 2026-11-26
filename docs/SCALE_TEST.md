# Kiểm chứng quy mô và sự cố: filter, snapshot, đồng bộ giữa các pod

Tài liệu này tóm tắt **số đo thật** của cơ chế filter mới và các lỗi đã tìm ra khi kiểm chứng. Vận hành xem [RUNBOOK.md](RUNBOOK.md); quyết định thiết kế còn mở xem [adr/](adr/). Log gốc của những con số được trích nằm ở [data/](data/).

## 1. Điều kiện đo

- **Máy:** Windows 11, Intel i5-13450HX, 11,8 GB RAM (lúc đo chỉ trống ~0,2–3 GB). Postgres 16 và Redis 7 chạy trong Docker **trên cùng máy**, `fsync=off`.
- **Hệ quả:** thời gian liên quan tới mạng và đĩa (quét bảng, tải snapshot, Pub/Sub) **lạc quan hơn production**. Thời gian CPU (dựng filter) và số byte thì sát thực tế.
- **Dữ liệu:** bảng `blacklist_entries` thật (32 partition), hash phân bố đều, 2% WHITELIST, sinh bằng SQL. Từ 30M trở lên dùng seed "lean" (cột mã hóa 1 byte) để vừa ổ đĩa.
- **Đo thật** = có log trong `docs/data/`. **Ngoại suy** = tính từ số đo thật, có ghi cách tính.

## 2. Kết quả chính

### 2.1 Filter: binary fuse thay Bloom (đo thật ở 1M, 10M, 30M, 60M)

| | Binary fuse (mới) | Bloom cũ |
|---|---|---|
| RAM thường trực | **1,13 B/số** (113 MB ở 100M, ngoại suy) | 1,25 B/số |
| Tỉ lệ báo nhầm "có thể có" (FPR) | **0,39%** | 0,82% |
| Tra cứu | 6–107 ns | 24–95 ns |
| Âm tính giả (số có thật bị báo "không có") | **0** | 0 |

FPR giảm một nửa, nghĩa là số request phải xuống DB xác nhận giảm một nửa. Cái giá: RAM tạm lúc dựng khoảng 40 B/số (xem 2.3).

### 2.2 Khởi động và deploy (đo thật ở 10M, 30M, 60M)

| Kịch bản | Thời gian tới ready | Dòng đọc từ bảng |
|---|---|---|
| Cách cũ: mỗi pod tự quét bảng (10M) | 13,6 s | 10 triệu |
| **Pod mới từ snapshot** (10M / 30M / 60M) | **0,17 s / 0,55 s / 0,92 s** | **0** |
| 3 pod deploy cùng lúc, đã có snapshot (10M) | cả ba trong 298 ms | **0** |
| 3 pod deploy cùng lúc, chưa có snapshot (10M) | ~12,5 s | đúng **1** lần quét (leader), không phải 3 |

### 2.3 Giới hạn của leader (đo thật tới 60M, ngoại suy phần còn lại)

| | 10M | 30M | 60M | 100M | 300M |
|---|---|---|---|---|---|
| Leader quét + dựng | 12,8 s | 41 s | 78,5 s | ngoại suy ≥ 2 phút | |
| RAM đỉnh của leader | 433 MB | 1,2 GB | 2,4 GB | **~4,2 GB** (ngoại suy) | ~12 GB |
| Snapshot | 10,5 MB | 31,6 MB | 63,1 MB | ~111 MB | ~320 MB |

- **60M là mức lớn nhất máy dev dựng được.** Giới hạn nằm ở RAM của leader, không phải Postgres: bảng 100M (14 GB) vẫn quét được với tốc độ 1,25 triệu dòng/s.
- Hệ số 40–43 B/số lặp lại ở cả 10M, 30M và 60M, nên ngoại suy là đáng tin.
- Pod thường không bị giới hạn này: chỉ pod đang làm leader cần nhiều RAM, và chỉ trong lúc dựng.

### 2.4 Ảnh hưởng của lần quét bảng mỗi giờ (đo thật ở 29M, có tải)

- Trong 2–3 phút leader quét: p99 check tăng từ **~10 ms lên 14–37 ms** (đỉnh 98 ms), thông lượng giảm 30–45% ở các cửa sổ xấu. Không lỗi 5xx, không tăng kết nối.
- Postgres chịu khoảng 1 core và ~37 MB/s đọc đĩa trong lúc quét.
- Ngoại suy 100M: quét 6–11 phút mỗi giờ. **Đây là lý do có [ADR 0001](adr/0001-sharded-filter-incremental-snapshot.md)** (bỏ quét định kỳ).
- Log: [leader-build-load-30M.txt](data/leader-build-load-30M.txt), [build-60M.txt](data/build-60M.txt), [scan-100M.txt](data/scan-100M.txt).

### 2.5 Đồng bộ giữa các pod (đo thật, 3 server thật qua HTTP)

| Thao tác ở server A → server khác thấy | p50 | p99 |
|---|---|---|
| Tạo entry BLACKLIST | 3,6 ms | 9,6 ms |
| BLACKLIST → WHITELIST (gỡ) | 3,6 ms | 6,9 ms |
| Sửa số điện thoại | 5,2 ms | 10,2 ms |
| Không có Redis (poll 1 s) | ~1 s | ~1 s |

- Rolling restart 3 server: 306–496 probe trên các server còn lại mỗi lượt, **0 sai, 0 lỗi**.
- Tắt leader đột ngột: server khác lên làm leader sau 0,25 s; server bị tắt quay lại sau ~2 s và thấy cả thay đổi xảy ra lúc nó tắt.
- Log: [multi-node.txt](data/multi-node.txt).

### 2.6 Sự cố (đo thật)

| Sự cố | Kết quả |
|---|---|
| Kill leader giữa lúc ghi snapshot | Rollback sạch, pod sau đó dùng bản cũ, ready sau 156 ms, 0 dòng đọc |
| Snapshot mới nhất hỏng (3 kiểu) | Không bao giờ được dùng; lùi về bản cũ còn tốt trong 178 ms; không còn bản tốt thì leader dựng lại ngay (~11 s) |
| Redis đóng kết nối | Ghi vẫn thành công; các pod chuyển sang poll 1 s và hội tụ trong ≤ 1 s; Redis về thì subscribe lại sau ~2 s |
| **Redis treo 60 s** (`docker pause`) | p99 check **3–5 ms**, 10–14 nghìn rps, 0 lỗi; ghi entry p99 107 ms. Log: [redis-freeze.txt](data/redis-freeze.txt) |
| Message Pub/Sub bị mất | Poll an toàn bắt được đúng sau 1 chu kỳ (mặc định 30 s) |
| Replica trễ 0–5 s (`READ_DATABASE_URL`) | **0/45 âm tính giả** ở mọi mức; số mới thấy trong 5–35 ms. Gỡ/WHITELIST trễ bằng độ trễ replica (an toàn). Log: [replica-lag.txt](data/replica-lag.txt) |
| Import 1,5M dòng giữa hai lần snapshot | Có dựng sớm: FPR **0,48%** (không có: 4,07%; import 6M không dựng sớm từng lên 68%). Log: [import-early-rebuild.txt](data/import-early-rebuild.txt) |
| Cache API key hết hạn dưới tải (32 client × 3 server, 75 s) | **3.061.272 request, 0 lần 429**. Log: [apikey-bench.txt](data/apikey-bench.txt) |

## 3. Lỗi đã tìm ra và đã sửa

Mỗi lỗi đều có test tái hiện (fail trước khi sửa, pass sau khi sửa).

| # | Mức | Lỗi | Cách sửa |
|---|---|---|---|
| F1 | Cao | Leader lưu snapshot lỗi thì quét lại bảng liên tục, không chờ | Giữ filter đã dựng trong RAM, chỉ thử lưu lại; chờ tăng dần (`FILTER_RETRY_BASE`/`MAX`) |
| F2 | Trung bình | Snapshot mới nhất hỏng thì không lùi về bản cũ | Thử từ mới tới cũ, đánh dấu bản hỏng (`corrupt`) |
| F3 | Trung bình | Snapshot hỏng làm pod mới chờ tới ~1 giờ | Pod yêu cầu leader dựng ngay (`filter_rebuild_requests`), nhiều pod hỏi vẫn chỉ dựng 1 lần |
| F4 | Thấp | Không có metric hay health cho snapshot | 10 metric `vsf_filter_*`, mục `snapshot` trong `/readyz` |
| F5 | **Nghiêm trọng** | Khóa leader trùng khóa nhật ký kiểm toán: đăng nhập và mọi thao tác ghi ở admin treo | Đổi khóa leader sang 727276; test bảo đảm mọi khóa khác nhau |
| F6 | **Nghiêm trọng** (khi dùng replica) | Ghi ở A, hỏi B ngay có thể trả "an toàn" sai tới 30 s | Feed thử lại tới khi replica bắt kịp; checker hỏi primary và không cache kết quả âm trong lúc đó |
| F7 | Thấp | Nhiều pod cùng khởi động trên DB trống thì một pod thoát | Tạo admin đầu tiên trùng thì coi như đã có |
| F8 | Thấp | Key hợp lệ nhận 429 khi cache key hết hạn dưới tải | Gộp các lần tra trùng nhau (single-flight); jitter TTL chỉ rút ngắn |
| F9 | **Nghiêm trọng** | Redis treo làm mọi request check mất 5 s (go-redis mặc định bỏ qua timeout của context) | Timeout 100 ms mỗi thao tác Redis, circuit breaker, Pub/Sub dùng kết nối riêng |
| F10 | Trung bình | Import lớn làm lớp delta quá tải, FPR lên tới 68% | Leader dựng snapshot sớm khi delta ≥ 70% (`FILTER_DELTA_REBUILD_RATIO`) |
| G1 | **Nghiêm trọng** | Sau khi xoay `DATA_PEPPER`, pod dùng snapshot hash cũ: **mọi số BLACKLIST bị báo an toàn** (tái hiện 40/40) | Snapshot mang dấu `domain_id` của pepper; pod chỉ dùng snapshot khớp; `RotatePepper` xóa snapshot cũ |

Ngoài ra có bộ kiểm tra tính đúng đắn chạy nền (`internal/verify`): mỗi phút lấy mẫu số BLACKLIST trong DB và kiểm filter có báo "có" không; một lần báo nhầm là log ERROR và tăng metric `vsf_filter_verify_false_negative_total`.

## 4. Chưa kiểm chứng / còn mở

- **Dựng filter ở 100M+**: máy dev không đủ RAM; cần máy ≥ 16 GB.
- **Nhiều máy thật** và mạng thật: mới chạy nhiều process trên một máy (code đã sẵn sàng, xem mục 5).
- **Leader quét bảng mỗi giờ** và **RAM leader tăng theo số lượng**: chờ duyệt [ADR 0001](adr/0001-sharded-filter-incremental-snapshot.md).
- **Chính sách khi không pod nào có filter**: chờ duyệt [ADR 0002](adr/0002-degraded-mode-policy.md).
- Một pod bị lỗi RAM có thể đánh dấu nhầm snapshot tốt là hỏng (hậu quả: cả cụm lùi về bản cũ rồi dựng lại; không sai kết quả).
- Gỡ/WHITELIST qua replica mất ~0,6 s ngay cả khi replica không trễ; nguyên nhân chưa rõ, không ảnh hưởng tính đúng.

## 5. Cách chạy lại

```bash
# Quy mô + sự cố, trong một process (Postgres/Redis riêng: deploy/docker-compose.scale.yml)
scripts/scale-test.sh                 # filter + khởi động + deploy + chaos (10M dòng)
scripts/scale-test.sh filter          # chỉ bench filter, không cần DB
scripts/scale-test.sh import          # import lớn giữa hai lần snapshot
SCALE_LEAN=1 SCALE_BIG_N=30000000 go test -tags scale -run TestScaleBig -v -timeout 3h ./internal/scaletest

# Tải URL 100M request/ngày (mục 6): dựng stack, seed 1M entry, đo năng lực, batch, AI, giới hạn đầu vào
scripts/url-load-test.sh all          # ~25 phút; từng phần: up | capacity | sustain | batch | ai | limits | clean

# 3 server thật qua HTTP (deploy/docker-compose.multi.yml)
scripts/multi-test.sh                 # lan truyền, rolling restart, kill leader
scripts/multi-test.sh redis-freeze    # Redis treo 60 s dưới tải
DELAYS="0s 1s 2s" scripts/multi-test.sh replica-lag
scripts/multi-test.sh clean
```

Các test nặng nằm sau build tag `scale`, nên `go test ./...` thông thường không chạy chúng.

**Chạy trên nhiều máy thật:** trên mỗi máy chỉ chạy một server (`docker compose -f deploy/docker-compose.multi.yml up -d --no-deps server-a`) với `DATABASE_URL`, `READ_DATABASE_URL` (tùy chọn), `REDIS_ADDR` trỏ tới Postgres/Redis dùng chung; `DATA_KEY`, `DATA_PEPPER`, `SESSION_SECRET` phải giống nhau trên mọi máy. Rồi từ một máy bất kỳ:

```bash
go run ./cmd/multitest -nodes http://m1:8080,http://m2:8080,http://m3:8080 -metrics-token "$METRICS_TOKEN" -scenarios propagation
# thêm rolling/leader khi điều khiển được từ xa:
#   -services m1,m2,m3 -scenarios propagation,rolling,leader \
#   -restart-cmd 'ssh {name} sudo systemctl restart vsf' -kill-cmd 'ssh {name} sudo systemctl kill -s KILL vsf'
```

## 6. Tải URL 100M request/ngày

Mục tiêu: 100M request/ngày ≈ 1.160 rps trung bình, cao điểm thiết kế 6.000 rps, p99 check URL < 10 ms như SĐT. Log: [url-load-100M.txt](data/url-load-100M.txt). Chạy lại: `scripts/url-load-test.sh all`.

**Điều kiện đo.** Stack mục 5 (3 server × 384 MB, `PG_MAX_CONNS=16`, Postgres 16 `fsync=off`, Redis 7) trong Docker 16 CPU; **bench chạy chung máy** nên CPU bị tranh (rps là cận dưới của server) còn độ trễ lạc quan (loopback, không TLS, không RTT mạng, PG cùng máy). Dữ liệu: **1,05M entry** (250k SĐT + 804k URL: 40% domain, 40% prefix 3 tầng, 20% exact có query; kèm ~86k entry do AI ghi ở phần 6.4). Tải sinh bằng `cmd/bench -kind url|mixed` (trộn URL ngắn, subdomain, 12–20 tầng, ~1,8 KB, homoglyph, query; tỉ lệ trúng blacklist `-hit`), `-rate` (giữ rps cố định), `-window` (p99 theo cửa sổ), `-mode ai` (lô 1.000 URL vào `/v1/ai/verdicts`); seed bằng `cmd/gencsv -url-shapes` + import admin (1M dòng ~1 phút). Mọi lượt dùng `hit=0.1` đều (10% request trúng một entry ngẫu nhiên trong 1M): **khắc nghiệt hơn** lưu lượng thật, vì ~10% request xuống DB và cache gần như lạnh.

### 6.1 Năng lực một server, p99 < 10 ms (đo thật, server A, 8 s/bước)

| Loại | rps tối đa với p99 < 10 ms | Ghi chú |
|---|---|---|
| SĐT, hit 0,1 | **~18.900** (p99 8,4 ms) | c=64; c=128: 20.300 rps nhưng p99 15,6 ms |
| URL, hit 0,1 đều | **~10.200** (p99 9,0 ms) | c=32; c=64: 12.400 rps, p99 14,7 ms |
| URL, hit 0,1 zipf (khóa nóng) | ~11.700 (p99 7,9 ms) | c=32; cache hit 27% |
| URL, hit 0,5 (nửa xuống DB) | ~7.000 (p99 10,8 ms) | c=32; DB chiếm 50% request |

URL chậm hơn SĐT ~45% (nhiều khóa ứng viên, tới 88/URL; 12% xuống DB so với 10%). Chi phí CPU: **~0,45 ms/request** (server dùng ~0,93 core ở 2.000 rps) ≈ 2.100 rps/core lúc 100% CPU.

### 6.2 Ổn định 6.000 rps trong 5 phút (đo thật, 3 server × 2.000 rps, 50% URL/50% SĐT, hit 0,1)

| p50 | p95 | p99 | max | Lỗi | CPU server | RAM server | CPU Postgres | CPU Redis | Xuống DB | Cache hit |
|---|---|---|---|---|---|---|---|---|---|---|
| 1,05 ms | ~3 ms | **6,3–6,4 ms** (mọi cửa sổ 60 s) | 95 ms | **0 / 1,8M** | ~0,93 core | ≤ 63 MB | 0,58 core | 0,41 core | 9–10% | 11–20% |

### 6.3 `/v1/check/batch` với URL (đo thật, server A, 15 s)

| Lô | Mục/s | p99 theo lô | Ghi chú |
|---|---|---|---|
| 100 URL, c=8 | **38.900** | 35 ms | c=16: 40.300 (p99 70 ms); c=32: 41.500 (p99 140 ms): thêm kết nối chỉ tăng độ trễ |
| 20 URL, c=32 | 32.500 | 39 ms | |
| 100 SĐT, c=16 | 126.000 | 24 ms | URL chậm hơn ~3× vì 10% mục xuống DB |
| 100 URL ngắn không trúng | 223.000 | 14 ms | trần CPU của đường Bloom-âm |
| 100 URL homoglyph | 207.000 | 16 ms | phát hiện lookalike tốn ≤ 7% (trong nhiễu) |
| 100 URL ~1,8 KB / 12–20 tầng / ~1.000 tầng | 23.000 / 29.000 / **14.000** | 69 / 73 / **153** ms | **đắt gấp 8–16×** URL ngắn (xem 6.5) |

### 6.4 Ghi AI đồng thời (đo thật; check ở B và C mỗi bên 1.500 rps; ghi lô 1.000 URL ở A, c=2, 60 s)

| | p99 check lúc nền | p99 check lúc đang ghi (cửa sổ 20 s) | Lỗi |
|---|---|---|---|
| Lần 1 | 2,2–2,7 ms | **55–86 ms** (max 1,8 s) | 0 |
| Lần 2 | 2,2–2,6 ms | 5 ms → **314–336 ms** (max 3 s) → 7 ms | **2 × HTTP 500** ở B (`lookup: timeout`, 3 s) |

Ghi AI chỉ đạt **~510–660 mục/s** (lô 1.000 mất p50 2,2 s; 2–3 trong 34–42 lô quá 10 s). Trong lúc ghi, pool Postgres của B chạm **16/16** (`PG_MAX_CONNS`) và Postgres có 5–6 kết nối chờ `Lock`. Nên ghi AI bằng 1 luồng, hoặc tách pool (6.6). **Đã tách pool (U3): đo lại ở 6.6.1, p99 lúc ghi 5–8 ms, 0 lỗi.**

### 6.5 Bảo vệ đầu vào (đo thật)

| Trường hợp | Kết quả |
|---|---|
| URL 2048 B / 2049 B | 200 / 400 |
| URL ~2 KB gồm 1.000 tầng path | 200 (chấp nhận; xem chi phí dưới) |
| Query 100 KB / 1,5 MB | 400 / **431** |
| Batch 101 mục, JSON sai/rỗng | 400 |
| Batch body 1,1 MB | ~~400~~ → **413** (đã sửa U7) |
| Batch 100 × URL 2 KB (~200 KB) | 200 |
| AI 1.001 mục / body 9 MB / key chỉ scope check | 400 / 413 / 403 |
| Key sai hoặc thiếu | 401 |
| Key `rps_limit=100`, 32 kết nối chạy hết tốc độ | 699 × 200 + 74.117 × 429 trong 6 s (~117 rps gồm burst), **0 × 5xx** |
| Cùng key vào B và C đồng thời | 317 + 299 × 200 (~100 rps tổng: giới hạn dùng chung qua Redis) |
| Batch 100 với `rps_limit=100` | 5 lô qua (100 mục/s), còn lại 429 |
| Vượt `daily_quota` | 429, `Retry-After: 3600` |
| Flood key lạ (mỗi request một prefix) | 79 × 401 rồi 69.098 × 429 (giới hạn tra DB theo IP); key thật vẫn dùng được |

**Request đắt bất thường:** không có đường nào đắt vô hạn, nhưng rate limit đếm **mục**, không đếm chi phí. 1 URL ~1.000 tầng tốn gấp ~16× URL ngắn (batch 14k so với 223k mục/s; đơn lẻ 5.600 so với 14.000 rps), URL ~1,8 KB gấp ~10×. Một key có `rps_limit=R` có thể đốt CPU gấp ~16× so với R URL ngắn.

### 6.6 Điểm nghẽn, đề xuất và trạng thái sửa

| # | Mức | Điểm nghẽn | Vị trí | Đề xuất |
|---|---|---|---|---|
| U1 ✅ | **Cao** | Redis trong compose giới hạn 128 MB **không có `maxmemory`**: cache check đầy rồi **bị OOM-kill** (`oom=true`, exit 137) sau ~16 phút ở ~12k rps; trước khi chết p99 tăng 6 → 42 ms. Sau đó server fail-open: **rate limit và quota tắt hẳn** (key `rps_limit=100` nhận 13.500 rps, 0 lần 429) | `deploy/docker-compose.multi.yml:111`, `internal/apikey/apikey.go:310` | `maxmemory` + `allkeys-lru` (~340 B/khóa cache; 6.000 rps × 10% DB × TTL 10 phút ≈ 360k khóa ≈ 120 MB → cấp ≥ 256 MB). **Đã sửa:** mọi compose có `--maxmemory ${REDIS_MAXMEMORY:-256mb} --maxmemory-policy allkeys-lru`; server cảnh báo lúc khởi động (`vsf_redis_eviction_configured`); RUNBOOK 14.1. Tái hiện: container 64 MB, cũ → OOM-kill exit 137; mới → evict 333k khóa, sống ở 46,8 MB. Trần cục bộ khi Redis chết: U2 |
| U2 ✅ | Cao (≥ 14k rps) | Mỗi request check gọi 1 Lua rate limit lên Redis (đơn luồng): bão hòa ~14.600 rps toàn cụm | `internal/apikey/apikey.go` | **Đã sửa (local token lease):** mỗi pod thuê trước lô L = min(rps_limit/10, 50) token bằng 1 lệnh, tiêu trong RAM; quota trừ cùng lệnh, không vượt. Lệnh Redis/request 1 (2 nếu có quota) → **~0,02 (~51×)**; benchmark 20,9k → 102k ops/s (không quota), 10,5k → 36,8k (có quota). 4 pod × 1,5 s vào key 1000 rps: nhận 2.500 (cận 2.702). Redis lỗi: fail-open có trần cục bộ rps_limit/pod. Sai số: trong cửa sổ W nhận ≤ burst + rps·W + L × số pod. Trần hệ thống cần đo lại |
| U3 ✅ | Cao | Ghi AI và check dùng chung pool Postgres: lúc ghi, pool B 16/16, check hết 3 s → 500; p99 check ×25–150 | `internal/store/store.go:70`, `internal/checker/checker.go:208` (timeout 3 s), `internal/handler/api_ai.go:286-294` (4 worker/lô) | **Đã sửa:** pool riêng `AI_PG_MAX_CONNS` (mặc định 4, `store.WithOwnPool`); deadline theo từng mục AI + ngân sách lô 40 s (`status=retry`). Lúc ghi, p99 check ở B/C: **59–61 ms + 1×500 mỗi bên → 5,2–8,1 ms, 0×500**; ghi AI 816 → 1.132 mục/s (xem 6.6.1). Chưa hạ timeout DB của check |
| U4 ✅ (tùy chọn) | Trung bình | Mọi lần ghi lấy `pg_advisory_xact_lock` toàn cục của chuỗi audit: ghi tuần tự | `internal/store/auditchain.go` `lockAuditShard` | **Đã sửa:** chuỗi audit chia thành `AUDIT_CHAIN_SHARDS` chuỗi độc lập, mỗi chuỗi một khóa (migration 010, cột `chain_shard`); verify kiểm từng chuỗi, sửa/xóa/chèn vẫn bị phát hiện. 16 writer: 1 chuỗi 86–107 mục/s (14,5 kết nối chờ khóa) → 16 chuỗi **717–1.042 mục/s** (0 chờ). Mặc định 1 (như cũ); bật theo RUNBOOK mục 14 |
| U5 ✅ | Trung bình | Chi phí URL không bị giới hạn theo độ sâu/độ dài (gấp 10–16×) | `internal/normalize/url.go:65` (chỉ giới hạn 2048 B) | **Đã sửa:** rate limit/quota trừ theo chi phí `1 + (tầng−4)/2 + (label−4)/2 + (len−256)/256`, trần 16 (README). URL thường/SĐT = 1. Key `rps_limit=100` trong 6 s: URL ngắn 699, 12–20 tầng 120, ~1.000 tầng 38 lần 200 |
| U6 ✅ | Thấp | `CheckBatch` mở tới 16 goroutine mỗi request, không có trần toàn cục; thêm kết nối batch chỉ tăng p99 (35 → 140 ms) | `checker.go:361-380` | **Đã sửa:** semaphore toàn pod `CHECK_BATCH_WORKERS` (mặc định 4 × GOMAXPROCS, ≥ 16), giữ thứ tự. Batch 100 URL c=8/16/32: 38,9k/40,3k/41,5k mục/s p99 35/70/140 ms → **49,5k/51,4k/52,6k, p99 25,7/45,9/80,2 ms** |
| U7 ✅ | Thấp | Body batch > 1 MiB trả 400 thay vì 413 | `internal/handler/api.go:157,167` | **Đã sửa:** 413 (test `TestCheckBatchBodyTooLarge`; đo thật 1,1 MB → 413) |
| U8 | Giả thuyết | Khóa cache chứa epoch: mỗi lần ghi đổi epoch nên ghi liên tục (AI) làm cache lạnh. Chưa đo riêng | `checker.go:190-194` | Đo `vsf_check_layer_total{layer="cache"}` lúc ghi |

#### 6.6.1 Đo lại sau khi sửa (log: [url-load-fixes-U1-U7.txt](data/url-load-fixes-U1-U7.txt))

Cùng stack, cùng máy, đo đối chứng trong cùng phiên (`AI_PG_MAX_CONNS=0` là "trước"). Bench chạy chung máy, và trong lúc đo
có session khác chạy Postgres test riêng: đây là số so sánh tương đối, không phải số tuyệt đối.

| Kịch bản `ai` (check B, C mỗi bên 1.500 rps; ghi lô 1.000 ở A, c=2) | p99 nền | p99 lúc ghi (cửa sổ 20 s) | Lỗi check | Ghi AI |
|---|---|---|---|---|
| Trước: dùng chung pool (`AI_PG_MAX_CONNS=0`) | 5,3–10,3 ms | **59–61 ms** (max 3,0 s) | **1 × 500** ở B, 1 ở C | 816 mục/s, lô p50 2,3 s |
| Sau: pool riêng 4 kết nối | 3,7–10,6 ms | **5,2–8,1 ms** (max 1,3 s) | **0** | 1.132 mục/s, lô p50 1,7 s |

Pool A khi dùng chung lên 7–9/16 và Postgres có 5–6 kết nối chờ `Lock:advisory`. Với pool riêng, số giao dịch AI đồng thời
toàn cụm bị chặn ở 4, nên tranh khóa audit giảm (1–2 chờ `Lock`) và ghi nhanh hơn.

**Pool của B 16/16 là do đâu?** Lấy mẫu `pg_stat_activity` mỗi 3 s: không phải ghi AI và không phải `FindMatchesPrimary`
(`vsf_check_negative_not_cached` = 0). Đó là chính truy vấn check `FindMatches` của B và C chờ **`IO:DataFileRead`**, ngay
**sau** đợt ghi (lúc 10:11:18–25, 16 truy vấn mỗi pod). Postgres có `shared_buffers` 128 MB, DB 673 MB, container 1 GiB đã
dùng ~830 MiB: các trang ghi mới đẩy index của bảng entry ra khỏi page cache, nên tra cứu phải đọc đĩa. Code không sửa
được việc này. Production cần cấp RAM Postgres ≥ working set (`shared_buffers` ~25% RAM, `effective_cache_size`), và
cân nhắc hạ timeout DB của check (3 s) để thất bại nhanh (chưa làm, đổi độ trễ lấy lỗi).

| `sustain` 3 × 2.000 rps, 50% URL/50% SĐT, 150 s | p50 | p95 | p99 | max | Lỗi | CPU server |
|---|---|---|---|---|---|---|
| Mốc cũ 6.2 (300 s) | 1,05 ms | ~3 ms | 6,3–6,4 ms | 95 ms | 0 | ~0,93 core |
| Sau sửa, ngay sau restart (cache lạnh) | 1,30–1,36 ms | 13,3 ms | 25,0–25,3 ms | 385 ms | **0 / 900k** | ~0,60 core |
| Sau sửa, đã ấm | **0,54 ms** | 4,8 ms | 13–18 ms (cửa sổ cuối 36–38 ms) | 126 ms | **0 / 900k** | ~0,58 core |
| Sau sửa, `hit=0` (không xuống DB), 60 s | 0,52 ms | 1,55 ms | **4,3–4,4 ms** | 22 ms | 0 | |

Đường check (CPU, Redis, U5/U6) **không thoái lui**: p50 và CPU tốt hơn, và không xuống DB thì p99 4,4 ms. Đuôi p99 cao hơn
mốc cũ chỉ xuất hiện ở các request xuống DB. DB lúc này lớn hơn (thêm 119k entry AI, audit, change_log) và đọc đĩa nhiều hơn
(490 so với 335 `blks_read`/s). Max 126 ms trùng thời điểm trên cả 3 server, nên là sự kiện chung của Postgres hoặc máy
(checkpoint, tranh CPU). Kết luận này **có bằng chứng tương quan, chưa tách riêng** (chưa đo lại trên DB mới seed).
Redis 256 MB: dùng 76–100 MB, `evicted_keys=0`, CPU Redis 0,11 core (trước 0,41: nhờ token lease của U2).

### 6.7 Bảng năng lực (ngoại suy tuyến tính từ 6.1–6.2; **chưa đo ở 20.000 rps**)

Giả định: pod 2 vCPU; để giữ p99 < 10 ms chỉ chạy ≤ 60% CPU ≈ **1.250 rps/vCPU** (đo: 2.100 rps/core ở 100% CPU với hit 0,1 khắc nghiệt); thêm 1 pod dự phòng (N+1). Bench chung máy làm số CPU **bi quan** (tranh CPU, WSL2) nhưng độ trễ **lạc quan** (không TLS, không mạng, PG/Redis cùng máy): nên cấp dư ~30% rồi đo lại trên hạ tầng thật.

| Tải | Pod server (2 vCPU) | Redis | Postgres (≤ 12% request xuống DB) |
|---|---|---|---|
| 1.160 rps (trung bình) | 2 (1 đủ tải, 1 dự phòng) | 1 nhỏ (~0,08 core) | 1, ~0,1 core |
| 6.000 rps (cao điểm) | **4** (đo thật: 3 pod chạy 2.000 rps/pod, p99 6,4 ms, 0,93 core/pod) | 1 × 256 MB, ~0,41 core | 1 primary ≥ 2 vCPU (đo 0,58 core) |
| 20.000 rps | **9** | **Vượt trần Redis đơn luồng (~14.600 rps)**: cần U2 hoặc cluster | ~2 core; nên thêm replica đọc (`READ_DATABASE_URL`) |

Cấu hình khuyến nghị: `PG_MAX_CONNS=16` đủ cho check (pool_in_use ≤ 1 ở 6.000 rps), **tổng** `PG_MAX_CONNS × số pod ≤ max_connections − dự phòng` (4 pod × 16 = 64); ghi AI dùng pool riêng `AI_PG_MAX_CONNS` (mặc định 4), nên tổng mỗi pod = 16 + 4. `CACHE_TTL` giữ 10 phút (cache chỉ giúp khi có khóa nóng: zipf 27% so với 0,7% đều). `rps_limit` của key khách tính theo **mục/giây** (đặt `max_batch=100` nếu dùng batch); `RATE_LIMIT_RPS` mặc định áp cho key chưa đặt; `daily_quota` ≈ 100M chia theo số khách.

### 6.8 Chưa kiểm chứng

- Chưa đo 20.000 rps thật, nhiều máy, TLS, mạng thật; chưa đo DB 100M entry (chỉ 1,05M, bảng nằm gọn trong RAM Postgres) hay Postgres cache lạnh.
- 50% SĐT/50% URL với `hit=0,1` là kịch bản xấu, chưa có phân bố lưu lượng thật; cache hit thực tế sẽ khác.
- `-rate` của bench dùng `time.Sleep` (Windows, độ phân giải thô) và đo độ trễ từ lúc gửi (không bù coordinated omission): p99 vài ms có thể thấp hơn thực tế.
- Nguyên nhân 2 lỗi 500 và độ trễ tăng lúc ghi AI (6.4) mới có bằng chứng tương quan (pool 16/16, `Lock` wait), chưa tách riêng U3, U4, U8.
