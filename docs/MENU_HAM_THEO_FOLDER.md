# Menu hàm theo folder — dự án VSF (Spam Blacklist)

Tài liệu này là **"thực đơn"** tra nhanh: mỗi folder có những file nào, mỗi file có hàm gì, hàm đó dùng để làm gì.
Chỉ liệt kê hàm/method cấp package (hàm lồng bên trong hàm khác, closure không liệt kê).

- **Phần A** — Hàm trong mã nguồn (không tính test), theo thứ tự folder: `cmd/` → `internal/` → `web/` → `scripts/` → `deploy/` → `docs/` + file gốc.
- **Phần B** — Các file test (`*_test.go`): mỗi file kiểm tra cái gì + tên các hàm test.
- **Phần C** — Bảng thống kê số lượng hàm để đối chiếu độ đầy đủ.

Quy ước: `Hoa` đầu tên = hàm xuất (exported, package khác gọi được); `thường` đầu tên = hàm nội bộ.
Số liệu lấy tại commit `c1b4863` (nhánh `main`).

> Liên quan: [LUONG_VA_DANH_MUC_HAM.md](LUONG_VA_DANH_MUC_HAM.md) giải thích **luồng chạy** và số dòng gọi; file này là **menu phẳng** theo folder.

---

## Mục lục

