# VSF – Spam Blacklist (số điện thoại + URL)

Backend Go quản lý danh sách SĐT/URL có nguy cơ spam, có **Admin Portal** (HTMX) và **Check API**
tối ưu cho hàng trăm triệu bản ghi (filter 3 lớp trong RAM + snapshot trong Postgres + Redis + PostgreSQL partition).

## Chạy nhanh (development)

### 1. Khởi động Postgres + Redis + Kafka

```bash
docker compose -f deploy/docker-compose.yml up -d
```

### 2. Khởi chạy server

**Trên Windows (PowerShell):**
```powershell
$env:SESSION_SECRET = "dev-secret-not-for-production-0123456789"
$env:BOOTSTRAP_ADMIN_EMAIL = "admin@example.com"
$env:BOOTSTRAP_ADMIN_PASSWORD = "ChangeMe-12345"
$env:REDIS_ADDR = "localhost:6379"
$env:HTTP_ADDR = "127.0.0.1:8090"          # đổi nếu cổng 8080 đang bận
go run ./cmd/server
```

**Trên Linux / macOS (Bash):**
```bash
export SESSION_SECRET=dev-secret-not-for-production-0123456789
export BOOTSTRAP_ADMIN_EMAIL=admin@example.com
export BOOTSTRAP_ADMIN_PASSWORD='ChangeMe-12345'
export REDIS_ADDR=localhost:6379
export HTTP_ADDR=127.0.0.1:8090          # đổi nếu cổng 8080 đang bận
go run ./cmd/server
```

Mở `http://127.0.0.1:8090/admin/login` → đăng nhập bằng tài khoản bootstrap ở trên.
Vào **API keys** để tạo khóa rồi gọi:
     
```bash
curl -H "X-API-Key: vsf_xxxxxxxx_..." "http://127.0.0.1:8090/v1/check?type=phone&value=0901234567"
curl -H "X-API-Key: ..." -H 'Content-Type: application/json' \
     -d '{"items":[{"type":"phone","value":"0901234567"},{"type":"url","value":"http://evil.com/x"}]}' \
     http://127.0.0.1:8090/v1/check/batch
```

Dev nhanh không cần key (chỉ khi bind localhost): `AUTH_DISABLED=true`.

### Rate limit và quota tính theo chi phí (`/v1/check`, `/v1/check/batch`)

Bucket theo key nằm trên Redis, dùng chung mọi instance. Mỗi instance thuê trước một lô L = min(rps_limit/10, 50) token bằng một lệnh rồi tiêu trong RAM (key có rps_limit < 10 hỏi Redis mỗi request), nên mỗi request chỉ tốn ~0,02 lệnh Redis. Quota ngày trừ cùng lệnh, không vượt. Sai số: trong mọi cửa sổ W, số được nhận ≤ burst + rps_limit·W + L × số instance. Redis lỗi: fail-open nhưng có trần cục bộ rps_limit mỗi instance, bỏ qua quota.

`rps_limit`, burst và `daily_quota` của key đếm **đơn vị chi phí**, không đếm số mục. SĐT, giá trị không phải URL và URL
thường tốn **1** đơn vị như trước. Chỉ URL sâu, nhiều label hoặc dài mới tốn hơn, vì chúng tốn CPU gấp 8–16 lần
(docs/SCALE_TEST.md 6.3, U5):

```
cost(url) = 1 + max(0, tầng_path − 4) / 2 + max(0, label_host − 4) / 2 + max(0, độ_dài − 256) / 256   (chia nguyên, trần 16)
```

Công thức tính trên chuỗi gửi lên, trước khi chuẩn hóa: `\` và `%2f` cũng được đếm như `/`. Ví dụ: `https://shop.example.com/a/b/c/d?x=1` = 1;
URL 16 tầng = 7; URL ~1,8 KB có 8 tầng = 8; URL ~2 KB có 1.000 tầng = 16 (trần). Một batch tốn tổng chi phí các mục,
kẹp ở cỡ xô `max(rps_limit, max_batch)` để lô hợp lệ không bị 429 mãi mãi. Theo dõi: `vsf_api_cost_units_total{endpoint}`
so với `vsf_api_items_total{endpoint}`. `/v1/ai/verdicts` vẫn tính mỗi mục 1 đơn vị.

Batch: body tối đa 1 MiB (vượt trả **413**), tối đa 100 mục. Mỗi request chạy ≤ 16 mục song song, và cả pod chạy ≤
`CHECK_BATCH_WORKERS` mục cùng lúc (mặc định 4 × số CPU).

### Khớp URL: domain / prefix / exact

| match_type | Ví dụ entry | Chặn | Không chặn |
|---|---|---|---|
| `domain` (mặc định) | `luadao.com` | mọi path/query/port của `luadao.com` và mọi subdomain `*.luadao.com` | `notluadao.com`, `luadao.com.vn` |
| `prefix` | `goodsite.com/uploads/evil` | path đó và mọi path con (`/uploads/evil/a.exe`), với mọi query và port | `/uploads/evilx`, `/uploads`, phần còn lại của domain, subdomain khác |
| `exact` không query | `goodsite.com/uploads/evil.exe` | đúng path đó với **mọi** query (`?download=1`) | path con, path anh em |
| `exact` có query | `shop.com/item?id=5` | đúng bộ query đó (bỏ `utm_*`/`fbclid`/..., không phân biệt thứ tự tham số) | thiếu/khác/thêm tham số thật (`?id=5&x=1`) |

Trước khi so khớp, cả entry lẫn URL check đều qua cùng một chuẩn hóa (`normalize.ParseURL`), nên các biến thể sau **không lách được**:
`http`/`https`, `http:/`, `//host`, `\`, hoa/thường (host và path), `www.`, dấu chấm cuối host, IDN/punycode/full-width/`。`,
host percent-encoded (`%6cuadao.com`), IPv4 kiểu cũ (`2130706433`, `0x7f.1`), IPv6 viết khác, userinfo (`user@`), port 80/443
(kể cả `0443`), `#fragment`, `//`, `/./`, `/../`, `%xx` của ký tự thường, `;jsessionid`, tab/xuống dòng trong URL,
`%` lẻ, URL không scheme có `://` trong query. Ngoài dạng chuẩn, check còn thử thêm các **khóa mở rộng**: host không port
(entry không port chặn cả `:8080`), path coi `%2F` là `/` (server như nginx giải mã `%2F`), và exact không query.

**Khóa mở rộng chỉ dùng để chặn (BLACKLIST)**. WHITELIST chỉ thắng khi khớp đúng URL đã chuẩn hóa: exact đúng bộ query,
prefix/domain trên chính host:port đó. Nếu URL có `%2F`, prefix/exact WHITELIST còn phải khớp cả khi coi `%2F` là `/`.
Ví dụ: whitelist exact `site.com/redirect` + blacklist domain `site.com` thì `site.com/redirect` được cho qua, còn
`site.com/redirect?to=evil.com`, `site.com:8080/redirect` và `site.com/safe/a%2F..%2F..%2Fevil` (khi có whitelist prefix
`site.com/safe`) vẫn **bị chặn**. Trường hợp khớp khóa gốc thì WHITELIST cụ thể vẫn thắng BLACKLIST như trước.

Giới hạn (an toàn, xem `normalize.pathDepth`): entry `prefix` tối đa **16 tầng** path, entry `domain` tối đa **10 nhãn** trước
tên miền đăng ký; check sinh đủ các tầng đó cho mọi URL dù sâu đến đâu, nên không entry hợp lệ nào bị sót, và một URL 2048 ký tự
chỉ sinh ≤ 19 khóa thay vì ~1000. Admin form: để "mặc định" với giá trị có path/query thì hệ thống đề xuất `prefix`/`exact` để
xác nhận chứ không lưu thành domain. Đo trên máy dev (HTTP thật + Postgres + HMAC, cache tắt): p99 ~2 ms SĐT, ~3–4 ms URL
16 tầng/2048 ký tự khi xuống DB, ~1,5 ms khi sạch (`VSF_LATENCY=1 go test ./internal/handler -run TestURLCheckLatencyReport -v`).

### Tín hiệu domain giả (lookalike, chỉ type `url`)

Với URL, response có thêm hai trường **tùy chọn** (omitempty: không có tín hiệu thì JSON y như trước):

| Trường | Ý nghĩa |
|---|---|
| `lookalike_of` | domain được bảo vệ mà host nhìn giống, vd `gmail.com` cho `gmаil.com` (chữ "а" Cyrillic). Rỗng với `mixed_script` |
| `lookalike_reason` | `confusable` (cả domain hoặc label thương hiệu cùng skeleton Unicode: `gmаil.com`, `g00gle.com`, `rnomo.vn`, `gmаil.net`), `combo` (một phần tách theo `-` là bản giả: `login-gmаil.com`), `subdomain` (domain bảo vệ nằm ở subdomain: `gmail.com.evil.net`), `mixed_script` (label trộn Latin + Cyrillic/Greek... nhưng không giống domain nào) |

```json
{"type":"url","input":"https://gmаil.com/login","normalized":"xn--gmil-63d.com/login","blacklisted":false,
 "whitelisted":false,"lookalike_of":"gmail.com","lookalike_reason":"confusable"}
```