**Phần A — Mã nguồn**
[cmd/bench](#cmdbench) · [cmd/gencsv](#cmdgencsv) · [cmd/multitest](#cmdmultitest) · [cmd/rekey](#cmdrekey) · [cmd/risktest](#cmdrisktest) · [cmd/rotate-pepper](#cmdrotate-pepper) · [cmd/server](#cmdserver)
[internal/apikey](#internalapikey) · [internal/auth](#internalauth) · [internal/bloom](#internalbloom) · [internal/cache](#internalcache) · [internal/changefeed](#internalchangefeed) · [internal/checker](#internalchecker) · [internal/config](#internalconfig) · [internal/filter](#internalfilter) · [internal/handler](#internalhandler) · [internal/inspector](#internalinspector) · [internal/metrics](#internalmetrics) · [internal/model](#internalmodel) · [internal/normalize](#internalnormalize) · [internal/scaletest](#internalscaletest) · [internal/seal](#internalseal) · [internal/snapshot](#internalsnapshot) · [internal/store](#internalstore) · [internal/testutil/pgfault](#internaltestutilpgfault) · [internal/verify](#internalverify)
[web](#web) · [scripts](#scripts) · [deploy](#deploy) · [docs](#docs) · [.github](#github) · [File ở thư mục gốc](#file-ở-thư-mục-gốc)

**Phần B — Test:** [xem Phần B](#phần-b--các-file-test)  ·  **Phần C — Thống kê:** [xem Phần C](#phần-c--thống-kê-đối-chiếu)

---

# Phần A — Hàm trong mã nguồn

## `cmd/` — Các chương trình chạy được (binary)

### cmd/bench
Công cụ benchmark tải HTTP cho `/v1/check`: sinh khóa theo phân phối đều/zipf, chạy nhiều worker, in kết quả và tỉ lệ trúng từng lớp (Bloom/cache/DB).

**cmd/bench/main.go**
- `func resolveSeed(seed int64) int64` — trả seed cơ sở của lượt chạy; `0` = lấy theo thời gian để mỗi lượt sinh dãy khóa khác nhau (tránh cache hit giả tạo).
- `func workerSeed(base int64, worker int) int64` — cho mỗi luồng một seed riêng, suy ra từ seed cơ sở.
- `func newPicker(dist string, s float64, n int, rng *rand.Rand) (func() int, error)` — tạo hàm chọn chỉ số khóa trong `[0, n)`: `uniform` chọn đều, `zipf` lệch về khóa nóng (giống lưu lượng thật; yêu cầu `s > 1`).
- `func classify(err error) string` — gom lỗi kết nối vào vài nhóm dễ đọc thay vì đếm chung là mã 0.
- `func parseLayers(text string) map[string]float64` — đọc bộ đếm `vsf_check_layer_total` từ văn bản `/metrics`.
- `func layerDelta(before, after map[string]float64) map[string]float64` — hiệu `after - before` theo từng lớp (nhãn chưa có ở `before` coi là 0).
- `func cacheHitRatio(d map[string]float64) (ratio float64, ok bool)` — tỉ lệ `cache / (cache + db)`; `ok=false` khi chưa có lượt tra nào.
- `func fetchLayers(url string) (map[string]float64, error)` — gọi endpoint metrics để lấy số lượt tra theo lớp.
- `func main()` — điểm vào: gọi `run` rồi thoát với mã lỗi.
- `func run(args []string, out io.Writer) error` — phần thân của `main` (tách ra để test được): đọc tham số, sinh tải, in kết quả.

### cmd/gencsv
Sinh file CSV dữ liệu giả để thử chức năng import.

**cmd/gencsv/main.go**
- `func main()` — sinh file CSV số điện thoại/URL giả để test import.

### cmd/multitest
Kiểm chứng triển khai **nhiều instance** qua HTTP thật (3 server dùng chung Postgres + Redis). Ba kịch bản: `propagation` (thay đổi lan truyền giữa node), `rolling` (khởi động lại lần lượt từng node), `leader` (giết snapshot leader).

**cmd/multitest/main.go**
- `func ok(cond bool, format string, a ...any)` — in dòng PASS/FAIL cho một điều kiện kiểm tra.
- `func note(format string, a ...any)` — in dòng ghi chú/đo đạc.
- `func newNode(name, base, tok string) *node` — tạo đối tượng đại diện một node (URL + metrics token).
- `func (n *node) do(method, path string, form url.Values, hdr map[string]string) (int, string, error)` — gửi một request HTTP tới node, trả mã trạng thái + body.
- `func (n *node) ready() bool` — hỏi `/readyz`, node sẵn sàng chưa.
- `func (n *node) waitReady(limit time.Duration) (time.Duration, bool)` — chờ node sẵn sàng tới hạn `limit`, trả thời gian chờ.
- `func (n *node) login(email, pass string) error` — đăng nhập admin bootstrap và lấy CSRF token (phiên nằm trong Postgres nên node nào cũng nhận cookie).
- `func (n *node) write(method, path string, form url.Values) (int, string, error)` — request ghi kèm CSRF token và header HTMX.
- `func (n *node) newAPIKey(name string) (string, error)` — tạo API key mới qua giao diện admin.
- `func phoneNumber() string` — sinh số điện thoại giả ngẫu nhiên `09xxxxxxxx`.
- `func entryForm(phone, status string) url.Values` — dựng form tạo/sửa entry với số điện thoại và status.
- `func (n *node) latestEntryID() (string, error)` — lấy ID entry mới nhất từ trang danh sách.
- `func (n *node) blacklisted(key, phone string) (bool, error)` — gọi `/v1/check`; `err != nil` nghĩa là request hỏng (node chết), không phải "an toàn".
- `func waitFor(limit time.Duration, f func() bool) (time.Duration, bool)` — thăm dò `f` mỗi 2 ms tới khi đúng hoặc hết hạn, trả thời gian đã chờ.
- `func pcts(d []time.Duration) string` — tóm tắt phân vị (p50/p95/max…) của một dãy thời lượng.
- `func propagation(nodes []*node, key string, rounds int)` — kịch bản: tạo/đổi status/đổi giá trị ở node A rồi đo bao lâu B, C nhìn thấy cùng kết quả.
- `func (c control) run(tmpl, name, def string) error` — chạy lệnh restart/kill cho một node qua `sh -c`: dùng mẫu lệnh do người vận hành truyền (thay `{name}`), rỗng thì mặc định dùng `docker compose`.
- `func rolling(nodes []*node, key string, ctl control)` — kịch bản: khởi động lại từng node trong khi vòng thăm dò đập vào các node còn lại; kỳ vọng 0 đáp án sai, lỗi có giới hạn.
- `func (n *node) isLeader() (bool, bool)` — đọc `/metrics` để biết node có đang là snapshot leader không.
- `func leaderScenario(nodes []*node, key string, ctl control, snapPoll time.Duration)` — kịch bản: giết leader, kỳ vọng node khác nhận lead và node mới khởi động sẵn sàng từ snapshot cũ.
- `func main()` — điểm vào: đọc cờ (`-nodes`, `-scenarios`…) và chạy các kịch bản.

### cmd/rekey
Lệnh **mã hóa lại** các dòng blacklist còn dùng `DATA_KEY` cũ để gỡ được khóa đó sau khi xoay khóa. Chế độ: `-status`, `-dry-run`, chạy thật. Chạy lại được khi bị gián đoạn.

**cmd/rekey/main.go**
- `func main()` — điểm vào: chạy `run`, thoát với mã lỗi nếu có lỗi.
- `func run(args []string) error` — đọc cấu hình, nối database, thực hiện theo cờ (`-status`/`-dry-run`/chạy thật).
- `func runContext(ctx context.Context, args []string) error` — phần thân của `run` với context do người gọi cấp: Ctrl+C (hoặc test) hủy context để dừng giữa chừng.
- `func printStatus(ctx context.Context, st *store.Store, sl *seal.Sealer) error` — in số dòng theo từng phiên bản khóa và cho biết mọi phiên bản có đọc được không.

### cmd/risktest
Công cụ đo đạc đằng sau `docs/SCALE_TEST.md` (Redis đóng băng, replica trễ). Chỉ nói chuyện qua HTTP (và `docker` để pause Redis), không đụng logic server. Lệnh con: `setup`, `fresh`, `redis`, `import`.

**cmd/risktest/main.go**
- `func newNode(base, token string) *node` — tạo đối tượng node (URL + token).
- `func (n *node) do(method, path string, body io.Reader, hdr map[string]string) (int, string, error)` — gửi request HTTP tổng quát.
- `func (n *node) form(method, path string, f url.Values, extra map[string]string) (int, string, error)` — gửi request dạng form-urlencoded.
- `func (n *node) login(email, pass string) error` — đăng nhập admin, lấy cookie + CSRF.
- `func (n *node) write(method, path string, f url.Values) (int, string, error)` — request ghi kèm CSRF.
- `func (n *node) newAPIKey() (string, error)` — tạo API key qua giao diện admin.
- `func entryForm(phone, status string) url.Values` — dựng form entry.
- `func (n *node) latestEntryID() (string, error)` — lấy ID entry mới nhất.
- `func (n *node) check(key, phone string) (bool, error)` — gọi `/v1/check` cho một số điện thoại.
- `func (n *node) metric(name string) (float64, bool)` — đọc giá trị mẫu đầu tiên của một metric trong `/metrics` (`0,false` nếu không có).
- `func phone() string` — sinh số điện thoại giả ngẫu nhiên.
- `func pcts(d []time.Duration) string` — tóm tắt phân vị thời lượng.
- `func must(err error)` — dừng chương trình với thông báo nếu có lỗi.
- `func main()` — điểm vào: chọn lệnh con (`setup|fresh|redis|import`).
- `func adminFlags(fs *flag.FlagSet) (email, pass *string)` — khai báo cờ `-email`/`-pass` dùng chung.
- `func cmdSetup(args []string)` — lệnh `setup`: đăng nhập, tạo API key, (tùy chọn) import CSV; in key ra.
- `func uploadCSV(n *node, path string) error` — upload file CSV qua trang import của admin.
- `func cmdFresh(args []string)` — lệnh `fresh`: mỗi vòng tạo entry BLACKLIST ở writer, thăm dò từng reader tới khi báo blacklisted (read-after-write), đếm số lần trả "an toàn" trước đó; rồi đổi sang WHITELIST và chờ reader báo an toàn.
- `func docker(args ...string) (string, error)` — chạy lệnh `docker` và trả output.
- `func cmdRedis(args []string)` — lệnh `redis`: đóng băng container Redis (treo kết nối nhưng TCP vẫn mở) và đo độ trễ check/ghi/đồng bộ của các pod.
- `func cmdImport(args []string)` — lệnh `import`: upload CSV và lấy mẫu metrics mỗi giây tới khi job import rảnh.

### cmd/rotate-pepper
Lệnh **OFFLINE** chuyển mọi dòng sang `DATA_PEPPER` mới (chỉ mục blind + `value_hash`). Phải dừng mọi server trước khi chạy.

**cmd/rotate-pepper/main.go**
- `func main()` — điểm vào: chạy `run`, thoát với mã lỗi nếu có lỗi.
- `func run(args []string) error` — đọc cấu hình pepper cũ + mới, rồi chuyển các dòng (hoặc chỉ kiểm tra khi `-dry-run`).

### cmd/server
Server chính: nạp cấu hình, nối Postgres/Redis, dựng filter, chạy HTTP và các vòng nền.

**cmd/server/main.go**
- `func main()` — điểm vào: chạy `run`, thoát với mã lỗi nếu có lỗi.
- `func run(log *slog.Logger) error` — khởi tạo toàn bộ hệ thống và chạy tới khi nhận tín hiệu dừng (`SIGINT`/`SIGTERM`).
- `func serve(ctx context.Context, stop context.CancelFunc, log *slog.Logger) error` — luồng khởi động tuần tự (config → store → seal → migrate → bootstrap admin → Redis/filter/changefeed/checker → router → HTTP + snapshot bootstrap); chạy tới khi `ctx` hủy hoặc có lỗi nghiêm trọng.
- `func backgroundJobs(ctx, log, st, feed, keys, cfg)` — các vòng nền (flush lượt dùng API key, dọn phiên + change_log, đồng bộ filter), mỗi vòng được giám sát và khởi động lại khi panic.
- `func bootstrapAdmin(ctx context.Context, st *store.Store, cfg config.Config, log *slog.Logger) error` — tạo tài khoản admin đầu tiên từ `BOOTSTRAP_ADMIN_*` khi bảng admin còn trống.
- `func b2f(b bool) float64` — đổi bool sang 1/0 để dùng làm giá trị gauge metric.

**cmd/server/redis.go** — Client Redis cho đường request: timeout ngắn, tôn trọng `ctx`, có *circuit breaker* (F9: Redis treo từng làm mọi `/v1/check` mất 5 s).
- `func redisTuningFromEnv() redisTuning` — đọc `REDIS_OP_TIMEOUT`, `REDIS_BREAKER_FAILURES`, `REDIS_BREAKER_COOLOFF` (sai → mặc định).
- `func newRequestRedis(addr, password string, t redisTuning) *redis.Client` — client cho đường request: mọi thao tác bị chặn bởi `min(ctx, OpTimeout)`, có breaker.
- `func newPubSubRedis(addr, password string) *redis.Client` — client riêng cho Subscribe: kết nối dài hạn, không breaker, pool nhỏ.
- `func newRedisBreaker(threshold int, cooloff time.Duration) *redisBreaker` — tạo breaker: sau N lỗi mạng liên tiếp thì bỏ qua Redis một khoảng.
- `func (b *redisBreaker) allow() (bool, bool)` — trả (được chạy, là lệnh thăm dò) — breaker đang mở thì chỉ cho MỘT lệnh thăm dò đi qua.
- `func (b *redisBreaker) done(err error, probe bool)` — ghi nhận kết quả lệnh; chỉ lỗi hạ tầng (mạng, timeout, pool) mới tính, `redis.Nil` thì không.
- `func isRedisInfraErr(err error) bool` — phân biệt lỗi hạ tầng với lỗi reply của server.
- `func (b *redisBreaker) DialHook(next redis.DialHook) redis.DialHook` — hook chặn việc kết nối khi breaker mở.
- `func (b *redisBreaker) ProcessHook(next redis.ProcessHook) redis.ProcessHook` — hook bọc mỗi lệnh Redis: hỏi `allow`, chạy, báo `done`.
- `func (b *redisBreaker) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook` — như trên nhưng cho pipeline.

**cmd/server/supervise.go** — Giám sát vòng nền.
- `func supervise(ctx, log, name, delay, fn func(context.Context))` — chạy một vòng nền sống lâu và khởi động lại sau khi panic (ghi log + stack, đếm `vsf_background_panics_total`); vòng trả về bình thường thì dừng giám sát.
- `func runGuarded(ctx, log, name, delay, fn) (clean bool)` — chạy `fn` đúng một lần, trả cho biết nó có thoát bình thường không (`false` = đã panic).

---

## `internal/` — Thư viện lõi

### internal/apikey
Tạo, phân tích, xác thực API key; rate limit theo key (token bucket qua Redis) + giới hạn tra DB theo IP.

**internal/apikey/apikey.go**
- `func randString(n int) (string, error)` — chuỗi ngẫu nhiên `n` ký tự cho phần bí mật của key.
- `func Generate() (full, prefix string, hash []byte, err error)` — tạo API key mới: key đầy đủ (chỉ hiện một lần), tiền tố hiển thị, hash của phần bí mật.
- `func HashSecret(secret string) []byte` — băm phần bí mật bằng SHA-256 để lưu.
- `func Parse(full string) (prefix, secret string, ok bool)` — tách key đầy đủ thành tiền tố + bí mật; `ok=false` nếu sai định dạng.
- `func NewService(st Store, rdb *redis.Client, defaultRPS int) *Service` — tạo dịch vụ API key (store, Redis có thể nil, RPS mặc định).
- `func (s *Service) Authenticate(ctx, full, ip string) (*model.APIKey, error)` — xác thực key; `ip` chỉ dùng để giới hạn tốc độ tra DB cho prefix chưa có trong cache.
- `func (s *Service) lookup(ctx, prefix, ip string) (*model.APIKey, error)` — tìm key theo prefix: đọc cache trước, trượt thì tra DB (có giới hạn theo IP).
- `func (s *Service) load(ctx, prefix string) (*model.APIKey, error)` — tra Postgres theo prefix và ghi cache (kể cả cache âm); tách khỏi `ctx` người gọi để người dẫn đầu bị hủy không làm hỏng người đi theo (singleflight).
- `func (s *Service) allowLookup(ctx, ip string) bool` — `false` khi IP vượt `ipLookupRPS/ipLookupBurst` lượt tra DB (cache-miss) trong giây hiện tại (chống dò prefix xoay vòng).
- `func (s *Service) Allow(ctx, k *model.APIKey, units int) error` — trừ `units` token khỏi bucket của key (1 cho `/v1/check`, `len(items)` cho batch); `rps_limit` = số mục/giây; burst = `max(rps_limit, max_batch)`.
- `func (s *Service) checkDailyQuota(ctx, k, units) error` — kiểm tra và trừ hạn mức theo ngày (Redis; lỗi Redis thì cho qua và đếm metric).
- `func (s *Service) FlushLastUsed(ctx) error` — ghi thời điểm dùng gần nhất đã đệm xuống database theo lô.
- `func (s *Service) Invalidate(prefix string)` — xóa key khỏi cache để thu hồi/đổi có hiệu lực ngay.
- `func (s *Service) redisAllow(ctx, key string, rps float64, burst, units int) (bool, error)` — trừ token trên bucket Redis; lỗi Redis/quá 50 ms trả `err` để caller quyết định, đếm vào `vsf_ratelimit_backend_errors_total`.

### internal/auth
Mật khẩu (argon2id), token phiên, bộ giới hạn đăng nhập thất bại, token "thiết bị tin cậy".

**internal/auth/auth.go**
- `func HashPassword(password string) (string, error)` — băm argon2id với salt ngẫu nhiên, trả chuỗi chứa tham số để xác minh sau.
- `func VerifyPassword(password, encoded string) bool` — kiểm tra mật khẩu với hash đã lưu, so sánh thời gian hằng số.
- `func BurnTime(password string)` — tốn thời gian bằng một lần xác minh để email không tồn tại vẫn phản hồi chậm như email có tồn tại (chống dò user).
- `func NewToken() (token string, hash []byte, err error)` — token ngẫu nhiên 32 byte + hash của nó (chỉ lưu hash).
- `func HashToken(token string) []byte` — băm token bằng SHA-256 để lưu DB.
- `func NewThrottle(max int, window time.Duration) *Throttle` — bộ đếm giới hạn số lần thất bại trong một cửa sổ thời gian.
- `func (t *Throttle) prune(key string, now time.Time) []time.Time` — bỏ các mốc thất bại quá cửa sổ, trả danh sách còn lại.
- `func (t *Throttle) Allowed(key string) bool` — khóa còn được thử đăng nhập hay đã vượt giới hạn.
- `func (t *Throttle) Fail(key string)` — ghi nhận một lần thất bại.
- `func (t *Throttle) Count(key string) int` — số lần thất bại còn trong cửa sổ.
- `func (t *Throttle) Reset(key string)` — xóa bộ đếm (đăng nhập thành công).
- `func SignDevice(secret, email string, now time.Time) string` — tạo token "thiết bị tin cậy" gắn với email: `<unix>.<hmac>`; thiết bị này không bị giới hạn rộng theo email (kẻ dò mật khẩu nhiều IP không khóa được người dùng thật), nhưng mật khẩu vẫn phải đúng.
- `func VerifyDevice(secret, email, token string, now time.Time, maxAge time.Duration) bool` — kiểm tra token: đúng email, đúng chữ ký, chưa quá `maxAge`, không ở tương lai.
- `func deviceMAC(secret, email, ts string) string` — HMAC của email + dấu thời gian, dùng cho token thiết bị.

### internal/bloom
Bloom filter lock-free (bitset atomic) — lớp lọc nhanh đầu tiên; **không bao giờ** âm tính giả.

**internal/bloom/bloom.go**
- `func New(expectedItems uint64) *Filter` — tạo Bloom filter với số phần tử dự kiến và tỉ lệ dương giả mục tiêu.
- `func (f *Filter) probe(h, i uint64) uint64` — tính vị trí bit thứ `i` cho hash `h` (double hashing).
- `func (f *Filter) Add(h uint64)` — thêm một hash vào filter.
- `func (f *Filter) Test(h uint64) bool` — hash có thể có trong filter không (không bao giờ bỏ sót hash đã thêm).
- `func (f *Filter) SizeBytes() uint64` — bộ nhớ filter đang dùng (byte).
- `func NewManager() *Manager` — tạo Manager quản lý filter hiện tại và filter đang dựng lại.
- `func (m *Manager) Ready() bool` — filter đã dựng xong lần đầu chưa.
- `func (m *Manager) Items() uint64` — số phần tử đã thêm vào filter hiện tại.
- `func (m *Manager) SizeBytes() uint64` — bộ nhớ của filter hiện tại.
- `func (m *Manager) Test(h uint64) bool` — kiểm tra qua filter hiện tại; chưa sẵn sàng thì coi là "có thể có" (an toàn).
- `func (m *Manager) Add(h uint64)` — thêm hash vào filter hiện tại (và vào filter đang dựng lại nếu có).
- `func (m *Manager) Rebuild(ctx, expectedItems uint64, load func(ctx, emit func(uint64)) error) error` — dựng lại filter từ toàn bộ hash trong DB rồi thay filter cũ; hash thêm trong lúc quét không bị mất; lỗi thì giữ filter cũ; đang dựng thì trả `ErrRebuilding`.

### internal/cache
Cache kết quả tra cứu (Redis có TTL, hoặc Noop khi tắt Redis).

**internal/cache/cache.go**
- `func (Noop) Get(ctx, key) ([]byte, bool)` — luôn báo "không có" (dùng khi không bật Redis).
- `func (Noop) Set(ctx, key, val)` — không làm gì.
- `func NewRedis(rdb *redis.Client, ttl time.Duration) *Redis` — tạo cache Redis với TTL cho trước.
- `func (r *Redis) Get(ctx, key string) ([]byte, bool)` — đọc theo khóa; không có hoặc lỗi → `false` (lỗi được đếm metric).
- `func (r *Redis) Set(ctx, key string, val []byte)` — ghi với TTL đã cấu hình; lỗi chỉ đếm, không làm hỏng request.

### internal/changefeed
Đồng bộ bảng `change_log` (outbox) vào filter đang phục vụ: poll + Pub/Sub Redis, theo con trỏ an toàn `(xid, seq)`, xử lý transaction chưa chốt (Pending/tail), tính *epoch* để vô hiệu cache.

**internal/changefeed/changefeed.go**
- `func New(src Source, m *filter.Manager, log *slog.Logger) *Feed` — khởi tạo Feed đồng bộ `change_log` vào filter của `m`.
- `func (f *Feed) Epoch() string` — chuỗi định danh phiên bản trạng thái hiện tại (đổi → cache Redis cũ vô hiệu).
- `func (f *Feed) Lag() time.Duration` — thời gian từ lần đồng bộ thành công gần nhất (lấy mốc gần hơn giữa poll và ping Pub/Sub).
- `func (f *Feed) TailLen() int` — số bản ghi đang chờ sau các transaction chưa đóng.
- `func (f *Feed) StalledFor() time.Duration` — thời gian tail liên tục bị ứ đọng do transaction dài (0 nếu không kẹt).
- `func (f *Feed) TailOverflow() bool` — tail vượt ngưỡng an toàn (lỗi ảnh hưởng tính đúng dữ liệu, khác ứ đọng thường).
- `func mixSeq(seq int64) uint64` — băm số thứ tự `seq` thành dấu vân tay không phụ thuộc thứ tự hàng.
- `func (f *Feed) publishEpoch()` — cập nhật epoch mới phản ánh đúng trạng thái dữ liệu (gọi khi giữ `f.mu`).
- `func (f *Feed) Filter() *filter.Manager` — trả Manager của filter đang phục vụ.
- `func (f *Feed) Init(ctx, expectedItems uint64) error` — full build cục bộ (quét bảng) rồi cài; chỉ cho test/dev (production khởi động từ snapshot).
- `func (f *Feed) BuildStatic(ctx, expectedItems) (*filter.BinaryFuse8, string, int64, error)` — đọc con trỏ an toàn (Head) rồi quét mọi hash BLACKLIST dựng lớp cố định (đọc Head TRƯỚC khi quét).
- `func (f *Feed) Rebuild(ctx, expectedItems uint64) error` — full build cục bộ rồi cài; lỗi thì giữ filter cũ.
- `func (f *Feed) Install(ctx, l *filter.Layered, src filter.Source) error` — replay `change_log` sau con trỏ vào `l` (khi chưa phục vụ), rồi swap atomic → không có lúc nào filter đang phục vụ thiếu thay đổi (không âm tính giả).
- `func apply(l *filter.Layered, c model.Change, seen bool)` — áp một thay đổi vào filter; "gỡ" đang Pending thì hoãn, "thêm" áp ngay.
- `func (f *Feed) replay(ctx, l, x string, s int64, prevTail map[int64]struct{}) (...)` — đọc mọi thay đổi sau `(x, s)` và áp vào `l`; trả con trỏ an toàn mới, tập tail và cờ tràn.
- `func (f *Feed) finishPoll(tail, overflow)` — cập nhật tail, epoch, chỉ số sau một lần đồng bộ thành công.
- `func (f *Feed) SyncNow(ctx) error` — quét và nạp các thay đổi mới từ `change_log` vào filter đang phục vụ; con trỏ chỉ dịch qua dòng đã chốt.
- `func (f *Feed) Run(ctx, interval time.Duration)` — vòng nền gọi `SyncNow` theo chu kỳ cố định (không dùng Pub/Sub).
- `func (f *Feed) RunSync(ctx, safety, fallback time.Duration)` — vòng catch-up: chạy `SyncNow` khi được đánh thức (Pub/Sub) hoặc hết chu kỳ (thưa khi đang subscribe, nhanh khi không có Redis).

**internal/changefeed/notify.go** — Pub/Sub Redis "đánh thức" các pod ngay khi có thay đổi.
- `func NewPublisher(rdb redis.UniversalClient, channel string, log *slog.Logger) *Publisher` — tạo Publisher trên kênh (rỗng = `DefaultChannel`).
- `func EncodeMessage(seqMax int64, changes []model.Change, now time.Time) []byte` — dựng payload; quá `MaxHintHashes` thì bỏ danh sách hash.
- `func (p *Publisher) NotifyChanges(ctx, seqMax, changes)` — publish đồng bộ với timeout ngắn; không bao giờ trả lỗi.
- `func (f *Feed) Wake()` — đánh thức vòng `RunSync` (không chặn, nhiều lần gọi dồn thành một `SyncNow`).
- `func (f *Feed) Live() bool` — đang nhận tín hiệu Pub/Sub (poll thưa); `false` = poll nhanh/không có Redis.
- `func (f *Feed) setLive(v bool)` — đổi trạng thái live và đánh thức vòng lặp chọn lại chu kỳ.
- `func (f *Feed) HandleMessage(payload string)` — áp gợi ý từ message: add áp ngay, remove bỏ qua (chờ catch-up theo thứ tự seq), gợi ý cũ bị bỏ.
- `func (f *Feed) observeHintLatency()` — ghi độ trễ publish → catch-up xong cho message sớm nhất đang chờ.
- `func (f *Feed) Subscribe(ctx, rdb redis.UniversalClient, channel string)` — giữ subscription Redis, đẩy message vào `HandleMessage`; mất kết nối → fallback poll nhanh, thử lại với backoff.
- `func (f *Feed) subscribeOnce(ctx, rdb, channel, onOK func()) error` — giữ một subscription tới khi có lỗi (ReceiveTimeout + Ping phát hiện kết nối chết).
- `func (f *Feed) noteSeen(seq int64)` — ghi nhận seq lớn nhất đã đọc từ `change_log` (CAS max).
- `func (f *Feed) noteWant(seq int64)` — ghi nhận `seq_max` lớn nhất đã được báo qua Pub/Sub.
- `func (f *Feed) Pending() bool` — feed biết có thay đổi đã commit mà catch-up chưa đọc được (replica trễ) → checker không được cache kết quả âm.
- `func (f *Feed) trackCatchUp(behindSince time.Time, retry time.Duration) (time.Time, time.Duration)` — cập nhật trạng thái chờ sau mỗi `SyncNow`, trả (mốc bắt đầu trễ, chu kỳ thử lại).

### internal/checker
Pipeline tra cứu: chuẩn hóa → Bloom → cache → DB (singleflight), chọn entry thắng (WHITELIST > BLACKLIST), batch song song.

**internal/checker/checker.go**
- `func New(region string, f Filter, c cache.Cache, finder EntryFinder, e Epocher) *Checker` — tạo Checker với vùng mặc định, bộ lọc, cache, nguồn tra DB, epoch.
- `func (c *Checker) SetCacheSealer(cs CacheSealer)` — bật mã hóa dữ liệu ghi vào cache và dùng chỉ mục blind (không dùng SĐT/URL gốc) trong khóa cache.
- `func ValidRegion(region string) bool` — mã vùng có được thư viện số điện thoại hỗ trợ không (phân biệt hoa thường: `"VN"`).
- `func (c *Checker) Check(ctx, typ normalize.Type, raw string) (Result, error)` — kiểm tra một giá trị: chuẩn hóa, lọc Bloom, cache, rồi tra DB nếu cần.
- `func (c *Checker) CheckRegion(ctx, typ, raw, region string) (Result, error)` — như `Check` nhưng client chỉ định vùng để hiểu số nội địa; khóa cache theo giá trị E.164 nên không lẫn giữa vùng.
- `func (c *Checker) pending() bool` — feed đang biết có thay đổi chưa áp (Epocher không cài Pender thì luôn `false`).
- `func (c *Checker) finish(res Result, m *Match) Result` — điền kết quả (blacklisted/safe) và tăng metric.
- `func best(entries []model.Entry) *Match` — chọn entry thắng, chuyển thành `Match`.
- `func bestWithExpiry(entries []model.Entry) (*Match, *time.Time)` — như `best` + trả hạn của entry được chọn. Ưu tiên: WHITELIST thắng mọi BLACKLIST; cùng nhóm thì risk cao nhất, hòa thì id nhỏ nhất.
- `func (c *Checker) CheckBatch(ctx, items []Item) []BatchResult` — kiểm tra nhiều mục song song (tối đa 16 goroutine), giữ nguyên thứ tự kết quả.
- `func (c *Checker) checkItem(ctx, it Item) (out BatchResult)` — xử lý một mục batch và **không bao giờ để panic thoát ra** (panic ở goroutine không bắt sẽ sập cả process); mục lỗi trả "internal error", các mục khác vẫn đúng.
- `func (c *Checker) sealCache(v cached) ([]byte, error)` — mã hóa giá trị cache bằng sealer (nếu có) trước khi ghi vào Redis.
- `func (c *Checker) openCache(b []byte, v *cached) error` — giải mã và parse giá trị cache đọc từ Redis.

### internal/config
Nạp cấu hình từ biến môi trường, đặt mặc định, kiểm tra ràng buộc bảo mật.

**internal/config/config.go**
- `func Load() (Config, error)` — đọc biến môi trường, gán mặc định, kiểm tra hợp lệ.
- `func ParseCIDRs(list string) ([]*net.IPNet, error)` — đọc danh sách CIDR/IP đơn phân cách bằng dấu phẩy (dùng cho `TRUSTED_PROXIES`…).
- `func retiredDataKeys(environ []string) (map[int16]string, error)` — gom các biến `DATA_KEY_V<n>` thành danh sách khóa cũ.
- `func (c Config) validate() error` — kiểm tra các ràng buộc bảo mật bắt buộc của toàn bộ cấu hình.
- `func dbTLSEnforced(dsn string) bool` — DSN Postgres có bắt buộc TLS không.
- `func isLoopbackAddr(addr string) bool` — địa chỉ có phải localhost/loopback không.
- `func checkPositive(name string, v, max int) error` — số cấu hình phải nằm trong `1..max`; sai thì báo lỗi nêu tên biến.
- `func getenv(key, def string) string` — biến môi trường kiểu chuỗi, rỗng → mặc định.
- `func getenvInt(key string, def int) int` — kiểu số nguyên, không hợp lệ → mặc định.
- `func getenvFloat(key string, def float64) float64` — kiểu số thực.
- `func getenvBool(key string, def bool) bool` — kiểu boolean.
- `func getenvDuration(key string, def time.Duration) time.Duration` — kiểu thời lượng.
- `func (c Config) Warnings() []string` — cảnh báo cấu hình không chặn khởi động nhưng người vận hành nên biết.
- `func KeyFingerprint(key string) string` — vân tay ngắn (8 byte đầu SHA-256, hex) của một khóa để đối chiếu mà không lộ khóa; khóa rỗng → chuỗi rỗng.

### internal/filter
Filter 3 lớp trong RAM: **Binary Fuse 8** bất biến (từ snapshot) + lớp *delta* (Bloom, các hash thêm sau snapshot) + lớp *removed* (hash bị gỡ).

**internal/filter/fuse.go** — Binary Fuse filter 8-bit.
- `func murmur64(h uint64) uint64` — finalizer MurmurHash3 để trộn key và seed.
- `func splitmix64(seed *uint64) uint64` — bộ sinh số giả ngẫu nhiên SplitMix64 (dùng để đổi seed khi dựng).
- `func fingerprint(hash uint64) uint8` — rút 8-bit vân tay từ hash.
- `func (f *BinaryFuse8) positions(hash uint64) (h0, h1, h2 uint32)` — ánh xạ hash tới 3 ô, nằm ở 3 segment liên tiếp nên luôn khác nhau.
- `func (f *BinaryFuse8) init(size uint32)` — tính hình học (độ dài segment, số segment) cho kích thước cho trước.
- `func (f *BinaryFuse8) Contains(key uint64) bool` — key có thể thuộc tập không (`false` = chắc chắn không).
- `func (f *BinaryFuse8) SizeBytes() uint64` — bộ nhớ của mảng vân tay.
- `func DedupeSorted(keys []uint64) []uint64` — sắp xếp tại chỗ và loại trùng (O(n log n)); Binary Fuse yêu cầu khóa duy nhất.
- `func BuildBinaryFuse8(keys []uint64) (*BinaryFuse8, error)` — dựng filter từ khóa DUY NHẤT; O(n) kỳ vọng, ~15 byte/khóa bộ nhớ tạm.
- `func (f *BinaryFuse8) WriteTo(w io.Writer) (int64, error)` — tuần tự hóa (header little-endian + vân tay).
- `func ReadBinaryFuse8(r io.Reader, maxBytes uint64) (*BinaryFuse8, error)` — đọc ngược lại `WriteTo`, kiểm tra hình học để dữ liệu hỏng không gây đọc ngoài biên.

**internal/filter/layered.go** — Filter nhiều lớp + Manager (con trỏ atomic tới filter đang phục vụ).
- `func NewLayered(static *BinaryFuse8, deltaCap uint64) *Layered` — bọc filter tĩnh với lớp delta/removed rỗng; `deltaCap` là số phần tử delta Bloom được định cỡ.
- `func DefaultDeltaCapacity(staticItems uint64) uint64` — cỡ delta = 5% tập tĩnh (tối thiểu `MinDeltaCapacity`).
- `func (l *Layered) Test(h uint64) bool` — hash có thể bị blacklist không (`false` = chắc chắn không).
- `func (l *Layered) Add(h uint64)` — ghi hash được thêm sau snapshot.
- `func (l *Layered) Readd(h uint64)` — như `Add` nhưng không đếm lại item: dùng khi cùng một dòng change-log được áp lại (dòng Pending đọc lại ở lần poll sau).
- `func (l *Layered) Remove(h uint64)` — ghi hash bị gỡ sau snapshot.
- `func (l *Layered) Static() *BinaryFuse8` — trả lớp bất biến.
- `func (l *Layered) Stats() Stats` — kích thước 3 lớp (tĩnh, delta, ~48 byte/mục removed).
- `func (l *Layered) DeltaFillRatio() float64` — số item delta / dung lượng đã định cỡ; vượt 1.0 thì FPR tăng nhanh → leader rebuild sớm.
- `func NewManager() *Manager` — Manager chưa có filter (chưa ready).
- `func (m *Manager) Ready() bool` — đã cài filter chưa (pod không nhận traffic trước đó).
- `func (m *Manager) Test(h uint64) bool` — thận trọng khi chưa ready (trả `true` để rơi xuống DB).
- `func (m *Manager) Current() *Layered` — filter đang hoạt động (nil nếu chưa ready).
- `func (m *Manager) Swap(l *Layered, src Source)` — cài `l` làm filter đang hoạt động.
- `func (m *Manager) Source() Source` — nguồn gốc filter đang hoạt động (snapshot/full build).
- `func (m *Manager) Items() uint64` — số item lớp tĩnh + delta adds.
- `func (m *Manager) DeltaPressure() (fill float64, removed int64)` — tỉ lệ đầy của delta và cỡ tập removed (0,0 khi chưa ready).
- `func (m *Manager) SizeBytes() uint64` — bộ nhớ xấp xỉ của filter đang hoạt động.

### internal/handler
Tầng HTTP (chi router): API công khai `/v1/check`, portal admin (HTMX), middleware bảo mật, `/readyz`, `/metrics`, import/export CSV, Live Inspector.

**internal/handler/handler.go** — Khung Handler, router, tiện ích dùng chung.
- `func New(d Deps) (*Handler, error)` — tạo Handler từ các phụ thuộc: nạp template, khởi tạo throttle và bộ quản lý job import.
- `func (h *Handler) Router() http.Handler` — dựng cây route (công khai, API, admin) cùng middleware.
- `func (h *Handler) readyz(w, r)` — kiểm tra sẵn sàng (Bloom, changefeed, DB), trả 503 nếu chưa.
- `func snapshotReport(st snapshot.Status, now time.Time) (map[string]any, map[string]string)` — dựng chi tiết snapshot cho `/readyz` (chỉ loopback thấy) và các cảnh báo; chỉ cảnh báo, không bao giờ là problem.
- `func writeJSON(w, status int, v any)` — ghi phản hồi JSON với mã trạng thái.
- `func writeErr(w, status int, msg string)` — ghi lỗi dạng `{"error": ...}`.
- `func peerIP(r *http.Request) string` — IP kết nối trực tiếp (bỏ cổng).
- `func inNets(ip net.IP, nets []*net.IPNet) bool` — IP có thuộc một trong các mạng không.
- `func (h *Handler) clientIP(r *http.Request) string` — IP client thật; chỉ đọc `X-Forwarded-For` khi kết nối đến từ proxy tin cậy (`TRUSTED_PROXIES`), duyệt phải→trái lấy hop đầu không tin cậy.
- `func (h *Handler) metricsAuth(next http.Handler) http.Handler` — bảo vệ `/metrics`: có `METRICS_TOKEN` thì cần Bearer đúng, không có thì chỉ nhận loopback.
- `func (h *Handler) actorFrom(r *http.Request) model.Actor` — tạo `Actor` cho audit từ IP và phiên hiện tại.
- `func (h *Handler) newPage(r, title, active string, data any) pageData` — dữ liệu chung cho trang (tiêu đề, CSRF, quyền).
- `func (h *Handler) render(w, status int, page, name string, pd pageData)` — hiển thị template với mã trạng thái.
- `func isHTMX(r *http.Request) bool` — request có từ HTMX không (header `HX-Request`).
- `func (h *Handler) serverError(w, r, err error)` — ghi log lỗi và trả 500 mà không lộ chi tiết.

**internal/handler/middleware.go** — Middleware.
- `func (h *Handler) securityHeaders(next http.Handler) http.Handler` — thêm header bảo mật (CSP, nosniff, chống nhúng khung, HSTS khi bật HTTPS).
- `func (w *statusWriter) WriteHeader(code int)` — ghi nhận mã trạng thái lần đầu rồi chuyển tiếp.
- `func (w *statusWriter) Write(b []byte) (int, error)` — ghi nội dung, đặt mã 200 nếu chưa có.
- `func (w *statusWriter) Flush()` — chuyển tiếp `Flush` (khi stream).
- `func (w *statusWriter) Unwrap() http.ResponseWriter` — trả writer gốc cho `http.ResponseController`.
- `func (h *Handler) instrument(next http.Handler) http.Handler` — đo thời gian, ghi metric, Inspector và log cho mỗi request.
- `func sessionFrom(r *http.Request) *model.Session` — lấy phiên đăng nhập từ context (nil nếu không có).
- `func redirectToLogin(w, r)` — chuyển về trang đăng nhập (dùng `HX-Redirect` nếu là HTMX).
- `func (h *Handler) requireSession(next http.Handler) http.Handler` — yêu cầu phiên đăng nhập hợp lệ.
- `func requireRole(min model.Role) func(http.Handler) http.Handler` — yêu cầu vai trò tối thiểu `min`.
- `func (h *Handler) requirePerm(ids ...string) func(http.Handler) http.Handler` — yêu cầu có ít nhất một trong các quyền `ids`.
- `func sameOrigin(r *http.Request) bool` — `Origin` cùng nguồn với server (chống CSRF).
- `func (h *Handler) csrfProtect(next http.Handler) http.Handler` — kiểm tra token CSRF cho request ghi.
- `func (h *Handler) clearCookie(w http.ResponseWriter)` — xóa cookie phiên trên trình duyệt.

**internal/handler/api.go** — API công khai (xác thực bằng `X-API-Key`).
- `func requestIDKey() any` — khóa context lưu request ID.
- `func apiKeyFrom(r *http.Request) *model.APIKey` — lấy API key đã xác thực từ context.
- `func (h *Handler) apiAuth(next http.Handler) http.Handler` — middleware kiểm tra `X-API-Key`; thiếu/sai thì từ chối.
- `func (h *Handler) limited(w, r, units int) bool` — kiểm tra rate limit theo số mục; vượt thì ghi 429 và trả `false`.
- `func (h *Handler) apiCheckOne(w, r)` — `GET /v1/check`: kiểm tra một giá trị.
- `func (h *Handler) apiCheckBatch(w, r)` — `POST /v1/check/batch`: kiểm tra nhiều mục trong một request.

**internal/handler/admin_auth.go** — Đăng nhập/đăng xuất admin.
- `func (h *Handler) deviceCookieName() string` — tên cookie thiết bị tin cậy (cùng quy tắc với cookie phiên).
- `func (h *Handler) loginPage(w, r)` — hiển thị trang đăng nhập.
- `func (h *Handler) loginSubmit(w, r)` — xử lý đăng nhập: kiểm tra giới hạn, xác minh mật khẩu, tạo phiên + cookie.
- `func (h *Handler) logout(w, r)` — xóa phiên + cookie, chuyển về trang đăng nhập.

**internal/handler/admin_entries.go** — CRUD entry + trang "Check thử".
- `func actorOf(id int64, email, ip string) model.Actor` — tạo `Actor` từ ID/email/IP admin (ghi audit).
- `func (h *Handler) listEntries(w, r)` — danh sách entry theo bộ lọc và trang.
- `func (h *Handler) searchEntries(w http.ResponseWriter, r *http.Request)` — tìm entry (POST), kèm bộ lọc của danh sách.
- `func (h *Handler) showEntries(w http.ResponseWriter, r *http.Request, q url.Values, raw string)` — dựng bảng cho cả danh sách và tìm kiếm.
- `func newPager(page, total int64, size int) pager` — tính trang hiện tại, tổng số trang và các số trang hiển thị.
- `func (h *Handler) countEntries(ctx context.Context, f store.ListFilter) (int64, error)` — tổng số theo bộ lọc, cache 15 giây khi đếm chậm.
- `func (h *Handler) listPage(ctx context.Context, d *entriesData, f store.ListFilter, page int64, q url.Values) error` — đọc một trang: keyset cho trang kề, OFFSET khi nhảy trang.
- `func (h *Handler) searchPage(ctx context.Context, d *entriesData, f store.ListFilter, raw string, page int64) error` — đọc một trang kết quả tìm: chính xác, chứa chuỗi, nhìn giống.
- `func (h *Handler) renderForm(w, r, f entryForm)` — hiển thị lại form kèm lỗi.
- `func (h *Handler) renderFormStatus(w, r, code int, f entryForm)` — như trên với mã HTTP tùy chọn (409 khi trùng entry khác).
- `func (h *Handler) newEntryForm(w, r)` — form thêm entry mới.
- `func parseEntryForm(r *http.Request) (entryForm, model.EntryInput, error)` — đọc + kiểm tra dữ liệu form.
- `func (h *Handler) createEntry(w, r)` — tạo entry từ form, ghi audit, chuyển hướng.
- `func entryID(r *http.Request) (int64, bool)` — lấy ID entry từ đường dẫn.
- `func (h *Handler) editEntryForm(w, r)` — form sửa entry.
- `func (h *Handler) updateEntry(w, r)` — cập nhật entry từ form.
- `func (h *Handler) deleteEntry(w, r)` — xóa entry và ghi audit.
- `func (h *Handler) afterWrite(r *http.Request)` — đồng bộ changefeed ngay sau khi ghi để thay đổi có hiệu lực tức thì.
- `func userMessage(err error) string` — đổi lỗi thành thông báo ngắn cho người dùng.
- `func (h *Handler) checkPage(w, r)` — trang kiểm tra một giá trị.
- `func (h *Handler) checkSubmit(w, r)` — xử lý form kiểm tra và hiển thị kết quả.
- `func writeCtx(r *http.Request) (context.Context, context.CancelFunc)` — context cho thao tác GHI: tách khỏi việc client hủy (rời trang ngay sau khi bấm Lưu) nhưng vẫn có hạn chót, tránh COMMIT đã chạy mà handler trả 500.
- `func (h *Handler) annotateWhitelist(ctx, typ, raw, res checker.Result) checker.Result` — chỉ cho trang admin: khi kết quả "an toàn", tra thêm DB để cho biết số đó có entry WHITELIST (API công khai không bị ảnh hưởng).

**internal/handler/admin_import.go** — Import CSV (job nền) và export CSV.
- `func (j *importJob) view() importView` — bản hiển thị của job cho trang trạng thái.
- `func newImportJobs() *importJobs` — bộ quản lý job import (trong bộ nhớ).
- `func (s *importJobs) add(j *importJob)` — thêm job.
- `func (s *importJobs) get(id string) *importJob` — tìm job theo ID (nil nếu không có).
- `func newCSVIterator(rd io.Reader, defaultType, region string, job *importJob) (*csvIterator, error)` — iterator đọc CSV, nhận diện cột và kiểu mặc định.
- `func (it *csvIterator) field(rec []string, name string) string` — lấy giá trị cột theo tên.
- `func (it *csvIterator) reject(msg string)` — ghi nhận dòng bị loại kèm lý do.
- `func (it *csvIterator) Next() (store.ImportRow, bool)` — dòng hợp lệ kế tiếp; bỏ qua và đếm dòng lỗi.
- `func (it *csvIterator) Err() error` — lỗi đọc file (nil nếu không có).
- `func (h *Handler) importPage(w, r)` — trang import.
- `func (h *Handler) importStart(w, r)` — nhận file upload, lưu tạm, bắt đầu job nền.
- `func (h *Handler) guardImport(job *importJob, fn func())` — chạy job và biến panic thành job `failed` (giữ các lô đã commit, ghi log + stack) thay vì làm sập process.
- `func (h *Handler) cleanup(path string)` — xóa file tạm sau khi job xong.
- `func (h *Handler) runImport(job *importJob, path, defaultType string)` — chạy job trong goroutine nền, cập nhật tiến độ và trạng thái.
- `func (h *Handler) importStatus(w, r)` — trạng thái và tiến độ của một job.
- `func csvSafe(s string) string` — thêm `'` trước giá trị bắt đầu bằng `= + - @` để chống CSV injection.
- `func (h *Handler) exportCSV(w, r)` — xuất entry ra CSV theo từng lô, ghi audit bắt đầu/kết thúc.

**internal/handler/admin_manage.go** — Audit, người dùng admin, API key.
- `func (h *Handler) auditPage(w, r)` — trang nhật ký audit.
- `func (h *Handler) usersPage(w, r)` — trang quản lý người dùng.
- `func (h *Handler) permissionsPage(w, r)` / `permissionsSave(w, r)` — xem và lưu bảng quyền theo vai trò.
- `func (h *Handler) renderUsers(w, r, status int, errMsg string)` — hiển thị lại trang người dùng kèm trạng thái/lỗi.
- `func (h *Handler) userCreate(w, r)` — tạo tài khoản admin mới từ form.
- `func (h *Handler) userUpdate(w, r)` — đổi vai trò hoặc khóa/mở khóa tài khoản.
- `func (h *Handler) apiKeysPage(w, r)` — trang quản lý API key.
- `func (h *Handler) renderAPIKeys(w, r, d apiKeysData, errMsg string)` — hiển thị lại trang API key kèm lỗi.
- `func (h *Handler) createKey(r, name string, rps, maxBatch int, quota int64, exp *time.Time, rotatedFrom *int64) (string, error)` — tạo API key với các tham số đã nhập, trả key đầy đủ (chỉ hiện một lần).
- `func (h *Handler) apiKeyCreate(w, r)` — xử lý form tạo API key.
- `func (h *Handler) apiKeyRevoke(w, r)` — thu hồi API key.
- `func (h *Handler) apiKeyRotate(w, r)` — xoay API key: tạo key mới, giữ key cũ trong thời gian ân hạn.
- `func (h *Handler) auditVerify(w, r)` — duyệt chuỗi hash audit và báo dòng hỏng đầu tiên.

**internal/handler/admin_inspector.go** — Giao diện Live Inspector.
- `func (h *Handler) inspectorFeed(w, r)` — danh sách request mới nhất (HTMX).
- `func (h *Handler) inspectorStats(w, r)` — số liệu thống kê cho một màn hình.
- `func (h *Handler) inspectorDetail(w, r)` — chi tiết một request, kèm mã nguồn handler nếu được bật.
- `func (h *Handler) inspectorCloseDetail(w, r)` — đóng khung chi tiết.
- `func (h *Handler) inspectorClear(w, r)` — xóa toàn bộ bản ghi Inspector.
- `func (h *Handler) inspectorPage(w, r)` — trang Live Inspector.

**internal/handler/admin_inspector_source.go** — Tra mã nguồn handler cho Inspector (chỉ hoạt động ở môi trường dev có checkout).
- `func buildRouteIndex(r chi.Routes) map[string]routeInfo` — ánh xạ `"METHOD /route"` tới handler và chuỗi middleware.
- `func funcName(v any) string` — tên hàm runtime của một giá trị hàm.
- `func shortFuncName(full string) string` — rút gọn `vsf/internal/handler.(*Handler).requireSession-fm` thành `(*Handler).requireSession`.
- `func lookupHandlerSource(fullName string) *handlerSource` — phân giải tên hàm runtime thành mã nguồn (đọc từ thư mục biên dịch).
- `func lookupCached(fullName string) *handlerSource` — tra mã nguồn đã đệm, không đọc lại file mỗi lần.

### internal/inspector
Bộ đệm vòng các request gần nhất cho trang Live Inspector (che dữ liệu nhạy cảm).

**internal/inspector/inspector.go**
- `func New(capacity int) *Inspector` — Inspector giữ tối đa `capacity` bản ghi gần nhất.
- `func (ins *Inspector) Record(r Record)` — thêm một request vào bộ đệm vòng.
- `func (ins *Inspector) Clear()` — xóa toàn bộ bản ghi.
- `func (ins *Inspector) GetRecent(limit int, method, status, search, screen string) []Record` — bản ghi gần nhất, lọc theo method, status, từ khóa, màn hình.
- `func (ins *Inspector) GetByID(id uint64) *Record` — tìm bản ghi theo ID (nil nếu không có).
- `func (ins *Inspector) GetStats(screen string) Stats` — thống kê (số lượng, thời gian, trạng thái), có thể giới hạn theo màn hình.
- `func formatDuration(d time.Duration) string` — định dạng thời lượng để hiển thị (µs/ms/s).
- `func ExtractHeaders(h http.Header) map[string]string` — chọn danh sách header cố định (Content-Type, User-Agent…) để hiển thị.
- `func RedactBody(path, body string) string` — che thông tin nhạy cảm trước khi lưu body (body đăng nhập bỏ hẳn; trường nhạy cảm bị che).
- `func MaskSensitive(s string) string` — che dữ liệu đang được tra cứu để không lưu chính số điện thoại/URL.
- `func ScreenOf(r *http.Request) string` — trang ("screen") mà request thuộc về (HTMX thuộc trang kích hoạt nó).

### internal/metrics
Metric Prometheus của dự án (counter/histogram khai báo sẵn + gauge đăng ký lúc chạy).

**internal/metrics/metrics.go**
- `func RegisterGauges(bloomItems, bloomBytes, feedLagSeconds, dbInUse, feedTail, feedStalledSeconds func() float64)` — đăng ký các gauge đọc giá trị sống qua hàm; gọi lại được (lần sau thay lần trước).
- `func RegisterFuncs(items []FuncMetric)` — đăng ký metric dựa trên hàm; cũng gọi lại được.

### internal/model
Kiểu dữ liệu miền (Entry, APIKey, Admin, Session, Change, Actor…) và quyền.

**internal/model/model.go**
- `func (in *EntryInput) Validate() error` — kiểm tra dữ liệu nhập của entry (loại, kiểu khớp, rủi ro, danh mục, status…).
- `func (r Role) Level() int` — mức quyền dạng số của vai trò (0 = không hợp lệ).
- `func (r Role) AtLeast(min Role) bool` — vai trò có ít nhất quyền `min` không.
- `func ValidRole(r Role) bool` — vai trò có hợp lệ (mức quyền > 0) không.
- `func (r Role) Allowed(id string, overrides map[string]bool) bool` — vai trò có quyền `id` không.

### internal/normalize
Chuẩn hóa số điện thoại / URL / tên miền thành khóa tra cứu (hash + blind index), chống các cách viết lách luật.

**internal/normalize/normalize.go**
- `func NormalizeEntry(t Type, m MatchType, raw, region string) (Key, error)` — chuẩn hóa giá trị khi tạo/nhập entry và trả `Key`.
- `func Candidates(t Type, raw, region string) (string, []Key, error)` — giá trị đã chuẩn hóa + danh sách khóa ứng viên để tra cứu (exact, domain cha, prefix path…).
- `func CanonicalURLValue(m MatchType, stored string) (string, error)` — chuẩn hóa lại giá trị URL đã lưu theo luật hiện tại (dùng cho migration một lần sau khi đổi luật path, M9).

**internal/normalize/detect.go** (phần tìm kiếm)
- `func PartialNeedles(raw, region string) (url, phone string)` — chuỗi con cần tìm trong URL và trong số E.164.

**internal/normalize/key.go**
- `func invalidf(format string, args ...any) error` — tạo lỗi đầu vào không hợp lệ (bọc `ErrInvalid`).
- `func SetHasher(h Hasher)` — cài hàm băm có khóa dùng cho mọi `Key` tạo sau đó (khi bật mã hóa lưu trữ).
- `func MakeKey(t Type, m MatchType, value string) Key` — tạo `Key` tra cứu cho loại/kiểu khớp/giá trị, kèm hash và blind index.

**internal/normalize/phone.go**
- `func Phone(raw, region string) (string, error)` — chuẩn hóa SĐT về E.164, dùng `region` khi số không có `+`.

**internal/normalize/url.go**
- `func (p URLParts) Host() string` — host đã chuẩn hóa.
- `func (p URLParts) Full() string` — dạng đầy đủ host + path + query.
- `func isTracking(name string) bool` — tham số query có phải tham số theo dõi (`utm_*`, `fbclid`…) không.
- `func ParseURL(raw string) (URLParts, error)` — phân tích và chuẩn hóa URL (scheme, host, path, query) theo luật blacklist.
- `func domainChain(host string) []string` — các domain cha của host (`a.b.com` → `a.b.com`, `b.com`).
- `func pathPrefixes(p URLParts) []string` — các tiền tố path, dùng để khớp kiểu prefix.
- `func canonicalPath(escaped string) string` — đưa path về MỘT dạng chuẩn (giải mã `%` không bảo lưu, giải dot-segment, gộp `/`, hạ chữ thường) để không lách luật bằng cách viết khác (M9).
- `func isHex(c byte) bool` — byte có phải chữ số hex không.
- `func unhex(c byte) byte` — đổi chữ số hex thành giá trị 0–15.
- `func isUnreserved(b byte) bool` — ký tự không bảo lưu theo RFC 3986.
- `func backslashesToSlashes(s string) string` — đổi `\` thành `/` trong authority + path (trình duyệt coi như nhau); query/fragment giữ nguyên.
- `func legacyIPv4(host string) (string, bool)` — đổi cách viết IPv4 kiểu `inet_aton` (`2130706433`, `0x7f000001`, `0177.0.0.1`) sang dạng chấm thập phân; domain thường không bị động tới.
- `func parseIPv4Part(p string) (uint64, bool)` — đọc một thành phần IPv4 kiểu `inet_aton` (thập phân/hex/bát phân).

### internal/scaletest
Test quy mô lớn + chaos (build tag `scale`, không chạy trong `go test ./...` thường). **Không có hàm mã nguồn** — chỉ có file test (xem Phần B).

**internal/scaletest/doc.go** — chỉ chứa comment mô tả package và cách chạy (`scripts/scale-test.sh`). *0 hàm.*

### internal/search
Index tìm một phần giá trị trong RAM cho trang admin (đường check không dùng).

**internal/search/search.go**
- `func New(src Source, log *slog.Logger, maxRows int) *Index` — tạo index rỗng.
- `func (x *Index) Ready() bool` — index đã dùng được chưa (nil = tắt).
- `func (x *Index) Run(ctx context.Context)` — vòng nền dựng index và bám change_log.
- `func (x *Index) step(ctx context.Context) error` — một bước: dựng, dựng lại hoặc đồng bộ.
- `func (x *Index) build(ctx context.Context) error` — đọc cả bảng thành base và look mới.
- `func (x *Index) sync(ctx context.Context) error` — áp các thay đổi sau con trỏ change_log.
- `func (x *Index) apply(ctx context.Context, changes []model.Change) error` — đọc lại các hash đã đổi và thay lớp delta.
- `func (x *Index) Search(ctx context.Context, q Query) (exact, similar []int64, err error)` — id các dòng chứa chuỗi tìm (exact) và chỉ nhìn giống (similar).
- `func (c *chunk) scan(q *Query, emit func(i int))` — (Index và chunk cùng có hàm scan) quét một danh sách chunk, bỏ dòng đã đổi.
- `func (c *chunk) find(q *Query, needle string, kind uint8, emit func(i int))` — tìm một chuỗi con trong chunk.
- `func (q *Query) compile()` — đổi bộ lọc của Query thành mặt nạ meta.
- `func metaOf(typ, status, category string) uint8` — gói type, status, category vào một byte.
- `func (c *chunk) put(r model.SearchRow, text string, meta uint8)` — ghi một dòng vào chunk.
- `func (c *chunk) add(r model.SearchRow)` — thêm giá trị chữ thường vào chunk.
- `func (c *chunk) addLook(r model.SearchRow)` — thêm skeleton của host có thể là chữ giả.
- `func lookFold(host string) string` — skeleton mở rộng dùng để so nhìn giống.
- `func lookNeedle(s string) string` — chuỗi tìm ở dạng nhìn giống, rỗng nếu không nên tìm.
- `func minus(a, b []int64) []int64` — hiệu của hai danh sách id tăng dần.

### internal/seal
Bảo vệ dữ liệu ở trạng thái lưu trữ: AES-256-GCM (mã hóa) + HMAC-SHA256 có pepper (blind index), khóa dẫn xuất bằng HKDF, hỗ trợ xoay khóa.

**internal/seal/seal.go**
- `func WithRetiredKeys(keys map[int16]string) Option` — thêm các khóa cũ để vẫn giải mã được dữ liệu quá khứ (key rotation).
- `func aeadFor(secret string) (cipher.AEAD, error)` — dẫn xuất khóa và dựng AES-256-GCM từ một secret.
- `func New(dataKey, pepper string, version int16, opts ...Option) (*Sealer, error)` — tạo Sealer với khóa hiện tại, khóa cũ (nếu có) và pepper blind-index.
- `func derive(secret, info string) ([]byte, error)` — dẫn xuất khóa 32 byte bằng HKDF-SHA256.
- `func (s *Sealer) Version() int16` — phiên bản khóa hiện tại.
- `func (s *Sealer) Versions() []int16` — mọi phiên bản khóa đã cấu hình (tăng dần).
- `func (s *Sealer) HasVersion(version int16) bool` — có khóa cho phiên bản này không.
- `func (s *Sealer) Seal(plaintext, aad string) ([]byte, error)` — mã hóa AES-256-GCM, nonce ngẫu nhiên 12 byte, kèm AAD.
- `func (s *Sealer) Open(blob []byte, aad string) (string, error)` — giải mã bằng DUY NHẤT khóa hiện tại (cache Redis, dữ liệu tạm).
- `func (s *Sealer) OpenVersion(version int16, blob []byte, aad string) (string, error)` — giải mã theo đúng phiên bản khóa đã lưu trong DB.
- `func openWith(aead cipher.AEAD, blob []byte, aad string) (string, error)` — bóc 12 byte nonce và giải mã payload.
- `func (s *Sealer) Blind(typ, matchType, value string) []byte` — blind index HMAC-SHA256 có pepper (so sánh bằng mà không brute-force ngược được).
- `func Hash64(blind []byte) int64` — lấy 8 byte đầu của blind index làm số nguyên 64-bit (khóa partition DB + Bloom).
- `func Mask(v string) string` — che bớt ký tự nhạy cảm (giữ 3 đầu + 2 cuối) để hiển thị.
- `func (s *Sealer) Hasher() func(typ, matchType, value string) (int64, []byte)` — chuyển Sealer thành hàm băm cho `normalize.SetHasher`.
- `func (s *Sealer) FilterDomain() uint64` — "miền hash" của `value_hash` (pepper nào tạo ra) mà không lộ pepper; snapshot chỉ dùng được nếu cùng miền (G1); không bao giờ là 0.

### internal/snapshot
Lưu **lớp tĩnh** của filter (Binary Fuse) thành snapshot để pod khởi động không phải quét bảng; một *leader* (advisory lock) dựng và đăng snapshot, các pod khác tải về + replay `change_log`.

**internal/snapshot/snapshot.go** — Định dạng file snapshot.
- `func Encode(w io.Writer, f *filter.BinaryFuse8, domain uint64, xid string, seq int64) (sum uint64, size int64, err error)` — ghi filter + header con trỏ + checksum cuối; trả checksum và kích thước.
- `func Decode(r io.Reader) (*Decoded, error)` — đọc và xác minh snapshot (checksum kiểm tra TRƯỚC khi trả kết quả, nên file hỏng/cụt không bao giờ được dùng).
- `func (t *errTracker) Read(p []byte) (int, error)` — wrapper ghi nhớ lỗi đọc không phải EOF, để phân biệt "bytes hỏng" với "đọc thất bại".
- `func decode(r io.Reader) (*Decoded, error)` — phần thân giải mã: magic, version, header, filter, checksum CRC64.
- `func (c *countWriter) Write(p []byte) (int, error)` — writer đếm số byte đã ghi (để biết kích thước snapshot).

**internal/snapshot/syncer.go** — Vòng đời snapshot: bootstrap, leader build/publish, backoff, rebuild theo áp lực.
- `func (c *Config) defaults()` — điền mặc định cho cấu hình (interval, poll, backoff, ngưỡng rebuild…).
- `func NewSyncer(st Store, feed Installer, leader Leader, log *slog.Logger, cfg Config) *Syncer` — tạo Syncer.
- `func (s *Syncer) Status() Status` — trạng thái hiện tại (an toàn đồng thời; dùng cho `/readyz`).
- `func (s *Syncer) setLeader(v bool)` — ghi nhận pod này đang/không còn là leader.
- `func isCorrupt(err error) bool` — lỗi có phải checksum/corrupt không.
- `func (s *Syncer) LoadNewer(ctx) (bool, error)` — cài snapshot dùng được mới nhất nếu mới hơn cái đang phục vụ; thử từ mới tới cũ, cái hỏng bị đánh dấu corrupt, cái quá `MaxAge` dừng tìm; lỗi tạm thời không đánh dấu gì.
- `func (s *Syncer) tryLoad(ctx, id int64) error` — giải mã, xác minh và cài một snapshot.
- `func (s *Syncer) backoff(n int) time.Duration` — độ trễ sau `n` lần lỗi liên tiếp: `RetryBase·2^(n-1)` chặn ở `RetryMax`, có "equal jitter" để nhiều pod không retry cùng lúc.
- `func (s *Syncer) fail(kind string, err error)` — ghi nhận lỗi (build/save/install), tăng bộ đếm, đặt thời điểm thử lại theo backoff, ghi log.
- `func (s *Syncer) canBuild() bool` — backoff sau lần lỗi cuối đã hết chưa.
- `func (s *Syncer) hasPending() bool` — leader đang giữ một layer đã dựng nhưng chưa lưu được không.
- `func (s *Syncer) BuildAndPublish(ctx) error` — (chỉ leader) quét bảng, dựng lớp tĩnh (gộp mọi delta/removed tới con trỏ), lưu, cài cục bộ, dọn snapshot cũ; Save lỗi thì giữ layer trong RAM và lần sau chỉ retry Save.
- `func (s *Syncer) noteBuilt(t time.Time)` — ghi nhận thời điểm dựng gần nhất.
- `func (s *Syncer) lastBuilt() time.Time` — thời điểm dựng gần nhất.
- `func (s *Syncer) requestRebuild(ctx)` — nhờ leader dựng snapshot; tối đa một yêu cầu chờ trên toàn cluster (migration 007).
- `func (s *Syncer) rebuildRequested(ctx) bool` — có yêu cầu đang chờ không (`requests > handled`).
- `func (s *Syncer) Bootstrap(ctx) error` — làm pod sẵn sàng: snapshot hợp lệ mới nhất → replay `change_log`; không có snapshot thì chỉ leader dựng đầy đủ, pod khác ghi yêu cầu và chờ (N pod cùng khởi động không quét bảng N lần).
- `func (s *Syncer) underPressure() (bool, float64, int64)` — delta/removed của filter đang phục vụ vượt giới hạn và snapshot cuối đã đủ cũ (`MinRebuildGap`) chưa.
- `func (s *Syncer) Tick(ctx)` — một bước bảo trì: leader dựng khi hết interval / còn layer chờ lưu / delta quá đầy (F10) / có pod yêu cầu; mọi pod cài snapshot mới hơn nếu có.
- `func (s *Syncer) Run(ctx)` — gọi `Tick` mỗi `PollEvery` tới khi `ctx` hủy, rồi nhả quyền leader.

### internal/store
Tầng Postgres (pgx): entries mã hóa + partition, admin/phiên, API key, audit có chuỗi hash, change_log, snapshot filter, import, các migration vận hành (seal, URL path, rekey, rotate pepper). Migration SQL nằm ở `internal/store/migrations/`.

**internal/store/store.go** — Kết nối, vòng đời Store.
- `func New(ctx, writeDSN, readDSN string, maxConns int) (*Store, error)` — mở kết nối primary (và replica nếu có).
- `func openPool(ctx, dsn string, maxConns int) (*pgxpool.Pool, error)` — mở pool pgx với số kết nối tối đa.
- `func (s *Store) Close()` — đóng các pool.
- `func (s *Store) Ping(ctx) error` — kiểm tra kết nối DB còn sống.
- `func (s *Store) PoolStats() (inUse, total int32)` — số kết nối đang dùng/tổng của pool ghi.
- `func (s *Store) Migrate(ctx) error` — chạy bước khởi động dưới advisory lock: SQL migrations → chuyển bảng sang dạng mã hóa → kiểm tra khóa → chuẩn hóa URL.
- `func (s *Store) LastKeyCheck() KeyCheck` — kết quả kiểm tra khóa mà `Migrate` tìm được.
- `func isUniqueViolation(err error) bool` — lỗi có phải vi phạm unique (SQLSTATE 23505) không.
- `func mapNotFound(err error) error` — đổi lỗi "không có dòng" của pgx thành `ErrNotFound`.

**internal/store/admins.go** — Admin, phiên đăng nhập, audit (đọc/ghi đơn giản).
- `func scanAdmin(row rowScanner) (model.Admin, error)` — đọc một dòng admin.
- `func (s *Store) CountAdmins(ctx) (int, error)` — đếm admin (nhận biết lần khởi động đầu).
- `func (s *Store) CreateAdmin(ctx, email, passwordHash string, role model.Role, actor model.Actor) (model.Admin, error)` — tạo admin + ghi audit.
- `func (s *Store) GetAdminByEmail(ctx, email string) (model.Admin, error)` — tìm theo email (`ErrNotFound` nếu không có).
- `func (s *Store) ListAdmins(ctx) ([]model.Admin, error)` — liệt kê admin.
- `func (s *Store) RolePermissions(ctx)` / `SetRolePermissions(ctx, perms, actor)` — đọc / thay quyền đã chỉnh (kèm audit).
- `func (s *Store) UpdateAdmin(ctx, id int64, role model.Role, disabled bool, actor model.Actor) error` — đổi vai trò/khóa tài khoản + audit.
- `func (s *Store) CreateSession(ctx, idHash []byte, adminID int64, csrf, ip, ua string, expires time.Time) error` — lưu phiên mới (chỉ hash token).
- `func (s *Store) GetSession(ctx, idHash []byte) (model.Session, error)` — tìm phiên còn hiệu lực.
- `func (s *Store) TouchSession(ctx, idHash []byte) error` — cập nhật hoạt động gần nhất (gia hạn idle timeout).
- `func (s *Store) DeleteSession(ctx, idHash []byte) error` — xóa phiên (đăng xuất).
- `func (s *Store) PurgeSessions(ctx, idle time.Duration) (int64, error)` — xóa phiên hết hạn.
- `func (s *Store) ListAudit(ctx, before int64, limit int) ([]model.AuditLog, int64, error)` — liệt kê audit theo trang, mới nhất trước.
- `func (s *Store) WriteAudit(ctx, a model.Actor, action string, detail any) error` — ghi một dòng audit trong transaction riêng.
- `func truncate(s string, n int) string` — cắt chuỗi tối đa `n` byte (giới hạn độ dài khi ghi log/audit).

**internal/store/apikeys.go** — API key trong DB.
- `func scanAPIKey(row rowScanner) (model.APIKey, error)` — đọc một dòng API key.
- `func (s *Store) CreateAPIKey(ctx, n NewAPIKey, actor model.Actor) (model.APIKey, error)` — tạo key (chỉ lưu hash) + audit.
- `func (s *Store) GetAPIKeyByPrefix(ctx, prefix string) (model.APIKey, error)` — tìm theo tiền tố (dùng khi xác thực).
- `func (s *Store) GetAPIKey(ctx, id int64) (model.APIKey, error)` — lấy theo ID.
- `func (s *Store) ListAPIKeys(ctx) ([]model.APIKey, error)` — liệt kê key.
- `func (s *Store) RevokeAPIKey(ctx, id int64, actor model.Actor) error` — thu hồi (đánh dấu vô hiệu).
- `func (s *Store) SetAPIKeyExpiry(ctx, id int64, at time.Time) error` — đặt ngày hết hạn (dùng khi xoay key: key cũ còn ân hạn).
- `func (s *Store) TouchAPIKeys(ctx, ids []int64) error` — cập nhật thời điểm dùng gần nhất cho các key vừa dùng.

**internal/store/auditchain.go** — Audit chống sửa: mỗi dòng mang HMAC của nội dung + hash dòng trước.
- `func AuditKeyFrom(auditKey, sessionSecret string) []byte` — khóa HMAC cho chuỗi audit: khóa riêng nếu có, không thì dẫn xuất từ session secret.
- `func (s *Store) SetAuditKey(key []byte)` — bật nối chuỗi hash cho các dòng audit ghi từ giờ.
- `func optInt(v *int64) []byte` — con trỏ số nguyên → byte để đưa vào hash (nil → dấu `-`).
- `func auditHash(key, prev []byte, f auditFields) []byte` — HMAC-SHA256 trên `prev` và mọi trường (mỗi phần có tiền tố độ dài để không dịch ranh giới trường gây va chạm).
- `func (s *Store) writeAudit(ctx, tx pgx.Tx, a model.Actor, action string, entryID int64, detail any) error` — ghi audit trong transaction cho trước, có nối chuỗi nếu đã bật khóa.
- `func (s *Store) VerifyAuditChain(ctx) (AuditVerifyResult, error)` — tính lại mọi hash theo id: phát hiện dòng bị sửa/xóa/chèn giữa chuỗi, hash bị gỡ (không phát hiện được việc cắt cuối bảng).

**internal/store/changes.go** — Đọc/dọn `change_log` (outbox của changefeed).
- `func (s *Store) Head(ctx) (xid string, seq int64, err error)` — `xid` và `seq` của dòng change_log an toàn gần nhất (điểm bắt đầu changefeed).
- `func (s *Store) ChangesSince(ctx, afterXID string, afterSeq int64, limit int) ([]model.Change, error)` — mọi thay đổi đã commit sau `(afterXID, afterSeq)`, đúng thứ tự `(xid, seq)`; dòng xid ≥ xmin được đánh dấu `Pending`.
- `func (s *Store) PurgeChanges(ctx, olderThan time.Duration) (int64, error)` — xóa dòng change_log cũ hơn khoảng cho trước.

**internal/store/entries.go** — CRUD entry blacklist/whitelist (dữ liệu mã hóa + blind index).
- `func (s *Store) scanEntry(row rowScanner, extra ...any) (model.Entry, error)` — đọc một dòng + giải mã các trường đã mã hóa.
- `func (s *Store) scanEntryHash(row rowScanner) (model.Entry, int64, error)` — đọc entry kèm `value_hash`.
- `func opForStatus(status string) int16` — BLACKLIST → op add (hash cần có trong filter); WHITELIST → op remove.
- `func (s *Store) CreateEntry(ctx, key normalize.Key, in model.EntryInput, actor model.Actor) (model.Entry, error)` — tạo entry (mã hóa, tính chỉ mục) + ghi change_log.
- `func (s *Store) GetEntry(ctx, id int64) (model.Entry, error)` — lấy theo ID.
- `func (s *Store) UpdateEntry(ctx, id int64, in model.EntryInput, actor model.Actor) (model.Entry, error)` — cập nhật metadata và (tùy chọn) status, không đổi giá trị.
- `func (s *Store) UpdateEntryKey(ctx, id, in, newKey *normalize.Key, actor) (model.Entry, error)` — như trên nhưng cho đổi cả giá trị (chuyển partition: DELETE + INSERT cùng id trong MỘT transaction; trùng → `ErrDuplicate`).
- `func (s *Store) DeleteEntry(ctx, id int64, actor model.Actor) error` — xóa entry + ghi change_log cho hash.
- `func (s *Store) ListEntries(ctx, f ListFilter) ([]model.Entry, int64, error)` — liệt kê theo bộ lọc, phân trang keyset (`Back` đọc ngược, `Offset` khi nhảy trang).
- `func (f ListFilter) where() (where []string, args []any)` — điều kiện lọc chung của danh sách và đếm.
- `func (s *Store) CountEntries(ctx context.Context, f ListFilter) (n int64, err error)` — đếm chính xác theo bộ lọc.
- `func (s *Store) EntriesByID(ctx context.Context, ids []int64) ([]model.Entry, error)` — đọc entry theo id, giữ thứ tự.
- `func (s *Store) SearchRowsAfter(ctx context.Context, afterID int64, limit int) ([]model.SearchRow, error)` — đọc một lô dòng cho index tìm kiếm.
- `func (s *Store) SearchRowsByHash(ctx context.Context, hashes []int64) ([]model.SearchRow, error)` — đọc lại các dòng theo value_hash cho index.
- `func (s *Store) searchRows(ctx context.Context, cond string, args ...any) ([]model.SearchRow, error)` — phần chung của hai hàm trên.
- `func (s *Store) FindMatches(ctx, keys []normalize.Key) ([]model.Entry, error)` — entry khớp danh sách khóa đã băm, bỏ qua entry hết hạn (dùng khi Bloom báo "có thể có").
- `func (s *Store) FindMatchesPrimary(ctx, keys []normalize.Key) ([]model.Entry, error)` — như trên nhưng đọc primary (khi replica có thể đang trễ, F6).
- `func (s *Store) findMatches(ctx, db *pgxpool.Pool, keys) ([]model.Entry, error)` — phần chung của hai hàm trên, chạy trên pool cho trước.
- `func (s *Store) AllHashes(ctx, emit func(uint64)) error` — gọi `emit` với mọi `value_hash` (dựng lại Bloom).
- `func (s *Store) EstimatedCount(ctx) (int64, error)` — ước lượng số dòng từ thống kê PostgreSQL (nhanh, không quét bảng).
- `func (s *Store) ExportBatch(ctx, typ string, afterID int64, limit int) ([]model.Entry, error)` — một lô entry để xuất CSV theo thứ tự id.
- `func ParseExpiry(s string) (*time.Time, error)` — đọc ngày hết hạn (`YYYY-MM-DD` hoặc RFC3339); rỗng → nil.
- `func riskScore16(score int) (int16, error)` — kiểm tra `risk_score` trong 0..100 rồi đổi sang `int16`.

**internal/store/filtersnap.go** — Lưu snapshot filter trong Postgres + bầu leader bằng advisory lock.
- `func SetScanOptions(o ScanOptions)` — cấu hình `ScanBlacklistHashes` (gọi lúc khởi động).
- `func (s *Store) ScanBlacklistHashes(ctx, emit func(uint64)) error` — phát `value_hash` của mọi dòng BLACKLIST: duyệt lần lượt 32 partition, phân trang keyset theo id (truy vấn ngắn, không sort lớn), nghỉ giữa các trang, đọc replica nếu có.
- `func (p PGSnapshots) Domain() uint64` — miền hash của store này (từ `DATA_PEPPER` qua sealer; không có thì `snapshot.PlainDomain`); chỉ snapshot cùng miền mới được liệt kê/tải.
- `func (p PGSnapshots) domainArg() int64` — `Domain()` dưới dạng bit-pattern BIGINT lưu trong DB.
- `func (s *Store) Snapshots() PGSnapshots` — trả kho snapshot Postgres.
- `func (p PGSnapshots) Save(ctx, meta snapshot.Meta, r io.Reader) (int64, error)` — ghi snapshot trong MỘT transaction, từng chunk, chỉ đặt `complete` sau chunk cuối; lỗi thì rollback hết.
- `func (p PGSnapshots) LatestID(ctx) (int64, error)` — id snapshot hoàn chỉnh mới nhất.
- `func (p PGSnapshots) LoadLatest(ctx) (snapshot.Meta, io.ReadCloser, error)` — mở snapshot dùng được mới nhất (hoàn chỉnh, không corrupt).
- `func (p PGSnapshots) ListUsable(ctx) ([]int64, error)` — id các snapshot dùng được, mới nhất trước (chỉ đọc index, rẻ).
- `func (p PGSnapshots) Load(ctx, id int64) (snapshot.Meta, io.ReadCloser, error)` — mở một snapshot theo id, tải từng chunk khi reader được tiêu thụ; đọc primary vì replica có thể chưa có dòng vừa commit.
- `func (p PGSnapshots) MarkCorrupt(ctx, id int64, reason string) error` — đánh dấu hỏng để không pod nào thử lại.
- `func (p PGSnapshots) RebuildState(ctx) (requests, handled int64, err error)` — bộ đếm yêu cầu rebuild.
- `func (p PGSnapshots) RequestRebuild(ctx) (bool, error)` — ghi "hãy dựng snapshot" trừ khi đã có yêu cầu chờ (nguyên tử → nhiều pod hỏi cùng lúc chỉ ra một yêu cầu).
- `func (p PGSnapshots) MarkRebuildHandled(ctx, upTo int64) error` — đặt `handled = upTo` (không bao giờ hạ thấp).
- `func (c *chunkReader) Read(b []byte) (int, error)` — reader nối các chunk snapshot, tải chunk kế khi cần.
- `func (c *chunkReader) Close() error` — đóng reader, bỏ chunk đang giữ.
- `func (p PGSnapshots) Prune(ctx, keep int) (int64, error)` — giữ `keep` snapshot dùng được mới nhất của miền này, xóa cũ hơn, snapshot miền khác quá 1 ngày, dòng dở dang quá 1 giờ.
- `func (s *Store) Leader(key int64) *AdvisoryLeader` — bộ bầu leader gắn với pool primary (advisory lock).
- `func (l *AdvisoryLeader) TryAcquire(ctx) (bool, error)` — `true` nếu process đang giữ lock (lấy nếu rảnh); kiểm tra phiên đang giữ còn sống, mất thì bỏ leadership và thử lại.
- `func (l *AdvisoryLeader) Release()` — nhả leadership.

**internal/store/import.go** — Import hàng loạt bằng nhiều transaction ngắn.
- `func (s *Store) Import(ctx, it RowIterator, actor model.Actor) (ImportResult, error)` — nạp dòng với cỡ lô mặc định (xem `ImportWith`).
- `func (s *Store) ImportWith(ctx, it, actor, opts ImportOptions) (ImportResult, error)` — nạp theo lô, mỗi lô một transaction ngắn (bảng tạm + upsert + change_log); lỗi giữa chừng giữ các lô đã commit, chạy lại an toàn; audit `entry.import.start` và `entry.import` (done/failed).
- `func (s *Store) readImportBatch(it RowIterator, ord *int64, maxRows, maxBytes int) (rows [][]any, eof bool, err error)` — lấy dòng từ iterator và mã hóa trong bộ nhớ (không chạm DB) tới khi lô đầy/hết đầu vào.
- `func (s *Store) importBatch(ctx, rows [][]any, actor) (ImportResult, error)` — ghi một lô đã chuẩn bị trong một transaction ngắn.

**internal/store/keys.go** — Kiểm tra khóa + rekey (xoay `DATA_KEY`).
- `func (s *Store) sampleRows(ctx, query string, args ...any) ([]sampledRow, error)` — lấy mẫu dòng (bản mã + `key_version`) để kiểm tra khóa.
- `func (s *Store) VerifyKeys(ctx) (KeyCheck, error)` — kiểm tra khóa cấu hình trên mẫu dữ liệu (cũ nhất, mới nhất, ngẫu nhiên): có khóa cho `key_version`, giải mã được, chỉ mục tính lại khớp `value_hash/value_blind` (phát hiện sai `DATA_PEPPER`).
- `func (s *Store) KeyVersionCounts(ctx) (map[int16]int64, error)` — số dòng theo từng phiên bản khóa (quét toàn bảng, chỉ dùng cho `rekey -status`).
- `func (s *Store) Rekey(ctx, actor, opts RekeyOptions) (RekeyResult, error)` — mã hóa lại mọi dòng chưa ở khóa hiện tại: lô ngắn, chỉ chạm cột `*_enc` + `key_version`, bảo vệ bằng điều kiện `key_version` cũ, chạy lại được, ghi audit đầu/cuối.

**internal/store/notify.go** — Ghi `change_log` và báo thay đổi sau commit.
- `func (s *Store) SetChangeNotifier(n ChangeNotifier)` — gắn notifier (gọi một lần lúc khởi động).
- `func logChange(ctx, tx pgx.Tx, hash int64, op int16, b *changeBatch) error` — ghi một dòng change_log (hash + op add/remove) trong transaction; mọi thay đổi entry phải gọi để epoch đổi và cache cũ bị vô hiệu.
- `func (s *Store) commitAndNotify(ctx, tx pgx.Tx, b *changeBatch) error` — commit rồi (chỉ khi thành công) báo các thay đổi đã gom cho notifier — publish nằm SAU commit.
- `func (s *Store) notify(ctx, seqMax int64, changes []model.Change)` — gọi notifier (nếu có), context tách khỏi việc hủy request.

**internal/store/pepper.go** — Xoay `DATA_PEPPER`.
- `func (s *Store) RotatePepper(ctx, actor, opts PepperRotateOptions) (PepperRotateResult, error)` — chuyển mọi dòng từ pepper cũ sang pepper hiện tại (blind index + `value_hash`); chạy lại được; ghi audit đầu/cuối.

**internal/store/sealed.go** — Mã hóa/giải mã trường entry.
- `func (s *Store) SetSealer(sl *seal.Sealer)` — bật mã hóa dữ liệu lưu trữ và cài hàm băm có khóa vào `normalize`; phải gọi trước `Migrate`.
- `func (s *Store) sealNoteSource(note, source string) (noteEnc, sourceEnc []byte, err error)` — mã hóa hai cột văn bản tự do.
- `func (s *Store) openEntry(e *model.Entry, version int16, valueEnc, noteEnc, sourceEnc []byte) error` — giải mã các cột vào `e` theo `key_version` của dòng (dòng cũ vẫn đọc được nếu khóa `DATA_KEY_V<n>` còn cấu hình).
- `func (s *Store) auditView(e model.Entry) model.Entry` — dạng entry đưa vào `audit_logs.detail`: giá trị bị che, text tự do thay bằng dấu đánh dấu.

**internal/store/sealmigrate.go** — Chuyển bảng plaintext cũ sang bố cục mã hóa.
- `func (s *Store) convertToSealed(ctx) error` — chuyển `blacklist_entries` sang dạng mã hóa trong MỘT transaction (tạo `_v2` phân vùng → mã hóa từng dòng → kiểm số dòng + mẫu → hoán đổi → xóa bản rõ khỏi audit cũ); lỗi thì rollback, giữ nguyên bảng cũ; không làm gì nếu đã ở dạng mới.
- `func createSealedTable(ctx, tx pgx.Tx) error` — tạo `blacklist_entries_v2` với cột mã hóa.
- `func (s *Store) copySealed(ctx, tx pgx.Tx) (int64, error)` — sao chép plaintext → bảng mới theo lô keyset.
- `func (s *Store) sealRows(rows pgx.Rows) (batch [][]any, last int64, err error)` — mã hóa các dòng plaintext thành lô ghi vào bảng mới.
- `func (s *Store) verifySealed(ctx, tx pgx.Tx, want int64) error` — kiểm số dòng và giải mã ~1/997 mẫu, so với bản rõ + tính lại hash/blind.
- `func swapSealedTable(ctx, tx pgx.Tx) error` — đổi tên bảng mã hóa thành `blacklist_entries`, xóa bảng plaintext.
- `func (s *Store) scrubAudit(ctx, tx pgx.Tx) (scrubbed, chained int, err error)` — xóa bản rõ trong chi tiết audit `entry.*` cũ (dòng đã có `entry_hash` giữ nguyên, chỉ đếm).
- `func scrubAuditDetail(detail string) ([]byte, bool)` — che `value/note/source` trong `before/after` của một chi tiết audit; trả `true` nếu có đổi.

**internal/store/urlmigrate.go** — Migration một lần: chuẩn hóa lại path URL (M9).
- `func (s *Store) runURLPathMigration(ctx) error` — điểm vào khi khởi động: chạy `canonicalizeURLPaths` đúng một lần, ghi cờ đã chạy + audit trong cùng transaction.
- `func (s *Store) canonicalizeURLPaths(ctx, scanPage, applyChunk int) (urlPathMigrationResult, error)` — chuyển entry URL theo luật path cũ sang dạng chuẩn (hash/blind/bản mã mới + change_log); hai entry trùng khóa chuẩn được gộp (giữ risk cao hơn, expiry bảo vệ nhiều nhất); idempotent, chạy tiếp được.
- `func protectiveExpiry(a, b *time.Time) *time.Time` — expiry bảo vệ lâu nhất (không hết hạn thắng; còn lại lấy ngày muộn hơn).
- `func (s *Store) applyURLMoves(ctx, moves []urlRowMove, res *urlPathMigrationResult) error` — ghi một đoạn thay đổi khóa trong một transaction ngắn bằng ít câu lệnh theo tập hợp; xử lý va chạm khóa chuẩn trong bộ nhớ.

**internal/store/verify.go** — Truy vấn phục vụ `internal/verify`.
- `func (s *Store) SampleActiveBlacklistHashes(ctx, n int) ([]int64, error)` — lấy mẫu ngẫu nhiên `value_hash` các dòng BLACKLIST còn hiệu lực bằng `TABLESAMPLE SYSTEM` (không `ORDER BY random()` để khỏi quét cả bảng trăm triệu dòng).
- `func (s *Store) ActiveBlacklistVersions(ctx, hashes []int64) (map[int64]string, error)` — với mỗi hash còn dòng BLACKLIST hiệu lực, trả chuỗi "phiên bản" `id:xmin`; hai lần đọc cùng chuỗi nghĩa là không có ghi nào giữa hai lần.

**internal/store/migrations/** — Các migration SQL (chạy tuần tự bởi `Migrate`). *Không có hàm.*
- `001_init.sql` — tạo bảng gốc: `blacklist_entries` (phân vùng), admin, phiên, API key, audit, change_log.
- `002_audit_chain.sql` — thêm `prev_hash`/`entry_hash` để audit chống sửa (chuỗi HMAC).
- `003_sealed_columns.sql` — thêm cột mã hóa (`value_blind`, `value_enc`, `note_enc`, `source_enc`, `key_version`) — bước 1 mã hóa dữ liệu lưu trữ.
- `004_api_key_max_batch.sql` — thêm `max_batch` cho burst của lệnh batch theo từng key.
- `005_entry_status.sql` — thêm `status` BLACKLIST/WHITELIST (whitelist thắng mọi luật blacklist).
- `006_filter_snapshots.sql` — bảng lưu snapshot lớp tĩnh của filter (theo chunk).
- `007_snapshot_corrupt_and_rebuild_requests.sql` — cột `corrupt` + bộ đếm yêu cầu rebuild toàn cluster (F2/F3).
- `008_filter_snapshot_domain.sql` — cột `domain_id` (miền hash theo pepper) cho snapshot (G1).

### internal/testutil/pgfault
Proxy TCP tới PostgreSQL **chỉ dùng trong test** để mô phỏng tất định việc mất kết nối giữa hai câu lệnh hoặc giữa lúc nhận dữ liệu. Không package production nào import.

**internal/testutil/pgfault/pgfault.go**
- `func Start(t testing.TB, target string) *Proxy` — mở proxy ở cổng ngẫu nhiên trên 127.0.0.1, chuyển tiếp tới `target`; tự đóng khi test xong.
- `func (p *Proxy) DSN(t testing.TB, base string) string` — DSN giống `base` nhưng đi qua proxy.
- `func TargetOf(t testing.TB, dsn string) string` — `host:port` của một DSN để truyền cho `Start`.
- `func (p *Proxy) FailAtRoundTrip(n int)` — đứt mọi kết nối ngay TRƯỚC vòng đi-về thứ `n`.
- `func (p *Proxy) FailAfterRoundTrip(n int)` — chuyển vòng thứ `n` cho server rồi đứt NGAY: server xử lý trọn (COMMIT đã lưu) nhưng client không nhận phản hồi — tình huống khó nhất.
- `func (p *Proxy) FailAfterServerBytes(n int)` — đứt khi server đã gửi hơn `n` byte (mất kết nối GIỮA LÚC nhận kết quả lớn).
- `func (p *Proxy) ServerBytes() int` — tổng byte server đã gửi cho client (để đặt ngưỡng đứt ở giữa).
- `func (p *Proxy) Heal()` — tắt mọi lỗi đã đặt; proxy chuyển tiếp bình thường.
- `func (p *Proxy) RoundTrips() int` — số vòng đi-về đã thấy kể từ lần `FailAtRoundTrip` gần nhất.
- `func (p *Proxy) Cuts() int` — số lần proxy đã làm đứt kết nối.
- `func (p *Proxy) Cut()` — đứt mọi kết nối đang mở ngay bây giờ.
- `func (p *Proxy) track(c net.Conn)` — ghi kết nối vào tập `conns` để `Cut` đứt được sau.
- `func (p *Proxy) accept()` — vòng chấp nhận kết nối: mỗi client vào thì mở kết nối tới server thật, `track` cả hai và chạy hai goroutine pipe hai chiều.
- `func (p *Proxy) pipeServerToClient(server, client net.Conn)` — chuyển byte server → client, đếm byte và áp ngưỡng đứt.
- `func (p *Proxy) pipeClientToServer(client, server net.Conn)` — chuyển byte client → server, đếm vòng đi-về (khung thông điệp PG) và áp lỗi theo vòng.

### internal/verify
Vòng nền trên mỗi pod: lấy mẫu ngẫu nhiên hash BLACKLIST từ DB rồi kiểm tra filter trong RAM có chứa không — phát hiện **âm tính giả** (spam lọt qua) khi đang chạy, đã loại các báo động giả do race.

**internal/verify/verify.go**
- `func New(f Filter, s Syncer, src Source, cfg Config, log *slog.Logger) *Verifier` — tạo Verifier.
- `func (v *Verifier) Status() Status` — bản sao trạng thái hiện tại.
- `func (v *Verifier) Warning(now time.Time) string` — chuỗi cảnh báo cho `/readyz` (`""` = không có).
- `func (v *Verifier) Run(ctx)` — chạy `RunOnce` mỗi `Interval` tới khi `ctx` hủy.
- `func (v *Verifier) RunOnce(ctx) ([]uint64, error)` — chạy một chu kỳ, trả các hash âm tính giả đã xác nhận.
- `func (v *Verifier) round(ctx) ([]uint64, int, error)` — lấy mẫu → Test → chuỗi loại race (SyncNow + đối chiếu phiên bản `id:xmin`); O(n) phép Test + 2 truy vấn.
- `func (v *Verifier) syncAndRetest(ctx, suspects []int64) ([]int64, error)` — `SyncNow` rồi Test lại các nghi vấn; giữ lại cái vẫn vắng mặt.
- `func keepIf(in []int64, keep func(int64) bool, reason string) []int64` — giữ phần tử thỏa `keep`, đếm phần bị loại vào metric theo lý do.
- `func dedupeSample(raw []int64, n int) []int64` — khử trùng rồi giữ ngẫu nhiên tối đa `n` phần tử (Fisher–Yates một phần, O(len)).
- `func hashStr(h uint64) string` — hash dạng hex 16 ký tự để ghi log.

---

## `web/` — Giao diện admin (nhúng vào binary)

**web/embed.go** — `//go:embed all:templates all:static` gom template + file tĩnh vào biến `web.FS` (`embed.FS`). *0 hàm.*

**web/static/** — JavaScript/CSS phía trình duyệt.
- `entries.js` — 1 hàm xử lý sự kiện ẩn danh: lắng nghe `htmx:beforeSwap`, cho phép HTMX swap phản hồi **409** (form entry trả lại kèm lỗi "giá trị đã tồn tại") thay vì bỏ qua như mặc định với mã 4xx.
- `inspector.js` — IIFE điều khiển dock Live Inspector. Hàm đặt tên trong đó:
  - `function openRows()` — các hàng chi tiết request đang mở.
  - `function closeRow(row)` — đóng một hàng chi tiết và xóa nội dung.
  - Cùng các handler sự kiện: nhớ trạng thái mở/đóng dock bằng `localStorage`, nút Tạm dừng/Tiếp tục, đóng chi tiết, chỉ cho mở một chi tiết tại một thời điểm, chặn polling 2 giây khi đang xem chi tiết/tạm dừng/dock thu gọn.
- `htmx.min.js` — thư viện HTMX (bên thứ ba, đã minify).
- `style.css` — CSS giao diện admin.

**web/templates/** — Template HTML (Go `html/template`; mỗi `define` là một khối dùng được).
- `layout.html` — khung trang chung (`layout`).
- `login.html` — trang đăng nhập (`content`).
- `entries.html` — danh sách + form entry (`content`, `entries_table`, `entry_form`).
- `check.html` — trang "Check thử" (`content`, `check_result`).
- `import.html` — trang import CSV (`content`, `import_status`).
- `apikeys.html` — quản lý API key (`content`).
- `users.html` — quản lý người dùng admin (`content`).
- `audit.html` — nhật ký audit (`content`, `audit_table`).
- `_inspector.html` — Live Inspector (`inspector_dock`, `inspector_stats`, `inspector_rows`, `inspector_detail`).

---

## `scripts/` — Script vận hành/kiểm thử (bash)

- **scripts/e2e.sh** — test end-to-end bằng `curl` vào server đang chạy (đăng nhập, CRUD entry, check API…). Hàm:
  - `ok()` — in "ok" và tăng bộ đếm PASS.
  - `bad()` — in "FAIL" kèm giá trị nhận được và tăng bộ đếm FAIL.
  - `expect()` — so sánh bằng (`mô tả, thực tế, mong đợi`).
  - `contains()` — kiểm tra chuỗi có chứa mẫu.
  - `code()` — lấy mã HTTP của một request `curl`.
  - `csrf_of()` — rút CSRF token (`X-CSRF-Token`) từ file HTML trang đã lưu.
  - `post()` — `curl` POST kèm cookie, CSRF, header HTMX.
  - `chk()` — gọi `/v1/check?type=…&value=…` với API key.
- **scripts/multi-test.sh** — dựng 3 server + Postgres (+replica) + Redis bằng `docker-compose.multi.yml` và chạy `cmd/multitest`/`cmd/risktest`. Hàm:
  - `tool()` — build công cụ `cmd/<tên>` nếu chưa có binary, in ra đường dẫn binary.
  - `wait_ready()` — chờ các node `/readyz`.
  - `up()` — dựng stack docker compose.
  - `api_key()` — một lần mỗi stack: sinh `hits.csv` bằng `gencsv`, chạy `risktest setup` để tạo API key + import CSV, rồi in key.
  - `bench_windows()` — chạy `cmd/bench` theo từng cửa sổ thời gian, mỗi cửa sổ ghi một dòng CSV (để đối chiếu độ trễ với sự kiện xảy ra giữa lúc chạy).
  - `metrics()` — in các metric `vsf_sync_*`, `vsf_filter_*`, lỗi cache/rate-limit… của cả 3 node từ `/metrics`.
  - `finish()` — dừng container khi xong (trừ khi `KEEP=1` hoặc lệnh là `clean`).
- **scripts/scale-test.sh** — chạy bộ test quy mô + chaos (`internal/scaletest`, build tag `scale`) trên Postgres/Redis riêng. Hàm:
  - `run()` — `run <regex> <timeout>`: chạy `go test -tags scale -run <regex>` trên `internal/scaletest`, vừa hiện vừa ghi log (`tee`) vào file kết quả trong `docs/data/`.

## `deploy/` — Triển khai (Docker)

- **deploy/Dockerfile** — build image server nhiều tầng: build bằng `golang:alpine`, chạy trên `distroless/static` bằng user `nonroot`, entrypoint `/server`.
- **deploy/docker-compose.yml** — môi trường dev chính: dịch vụ `postgres` (16), `redis` (7) và `app`; dữ liệu Postgres giữ trong volume `pgdata`.
- **deploy/docker-compose.test.yml** — Postgres riêng chỉ cho test (cổng 127.0.0.1:5544), không có session khác kết nối.
- **deploy/docker-compose.scale.yml** — Postgres + Redis riêng cho test quy mô (volume giữ bảng 10M dòng).
- **deploy/docker-compose.multi.yml** — 3 instance server thật + Postgres primary (+replica tùy chọn) + Redis, cho `cmd/multitest`.
- **deploy/docker-compose.loadtest.yml** — loadtest có giới hạn tài nguyên để xem CPU/RAM từng thành phần.
- **deploy/multi/10-replication.sh** — script init chạy một lần khi tạo thư mục dữ liệu primary: tạo role replication + dòng `pg_hba` cho replica tùy chọn. *(Shell script thẳng, không có hàm.)*

## `docs/` — Tài liệu

- `LUONG_VA_DANH_MUC_HAM.md` — bản đồ luồng chạy chính + từ điển hàm kèm số dòng.
- `MENU_HAM_THEO_FOLDER.md` — *(file này)* menu hàm theo folder.
- `BAO_CAO_TONG_HOP.md` — báo cáo tổng hợp debug, loadtest, tấn công API public.
- `RUNBOOK.md` — runbook vận hành: filter 3 lớp, snapshot, leader, Pub/Sub.
- `SCALE_TEST.md` — kiểm chứng quy mô và sự cố (filter, snapshot, đồng bộ giữa pod).
- `LOADTEST.md` — báo cáo loadtest.
- `ATTACK_PUBLIC_API.md` — nhật ký và số liệu thử tấn công API công khai (các mã M1, M9, M10…).
- `adr/0001-sharded-filter-incremental-snapshot.md` — ADR: filter chia mảnh + snapshot tăng dần (không quét bảng định kỳ).
- `adr/0002-degraded-mode-policy.md` — ADR: chính sách khi filter không dùng được (fail-open/fail-closed).
- `data/README.md` + `data/*.txt` (`apikey-bench`, `build-60M`, `import-early-rebuild`, `leader-build-load-30M`, `multi-node`, `redis-freeze`, `replica-lag`, `scan-100M`) — log gốc của các số đo.

## `.github/`

- `workflows/ci.yml` — CI: `go vet ./...` và `go test ./...` trên Postgres + Redis thật (không mock).
- `workflows/security.yml` — quét bảo mật bằng `govulncheck` (lỗ hổng phụ thuộc) và `gosec` (phân tích tĩnh); chạy khi push `main`, pull request và định kỳ hàng tuần.

## File ở thư mục gốc

- `go.mod` / `go.sum` — module `vsf` và checksum phụ thuộc.
- `README.md` — giới thiệu dự án, cấu hình, xoay khóa.
- `GUIDE.md` — hướng dẫn khái niệm + sử dụng.
- `start.bat` — nhấp đúp để chạy hệ thống trên Windows: kiểm tra Docker → bật Postgres + Redis (giữ dữ liệu) → tắt server cũ → build lại và chạy. *(Batch script, không có hàm.)*
- `stop.bat` — tắt `server.exe` (Postgres/Redis vẫn chạy để giữ dữ liệu). *(Không có hàm.)*
- `.gitignore`, `.dockerignore` — loại file khỏi git / khỏi image Docker.


---

# Phần B — Các file test

Mỗi file test: mô tả ngắn kiểm tra gì, số hàm test (`Test*`) và tên từng hàm. Tên test viết theo kiểu mô tả hành vi nên đọc tên là hiểu ý. Hàm phụ trợ trong file test (không bắt đầu bằng `Test`) không liệt kê chi tiết, chỉ ghi số lượng.

Test dùng Postgres/Redis thật (xem `deploy/docker-compose.test.yml`); các file `[scale]` gắn `//go:build scale` nên chỉ chạy qua `scripts/scale-test.sh`.


### cmd/bench

**main_test.go** (12 test · 3 hàm phụ trợ) — Kiểm tra bench: seed, bộ chọn khóa uniform/zipf, phân loại lỗi, đọc metrics theo lớp, chạy thử với server giả.
  - `TestResolveSeed`, `TestWorkerSeedsDifferAndAreStable`, `TestSameSeedReplaysDifferentSeedDiffers`, `TestPickerRangeAndSkew`, `TestPickerValidation`, `TestClassify`, `TestParseLayersAndRatio`, `TestCacheHitRatioNoLookups`, `TestRunAgainstAServer`, `TestRunZipfAndSameSeedIsReproducible`, `TestRunReportsErrorsAndBadInput`, `TestFetchLayers`

**mode_test.go** (2 test) — Kiểm tra chế độ single/batch của bench: từ chối mode/batch sai, batch gửi đúng số mục.
  - `TestBenchRejectsBadModeAndBatch`, `TestBenchBatchModeSendsRequestedItems`


### cmd/rekey

**errors_test.go** (1 test) — rekey dừng sớm khi cấu hình hoặc kết nối sai.
  - `TestRekeyStopsEarlyOnBadConfigurationOrConnection`

**interrupt_test.go** (2 test · 2 hàm phụ trợ) — rekey in tiến độ mỗi 20 lô; ngắt (Ctrl+C) rồi chạy tiếp được.
  - `TestRekeyPrintsProgressEveryTwentyBatches`, `TestRekeyCanBeInterruptedAndResumed`

**main_test.go** (4 test · 4 hàm phụ trợ) — rekey: thiếu khóa cũ thì không ghi gì, cờ sai, `-status`/`-dry-run` không ghi, chạy thật chuyển dòng sang khóa hiện tại.
  - `TestRekeyFailsWhenOldKeyIsMissingAndWritesNothing`, `TestRekeyRejectsUnknownFlag`, `TestRekeyStatusAndDryRunWriteNothing`, `TestRekeyMovesRowsToCurrentKey`


### cmd/rotate-pepper

**errors_test.go** (1 test) — rotate-pepper dừng sớm khi cấu hình hoặc kết nối sai.
  - `TestRotatePepperStopsEarlyOnBadConfigurationOrConnection`

**main_test.go** (6 test · 4 hàm phụ trợ) — rotate-pepper: đòi xác nhận khi chạy thật, cần pepper cũ, từ chối pepper trùng, dry-run không ghi, chuyển dòng sang pepper mới, pepper cũ sai thì không đổi gì.
  - `TestRotatePepperRefusesRealRunWithoutConfirmation`, `TestRotatePepperRequiresOldPepper`, `TestRotatePepperRejectsSamePepper`, `TestRotatePepperDryRunWritesNothing`, `TestRotatePepperMovesRowsToNewPepper`, `TestRotatePepperWrongOldPepperChangesNothing`


### cmd/server

**main_test.go** (11 test · 6 hàm phụ trợ) — Server: bootstrap admin (kể cả nhiều pod cùng khởi động), vòng nền chạy/dừng/sống sót lỗi DB, khởi động/tắt, từ chối khóa sai, chịu replica hỏng/Redis chết, không ready khi filter không dựng được.
  - `TestMain`, `TestBootstrapAdmin`, `TestBootstrapAdminIsSafeWhenManyPodsStartTogether`, `TestBackgroundJobsRunAndStop`, `TestRunFailsFastOnBadConfiguration`, `TestServeStartsServesAndShutsDown`, `TestServeRefusesWrongDataKey`, `TestServeFailsOnBadReplicaAndBadBootstrapAndBusyPort`, `TestServeStartsEvenWhenRedisIsDown`, `TestServeStaysNotReadyWhenTheFilterCannotBeBuilt`, `TestBackgroundJobsSurviveDatabaseErrors`

**network_fault_test.go** (1 test · 2 hàm phụ trợ) — Server khởi động khi mạng tới Postgres bị cắt tại các điểm lấy mẫu.
  - `TestServeStartupCutAtSampledPoints`

**redis_test.go** (4 test · 6 hàm phụ trợ) — F9: Redis treo — client cũ bị treo, client mới bị chặn thời gian, breaker hồi phục, các trạng thái breaker.
  - `TestF9LegacyClientHangsOnPausedRedis`, `TestF9RequestRedisBoundedWhenHung`, `TestF9BreakerRecoversAfterPause`, `TestRedisBreakerStates`

**supervise_test.go** (2 test · 3 hàm phụ trợ) — supervise khởi động lại vòng nền sau panic và dừng ngay khi ctx hủy trong lúc chờ backoff.
  - `TestSuperviseRestartsLoopAfterPanic`, `TestSuperviseStopsDuringBackoff`


### internal/apikey

**apikey_test.go** (8 test · 3 hàm phụ trợ) — API key: sinh/parse, xác thực, cache + độ trễ thu hồi, giới hạn tra DB theo IP, rate limit, `max_batch`, batch tính token theo số mục.
  - `TestGenerateParse`, `TestAuthenticate`, `TestLookupCachingAndRevocationLatency`, `TestIPLookupRateLimit_BlocksRotatingPrefixes`, `TestIPLookupRateLimit_IndependentPerIP`, `TestRateLimit`, `TestRateLimit_MaxBatchGrantsBurstOnly`, `TestRateLimit_BatchCostsProportionally`

**redis_limit_test.go** (6 test · 3 hàm phụ trợ) — Rate limit qua Redis: chặn sau burst, dùng chung giữa instance, hồi token theo thời gian, batch, fail-open khi Redis chết, giới hạn tra IP dùng chung.
  - `TestRedisRateLimitBlocksAfterBurst`, `TestRedisRateLimitIsSharedBetweenInstances`, `TestRedisRateLimitRefillsOverTime`, `TestRedisRateLimitBatchCostsProportionally`, `TestRedisRateLimitFailsOpenWhenRedisIsDown`, `TestRedisIPLookupLimitIsShared`

**singleflight_test.go** (3 test · 3 hàm phụ trợ) — Singleflight: cache hết hạn đồng thời không sinh 429 giả, không chia sẻ kết luận giữa các secret, prefix lạ vẫn bị giới hạn.
  - `TestConcurrentCacheExpiryNoSpurious429`, `TestSingleflightDoesNotShareVerdictAcrossSecrets`, `TestUnknownPrefixesStillRateLimited`


### internal/auth

**auth_test.go** (5 test · 1 hàm phụ trợ) — Mật khẩu argon2id, token, Throttle, token thiết bị tin cậy, đếm thất bại.
  - `TestPasswordHashVerify`, `TestTokens`, `TestThrottle`, `TestDeviceToken`, `TestThrottleCount`

**hash_limit_test.go** (1 test) — VerifyPassword từ chối hash có tham số quá lớn (chống DoS bộ nhớ).
  - `TestVerifyPasswordRejectsOversizedHashKey`


### internal/bloom

**bloom_test.go** (6 test) — Bloom: không âm tính giả, truy cập đồng thời, Manager chưa ready thì thận trọng, rebuild giữ hash thêm trong lúc quét, rebuild lỗi giữ filter cũ, từ chối rebuild đồng thời.
  - `TestNoFalseNegativesAndLowFalsePositives`, `TestConcurrentAddTest`, `TestManagerNotReadyIsConservative`, `TestRebuildKeepsHashesAddedDuringScan`, `TestRebuildFailureKeepsOldFilter`, `TestConcurrentRebuildRejected`

**falsepositive_test.go** (2 test) — Đo tỉ lệ dương giả thực tế, và khi filter bị nhồi quá dung lượng.
  - `TestMeasuredFalsePositiveRate`, `TestFalsePositiveRateWhenOverfilled`


### internal/cache

**cache_test.go** (3 test · 1 hàm phụ trợ) — Cache: Noop không lưu gì, Redis get/set/hết hạn, lỗi Redis bị nuốt.
  - `TestNoopNeverStoresAnything`, `TestRedisGetSetAndExpiry`, `TestRedisErrorsAreSwallowed`


### internal/changefeed

**changefeed_test.go** (10 test · 8 hàm phụ trợ) — Changefeed: Init rồi Sync, Lag, Pending/tail (không tăng lại, chốt thì đẩy con trỏ, commit muộn vẫn nạp), tail tràn, tính epoch theo trạng thái.
  - `TestInitThenSync`, `TestLagIsHugeBeforeFirstPoll`, `TestPendingChangesReachBloomButDoNotAdvanceCursor`, `TestPendingTailIsNotReAddedOrRecounted`, `TestPendingBecomesSafeAdvancesCursor`, `TestLateCommitInsideTailIsStillLoaded`, `TestTailOverflowIsFlagged`, `TestEpochDependsOnStateNotOnPollHistory`, `TestEpochDiffersForDifferentTailSets`, `TestTailExactlyAtCapIsNotOverflow`

**network_fault_test.go** (2 test · 3 hàm phụ trợ) — Mạng bị cắt giữa chừng: rebuild giữ filter cũ, SyncNow cắt ở mọi điểm không mất thay đổi.
  - `TestRebuildCutMidStreamKeepsTheOldFilter`, `TestSyncNowCutAtAnyPointNeverLosesAChange`

**notify_test.go** (9 test · 15 hàm phụ trợ) — Pub/Sub: message remove chỉ áp qua catch-up, add áp ngay, Wake gộp, tập lớn chỉ báo hiệu, 2 pod lan truyền <500 ms, lật status nhanh vẫn đúng thứ tự, mất message hội tụ qua safety poll, Redis chết rồi sống resync, không Redis thì poll nhanh.
  - `TestMessageRemoveIsOnlyAppliedViaCatchUp`, `TestMessageAddAppliedNowAndStaleAddIgnored`, `TestWakeCoalesces`, `TestLargeChangeSetIsSignalOnly`, `TestPubSubTwoPodsPropagateUnder500ms`, `TestPubSubRapidStatusFlipsEndInOrder`, `TestPubSubLostMessageConvergesViaSafetyPoll`, `TestPubSubRedisDownThenUpResyncs`, `TestNoRedisFallsBackToFastPoll`

**ops_test.go** (4 test · 1 hàm phụ trợ) — Thao tác add/remove: remove vào tập removed và re-add khôi phục, remove Pending bị hoãn đúng thứ tự, Install replay sau con trỏ, SyncNow khi chưa ready không làm gì.
  - `TestOpRemoveRoutesToRemovedSetAndReAddRestores`, `TestPendingRemovalDeferredAndOrderKept`, `TestInstallReplaysAfterCursor`, `TestSyncNowBeforeReadyDoesNothing`

**replica_lag_test.go** (2 test) — Replica trễ: catch-up thử lại tới khi đủ seq_max, và bỏ cuộc khi quá hạn.
  - `TestLaggingReplicaCatchUpRetriesUntilSeqMax`, `TestCatchUpGivesUp`


### internal/checker

**checker_batch_test.go** (1 test · 2 hàm phụ trợ) — CheckBatch sống sót khi một mục gây panic.
  - `TestCheckBatchSurvivesPanicInOneItem`

**checker_test.go** (12 test · 9 hàm phụ trợ) — Checker: Bloom âm tính bỏ qua mọi lớp sau, DB rồi cache, cache âm, đổi epoch vô hiệu cache, singleflight, đầu vào sai/lỗi DB, batch giữ thứ tự, cache mã hóa, entry hết hạn, vùng, whitelist thắng blacklist.
  - `TestBloomNegativeSkipsEverything`, `TestDBHitThenCacheHit`, `TestNegativeResultIsCached`, `TestEpochChangeInvalidatesCache`, `TestSingleflightCollapsesConcurrentRequests`, `TestInvalidInputAndDBError`, `TestBatchKeepsOrderAndIsolatesErrors`, `TestCacheIsSealedAndKeyHidesInput`, `TestCachedMatchIsIgnoredAfterEntryExpires`, `TestCheckRegion`, `TestCheckRegionIsValidatedForEveryType`, `TestWhitelistBeatsBlacklistRules`

**replica_lag_test.go** (3 test · 3 hàm phụ trợ) — Replica trễ: kết quả âm khi Pending không được cache, kiểm lại trên primary, không Pending thì cache như thường.
  - `TestPendingNegativeIsNotCached`, `TestPendingNegativeRecheckedOnPrimary`, `TestNotPendingNegativeCachedNoPrimary`


### internal/config

**config_test.go** (6 test) — Config: validate, khóa cũ `DATA_KEY_V<n>`, nạp từ môi trường, ParseCIDRs, proxy/metrics production, KeyFingerprint.
  - `TestValidate`, `TestRetiredDataKeys`, `TestLoadReadsRetiredKeysFromEnvironment`, `TestParseCIDRs`, `TestProductionProxyAndMetrics`, `TestKeyFingerprint`

**limits_test.go** (2 test · 1 hàm phụ trợ) — Config từ chối số không dương và chấp nhận số hợp lệ.
  - `TestLoadRejectsNonPositiveNumbers`, `TestLoadAcceptsValidNumbers`


### internal/filter

**delta_fill_test.go** (3 test) — Delta đầy vượt dung lượng làm FPR tăng và được báo, dung lượng delta theo tập tĩnh, DeltaPressure của Manager.
  - `TestDeltaOverfillRaisesFPRAndIsReported`, `TestDefaultDeltaCapacityScalesWithStatic`, `TestManagerDeltaPressure`

**filter_test.go** (7 test · 1 hàm phụ trợ) — Binary Fuse: 1 triệu khóa không âm tính giả + đo FPR, cỡ nhỏ, trùng khóa thì lỗi, tuần tự hóa round-trip, ngữ nghĩa Layered, Manager chưa ready.
  - `TestBinaryFuseOneMillionNoFalseNegativesAndFPR`, `TestBinaryFuseSmallSizes`, `TestBinaryFuseDuplicatesFailWithoutDedupe`, `TestBinaryFuseSerializeRoundTrip`, `TestLayeredSemantics`, `TestLayeredOneMillionNoFalseNegatives`, `TestManagerNotReady`


### internal/handler

**admin_import_scale_test.go** (2 test · 3 hàm phụ trợ) — Import 1 triệu dòng báo đúng số lượng; trùng xuyên lô ở quy mô lớn.
  - `TestImportOneMillionRowsReportsExactCounts`, `TestImportCrossBatchDuplicatesAtScale`

**admin_import_test.go** (2 test · 2 hàm phụ trợ) — guardImport biến panic thành job failed; giữ tiến độ và không đụng lần chạy bình thường.
  - `TestGuardImportTurnsPanicIntoFailedJob`, `TestGuardImportKeepsProgressAndLeavesNormalRunAlone`

**admin_inspector_test.go** (3 test) — Endpoint Inspector, chi tiết hiện mã nguồn handler, bật/tắt middleware + mã nguồn.
  - `TestInspector_Endpoints`, `TestInspector_DetailShowsHandlerSource`, `TestInspector_DetailMiddlewareAndSourceToggle`

**app_branches_test.go** (4 test · 1 hàm phụ trợ) — Nhánh nghiệp vụ: luật cập nhật user, xoay API key, `/readyz` báo vấn đề, peerIP/sameOrigin/tên cookie thiết bị.
  - `TestAppUserUpdateRules`, `TestAppAPIKeyRotationRules`, `TestAppReadyzReportsProblems`, `TestPeerIPAndSameOriginAndDeviceCookieName`

**app_errors_test.go** (3 test) — Đường lỗi: từ chối upload import sai, audit verify phát hiện sửa đổi, lỗi server khi DB mất.
  - `TestAppImportRejectsBadUploads`, `TestAppAuditVerifyDetectsTampering`, `TestAppServerErrorsWhenTheDatabaseIsGone`

**app_network_test.go** (3 test · 4 hàm phụ trợ) — Mạng: app tự hồi phục sau khi kết nối DB bị cắt, tạo entry dưới mọi điểm cắt, tra API key lúc cắt trả 503 chứ không phải 401.
  - `TestAppSelfHealsAfterTheDatabaseConnectionIsCut`, `TestAppCreateEntryUnderEveryNetworkCut`, `TestAppAPIKeyLookupDuringANetworkCutIsServiceUnavailableNotUnauthorized`

**app_render_test.go** (2 test · 3 hàm phụ trợ) — Check submit giấu lỗi nội bộ; lỗi render được khoanh vùng.
  - `TestAppCheckSubmitHidesInternalErrors`, `TestAppRenderFailuresAreContained`

**app_test.go** (9 test · 15 hàm phụ trợ) — Kịch bản app đầu-cuối: endpoint công khai + đăng nhập, CSRF + vai trò, vòng đời entry, trang check, import/export, csvSafe, users + audit, API key + API check, inspector.
  - `TestAppPublicEndpointsAndLogin`, `TestAppCSRFAndRoles`, `TestAppEntriesLifecycle`, `TestAppCheckPage`, `TestAppImportAndExport`, `TestCSVSafe`, `TestAppUsersAndAudit`, `TestAppAPIKeysAndCheckAPI`, `TestAppInspector`

**login_throttle_test.go** (8 test · 10 hàm phụ trợ) — Giới hạn đăng nhập: kẻ tấn công không khóa được nạn nhân, đoán phân tán chạm trần theo email, đăng nhập thành công reset đếm, thiết bị tin cậy, backoff chỉ với thiết bị lạ, cảnh báo tấn công chỉ bắn một lần.
  - `TestMain`, `TestLoginThrottleAttackerCannotLockOutVictim`, `TestLoginThrottleDistributedGuessingHitsEmailCap`, `TestLoginSuccessResetsPairCounter`, `TestTrustedDeviceSurvivesDistributedGuessing`, `TestTrustedDeviceStillNeedsThePassword`, `TestLoginBackoffSlowsUnknownDevicesOnly`, `TestLoginAttackAlertFiresOnce`

**race_off_test.go** (0 test) — Cờ build `!race` (không có hàm test) — dành cho lúc chạy không bật race detector.

**race_on_test.go** (0 test) — Cờ build `race` (không có hàm test) — dành cho lúc chạy với race detector.

**readyz_snapshot_test.go** (1 test) — Báo cáo snapshot của `/readyz` chỉ sinh cảnh báo, không bao giờ là problem.
  - `TestSnapshotReportWarningsOnly`

**security_test.go** (2 test · 1 hàm phụ trợ) — clientIP (proxy tin cậy, X-Forwarded-For) và metricsAuth (token/loopback).
  - `TestClientIP`, `TestMetricsAuth`

**server_error_test.go** (1 test) — serverError khi client hủy request.
  - `TestServerErrorClientCanceled`


### internal/inspector

**inspector_test.go** (7 test) — Inspector: ghi + lấy gần nhất, ExtractHeaders, phạm vi theo màn hình, ScreenOf, RedactBody, MaskSensitive.
  - `TestInspector_RecordAndGetRecent`, `TestExtractHeaders`, `TestInspector_ScreenScope`, `TestScreenOf`, `TestRedactBody`, `TestMaskSensitive`, `TestRedactBodyMasksJSONValues`


### internal/metrics

**metrics_test.go** (3 test · 1 hàm phụ trợ) — Metrics: counter đăng ký + đếm, gauge trả giá trị sống, đăng ký gauge lặp lại không panic.
  - `TestCountersRegisterAndCount`, `TestRegisterGaugesReportsLiveValues`, `TestRegisterGaugesCanBeCalledAgain`


### internal/model

**model_test.go** (3 test) — Mức quyền vai trò, validate EntryInput và status.
  - `TestRoleLevelsAndPermissions`, `TestEntryInputValidate`, `TestEntryInputValidateStatus`


### internal/normalize

**checklist_examples_test.go** (2 test · 1 hàm phụ trợ) — Ví dụ checklist: domain entry chặn subdomain kèm tracking; prefix entry không chặn path anh em.
  - `TestChecklistDomainEntryBlocksSubdomainWithTracking`, `TestChecklistPrefixEntryDoesNotBlockSiblingPath`

**ip_canonical_test.go** (2 test) — ParseURL chuẩn hóa host IP (inet_aton); CanonicalURLValue với domain.
  - `TestParseURLCanonicalizesIPHosts`, `TestCanonicalURLValueDomain`

**normalize_test.go** (6 test · 1 hàm phụ trợ) — Phone, ParseURL, domainChain, NormalizeEntry, Candidates URL, khóa lưu khớp khóa ứng viên.
  - `TestPhone`, `TestParseURL`, `TestDomainChain`, `TestNormalizeEntry`, `TestCandidatesURL`, `TestStoredKeyMatchesCandidate`

**url_canonical_test.go** (5 test) — Canonical path (+ idempotent), entry và candidates khớp nhau với biến thể path, các cách lách, legacyIPv4 không đụng domain.
  - `TestParseURLCanonicalPath`, `TestParseURLCanonicalPathIsIdempotent`, `TestEntryAndCandidatesAgreeOnPathVariants`, `TestParseURLEvasions`, `TestLegacyIPv4LeavesDomainsAlone`


### internal/scaletest

**big_test.go** (2 test) — [scale] Bảng rất lớn: scale đầy đủ và chỉ quét.
  - `TestScaleBig`, `TestScaleBigScanOnly`

**chaos_test.go** (9 test · 14 hàm phụ trợ) — [scale] Chaos: leader chết giữa lúc ghi snapshot, failover lock, snapshot hỏng → lùi về cũ, độ trễ Pub/Sub, Redis chết rồi sống, safety poll bắt message mất, Save lỗi → vòng quét lại.
  - `TestChaosLeaderKilledMidSnapshotWrite`, `TestChaosLeaderLockFailover`, `TestChaosCorruptSnapshotFallsBack`, `TestChaosPubSubLatency`, `TestChaosRedisDownAndRecover`, `TestChaosSafetyPollCatchesLostMessage`, `TestChaosSaveFailureRescanLoop`, `TestChaosCorruptSnapshotWithLiveLeader`, `TestChaosCorruptNewestFallsBackToOlder`

**early_rebuild_test.go** (1 test) — [scale] Rủi ro: import lớn kích hoạt rebuild sớm.
  - `TestRiskImportEarlyRebuild`

**env_test.go** (0 test · 22 hàm phụ trợ) — [scale] Hàm hỗ trợ đọc môi trường cho các test quy mô (không có hàm test).

**filter_test.go** (1 test · 1 hàm phụ trợ) — [scale] Bench filter ở quy mô lớn (không cần DB).
  - `TestScaleFilter`

**risks_test.go** (1 test · 6 hàm phụ trợ) — [scale] Rủi ro: import giữa hai lần snapshot (FPR của delta).
  - `TestRiskImportBetweenSnapshots`

**startup_test.go** (2 test · 2 hàm phụ trợ) — [scale] Thời gian khởi động và rolling deploy ở quy mô lớn.
  - `TestScaleStartup`, `TestScaleRollingDeploy`


### internal/search

**search_test.go** — tìm và đồng bộ, nhóm nhìn giống, bảng quá lớn, đối chiếu với quét từng dòng.
  - `TestSearchAndSync`, `TestSimilar`, `TestTooLarge`, `TestSearchMatchesNaive`, `BenchmarkSearch4M`

### internal/seal

**seal_test.go** (9 test · 2 hàm phụ trợ) — Seal/Open round-trip, từ chối giả mạo/sai cột, Blind, kiểm tra secret, Mask, OpenVersion chọn đúng khóa, khóa cũ, blind không phụ thuộc DATA_KEY.
  - `TestSealOpenRoundTrip`, `TestOpenRejectsTamperingAndWrongColumn`, `TestBlind`, `TestNewValidatesSecrets`, `TestMask`, `TestOpenVersionSelectsTheRightKey`, `TestOpenVersionUnknownIsExplicit`, `TestNewValidatesRetiredKeys`, `TestBlindIndexDoesNotDependOnDataKey`


### internal/snapshot

**domain_test.go** (3 test) — Miền hash (G1): decode v1 không có domain, snapshot miền lạ bị bỏ qua và dựng lại, file sai miền bị từ chối.
  - `TestDecodeVersion1HasNoDomain`, `TestForeignDomainSnapshotSkippedAndRebuilt`, `TestFileDomainMismatchRefused`

**pressure_test.go** (4 test · 1 hàm phụ trợ) — F10: leader rebuild sớm khi delta đầy hoặc removed lớn; tôn trọng backoff; tắt khi ratio = 0.
  - `TestF10LeaderRebuildsEarlyWhenDeltaFull`, `TestF10LeaderRebuildsWhenRemovedSetLarge`, `TestF10PressureRebuildHonoursBackoff`, `TestF10DisabledByZeroRatio`

**resilience_test.go** (10 test · 6 hàm phụ trợ) — F1 (Save lỗi chỉ retry Save, build lỗi backoff), F2 (lùi về snapshot cũ + đánh dấu corrupt, lỗi tạm không đánh dấu, snapshot cũ bị bỏ qua), F3 (bão yêu cầu rebuild chỉ dựng một lần), F4 (Status).
  - `TestF1SaveFailureRetriesSaveOnlyWithBackoff`, `TestF1BuildFailureBacksOff`, `TestF1BootstrapLeaderHonoursBackoff`, `TestF2FallsBackToOlderSnapshotAndFlagsCorrupt`, `TestF2AllCorruptInstallsNothing`, `TestF2TransientErrorDoesNotFlag`, `TestF2StaleIsSkippedNotFlagged`, `TestF3RebuildRequestStormBuildsOnce`, `TestF3RequestStillHonoursBackoff`, `TestF4Status`

**snapshot_test.go** (7 test · 23 hàm phụ trợ) — Encode/Decode round-trip, từ chối dữ liệu hỏng, bootstrap (leader dựng, pod khác tải/chờ), snapshot cũ bị từ chối, swap reset delta đến con trỏ, checksum lệch với meta.
  - `TestEncodeDecodeRoundTrip`, `TestDecodeRejectsCorruption`, `TestBootstrapLeaderBuildsOthersLoad`, `TestBootstrapNonLeaderWaitsForSnapshot`, `TestStaleSnapshotRefusedAndLeaderRebuilds`, `TestNewSnapshotSwapsAndResetsDeltaOnlyUpToCursor`, `TestChecksumMismatchWithMetaRejected`


### internal/store

**admin_apikey_test.go** (6 test) — Admin + phiên, phân trang audit, vòng đời API key, change_log Head/Purge, ParseExpiry, tiện ích kết nối.
  - `TestAdminsAndSessions`, `TestListAuditPaging`, `TestAPIKeysLifecycle`, `TestChangeLogHeadAndPurge`, `TestParseExpiry`, `TestStoreConnectionHelpers`

**atomicity_test.go** (1 test · 2 hàm phụ trợ) — Ghi nguyên tử khi một bước phụ thất bại.
  - `TestWritesAreAtomicWhenASideStepFails`

**auditchain_test.go** (2 test) — Hash audit và phát hiện sửa đổi trên chuỗi.
  - `TestAuditHash`, `TestVerifyAuditChain_DetectsTampering`

**commit_failure_test.go** (5 test · 2 hàm phụ trợ) — COMMIT thất bại thì rollback mọi ghi có audit, import + URL moves, migration; không đánh dấu URL migration xong; giữ nguyên bảng legacy.
  - `TestCommitFailureRollsBackEveryAuditedWrite`, `TestCommitFailureRollsBackImportAndURLMoves`, `TestCommitFailureDuringMigrationLeavesNothingBehind`, `TestCommitFailureDoesNotMarkTheURLMigrationDone`, `TestCommitFailureKeepsTheLegacyTableIntact`

**connection_loss_test.go** (1 test · 2 hàm phụ trợ) — Mọi thao tác đều báo lỗi khi database biến mất.
  - `TestEveryOperationReportsAnErrorWhenTheDatabaseIsGone`

**entry_status_test.go** (2 test · 2 hàm phụ trợ) — Chuyển status ghi đúng op change_log; UpdateEntryKey chuyển dòng.
  - `TestStatusTransitionsLogCorrectOps`, `TestUpdateEntryKeyMovesRow`

**filtersnap_pepper_test.go** (2 test) — Snapshot không dùng sau khi xoay pepper; PGSnapshots chỉ liệt kê miền của mình.
  - `TestSnapshotNotUsedAfterPepperRotation`, `TestPGSnapshotsListOnlyOwnDomain`

**filtersnap_resilience_test.go** (3 test · 1 hàm phụ trợ) — MarkCorrupt ẩn snapshot + thứ tự ListUsable, thiếu chunk = corrupt, yêu cầu rebuild chỉ ghi một lần.
  - `TestPGSnapshotMarkCorruptHidesItAndListUsableOrder`, `TestPGSnapshotMissingChunkIsCorrupt`, `TestPGRebuildRequestIsRecordedOnce`

**filtersnap_test.go** (7 test · 3 hàm phụ trợ) — Quét hash mọi partition (bỏ whitelist), snapshot Postgres round-trip nhiều chunk + hỏng, Save lỗi không để lại gì, advisory leader (một người giữ, mất phiên thì chuyển giao), Syncer đầu-cuối trên Postgres, SetScanOptions.
  - `TestScanBlacklistHashesAllPartitionsSkipsWhitelist`, `TestPGSnapshotRoundTripMultiChunkAndCorruption`, `TestPGSnapshotSaveFailureLeavesNothing`, `TestAdvisoryLeaderSingleHolder`, `TestAdvisoryLeaderLostSessionHandsOver`, `TestSyncerEndToEndOnPostgres`, `TestSetScanOptionsCapsBatch`

**findmatches_test.go** (2 test · 2 hàm phụ trợ) — FindMatches đa khóa + bộ lọc; phần khóa không khớp thì không match.
  - `TestFindMatches_MultiKeyAndFilters`, `TestFindMatches_MismatchedKeyPartsDoNotMatch`

**guards_test.go** (3 test) — Store không có sealer từ chối mọi thứ; RotatePepper cần blind cũ; ghi entry trên dòng không tồn tại.
  - `TestStoreWithoutSealerRefusesEverything`, `TestRotatePepperNeedsOldBlind`, `TestEntryWritesOnMissingRows`

**import_batch_test.go** (5 test · 7 hàm phụ trợ) — Import commit theo lô ngắn, lỗi giữa chừng giữ lô đã commit, trùng xuyên lô + chạy lại, lỗi iterator bỏ lô dở, đầu vào rỗng vẫn có audit.
  - `TestImportCommitsInShortBatches`, `TestImportMidwayFailureKeepsCommittedBatches`, `TestImportCrossBatchDuplicatesAndRerun`, `TestImportIteratorErrorDiscardsPartialBatch`, `TestImportEmptyInputStillAudited`

**keys_test.go** (8 test · 6 hàm phụ trợ) — Xoay khóa: dòng cũ vẫn đọc được, ghi mã hóa lại cả dòng, URL migration mã hóa lại, Rekey (chuyển dòng, dry-run, dừng khi phiên bản lạ, bỏ qua dòng vừa sửa), VerifyKeys.
  - `TestRotationKeepsOldRowsReadable`, `TestWritesResealWholeRowUnderCurrentKey`, `TestURLPathMigrationResealsWholeRow`, `TestRekeyMovesOldRowsToTheCurrentKey`, `TestRekeyDryRunWritesNothingButVerifiesEverything`, `TestRekeyStopsOnUnknownVersionAndRecordsFailure`, `TestRekeySkipsRowsEditedMeanwhile`, `TestVerifyKeys`

**legacy_convert_test.go** (4 test · 1 hàm phụ trợ) — Chuyển bảng legacy sang sealed: bảng lớn kiểm mẫu, từ chối khi không có sealer, rollback khi gặp dòng xấu, verifySealed bắt sai lệch.
  - `TestConvertLegacyLargeTableVerifiesSample`, `TestConvertLegacyWithoutSealerIsRefused`, `TestConvertLegacyRollsBackOnABadRow`, `TestVerifySealedCatchesMismatches`

**locks_repro_test.go** (1 test) — Các khóa advisory lock không trùng nhau.
  - `TestAdvisoryLockKeysAreDistinct`

**migrate_fresh_test.go** (4 test · 3 hàm phụ trợ) — Migrate DB mới, dừng khi migration lỗi và không ghi gì, an toàn khi 2 instance khởi động cùng lúc, tôn trọng ctx bị hủy.
  - `TestMigrateBuildsAFreshDatabase`, `TestMigrateStopsOnAFailingMigrationAndRecordsNothing`, `TestMigrateIsSafeWhenTwoInstancesStartTogether`, `TestMigrateHonoursACancelledContext`

**network_fault_test.go** (9 test · 9 hàm phụ trợ) — Cắt mạng: tạo/đổi entry, ghi admin/API key, import, rekey/rotate pepper/URL migration chạy tiếp được từ mọi điểm cắt, migration hồi phục, chuyển legacy tất cả-hoặc-không, cắt khi đang stream kết quả.
  - `TestNetworkFaultCreateAndChangeEntries`, `TestNetworkFaultAdminAndAPIKeyWrites`, `TestNetworkFaultImport`, `TestNetworkFaultRekeyIsResumableFromAnyCut`, `TestNetworkFaultPepperRotationIsResumableFromAnyCut`, `TestNetworkFaultURLMigrationIsResumableFromAnyCut`, `TestNetworkFaultMigrationRecoversFromACut`, `TestNetworkFaultLegacyConversionIsAllOrNothing`, `TestNetworkFaultCutWhileStreamingAResult`

**pepper_test.go** (4 test · 2 hàm phụ trợ) — RotatePepper: dòng tìm thấy dưới pepper mới, chạy lại/idempotent, từ chối pepper cũ sai, có audit.
  - `TestRotatePepperMakesRowsFindableUnderTheNewPepper`, `TestRotatePepperIsResumableAndIdempotent`, `TestRotatePepperRejectsAWrongOldPepper`, `TestRotatePepperIsAudited`

**pool_limit_test.go** (1 test) — openPool từ chối số kết nối quá nhiều.
  - `TestOpenPoolRejectsTooManyConnections`

**risk_score_test.go** (1 test) — riskScore16 kiểm tra khoảng 0..100.
  - `TestRiskScore16`

**sealed_test.go** (4 test · 1 hàm phụ trợ) — Entry mã hóa khi lưu, từ chối khi không có sealer, chuyển bảng legacy sang sealed, scrubAuditDetail.
  - `TestEntriesAreEncryptedAtRest`, `TestWithoutSealerIsRefused`, `TestConvertLegacyTableToSealed`, `TestScrubAuditDetail`

**store_test.go** (6 test · 5 hàm phụ trợ) — Vòng đời entry, phân trang, import + changes, admin/phiên/API key, ChangesSince báo Pending sau transaction mở, sắp xếp xid theo số.
  - `TestEntriesLifecycle`, `TestListPagination`, `TestImportAndChanges`, `TestAdminsSessionsAPIKeys`, `TestChangesSinceReportsPendingBehindOpenTransaction`, `TestChangesSinceOrdersXIDNumerically`

**urlmigrate_test.go** (4 test · 2 hàm phụ trợ) — URL path migration: chuyển entry legacy, gộp va chạm, chạy một lần + có audit, luật v2.
  - `TestURLPathMigrationMovesLegacyEntries`, `TestURLPathMigrationMergesCollisions`, `TestURLPathMigrationRunsOnceAndIsAudited`, `TestURLPathMigrationV2Rules`


### internal/testutil/pgfault

**pgfault_test.go** (5 test · 2 hàm phụ trợ) — Proxy trong suốt tới khi bị bảo lỗi, cắt đúng vòng, cắt trong transaction thì rollback, cắt khi stream, mất ack của COMMIT.
  - `TestProxyIsTransparentUntilToldToFail`, `TestFailAtRoundTripCutsExactlyThere`, `TestCutInsideATransactionRollsItBack`, `TestFailAfterServerBytesCutsAStreamingResult`, `TestFailAfterRoundTripLosesTheCommitAcknowledgement`


### internal/verify

**pg_test.go** (2 test · 3 hàm phụ trợ) — Verify trên Postgres thật; lấy mẫu bằng TABLESAMPLE.
  - `TestPGVerify`, `TestPGSampleUsesTableSample`

**verify_test.go** (6 test · 9 hàm phụ trợ) — Verifier: filter đúng thì không âm tính giả, hash thiếu bị bắt và tự chữa, ghi chưa đồng bộ không phải báo động giả, dòng bị xóa lúc kiểm, dòng bị ghi lại giữa hai lần kiểm bị bỏ, dedupeSample.
  - `TestCorrectFilterHasNoFalseNegatives`, `TestMissingHashIsCaughtAndHealed`, `TestUnsyncedWriteIsNotAFalseAlarm`, `TestRowRemovedDuringCheckIsNotAFalseAlarm`, `TestRowRewrittenBetweenRechecksIsDiscarded`, `TestDedupeSampleCapsAndDedupes`

---

# Phần C — Thống kê đối chiếu

Số hàm/method cấp package đếm trực tiếp từ mã nguồn (`^func `), dùng để kiểm tra menu ở Phần A không sót.

| Folder | File | Số hàm |
|---|---|---:|
| `cmd/bench` | `main.go` | 10 |
| `cmd/gencsv` | `main.go` | 1 |
| `cmd/multitest` | `main.go` | 21 |
| `cmd/rekey` | `main.go` | 4 |
| `cmd/risktest` | `main.go` | 21 |
| `cmd/rotate-pepper` | `main.go` | 2 |
| `cmd/server` | `main.go` | 6 |
| `cmd/server` | `redis.go` | 10 |
| `cmd/server` | `supervise.go` | 2 |
| `internal/apikey` | `apikey.go` | 14 |
| `internal/auth` | `auth.go` | 14 |
| `internal/bloom` | `bloom.go` | 12 |
| `internal/cache` | `cache.go` | 5 |
| `internal/changefeed` | `changefeed.go` | 19 |
| `internal/changefeed` | `notify.go` | 14 |
| `internal/checker` | `checker.go` | 13 |
| `internal/config` | `config.go` | 14 |
| `internal/filter` | `fuse.go` | 11 |
| `internal/filter` | `layered.go` | 18 |
| `internal/handler` | `admin_auth.go` | 4 |
| `internal/handler` | `admin_entries.go` | 17 |
| `internal/handler` | `admin_import.go` | 17 |
| `internal/handler` | `admin_inspector.go` | 6 |
| `internal/handler` | `admin_inspector_source.go` | 5 |
| `internal/handler` | `admin_manage.go` | 12 |
| `internal/handler` | `api.go` | 6 |
| `internal/handler` | `handler.go` | 15 |
| `internal/handler` | `middleware.go` | 13 |
| `internal/inspector` | `inspector.go` | 11 |
| `internal/metrics` | `metrics.go` | 2 |
| `internal/model` | `model.go` | 4 |
| `internal/normalize` | `key.go` | 3 |
| `internal/normalize` | `normalize.go` | 3 |
| `internal/normalize` | `phone.go` | 1 |
| `internal/normalize` | `url.go` | 13 |
| `internal/scaletest` | `doc.go` | 0 |
| `internal/seal` | `seal.go` | 16 |
| `internal/snapshot` | `snapshot.go` | 5 |
| `internal/snapshot` | `syncer.go` | 20 |
| `internal/store` | `admins.go` | 14 |
| `internal/store` | `apikeys.go` | 8 |
| `internal/store` | `auditchain.go` | 6 |
| `internal/store` | `changes.go` | 3 |
| `internal/store` | `entries.go` | 17 |
| `internal/store` | `filtersnap.go` | 20 |
| `internal/store` | `import.go` | 4 |
| `internal/store` | `keys.go` | 4 |
| `internal/store` | `notify.go` | 4 |
| `internal/store` | `pepper.go` | 1 |
| `internal/store` | `sealed.go` | 4 |
| `internal/store` | `sealmigrate.go` | 8 |
| `internal/store` | `store.go` | 9 |
| `internal/store` | `urlmigrate.go` | 4 |
| `internal/store` | `verify.go` | 2 |
| `internal/testutil/pgfault` | `pgfault.go` | 15 |
| `internal/verify` | `verify.go` | 10 |
| `web` | `embed.go` | 0 |
| **Tổng** | **57 file Go (không tính test)** | **517** |

Ngoài ra: 2 file Go không có hàm (`web/embed.go`, `internal/scaletest/doc.go`), 2 hàm JS có tên (`openRows`, `closeRow`) cùng các handler ẩn danh trong `web/static`, 16 hàm shell trong `scripts/` (8 ở `e2e.sh`, 7 ở `multi-test.sh`, 1 ở `scale-test.sh`; `deploy/multi/10-replication.sh` và `.bat` là script thẳng, không có hàm), 8 file migration SQL, 9 template HTML.