Đây chỉ là **tín hiệu**: không đổi `blacklisted`/`whitelisted`, không chặn; hiển thị cảnh báo là việc của frontend. URL khớp
WHITELIST thì không có tín hiệu (admin đã xác nhận domain). Domain thật và subdomain của nó (`mail.google.com`), IP, số điện
thoại không bao giờ có tín hiệu. Thuật toán tất định (UTS #39 confusables, không dùng AI), tốn ~0,1–0,5 µs/URL ASCII và
~0,5–1,5 µs/URL IDN. Danh sách bảo vệ mặc định (~250 domain VN + toàn cầu) ở `internal/lookalike/data/protected.txt`;
thêm domain riêng qua `LOOKALIKE_PROTECTED_FILE`. Có thêm `м т ь к κ` (ngoài confusables.txt) và `1` thay `i` (`1nstagram.com`). Đo trên Tranco top 1M: 3 domain bị gắn cờ. Chi tiết vận hành: [docs/RUNBOOK.md](docs/RUNBOOK.md) mục 12.

### API cho service AI (`POST /v1/ai/verdicts`)

Hợp đồng cho team AI: gửi kết quả đánh giá URL (phân tích chuỗi URL) để ghi **thẳng** vào blacklist dùng chung; admin
kiểm soát sau trên trang **/admin/ai**. Đường check (`/v1/check`) không chậm đi: endpoint này không thêm truy vấn hay khóa
nào vào đường check; entry mới tới mọi server qua `change_log` + Redis Pub/Sub như khi admin thêm (đo: server khác thấy bị
chặn ~2–4 ms sau khi request trả về).

**Quyền.** Key phải có scope `ai_write` (admin cấp ở trang *API keys*, ô "Quyền"; chỉ role `admin`). Key cũ có scope
`check` (mặc định, giữ nguyên hành vi); key chỉ có `ai_write` không gọi được `/v1/check`. Đổi scope có hiệu lực ngay trên
server xử lý thao tác, tối đa 30 giây trên server khác (cache key). Gửi key bằng `X-API-Key` hoặc `Authorization: Bearer`.

**Request** (`Content-Type: application/json`, trường lạ bị từ chối):

```json
{"items": [
  {"url": "https://vietcombank-xacminh.com", "verdict": "phishing", "confidence": 0.97,
   "reason": "giả mạo ngân hàng, tên miền mới đăng ký", "model": "url-clf-v3", "external_id": "job42-0001"},
  {"url": "goodsite.com/uploads/evil.exe", "verdict": "malware", "confidence": 0.81},
  {"url": "shop.example/pay?id=5", "match_type": "exact", "verdict": "scam", "confidence": 0.66},
  {"url": "news.example.com", "verdict": "safe", "confidence": 0.99}
]}
```

| Trường | Bắt buộc | Ý nghĩa |
|---|---|---|
| `url` | có | URL (có/không scheme). Chuẩn hóa bằng đúng luật của form admin (`normalize.NormalizeEntry`); chỉ nhận URL, không nhận số điện thoại |
| `match_type` | không | `domain` / `prefix` / `exact`. Mặc định suy từ URL như form admin: có query → `exact`; có path hoặc port → `prefix` (chặn path đó và path con, **không** chặn cả domain); chỉ host → `domain` |
| `verdict` | có | `scam`, `phishing`, `malware`, `spam` (độc hại → ghi BLACKLIST, category = verdict); `suspicious` (không chặn, báo admin); `safe` (không xóa gì) |
| `confidence` | có | 0–1. `risk_score` của entry = `round(confidence × 100)` |
| `reason` | không | ≤ 1000 byte UTF-8; lưu (mã hóa) trong ghi chú entry và thông báo admin |
| `model` | không | ≤ 100 byte |
| `external_id` | không | ≤ 128 ký tự ASCII in được, định danh **một** kết quả phía AI: gửi lại cùng `external_id` = phát lại, server trả `skipped` / `duplicate_external_id` |

**Response 200** (luôn có kết quả từng mục, cùng thứ tự với `items`):

```json
{"results": [
  {"index":0,"status":"created","entry_id":812,"match_type":"domain","value":"vietcombank-xacminh.com","external_id":"job42-0001"},
  {"index":1,"status":"skipped","reason":"admin_owned (AI suggests malware, admin notified)","entry_id":77,"match_type":"prefix","value":"goodsite.com/uploads/evil.exe"},
  {"index":2,"status":"created","entry_id":813,"match_type":"exact","value":"shop.example/pay?id=5"},
  {"index":3,"status":"skipped","reason":"recorded_safe","match_type":"domain","value":"news.example.com"}
 ],
 "summary": {"created":2,"skipped":2}}
```

| `status` | Khi nào |
|---|---|
| `created` | tạo entry BLACKLIST mới (`source` = `created_by` = `ai:<tên key>`) |
| `updated` | entry do chính AI tạo và từ đó **chưa ai sửa**: đổi category/risk theo verdict mới |
| `skipped` | không ghi gì; `reason`: `unchanged`, `duplicate_external_id (...)`, `duplicate_in_batch (...)`, `admin_owned (...)`, `admin_modified (...)`, `whitelisted (...)`, `admin_removed`, `safe_but_listed (...)`, `recorded_safe`, `needs_review (...)`, `already_listed (...)` |
| `invalid` | mục sai (URL không hợp lệ, verdict lạ, thiếu/sai confidence, quá dài): sửa rồi gửi lại mục đó |
| `error` | lỗi tạm phía server cho riêng mục này: gửi lại (an toàn, idempotent) |
| `retry` | **chưa xử lý**: client hủy request, hoặc lô chạy quá ngân sách 40 s của server (vd Postgres chậm). Chưa ghi gì, gửi lại mục này. Mỗi mục có deadline riêng 10 s; mục đã bắt đầu thì luôn chạy xong |

**Ngữ nghĩa "admin thắng AI"** (bất biến, có test end-to-end):
1. Entry do admin tạo, sửa, import hay đổi status **không bao giờ** bị AI ghi đè. AI đề xuất category khác → chỉ tạo thông báo "AI đề xuất khác".
2. Entry **WHITELIST** không bao giờ bị AI lật thành BLACKLIST (chỉ thông báo).
3. Entry AI đã thêm rồi bị gỡ (trang AI hoặc trang Blacklist) thì AI **không thêm lại**.
4. `safe` không xóa gì; URL đang bị chặn mà AI bảo safe → thông báo để admin quyết định.
5. Idempotent theo (`match_type`, giá trị đã chuẩn hóa) và `external_id`: gửi lại cùng lô không tạo/sửa gì, không ghi thêm audit.

**Mã lỗi (cả lô)**: `400` JSON sai / trường lạ / lô rỗng / quá cỡ lô · `401` thiếu hoặc sai key · `403` key thu hồi, hết hạn,
hoặc **thiếu scope `ai_write`** · `413` body quá `AI_MAX_BODY_BYTES` · `429` rate limit / quota ngày (`Retry-After`) ·
`503` DB tạm lỗi, chưa ghi gì: gửi lại cả lô.

**Giới hạn**: mỗi mục tính 1 đơn vị rate limit/quota (như `/v1/check/batch`). Cỡ lô tối đa = `min(AI_MAX_BATCH,
max(rps_limit, max_batch))` của key: muốn gửi lô 1000 mục thì admin đặt "Cỡ batch tối đa" của key = 1000 (key có
`ai_write` được đặt tới `AI_MAX_BATCH`). Lô 1000 mục mất ~2 s trên Postgres `fsync=off`, ~13 s với `fsync=on` (mỗi mục độc
hại là một transaction + audit + Pub/Sub, `AI_WRITE_WORKERS` mục song song). Ghi AI dùng pool Postgres **riêng**
(`AI_PG_MAX_CONNS`, mặc định 4), nên không bao giờ chiếm kết nối của đường check. Body tối đa `AI_MAX_BODY_BYTES` (8 MiB). Vận hành: [docs/RUNBOOK.md](docs/RUNBOOK.md) mục 13.

### Sơ loại URL và hàng đợi cho bộ phận AI (`GET /v1/ai/queue`)

Bật bằng `URL_RISK_ENABLED=true` (mặc định **tắt**). Server không phải AI: nó chấm điểm **chuỗi URL** theo luật
([`internal/urlrisk`](internal/urlrisk/urlrisk.go)) để chỉ cảnh báo và chuyển cho bộ phận AI những link đáng xem.

**1. Trên đường check** (chỉ URL **không khớp** entry nào): response có thêm trường tùy chọn, **không đổi** kết quả chặn:

```json
{"blacklisted": false, "risk": {"level": "dangerous", "score": 0.84, "reasons": ["brand_in_subdomain:shopee.vn(+0.55)", "scam_keywords:nhanqua(+0.30)"]}}
```

`level`: `dangerous` (điểm ≥ 0,60) hoặc `suspicious` (≥ 0,25). Không có trường `risk` = **không thấy dấu hiệu**, không
có nghĩa là an toàn. Domain được bảo vệ (Google, ngân hàng…) không bị chấm, trừ nơi người dùng tự đăng nội dung
(`sites.google.com`, `*.web.app`, `*.github.io`…). Chi phí thêm dưới vài µs mỗi URL, không I/O.

**2. Hàng đợi** (ghi ở nền, không làm check chờ): URL nguy hiểm, nghi ngờ và một mẫu nhỏ URL không có dấu hiệu
(`URL_REVIEW_SAMPLE_RATE`, để đo chỗ luật bỏ sót). URL đã có trong blacklist/whitelist không được đưa vào. Một link
chỉ một dòng, kèm `hits`. **Giá trị tham số được che trước khi lưu** (`?token=***`); giá trị là một link thì giữ tên
miền (`?url=link:evil.example`). Đoạn path **không** được che.

**3. Bộ phận AI kéo** (API key có scope `ai_write`; mỗi lần gọi tính 1 đơn vị rate limit):

```bash
curl -H "X-API-Key: $KEY" "http://127.0.0.1:8080/v1/ai/queue?limit=100"   # limit 1..500, mặc định 100
```

```json
{"lease_seconds": 900, "items": [{"queue_id": 42, "url": "evil.example/p?token=***", "block_target": "evil.example/p",
  "block_match_type": "exact", "level": "dangerous", "score": 0.84, "reasons": ["..."], "hits": 17,
  "first_seen_at": "...", "last_seen_at": "..."}]}
```

`level` còn có thể là `sample` (mẫu không có dấu hiệu). Thứ tự: nguy hiểm trước, điểm cao trước. Mục đã giao không
giao lại trong `lease_seconds`; hết hạn mà chưa trả lời thì giao lại, tối đa 5 lần. Nhiều worker kéo cùng lúc không
nhận trùng.

**4. Trả kết quả** qua `POST /v1/ai/verdicts`, mỗi mục gửi **`queue_id`** thay cho `url`:

```json
{"items": [{"queue_id": 42, "verdict": "phishing", "confidence": 0.97, "reason": "..."}]}
```

Server chặn `block_target` (đường dẫn, **bỏ qua tham số**), vì URL đã che không khớp link thật nào. `url`/`match_type`
gửi kèm bị bỏ qua. Mọi luật "admin thắng AI" ở trên vẫn áp dụng. Domain được bảo vệ và trang gốc của dịch vụ dùng
chung **không bị AI chặn tự động**: kết quả trả `skipped needs_review` và admin được báo. `queue_id` không còn (hết
hạn) -> `invalid`.

### Kafka: nhật ký request và kênh trao đổi với bộ phận AI

Đặt `KAFKA_BROKERS` để bật. Không đặt thì server chạy y như trước (không cần Kafka).

```
User ── /v1/check ──> server ── Bloom/cache/DB ──> response NGAY (không chờ Kafka, không chờ AI)
                        │ sau khi đã trả response
                        ├─> check.requests ──────> consumer của server ──> Postgres (check_requests, giữ 7 ngày)
                        └─> url.review.requests ─> bộ phận AI
bộ phận AI ── url.review.verdicts ──> consumer của server: kiểm tra (admin thắng AI, không lật WHITELIST, chống trùng)
                                        ──> Postgres ──> filter mọi server (như admin thêm)
                                        ──> url.review.results (báo AI từng kết luận đã ghi / bỏ qua / sai)
```

**Nhật ký request (`REQUEST_LOG_ENABLED=true`).** Mỗi mục của `/v1/check` và `/v1/check/batch` (kể cả mục không hợp lệ)
thành một dòng bảng `check_requests`: thời điểm, key, loại, kết quả (`blacklisted`/`whitelisted`/`clean`/`invalid`),
entry khớp, mức cảnh báo, lookalike. **Giá trị không bao giờ ở dạng rõ** trên Kafka hay trong DB: được niêm phong như
entry (URL che giá trị tham số trước), kèm `value_blind` để tìm mọi lượt check của cùng một giá trị. Đường check chỉ
đẩy sự kiện vào bộ đệm RAM (`REQUEST_LOG_BUFFER`); niêm phong và gửi Kafka chạy ở nền. Kafka chết hoặc chậm: check vẫn
chạy, sự kiện (đã niêm phong) được ghi tạm ra đĩa (`REQUEST_LOG_SPOOL_DIR`, tối đa `REQUEST_LOG_SPOOL_MAX_MB`) và tự gửi
lại khi Kafka lên (đo: Kafka dừng 40 s ở 3.000 rps, 210.037/210.037 lượt check vào DB, không mất). Bảng chia theo ngày (UTC); ngày quá `REQUEST_LOG_RETENTION_DAYS` bị xóa nguyên bảng mỗi giờ.

**Xác thực.** Kafka bắt buộc đăng nhập (SASL/SCRAM-SHA-512) và TLS; mỗi bên một tài khoản với đúng quyền của mình
(ACL, "không có quyền thì cấm"): `vsf-server` ghi/đọc các topic của server; `vsf-ai` **chỉ** đọc `url.review.requests`,
`url.review.results` và ghi `url.review.verdicts`, không đọc được nhật ký request, không gửi được link giả. Bản dev
(`deploy/docker-compose.yml` + `deploy/kafka/`) dựng sẵn tài khoản, topic và ACL; `start.bat` tự tạo mật khẩu và chứng
chỉ dev. Có test với Kafka thật cho từng quyền (`internal/aibus/auth_test.go`).

**AI qua Kafka (`AI_TRANSPORT=kafka`).** Bộ phận AI chỉ có quyền trên Kafka, không có API hay kết nối DB nào của mình.
Khi bật, `GET /v1/ai/queue` và `POST /v1/ai/verdicts` trả **410**. Cần một API key scope `ai_write` làm danh tính
của AI (`AI_KAFKA_API_KEY_ID`): tên key là người tạo entry (`ai:<tên>`); admin **thu hồi key là cắt quyền ghi ngay**.

| Topic | Ai ghi | Ai đọc | Tin |
|---|---|---|---|
| `url.review.requests` | server | AI | `{"url":"evil.example/p?token=***","block_target":"evil.example/p","block_match_type":"exact","level":"dangerous","score":0.84,"reasons":[...],"hits":3,"seen_at":"...","review_token":"..."}` |
| `url.review.verdicts` | AI | server | như một mục của `POST /v1/ai/verdicts` (`url`, `match_type`, `verdict`, `confidence`, `reason`, `model`, `external_id`) và `review_token` |
| `url.review.results` | server | AI | như một kết quả của `POST /v1/ai/verdicts` (`status`, `reason`, `entry_id`, `match_type`, `value`, `external_id`) và `review_token`, `verdict_partition`, `verdict_offset` |

Kết luận cho một tin của `url.review.requests` phải gửi `url` = `block_target`, `match_type` = `block_match_type` và
`review_token` **nguyên như đã nhận**: token là HMAC của server, sai một ký tự thì kết luận bị từ chối (`invalid`),
nên AI không đổi được thứ bị chặn (ví dụ từ một trang thành cả `google.com`). Kết luận không có token (URL AI tự tìm)
vẫn được nhận như `POST /v1/ai/verdicts`. Một link đã gửi cho AI không gửi lại trong `URL_REVIEW_TTL` (mỗi pod).

Đảm bảo: consumer chỉ commit offset **sau** khi đã ghi DB và đã gửi kết quả; DB lỗi thì lô được xử lý lại sau backoff
(at-least-once). Ghi lại một kết luận là idempotent (theo `external_id` và theo (match_type, giá trị)), nên tin bị giao
lại không tạo entry thứ hai. Tin không đọc được (JSON sai, trường lạ) trả kết quả `invalid`, không chặn hàng đợi.

**Chuyển từ HTTP sang Kafka** (không làm hỏng gì đang chạy): (1) deploy với `AI_TRANSPORT=http` (mặc định) và
`KAFKA_BROKERS`; (2) thử bằng `ai-sim kafka`; (3) đặt `AI_TRANSPORT=kafka` + `AI_KAFKA_API_KEY_ID` rồi rolling restart;
(4) khi bộ phận AI đã chạy ổn trên Kafka, xóa hai endpoint HTTP và bảng `url_review_queue` (chưa làm). Vận hành:
[docs/RUNBOOK.md](docs/RUNBOOK.md) mục 16.

### `cmd/ai-sim`: "AI riêng" để tự thử đường AI

Công cụ CLI đóng vai service AI: chấm điểm **chuỗi URL** (không tải trang) rồi gọi `POST /v1/ai/verdicts`.

```bash
# 1. Tạo key có scope check + ai_write (qua admin; in ra đúng một dòng là key)
go run ./cmd/ai-sim setup -node http://127.0.0.1:8080 -email admin@example.com -pass '...'

# 2. Chạy: mỗi dòng một URL (file hoặc stdin); '#' là chú thích
go run ./cmd/ai-sim -in cmd/ai-sim/testdata/urls.txt -url http://127.0.0.1:8080 -key vsf_...     -batch 100 -rps 200 -out results.jsonl          # thêm -dry-run để chỉ xem verdict, không gọi server

# 3. Check từng URL ở server khác + đếm thông báo /admin/ai
go run ./cmd/ai-sim verify -check-node http://127.0.0.1:8081 -key vsf_... -results results.jsonl -admin-node http://127.0.0.1:8080
```

- `-mode heuristic` (mặc định, offline): luật minh bạch, mỗi luật cộng điểm, `score = 1 - Π(1 - w)`; `>= 0.60` → scam/phishing/malware
  (ghi blacklist), `0.25–0.60` → suspicious (chỉ báo), còn lại safe. `reason` liệt kê luật đã kích hoạt kèm trọng số.
- Chế độ AI: mỗi URL gọi model một lần (tối đa 4 lần song song); retry 2 lần với 429/5xx/lỗi mạng, hết lượt thì **rơi về
  heuristic** cho URL đó. Key chỉ đọc từ biến môi trường, không bao giờ được log.

  | `-mode` | Biến key | `-model` | Endpoint | Timeout |
  |---|---|---|---|---|
  | `claude` | `ANTHROPIC_API_KEY` | mặc định `claude-haiku-5-5` | Anthropic Messages API | 30 s |
  | `gemini` | `GEMINI_API_KEY` | mặc định `gemini-3.5-flash-lite` | `generativelanguage.googleapis.com/v1beta/openai` | 30 s |
  | `openai` | `OPENAI_API_KEY` | **bắt buộc** | `api.openai.com/v1` | 30 s |
  | `ollama` (AI local) | không cần | **bắt buộc** | `127.0.0.1:11434/v1`, đổi bằng `-ai-url` | 120 s |
  | `compat` (hãng khác) | `AI_API_KEY` (nếu cần) | **bắt buộc** | **`-ai-url` bắt buộc**, phần đứng trước `/chat/completions` | 120 s |

  - Mọi chế độ trừ `claude` dùng chung một bộ kết nối chuẩn "OpenAI chat completions" ([`compat.go`](cmd/ai-sim/compat.go)); thêm hãng mới
    = thêm một dòng trong bảng `providers`.
  - An toàn key: `-ai-url` chỉ dùng được với `ollama`/`compat` (key của hãng có sẵn không bị gửi đi nơi khác); có key thì từ chối
    `http://` tới máy khác; không đi theo redirect.
  - Đọc dòng `sources:` trong tổng kết: `heuristic` = chạy không có AI (thiếu key), `fallback` = gọi AI lỗi, tên hãng = AI đã chấm.
  - URL được gửi sang hãng AI: đừng gửi URL chứa token/thông tin cá nhân. Gói miễn phí của một số hãng dùng dữ liệu để cải thiện
    sản phẩm.

  ```bash
  export GEMINI_API_KEY=...   # PowerShell: $env:GEMINI_API_KEY = Read-Host "Gemini API key"
  echo "https://shopee-trungthuong.example/nhanqua" | go run ./cmd/ai-sim -mode gemini -url http://127.0.0.1:8080 -key vsf_...
  ```
- Client tự retry 429 (theo `Retry-After`)/5xx/lỗi mạng (an toàn vì endpoint idempotent); `external_id` = hash(URL, model) nên chạy lại
  cùng dữ liệu cho toàn `skipped` (đổi `-run-id` để gửi như kết quả mới).
- Kiểm chứng đầy đủ bằng Docker: `scripts/ai-sim-e2e.sh` (dựng 3 server + Postgres + Redis, chạy ai-sim, check ở server khác, dọn dẹp).

## Kiểm thử

```bash
# 1. Unit test (không cần DB)
go vet ./... && go test ./...

# 2. Tạo database test
docker compose -f deploy/docker-compose.yml exec postgres psql -U vsf -d vsf -c "CREATE DATABASE vsf_test"
```

**Test tích hợp (Store):**
- *Windows (PowerShell):*
  ```powershell
  $env:TEST_DATABASE_URL = "postgres://vsf:vsf@localhost:5433/vsf_test?sslmode=disable"
  go test ./internal/store/
  ```
- *Linux / macOS (Bash):*
  ```bash
  TEST_DATABASE_URL='postgres://vsf:vsf@localhost:5433/vsf_test?sslmode=disable' go test ./internal/store/
  ```
- *Cụm Postgres riêng cho test (khuyến nghị):*
  ```bash
  docker compose -f deploy/docker-compose.test.yml up -d --wait
  TEST_DATABASE_URL='postgres://vsf:vsf@localhost:5544/vsf_test?sslmode=disable' go test -count=1 -p 1 ./...
  docker compose -f deploy/docker-compose.test.yml down
  ```
  `TestChangeLogHeadAndPurge` tự bỏ qua nếu có transaction mở ở nơi khác trong cụm Postgres (đúng hành vi của `Head`, chỉ trả các dòng trước xmin của cả cụm), nên cần cụm riêng này để nó chạy chắc chắn. Chạy với `-p 1` vì các test store dùng chung database `vsf_test`.
- ⚠️ Test này **xóa sạch mọi bảng** của database được trỏ tới. Nó tự từ chối nếu tên database không kết thúc bằng `_test`. Tuyệt đối không trỏ vào database thật (`vsf`).

**End-to-End test qua HTTP (khi server đang chạy):**
```bash
BASE=http://127.0.0.1:8090 bash scripts/e2e.sh
```

## Benchmark

```bash
go run ./cmd/gencsv -n 1000000 -out data.csv          # sinh dữ liệu giả → import qua portal (Import/Export)
go run ./cmd/bench -url http://127.0.0.1:8090 -key vsf_... -file data.csv -c 64 -d 20s -hit 0.1
```

## Vận hành và đo quy mô

- [docs/RUNBOOK.md](docs/RUNBOOK.md): deploy, snapshot hỏng, Redis down, rebuild thủ công, cấu hình đồng bộ.
- [docs/SCALE_TEST.md](docs/SCALE_TEST.md): số đo filter/khởi động/chaos ở 10 triệu dòng, phần nào đo thật, phần nào ngoại suy. Chạy lại: `scripts/scale-test.sh` (test nặng, build tag `scale`, CI thường không chạy).

## Biến môi trường

| Biến | Mặc định | Ý nghĩa |
|---|---|---|
| `APP_ENV` | `development` | `production` bật các kiểm tra chặt (secret ≥ 32 ký tự, `COOKIE_SECURE=true`, cấm `AUTH_DISABLED`) |
| `HTTP_ADDR` | `127.0.0.1:8080` | địa chỉ nghe |
| `DATABASE_URL` | `postgres://vsf:vsf@localhost:5433/vsf?sslmode=disable` | Postgres primary (ghi) |
| `READ_DATABASE_URL` | (rỗng = dùng primary) | replica cho đường check + changefeed (phải dùng cùng một node) |
| `TRUSTED_PROXIES` | (rỗng) | Danh sách CIDR/IP reverse proxy, phân cách bằng dấu phẩy (vd `10.0.0.0/8,172.16.0.5`). Chỉ khi kết nối đến từ các địa chỉ này mới đọc `X-Forwarded-For` để lấy IP client (dùng cho throttle đăng nhập, audit, rate limit). Rỗng = luôn dùng địa chỉ kết nối trực tiếp. **Production bắt buộc** đặt biến này hoặc `TRUSTED_PROXIES_NONE=true`, nếu không server từ chối khởi động |
| `TRUSTED_PROXIES_NONE` | `false` | Chỉ dùng ở production: xác nhận rõ ràng là chạy không qua reverse proxy. Đặt cùng lúc với `TRUSTED_PROXIES` bị từ chối |
| `METRICS_TOKEN` | (rỗng) | Bearer token cho `/metrics`, tối thiểu 16 ký tự nếu có đặt. Rỗng = `/metrics` chỉ nhận request từ loopback (production ghi cảnh báo khi khởi động). `/readyz` chỉ hiện chi tiết lỗi cho loopback |
| `REDIS_PASSWORD` | (rỗng) | Mật khẩu Redis (docker-compose dev đặt mặc định `vsf-dev-redis`) |
| `PG_MAX_CONNS` | `32` | kích thước pool |
| `REDIS_ADDR` | (rỗng = tắt cache/quota) | Redis. **Production bắt buộc** đặt `maxmemory` (< RAM của Redis) và `maxmemory-policy allkeys-lru`, nếu không Redis bị OOM-kill dưới tải. Server cảnh báo lúc khởi động và báo `vsf_redis_eviction_configured`; xem docs/RUNBOOK.md mục 14 |
| `REDIS_MAXMEMORY` | `256mb` | chỉ cho compose trong `deploy/`: giá trị `--maxmemory` của container Redis |
| `CACHE_TTL` | `10m` | TTL cache kết quả |
| `SESSION_SECRET` | **bắt buộc** | bí mật phiên |
| `COOKIE_SECURE` | `false` | `true` khi chạy HTTPS |
| `BOOTSTRAP_ADMIN_EMAIL/PASSWORD` | – | tạo admin đầu tiên khi bảng trống (mật khẩu ≥ 10 ký tự) |
| `AUTH_DISABLED` | `false` | bỏ API key (chỉ dev + localhost) |
| `INSPECTOR_SHOW_SOURCE` | `true` ở development, `false` ở production | Live Inspector hiện mã nguồn handler trong chi tiết request |
| `INSPECTOR_API` | `true` ở development, `false` ở production | Live Inspector ghi cả request `/v1/*`; tắt để bỏ chi phí ghi trên đường check |
| `AUDIT_HMAC_KEY` | (dẫn xuất từ `SESSION_SECRET`) | Khóa HMAC nối chuỗi hash cho `audit_logs`. Nên đặt riêng, vì đổi `SESSION_SECRET` sẽ làm không xác minh được bản ghi cũ. Kiểm tra bằng `GET /admin/audit/verify` (admin) |
| `DATA_KEY` | **bắt buộc** | Bí mật ≥ 32 ký tự để mã hóa AES-256-GCM `value/note/source`. **Mất khóa = mất dữ liệu**, hãy sao lưu riêng khỏi DB |
| `DATA_PEPPER` | **bắt buộc** | Bí mật ≥ 32 ký tự, khác `DATA_KEY`, dùng cho blind index HMAC (và `value_hash`) |
| `DATA_KEY_VERSION` | `1` | Phiên bản của `DATA_KEY` hiện tại (1 đến 32767). Mỗi dòng lưu phiên bản của khóa đã mã hóa nó (`key_version`) và dùng đúng khóa đó để đọc |
| `DATA_KEY_V<n>` | – | Khóa **cũ** của phiên bản `<n>` (ví dụ `DATA_KEY_V1`), chỉ để ĐỌC dữ liệu chưa được mã hóa lại. Xem "Xoay khóa mã hóa" |
| `DEFAULT_REGION` | `VN` | mã quốc gia khi SĐT không có dấu `+` |
| `BLOOM_EXPECTED_ITEMS` | `10000000` | gợi ý dung lượng cho lần quét bảng đầu tiên (không còn là giới hạn; lớp static là binary fuse ~1,13 byte/hash) |
| `BLOOM_REBUILD_INTERVAL` | `24h` | **Không còn dùng.** Filter làm mới qua snapshot (`FILTER_SNAPSHOT_INTERVAL`) |
| `POLL_INTERVAL` | `1s` | tần suất đọc `change_log` khi **không có** Redis Pub/Sub (không cấu hình `REDIS_ADDR`, hoặc Redis đang mất): đây là độ trễ đồng bộ tối đa giữa các pod lúc đó |
| `SAFETY_POLL_INTERVAL` | `30s` | khi đang subscribe Redis: poll `change_log` thưa chừng này chỉ để bắt message Pub/Sub bị mất (cận trên độ trễ khi mất message) |
| `SYNC_CHANNEL` | `vsf:changes` | kênh Redis Pub/Sub báo thay đổi giữa các pod; đổi khi nhiều môi trường dùng chung một Redis |
| `FILTER_SNAPSHOT_INTERVAL` | `1h` | leader dựng snapshot filter mới (quét bảng một lần) mỗi chừng này; snapshot được lưu trong Postgres |
| `FILTER_SNAPSHOT_POLL` | `30s` | chu kỳ mỗi pod tìm snapshot mới và thử giành quyền leader (advisory lock `727275`) |
| `FILTER_SNAPSHOT_KEEP` | `3` | số snapshot giữ lại |
| `FILTER_BOOTSTRAP_TIMEOUT` | `10m` | pod chờ snapshot của leader quá lâu thì ghi log lỗi mỗi chừng này (vẫn chờ, `/readyz` 503) |
| `FILTER_RETRY_BASE` / `FILTER_RETRY_MAX` | `5s` / `10m` | backoff mũ (có jitter) sau lần dựng/lưu snapshot lỗi; `Save` lỗi thì chỉ thử lại Save, không quét lại bảng |
| `FILTER_SCAN_BATCH` / `FILTER_SCAN_PAUSE` | `5000` / `2ms` | số dòng mỗi trang (tối đa 5000) và thời gian nghỉ giữa các trang khi leader quét bảng (giảm tải DB) |
| `RATE_LIMIT_RPS` | `100` | giới hạn mặc định mỗi key; có `REDIS_ADDR` thì bộ đếm nằm ở Redis, dùng chung mọi instance (Redis lỗi thì cho qua), không có Redis thì đếm trong bộ nhớ từng instance |
| `LOOKALIKE_PROTECTED_FILE` | (rỗng) | file thêm domain được bảo vệ cho tín hiệu `lookalike_of` (một domain mỗi dòng, `#` là chú thích, tối đa 1 MB), cộng vào danh sách nhúng sẵn. File thiếu/sai định dạng thì server từ chối khởi động |
| `AI_MAX_BATCH` | `1000` | số mục tối đa mỗi lần gọi `POST /v1/ai/verdicts` (trần 10000; key còn bị giới hạn bởi `max(rps_limit, max_batch)`) |
| `AI_MAX_BODY_BYTES` | `8388608` | kích thước body tối đa của `POST /v1/ai/verdicts` (413 khi vượt) |
| `AI_WRITE_WORKERS` | `4` | số mục của một lô AI được ghi song song (trần 32). Mỗi mục giữ 1 kết nối của pool AI khi ghi; giữ ≤ `AI_PG_MAX_CONNS` |
| `AI_PG_MAX_CONNS` | `4` | pool Postgres **riêng** (tới primary) cho `POST /v1/ai/verdicts`, để ghi AI không chiếm kết nối của check. Cộng thêm vào tổng kết nối mỗi pod (`PG_MAX_CONNS + AI_PG_MAX_CONNS`). `0` = dùng chung pool như cũ (không khuyến nghị) |
| `SEARCH_INDEX_MAX_ROWS` | `10000000` | index tìm một phần giá trị và domain nhìn giống (đổi font, thay số) cho trang Blacklist, giữ giá trị **đã giải mã trong RAM** của mỗi server (không ghi ra đĩa). Bảng lớn hơn mức này thì index tự tắt và chỉ còn tìm chính xác; `0` = tắt hẳn. Xem docs/RUNBOOK.md mục 18 |
| `URL_RISK_ENABLED` | `false` | bật sơ loại URL (trường `risk`) và hàng đợi cho bộ phận AI |
| `URL_REVIEW_SAMPLE_RATE` | `0.001` | tỉ lệ URL **không có dấu hiệu** vẫn đưa vào hàng đợi (0..1; chọn theo URL, không theo lượt) |
| `URL_REVIEW_TTL` / `URL_REVIEW_MAX_PENDING` | `72h` / `100000` | thời gian sống của một dòng và số dòng chưa trả lời tối đa (vượt thì bỏ dòng ít đáng ngại nhất) |
| `URL_REVIEW_LEASE` | `15m` | một URL đã giao cho AI không giao lại trong khoảng này |
| `KAFKA_BROKERS` | (rỗng) | `host:port,...`. Rỗng = không dùng Kafka (mọi thứ như trước) |
| `KAFKA_SASL_MECHANISM` | (rỗng) | `SCRAM-SHA-512` (khuyến nghị), `SCRAM-SHA-256`, hoặc `PLAIN` (chỉ cùng TLS). **`APP_ENV=production` bắt buộc có**, kèm `KAFKA_TLS=true`, nếu không server từ chối khởi động |
| `KAFKA_USERNAME` / `KAFKA_PASSWORD` | – | tài khoản Kafka của server (dev: `vsf-server`, mật khẩu do `start.bat` tạo trong `.env.local.bat`). Mật khẩu không bao giờ ghi ra log |
| `KAFKA_TLS` / `KAFKA_TLS_CA_FILE` / `KAFKA_TLS_SERVER_NAME` | `false` / – / – | mã hóa đường truyền tới Kafka; CA (PEM) ký chứng chỉ broker (dev: `deploy/kafka/certs/ca.pem` do `go run ./cmd/devcert` tạo) |
| `KAFKA_CREATE_TOPICS` | `true` | tạo topic còn thiếu khi khởi động (tắt khi topic do vận hành tạo). Kafka không lên thì chỉ ghi cảnh báo, server vẫn chạy |
| `REQUEST_LOG_ENABLED` | `false` | ghi mọi mục đã check vào `check_requests` qua topic `check.requests` (cần `KAFKA_BROKERS`) |
| `REQUEST_LOG_RETENTION_DAYS` | `7` | số ngày giữ nhật ký (1..90); xóa theo ngày |
| `REQUEST_LOG_PG_MAX_CONNS` | `2` | pool Postgres riêng của writer nhật ký (không chiếm kết nối của check) |
| `REQUEST_LOG_BUFFER` | `65536` | số sự kiện chờ gửi trong RAM; đầy thì bỏ (`vsf_request_log_events_total{result="dropped_buffer"}`) |
| `REQUEST_LOG_SPOOL_DIR` | `<thư mục tạm>/vsf-request-log-spool/<HTTP_ADDR>` | nơi giữ sự kiện Kafka chưa nhận. Trên Kubernetes nên gắn volume để còn dữ liệu khi pod khởi động lại |
| `REQUEST_LOG_SPOOL_MAX_MB` | `1024` | dung lượng tối đa trên đĩa (~4 triệu sự kiện, ~22 phút ở 3.000 rps). Đầy thì bỏ (`dropped_kafka`). `0` = tắt |
| `AI_TRANSPORT` | `http` | `http`: AI dùng `/v1/ai/queue` + `/v1/ai/verdicts`. `kafka`: AI chỉ qua topic `url.review.*`, hai endpoint trả 410 |
| `AI_KAFKA_API_KEY_ID` | – | bắt buộc khi `AI_TRANSPORT=kafka`: id của API key scope `ai_write` đại diện cho AI |
| `FILTER_FP_BITS` | `8` | độ rộng vân tay của bộ lọc cố định: `8` hoặc `16`. `16` làm URL sạch gần như không còn xuống DB nhầm, gấp đôi RAM bộ lọc. **Chỉ đặt `16` khi mọi pod đã chạy bản code mới** (RUNBOOK mục 17) |
| `AUDIT_CHAIN_SHARDS` | `1` | số chuỗi audit chạy song song (1..64). Đặt ≥ số transaction ghi đồng thời (ví dụ 16) để ghi không xếp hàng sau một khóa; **chỉ tăng khi mọi pod đã chạy bản có migration 010** (RUNBOOK mục 14) |
| `CHECK_BATCH_WORKERS` | `0` (= 4 × GOMAXPROCS, tối thiểu 16) | trần **toàn pod** số mục `/v1/check/batch` chạy đồng thời. Phần dư xếp hàng (`vsf_check_batch_queued_total`) |
| `DATA_PEPPER_OLD` | – | chỉ cho `cmd/rotate-pepper`: pepper mà dữ liệu đang lưu dưới nó, xem "Xoay DATA_PEPPER" |

## Mã hóa dữ liệu lưu trữ

- `blacklist_entries` không còn cột plaintext: `value_enc`, `note_enc`, `source_enc` là AES-256-GCM; tra cứu dùng `value_blind` = HMAC-SHA256(pepper, type|match_type|value); `value_hash` (khóa partition và filter) là 8 byte đầu của blind index nên không dò ngược được số điện thoại.
- Mọi kiểu khớp (`exact`/`prefix`/`domain`) vẫn hoạt động vì checker chỉ so sánh bằng (đẳng thức) trên các candidate key.
- Khóa nằm trong biến môi trường `DATA_KEY`, `DATA_PEPPER`. Với `start.bat`, đặt chúng trong file `.env.local.bat` (đã nằm trong `.gitignore`, không commit): `set DATA_KEY=...` và `set DATA_PEPPER=...`.
- Lần khởi động đầu tiên sau khi nâng cấp tự chuyển bảng cũ sang bảng mã hóa trong **một transaction** (khoảng 15 giây cho ~1 triệu dòng): sao chép, xác minh số dòng và mẫu giải mã, rồi mới đổi tên bảng và xóa bảng plaintext. Lỗi bất kỳ thì rollback, bảng cũ còn nguyên. Hãy `pg_dump` trước khi nâng cấp.
- Audit log, cache Redis và inspector đều không chứa giá trị gốc (che hoặc mã hóa).
- **Khi khởi động, server tự kiểm tra khóa** trên một mẫu dữ liệu thật (125 dòng: cũ nhất, mới nhất, vài chỗ ngẫu nhiên; 38 ms với 1 triệu dòng) và **từ chối chạy** nếu khóa cấu hình không đọc được dữ liệu: thiếu `DATA_KEY_V<n>`, sai `DATA_KEY`, hoặc sai `DATA_PEPPER` (sai pepper làm mọi tra cứu hỏng một cách âm thầm, nên được chặn ngay lúc khởi động).

## Xoay khóa mã hóa

Chỉ xoay được `DATA_KEY`. **Không** có công cụ xoay `DATA_PEPPER` (nó đổi `value_hash`/`value_blind` của mọi dòng); server chỉ phát hiện và chặn khởi động khi pepper bị đổi nhầm.

Mỗi dòng có **một** `key_version` cho cả ba cột `value_enc`, `note_enc`, `source_enc`. Đổi `DATA_KEY` mà không làm các bước dưới đây thì server từ chối khởi động (trước đây nó vẫn khởi động rồi trả lỗi 500 ở `/v1/check`).

1. **Sao lưu** (`pg_dump`) và sao lưu riêng **cả hai khóa**, ngoài DB.
2. Khai báo khóa mới và giữ khóa cũ, rồi khởi động lại server (giả sử khóa đang dùng là phiên bản 1):
   ```
   DATA_KEY=<khóa mới>
   DATA_KEY_VERSION=2
   DATA_KEY_V1=<khóa cũ>
   ```
   Từ lúc này dòng mới và dòng được sửa hoặc import lại được mã hóa bằng khóa mới; dòng cũ vẫn đọc được. Server báo cảnh báo "some rows are still sealed under an older key".
3. Mã hóa lại dòng cũ bằng `rekey`, **chạy với đúng biến môi trường của server**, được phép chạy khi server đang chạy và chạy lại được nếu bị ngắt:
   ```
   go run ./cmd/rekey -status     # số dòng theo từng phiên bản khóa (quét cả bảng)
   go run ./cmd/rekey -dry-run    # giải mã thử mọi dòng sẽ đổi, không ghi gì
   go run ./cmd/rekey             # mã hóa lại
   ```
   Đo thật: 1 triệu dòng mất khoảng 27 giây (~37.000 dòng/giây); 9,76 triệu dòng mất khoảng 29 phút (~5.600 dòng/giây), tức chậm hơn trên mỗi dòng khi bảng lớn hơn bộ nhớ đệm, nên không ngoại suy tuyến tính. `rekey` chỉ đổi bản mã và `key_version`, không đổi nội dung, `value_hash`, `value_blind` hay `updated_at`.
4. Khi `rekey -status` cho thấy **không còn dòng nào** ở phiên bản cũ thì mới bỏ `DATA_KEY_V1`.

**Cảnh báo:** các bản sao lưu làm *trước* khi xoay khóa vẫn mã hóa bằng khóa cũ. Hãy giữ khóa cũ chừng nào còn có thể cần khôi phục từ chúng. Mất khóa là mất dữ liệu, không công cụ nào cứu được.

## Xoay DATA_PEPPER

Pepper khóa blind index (`value_blind`, `value_hash`) của **mọi** dòng, nên khác với xoay `DATA_KEY`, **phải dừng toàn bộ server** trong lúc xoay: server chạy pepper cũ không tìm thấy dòng đã xoay và sẽ báo số bị chặn là an toàn.

1. `pg_dump` và sao lưu cả hai pepper ngoài DB. **Dừng mọi instance.**
2. Đặt `DATA_PEPPER=<pepper mới>` và `DATA_PEPPER_OLD=<pepper hiện tại>`, cùng các biến còn lại như server.
3. `go run ./cmd/rotate-pepper -dry-run` (giải mã và kiểm tra mọi dòng, không ghi), rồi `go run ./cmd/rotate-pepper -servers-stopped`. Chạy lại được nếu bị ngắt. Đo thật: 300 nghìn dòng mất khoảng 6 giây.
4. Xóa snapshot filter cũ (`DELETE FROM filter_snapshots;`: hash đã đổi nên snapshot cũ không còn dùng được), rồi khởi động lại các instance với `DATA_PEPPER` mới: leader quét bảng và dựng snapshot mới, xem [docs/RUNBOOK.md](docs/RUNBOOK.md) mục 2. Giữ pepper cũ chừng nào còn cần khôi phục từ bản sao lưu trước khi xoay.

Server cấu hình pepper mới trước khi xoay sẽ từ chối khởi động.
