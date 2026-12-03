# Menu Hàm VSF — Theo Folder

> Tài liệu này liệt kê **toàn bộ file và hàm** trong dự án VSF theo thứ tự folder.
> Mỗi hàm kèm mô tả ngắn để bạn nhanh chóng định vị khi đọc code.
> Sinh tự động từ AST – cập nhật lại bằng `scratch/gen_menu.py`.

---

## Mục lục nhanh

- [cmd/bench](#cmdbench)
- [cmd/gencsv](#cmdgencsv)
- [cmd/multitest](#cmdmultitest)
- [cmd/rekey](#cmdrekey)
- [cmd/risktest](#cmdrisktest)
- [cmd/rotate-pepper](#cmdrotate-pepper)
- [cmd/server](#cmdserver)
- [internal/apikey](#internalapikey)
- [internal/auth](#internalauth)
- [internal/bloom](#internalbloom)
- [internal/cache](#internalcache)
- [internal/changefeed](#internalchangefeed)
- [internal/checker](#internalchecker)
- [internal/config](#internalconfig)
- [internal/filter](#internalfilter)
- [internal/handler](#internalhandler)
- [internal/inspector](#internalinspector)
- [internal/metrics](#internalmetrics)
- [internal/model](#internalmodel)
- [internal/normalize](#internalnormalize)
- [internal/scaletest](#internalscaletest)
- [internal/search](#internalsearch)
- [internal/seal](#internalseal)
- [internal/snapshot](#internalsnapshot)
- [internal/store](#internalstore)
- [internal/testutil/pgfault](#internaltestutilpgfault)
- [internal/verify](#internalverify)
- [web](#web)

---

## 📦 File sản xuất (Production)


## `cmd/bench`

### cmd/bench/main.go

- `func resolveSeed(seed int64) int64` — resolveSeed trả về seed cơ sở của lượt chạy. 0 nghĩa là lấy theo thời gian, để mỗi lượt chạy
sinh một dãy khóa khác nhau (seed cố định làm các lượt "phát lại" cùng một dãy khóa, khiến
tỉ lệ trúng cache bị đẩy cao giả tạo). Truyền một số khác 0 để chạy lại đúng một dãy cũ.
- `func workerSeed(base int64, worker int) int64` — workerSeed cho mỗi luồng một seed riêng, suy ra từ seed cơ sở.
- `func newPicker(dist string, s float64, n int, rng *rand.Rand) (func() int, error)` — newPicker trả về hàm chọn chỉ số khóa trong [0, n). "uniform" chọn đều; "zipf" lệch về các
chỉ số đầu (khóa nóng), giống lưu lượng thật hơn. Zipf yêu cầu s > 1.
- `func classify(err error) string` — classify gom lỗi kết nối vào vài nhóm dễ đọc, thay vì chỉ đếm chung là mã 0.
- `func parseLayers(text string) map[string]float64` — parseLayers đọc bộ đếm vsf_check_layer_total từ văn bản /metrics.
- `func layerDelta(before, after map[string]float64) map[string]float64` — layerDelta là hiệu after - before. Một nhãn chưa xuất hiện ở before được coi là 0
(Prometheus chỉ tạo bộ đếm có nhãn sau lần tăng đầu tiên).
- `func cacheHitRatio(d map[string]float64) (ratio float64, ok bool)` — cacheHitRatio = cache / (cache + db): trong các request mà Bloom nói "có thể có", bao nhiêu
phần được cache trả lời. ok=false khi chưa có lượt tra nào.
- `func fetchLayers(url string) (map[string]float64, error)` — fetchLayers đọc số lượt tra cứu theo từng lớp (Bloom, cache, DB) từ endpoint metrics.
- `func main()` — main chạy benchmark: đọc tham số, sinh tải và in kết quả.
- `func run(args []string, out io.Writer) error` — run là phần thân của main, tách ra để test được: nhận tham số và nơi in kết quả.


## `cmd/gencsv`

### cmd/gencsv/main.go

- `func main()` — main sinh file CSV dữ liệu giả để test import.


## `cmd/multitest`

### cmd/multitest/main.go

- `func ok(cond bool, format string, a ...any)` — Kiểm tra điều kiện; in FAIL và thoát nếu sai.
- `func note(format string, a ...any)` — In dòng ghi chú có timestamp vào output multitest.
- `func newNode(name, base, tok string) *node` — Tạo node đại diện cho một pod server (name, base URL, auth token).
- `func (n *node) do(method, path string, form url.Values, hdr map[string]string) (int, string, error)` — Gửi HTTP request tới node; trả về status, body và lỗi.
- `func (n *node) ready() bool` — Kiểm tra pod có sẵn sàng nhận request (health check) không.
- `func (n *node) waitReady(limit time.Duration) (time.Duration, bool)` — Đợi pod sẵn sàng trong giới hạn thời gian; trả về thời gian chờ.
- `func (n *node) login(email, pass string) error` — Đăng nhập admin vào pod để lấy session cookie.
- `func (n *node) write(method, path string, form url.Values) (int, string, error)` — Gửi form POST/PUT/DELETE tới Admin API và kiểm tra status.
- `func (n *node) newAPIKey(name string) (string, error)` — Tạo API key mới qua Admin API và trả về giá trị key.
- `func phoneNumber() string` — Sinh số điện thoại ngẫu nhiên dạng +84xxxxxxxxx.
- `func entryForm(phone, status string) url.Values` — Tạo url.Values chứa phone + status để POST lên Admin API.
- `func (n *node) latestEntryID() (string, error)` — Lấy ID của entry mới nhất trong danh sách qua Admin API.
- `func (n *node) blacklisted(key, phone string) (bool, error)` — Gửi /v1/check tới pod; trả về true nếu số/URL bị blacklist.
- `func waitFor(limit time.Duration, f func() bool) (time.Duration, bool)` — Poll hàm f() cho đến khi trả về true hoặc hết timeout.
- `func pcts(d []time.Duration) string` — Tính và format p50/p95/p99 từ slice time.Duration.
- `func propagation(nodes []*node, key string, rounds int)` — Đo thời gian lan truyền entry từ pod ghi tới các pod khác.
- `func (c control) run(tmpl, name, def string) error` — Chạy một kịch bản kiểm thử theo template tên.
- `func rolling(nodes []*node, key string, ctl control)` — Kịch bản rolling update: ghi liên tục trong khi restart từng pod.
- `func (n *node) isLeader() (bool, bool)` — Kiểm tra pod hiện tại có đang là leader snapshot không.
- `func leaderScenario(nodes []*node, key string, ctl control, snapPoll time.Duration)` — Kịch bản: chuyển đổi leader; kiểm tra snapshot nhất quán.
- `func main()` — Điểm vào công cụ kiểm thử đa pod; parse flag và chạy từng kịch bản.


## `cmd/rekey`

### cmd/rekey/main.go

- `func main()` — main là điểm vào của công cụ rekey: chạy run và thoát với mã lỗi nếu có lỗi.
- `func run(args []string) error` — run đọc cấu hình, nối database và thực hiện theo cờ đã chọn (-status, -dry-run hoặc chạy thật).
- `func runContext(ctx context.Context, args []string) error` — runContext là phần thân của run với context do người gọi cấp: Ctrl+C (hoặc test) hủy context này để dừng giữa chừng.
- `func printStatus(ctx context.Context, st *store.Store, sl *seal.Sealer) error` — printStatus in số dòng theo từng phiên bản khóa và cho biết các phiên bản có đọc được không.


## `cmd/risktest`

### cmd/risktest/main.go

- `func newNode(base, token string) *node` — Tạo node đại diện cho một pod server (name, base URL, auth token).
- `func (n *node) do(method, path string, body io.Reader, hdr map[string]string) (int, string, error)` — Gửi HTTP request tới node; trả về status, body và lỗi.
- `func (n *node) form(method, path string, f url.Values, extra map[string]string) (int, string, error)` — Tạo url.Values từ cặp key-value để POST lên API.
- `func (n *node) login(email, pass string) error` — Đăng nhập admin vào pod để lấy session cookie.
- `func (n *node) write(method, path string, f url.Values) (int, string, error)` — Gửi form POST/PUT/DELETE tới Admin API và kiểm tra status.
- `func (n *node) newAPIKey() (string, error)` — Tạo API key mới qua Admin API và trả về giá trị key.
- `func entryForm(phone, status string) url.Values` — Tạo url.Values chứa phone + status để POST lên Admin API.
- `func (n *node) latestEntryID() (string, error)` — Lấy ID của entry mới nhất trong danh sách qua Admin API.
- `func (n *node) check(key, phone string) (bool, error)` — Gửi /v1/check tới pod; trả về true nếu số/URL bị blacklist.
- `func (n *node) metric(name string) (float64, bool)` — Đọc một metric cụ thể từ endpoint /metrics của pod.
- `func phone() string` — Sinh số điện thoại ngẫu nhiên dạng +84xxxxxxxxx.
- `func pcts(d []time.Duration) string` — Tính và format p50/p95/p99 từ slice time.Duration.
- `func must(err error)` — Kiểm tra lỗi; panic kèm thông báo nếu có lỗi.
- `func main()` — Điểm vào công cụ risktest; parse flag và chạy sub-command.
- `func adminFlags(fs *flag.FlagSet) (email, pass *string)` — Parse các flag admin (host, email, password) từ command line.
- `func cmdSetup(args []string)` — Sub-command setup: tạo admin user và API key khởi tạo.
- `func uploadCSV(n *node, path string) error` — Upload file CSV blacklist qua Admin API import.
- `func cmdFresh(args []string)` — Sub-command fresh: reset toàn bộ dữ liệu và import lại từ CSV.
- `func docker(args ...string) (string, error)` — Chạy lệnh docker (start/stop/restart) cho một service trong compose.
- `func cmdRedis(args []string)` — Sub-command redis: đo ảnh hưởng khi Redis down/up.
- `func cmdImport(args []string)` — Sub-command import: đo thời gian import lớn và changefeed bắt kịp.


## `cmd/rotate-pepper`

### cmd/rotate-pepper/main.go

- `func main()` — main là điểm vào của công cụ rotate-pepper: chạy run và thoát với mã lỗi nếu có lỗi.
- `func run(args []string) error` — run đọc cấu hình cả pepper cũ và mới, rồi chuyển các dòng (hoặc chỉ kiểm tra khi -dry-run).


## `cmd/server`

### cmd/server/main.go

- `func main()` — main là điểm vào của server: chạy run và thoát với mã lỗi nếu có lỗi.
- `func run(log *slog.Logger) error` — run khởi tạo toàn bộ hệ thống (cấu hình, DB, Redis, Bloom, changefeed, HTTP server) và chạy đến khi nhận tín hiệu dừng.
- `func serve(ctx context.Context, stop context.CancelFunc, log *slog.Logger) error` — serve chạy server cho tới khi ctx bị hủy (tín hiệu dừng, hoặc test hủy trực tiếp) hoặc có lỗi nghiêm trọng.
- `func backgroundJobs(ctx context.Context, log *slog.Logger, st *store.Store, feed *changefeed.Feed,
	keys *apikey.Service, cfg config.Config)` — backgroundJobs chạy các vòng nền (flush lượt dùng API key, dọn phiên và changelog; filter làm mới qua snapshot.Syncer, không rebuild mỗi pod), mỗi vòng được giám sát và khởi động lại khi panic.
- `func bootstrapAdmin(ctx context.Context, st *store.Store, cfg config.Config, log *slog.Logger) error` — bootstrapAdmin tạo tài khoản admin đầu tiên từ BOOTSTRAP_ADMIN_* khi bảng admin còn trống.
- `func b2f(b bool) float64` — Chuyển bool thành float64 (1.0 / 0.0) để xuất metric Prometheus.

### cmd/server/redis.go

- `func redisTuningFromEnv() redisTuning` — redisTuningFromEnv đọc REDIS_OP_TIMEOUT, REDIS_BREAKER_FAILURES, REDIS_BREAKER_COOLOFF (giá trị sai -> mặc định).
- `func newRequestRedis(addr, password string, t redisTuning) *redis.Client` — newRequestRedis tạo client cho đường request: mọi thao tác bị chặn bởi min(ctx, OpTimeout), có circuit breaker.
- `func newPubSubRedis(addr, password string) *redis.Client` — newPubSubRedis tạo client riêng cho Subscribe: kết nối dài hạn, không breaker; ReceiveTimeout/Ping trong
changefeed tự phát hiện mất kết nối. PoolSize nhỏ vì chỉ có một subscription.
- `func newRedisBreaker(threshold int, cooloff time.Duration) *redisBreaker` — Tạo circuit breaker 3 trạng thái (Closed/Open/HalfOpen) cho Redis client.
- `func (b *redisBreaker) allow() (bool, bool)` — allow trả (được chạy, là lệnh thăm dò).
- `func (b *redisBreaker) done(err error, probe bool)` — done ghi nhận kết quả. Chỉ lỗi hạ tầng (mạng, timeout, pool) mới tính; redis.Nil và lỗi reply của server thì không.
- `func isRedisInfraErr(err error) bool` — Kiểm tra lỗi có phải lỗi hạ tầng Redis (mạng/kết nối) hay lỗi phản hồi server.
- `func (b *redisBreaker) DialHook(next redis.DialHook) redis.DialHook` — Hook go-redis: theo dõi lần kết nối mới để cập nhật trạng thái circuit breaker.
- `func (b *redisBreaker) ProcessHook(next redis.ProcessHook) redis.ProcessHook` — Hook go-redis: theo dõi từng lệnh đơn để cập nhật trạng thái circuit breaker.
- `func (b *redisBreaker) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook` — Hook go-redis: theo dõi pipeline lệnh để cập nhật trạng thái circuit breaker.

### cmd/server/supervise.go

- `func supervise(ctx context.Context, log *slog.Logger, name string, delay time.Duration, fn func(context.Context))` — supervise chạy một vòng nền sống lâu và khởi động lại nó sau khi panic.

Vì sao khởi động lại thay vì chỉ recover: các vòng này (poll changefeed, các job định kỳ) là thứ giữ Bloom filter và
bộ đếm API key luôn cập nhật. Nếu một vòng panic và panic chỉ bị nuốt, hoặc để nó làm sập process, thì hoặc vòng biến mất
trong khi server vẫn trông khỏe (đúng kiểu đình trệ im lặng như C1), hoặc mọi client mất server. Ghi log kèm stack, đếm lại
(vsf_background_panics_total) và khởi động lại vòng giúp server vẫn đúng, còn /readyz vẫn báo changefeed không khỏe qua Lag()
nếu nó không hồi phục được.

Vòng trả về bình thường (context của nó đã bị hủy) thì kết thúc giám sát. Lúc khởi động lại có chờ delay, nhưng dừng ngay
nếu ctx bị hủy.
- `func runGuarded(ctx context.Context, log *slog.Logger, name string, delay time.Duration, fn func(context.Context)) (clean bool)` — runGuarded chạy fn đúng một lần và báo cho biết nó có trả về bình thường không (false nghĩa là đã panic).


## `internal/apikey`

### internal/apikey/apikey.go

- `func randString(n int) (string, error)` — randString tạo chuỗi ngẫu nhiên n ký tự dùng cho phần bí mật của API key.
- `func Generate() (full, prefix string, hash []byte, err error)` — Generate tạo API key mới: trả về key đầy đủ (chỉ hiện một lần), tiền tố hiển thị và hash của phần bí mật.
- `func HashSecret(secret string) []byte` — HashSecret băm phần bí mật của API key bằng SHA-256 để lưu.
- `func Parse(full string) (prefix, secret string, ok bool)` — Parse tách API key đầy đủ thành tiền tố và phần bí mật; ok là false nếu sai định dạng.
- `func NewService(st Store, rdb *redis.Client, defaultRPS int) *Service` — NewService tạo dịch vụ API key với store, Redis (có thể nil) và RPS mặc định.
- `func (s *Service) Authenticate(ctx context.Context, full, ip string) (*model.APIKey, error)` — Authenticate xác thực API key. ip là địa chỉ của caller (chỉ dùng để giới hạn tốc độ tra DB
cho các prefix chưa có trong cache, xem allowLookup); nó không ảnh hưởng tới kết quả xác thực.
- `func (s *Service) lookup(ctx context.Context, prefix, ip string) (*model.APIKey, error)` — lookup tìm API key theo tiền tố: đọc cache trước, nếu trượt thì tra DB (có giới hạn theo IP).
- `func (s *Service) load(ctx context.Context, prefix string) (*model.APIKey, error)` — load tra Postgres theo prefix và ghi cache (kể cả cache âm). Tách khỏi ctx của người gọi để người dẫn đầu bị hủy
không làm hỏng những người đi theo.
- `func (s *Service) allowLookup(ctx context.Context, ip string) bool` — allowLookup trả false khi ip đã vượt ipLookupRPS/ipLookupBurst lượt tra DB (cache-miss) trong
giây hiện tại. ip rỗng (ví dụ test không quan tâm tới IP) luôn được coi là một caller chung,
giới hạn như một IP duy nhất.
- `func (s *Service) Allow(ctx context.Context, k *model.APIKey, units int) error` — Allow tiêu units token khỏi bộ đếm tốc độ của k, trong đó units là số mục THẬT SẼ được xử lý
(1 cho /v1/check, len(items) cho /v1/check/batch — xem apiCheckBatch). rps_limit vì vậy luôn có
nghĩa là "số mục mỗi giây", không phải "số lần gọi mỗi giây": một batch 100 mục và 100 lần gọi
riêng lẻ tốn đúng số token như nhau. burst mặc định = rps_limit, nên một batch đơn lẻ lớn hơn rps_limit
luôn bị chặn (bucket không bao giờ giữ đủ token). Muốn cho phép batch lớn hơn rps_limit, đặt
max_batch của key (tối đa checker.MaxBatch): burst khi đó là max(rps_limit, max_batch), còn thông
lượng duy trì vẫn đúng rps_limit. Xem M1 trong docs/ATTACK_PUBLIC_API.md.
- `func (s *Service) checkDailyQuota(ctx context.Context, k *model.APIKey, units int) error` — checkDailyQuota kiểm tra và trừ hạn mức theo ngày của key (dùng Redis; lỗi Redis thì cho qua và đếm metric).
- `func (s *Service) FlushLastUsed(ctx context.Context) error` — FlushLastUsed ghi thời điểm dùng gần nhất đã đệm xuống database theo lô.
- `func (s *Service) Invalidate(prefix string)` — Invalidate xóa key khỏi cache theo tiền tố để thu hồi hoặc đổi có hiệu lực ngay.
- `func (s *Service) redisAllow(ctx context.Context, key string, rps float64, burst, units int) (bool, error)` — redisAllow trừ units token khỏi bucket key. Lỗi Redis (hoặc quá hạn 50ms) trả err để caller quyết định; mỗi lỗi
được đếm vào vsf_ratelimit_backend_errors_total.


## `internal/auth`

### internal/auth/auth.go

- `func HashPassword(password string) (string, error)` — HashPassword băm mật khẩu bằng argon2id với salt ngẫu nhiên, trả về chuỗi chứa tham số để xác minh sau này.
- `func VerifyPassword(password, encoded string) bool` — VerifyPassword kiểm tra mật khẩu với chuỗi hash đã lưu, so sánh theo thời gian hằng số.
- `func BurnTime(password string)` — BurnTime tốn thời gian bằng một lần xác minh mật khẩu, để khi email không tồn tại thì phản hồi vẫn chậm như khi có tồn tại.
- `func NewToken() (token string, hash []byte, err error)` — NewToken tạo token ngẫu nhiên 32 byte và hash của nó (chỉ lưu hash).
- `func HashToken(token string) []byte` — HashToken băm token bằng SHA-256 để lưu vào database.
- `func NewThrottle(max int, window time.Duration) *Throttle` — NewThrottle tạo bộ đếm giới hạn số lần thất bại trong một cửa sổ thời gian.
- `func (t *Throttle) prune(key string, now time.Time) []time.Time` — prune bỏ các thời điểm thất bại đã quá cửa sổ và trả về danh sách còn lại của khóa.
- `func (t *Throttle) Allowed(key string) bool` — Allowed cho biết khóa còn được phép thử đăng nhập hay đã vượt giới hạn.
- `func (t *Throttle) Fail(key string)` — Fail ghi nhận một lần thất bại cho khóa.
- `func (t *Throttle) Count(key string) int` — Count trả số lần thất bại còn nằm trong cửa sổ của key.
- `func (t *Throttle) Reset(key string)` — Reset xóa bộ đếm của khóa (khi đăng nhập thành công).
- `func SignDevice(secret, email string, now time.Time) string` — SignDevice tạo token "thiết bị tin cậy" gắn với một email: "<unix>.<hmac>". Cấp sau lần đăng nhập thành công; lần
sau thiết bị này không bị giới hạn rộng theo email (kẻ tấn công dò mật khẩu từ nhiều IP không khóa được người dùng
thật). Token không thay thế mật khẩu: nó chỉ miễn giới hạn đó, mật khẩu vẫn phải đúng.
- `func VerifyDevice(secret, email, token string, now time.Time, maxAge time.Duration) bool` — VerifyDevice kiểm tra token của SignDevice: đúng email, đúng chữ ký, chưa quá maxAge và không ở tương lai.
- `func deviceMAC(secret, email, ts string) string` — deviceMAC tính HMAC của email và dấu thời gian bằng secret, dùng cho token thiết bị tin cậy.


## `internal/bloom`

### internal/bloom/bloom.go

- `func New(expectedItems uint64) *Filter` — New tạo Bloom filter với số phần tử dự kiến và tỉ lệ dương giả mục tiêu.
- `func (f *Filter) probe(h, i uint64) uint64` — probe tính vị trí bit thứ i cho hash h (double hashing).
- `func (f *Filter) Add(h uint64)` — Add thêm một hash vào filter.
- `func (f *Filter) Test(h uint64) bool` — Test cho biết hash có thể có trong filter hay không (không bao giờ bỏ sót hash đã thêm).
- `func (f *Filter) SizeBytes() uint64` — SizeBytes trả về bộ nhớ filter đang dùng (byte).
- `func NewManager() *Manager` — NewManager tạo Manager quản lý filter hiện tại và filter đang dựng lại.
- `func (m *Manager) Ready() bool` — Ready cho biết filter đã được dựng xong lần đầu hay chưa.
- `func (m *Manager) Items() uint64` — Items trả về số phần tử đã thêm vào filter hiện tại.
- `func (m *Manager) SizeBytes() uint64` — SizeBytes trả về bộ nhớ của filter hiện tại.
- `func (m *Manager) Test(h uint64) bool` — Test kiểm tra hash qua filter hiện tại; khi chưa sẵn sàng thì coi là có thể có (an toàn).
- `func (m *Manager) Add(h uint64)` — Add thêm hash vào filter hiện tại (và vào filter đang dựng lại nếu có).
- `func (m *Manager) Rebuild(ctx context.Context, expectedItems uint64,
	load func(ctx context.Context, emit func(uint64)) error) error` — Rebuild dựng lại filter từ toàn bộ hash trong DB rồi thay thế filter cũ.


## `internal/cache`

### internal/cache/cache.go

- `func (Noop) Get(context.Context, string) ([]byte, bool)` — Get của Noop luôn báo không có, dùng khi không bật Redis.
- `func (Noop) Set(context.Context, string, []byte)` — Set của Noop không làm gì, dùng khi không bật Redis.
- `func NewRedis(rdb *redis.Client, ttl time.Duration) *Redis` — NewRedis tạo cache Redis với TTL cho trước.
- `func (r *Redis) Get(ctx context.Context, key string) ([]byte, bool)` — Get của Redis đọc giá trị theo khóa; trả false nếu không có hoặc lỗi (lỗi được đếm trong metric).
- `func (r *Redis) Set(ctx context.Context, key string, val []byte)` — Set của Redis ghi giá trị vào Redis với TTL đã cấu hình; lỗi chỉ được đếm, không làm hỏng request.


## `internal/changefeed`

### internal/changefeed/changefeed.go

- `func New(src Source, m *filter.Manager, log *slog.Logger) *Feed` — New: Khởi tạo Feed đồng bộ change_log vào filter do m quản lý.
- `func (f *Feed) Epoch() string` — Epoch: Trả về chuỗi định danh phiên bản trạng thái hiện tại của cache và Bloom filter.
- `func (f *Feed) Lag() time.Duration` — Lag: Đo khoảng thời gian từ lần cuối cùng thăm dò (poll) database thành công đến thời điểm hiện tại.
Khi đang subscribe Redis, safety poll chỉ chạy thưa (mặc định 30s) nhưng mọi thay đổi đều đánh thức feed ngay,
nên "đồng bộ" còn được xác nhận bởi kết nối Pub/Sub còn sống (ping định kỳ): Lag lấy mốc gần hơn trong hai mốc.
- `func (f *Feed) TailLen() int` — TailLen: Trả về số lượng bản ghi thay đổi đang tạm chờ sau các transaction database chưa đóng.
Hash của chúng đã được thêm vào Bloom filter, chỉ là con trỏ chưa thể vượt qua chúng.
- `func (f *Feed) StalledFor() time.Duration` — StalledFor: Trả về thời gian mà danh sách đuôi (tail) liên tục bị ứ đọng do transaction dài.
Bằng 0 nếu không có bản ghi nào bị kẹt ở tail.
- `func (f *Feed) TailOverflow() bool` — TailOverflow: Báo hiệu việc danh sách chờ vượt quá ngưỡng an toàn, cảnh báo nguy cơ thiếu sót dữ liệu.
Khác với ứ đọng thông thường, đây là lỗi ảnh hưởng đến tính đúng đắn của dữ liệu.
- `func mixSeq(seq int64) uint64` — mixSeq: Hàm băm số thứ tự seq để tạo dấu vân tay (fingerprint) không phụ thuộc vào thứ tự hàng.
- `func (f *Feed) publishEpoch()` — publishEpoch: Cập nhật và lưu trữ giá trị epoch mới phản ánh đúng trạng thái dữ liệu hiện tại.
Phải được gọi khi đang giữ f.mu. Epoch thay đổi sẽ làm vô hiệu hóa cache cũ ở Redis.
- `func (f *Feed) Filter() *filter.Manager` — Filter trả về Manager của filter đang phục vụ.
- `func (f *Feed) Init(ctx context.Context, expectedItems uint64) error` — Init: full build cục bộ (quét bảng) rồi cài đặt. Chỉ dùng cho test/dev hoặc khi được gọi tường minh;
production khởi động từ snapshot (package snapshot) để N pod không cùng quét bảng.
- `func (f *Feed) BuildStatic(ctx context.Context, expectedItems uint64) (*filter.BinaryFuse8, string, int64, error)` — BuildStatic đọc con trỏ an toàn (Head) rồi quét mọi hash BLACKLIST và dựng lớp cố định.
Đọc Head TRƯỚC khi quét: mọi thay đổi <= con trỏ đã commit trước lúc quét nên đã phản ánh trong kết quả quét;
các thay đổi sau con trỏ được replay khi cài đặt (replay theo đúng thứ tự nên thêm/gỡ lặp lại là vô hại).
- `func (f *Feed) Rebuild(ctx context.Context, expectedItems uint64) error` — Rebuild: full build cục bộ, rồi cài đặt (replay change_log sau con trỏ). Lỗi thì giữ filter cũ.
- `func (f *Feed) Install(ctx context.Context, l *filter.Layered, src filter.Source) error` — Install replay change_log sau con trỏ của src vào l (khi l CHƯA phục vụ), rồi swap atomic và đặt con trỏ của feed.
Vì replay xong mới swap, không có lúc nào filter đang phục vụ thiếu thay đổi (không âm tính giả).
delta/removed của filter cũ bị bỏ: chúng chỉ chứa thay đổi mà snapshot mới đã gộp (<= con trỏ) hoặc được replay lại (> con trỏ).
- `func apply(l *filter.Layered, c model.Change, seen bool)` — apply áp một thay đổi vào filter.
Gỡ (op=2) đang Pending thì HOÃN: một transaction cũ hơn còn mở có thể commit một lần thêm đứng TRƯỚC nó,
áp gỡ sớm có thể gây âm tính giả; dòng Pending được đọc lại mỗi lần poll nên sẽ được áp khi đã chốt.
Thêm thì áp ngay (dương tính giả là vô hại), và áp lại mỗi lần đọc lại để giữ đúng thứ tự với các lần gỡ.
seen: dòng này đã được áp ở lần poll trước (nằm trong tail cũ) — áp lại nhưng không đếm lại.
- `func (f *Feed) replay(ctx context.Context, l *filter.Layered, x string, s int64, prevTail map[int64]struct{}) (string, int64, map[int64]struct{}, bool, error)` — replay đọc mọi thay đổi sau (x, s) và áp vào l. Trả về con trỏ an toàn mới, tập tail (seq Pending) và cờ tràn.
Khi lỗi giữa chừng, các thay đổi đã áp vẫn nằm trong l; con trỏ trả về là điểm an toàn cuối cùng đã áp.
- `func (f *Feed) finishPoll(tail map[int64]struct{}, overflow bool)` — finishPoll cập nhật tail, epoch và các chỉ số sau một lần đồng bộ thành công. Gọi khi giữ f.mu.
- `func (f *Feed) SyncNow(ctx context.Context) error` — SyncNow: Quét và nạp các thay đổi mới nhất từ bảng change_log vào filter đang phục vụ.
Thêm được nạp ngay, kể cả dòng Pending; gỡ chỉ áp khi dòng đã chốt. Con trỏ an toàn chỉ dịch chuyển
qua các dòng đã hoàn tất hoàn toàn để tránh bỏ sót các transaction commit muộn hơn.
Chưa có filter (chưa ready) thì không làm gì: con trỏ chỉ được đặt bởi Install.
- `func (f *Feed) Run(ctx context.Context, interval time.Duration)` — Run: Vòng lặp chạy nền định kỳ gọi SyncNow theo chu kỳ cố định (không dùng Pub/Sub).
- `func (f *Feed) RunSync(ctx context.Context, safety, fallback time.Duration)` — RunSync: vòng lặp catch-up từ change_log. Chạy SyncNow khi (1) được đánh thức (Wake: có message Pub/Sub,
vừa (re)subscribe, hoặc trạng thái Redis đổi) hoặc (2) hết chu kỳ: safety khi đang subscribe Redis (thưa, chỉ để
phòng message bị mất), fallback khi không có Redis (poll nhanh như trước). Chu kỳ được chọn lại sau mỗi vòng,
và mỗi lần đổi trạng thái đều Wake nên chuyển sang fallback không phải chờ hết chu kỳ safety đang chạy.
Chỉ goroutine này gọi SyncNow cho tín hiệu Pub/Sub: tín hiệu dồn lại trong kênh cap 1 nên không spawn goroutine.

### internal/changefeed/notify.go

- `func NewPublisher(rdb redis.UniversalClient, channel string, log *slog.Logger) *Publisher` — NewPublisher tạo Publisher trên kênh channel (rỗng = DefaultChannel).
- `func EncodeMessage(seqMax int64, changes []model.Change, now time.Time) []byte` — EncodeMessage dựng payload; quá MaxHintHashes thì bỏ danh sách hash.
- `func (p *Publisher) NotifyChanges(ctx context.Context, seqMax int64, changes []model.Change)` — NotifyChanges publish (đồng bộ, timeout ngắn để không giữ request lâu). Không bao giờ trả lỗi.
- `func (f *Feed) Wake()` — Wake đánh thức vòng RunSync (không chặn; nhiều lần gọi dồn thành một lần SyncNow).
- `func (f *Feed) Live() bool` — Live: đang nhận tín hiệu Pub/Sub (safety poll thưa). false = poll nhanh (fallback) hoặc không cấu hình Redis.
- `func (f *Feed) setLive(v bool)` — setLive đổi trạng thái và đánh thức vòng lặp để nó chọn lại chu kỳ poll (và resync ngay khi vừa subscribe lại).
- `func (f *Feed) HandleMessage(payload string)` — HandleMessage áp gợi ý từ một message: add được áp ngay (an toàn), remove bỏ qua (chờ catch-up theo thứ tự seq),
rồi đánh thức catch-up. Gợi ý đã cũ (con trỏ đã vượt seq_max, tức catch-up đã áp mọi dòng của message, có thể cả
một remove sau đó) bị bỏ để không thêm lại một hash vừa bị gỡ.
- `func (f *Feed) observeHintLatency()` — observeHintLatency ghi độ trễ publish -> catch-up xong cho message sớm nhất đang chờ.
- `func (f *Feed) Subscribe(ctx context.Context, rdb redis.UniversalClient, channel string)` — Subscribe chạy đến khi ctx hủy: giữ subscription Redis trên channel, đẩy message vào HandleMessage.
(Re)subscribe thành công -> live + resync ngay. Lỗi/mất kết nối -> fallback poll nhanh, thử lại với backoff.
- `func (f *Feed) subscribeOnce(ctx context.Context, rdb redis.UniversalClient, channel string, onOK func()) error` — subscribeOnce giữ một subscription cho tới khi có lỗi. ReceiveTimeout + Ping phát hiện kết nối chết cả khi kênh im lặng.
- `func (f *Feed) noteSeen(seq int64)` — noteSeen ghi nhận seq lớn nhất đã đọc được từ change_log (CAS max, an toàn đồng thời).
- `func (f *Feed) noteWant(seq int64)` — noteWant ghi nhận seq_max lớn nhất đã được báo qua Pub/Sub.
- `func (f *Feed) Pending() bool` — Pending: feed biết có thay đổi đã commit (qua Pub/Sub) mà catch-up chưa đọc được (nguồn đọc đang trễ).
Khi true, filter có thể chứa hash vừa được gợi ý mà DB đọc (replica) chưa có dòng: checker không được cache kết quả âm.
- `func (f *Feed) trackCatchUp(behindSince time.Time, retry time.Duration) (time.Time, time.Duration)` — trackCatchUp cập nhật trạng thái chờ sau một lần SyncNow thành công. Trả (behindSince, retry) cho vòng tiếp theo:
behindSince zero = không chờ (dùng chu kỳ poll thường).


## `internal/checker`

### internal/checker/checker.go

- `func New(region string, f Filter, c cache.Cache, finder EntryFinder, e Epocher) *Checker` — New tạo Checker với vùng mặc định, bộ lọc Bloom, cache, nguồn tra cứu DB và epoch.
- `func (c *Checker) SetCacheSealer(cs CacheSealer)` — SetCacheSealer bật việc mã hóa những gì checker ghi vào cache, và dùng chỉ mục blind có khóa
(không dùng số điện thoại/URL gốc) trong khóa cache.
- `func ValidRegion(region string) bool` — ValidRegion: kiểm tra mã vùng có được thư viện số điện thoại hỗ trợ hay không (phân biệt hoa thường: "VN").
- `func (c *Checker) Check(ctx context.Context, typ normalize.Type, raw string) (Result, error)` — Check kiểm tra một giá trị có trong blacklist hay không: chuẩn hóa, lọc Bloom, cache, rồi tra DB nếu cần.
- `func (c *Checker) CheckRegion(ctx context.Context, typ normalize.Type, raw, region string) (Result, error)` — CheckRegion giống Check nhưng cho phép client chỉ định vùng để hiểu số nội địa (M10). region rỗng = mặc định.
Khóa cache dựa trên giá trị đã chuẩn hóa (E.164) nên không bị lẫn giữa các vùng.
- `func (c *Checker) pending() bool` — pending: feed đang biết có thay đổi chưa áp (xem Pender). Epocher không cài Pender thì luôn false.
- `func (c *Checker) finish(res Result, m *Match) Result` — finish điền kết quả (blacklisted hoặc safe) và tăng metric tương ứng.
- `func best(entries []model.Entry) *Match` — best chọn entry thắng (xem bestWithExpiry) và chuyển thành Match.
- `func bestWithExpiry(entries []model.Entry) (*Match, *time.Time)` — bestWithExpiry như best, nhưng trả thêm thời điểm hết hạn của entry được chọn.

Ưu tiên: WHITELIST thắng mọi BLACKLIST (kể cả luật domain/prefix rộng hơn); trong cùng nhóm status thì
risk cao nhất, hòa thì id nhỏ nhất.
- `func (c *Checker) CheckBatch(ctx context.Context, items []Item) []BatchResult` — CheckBatch kiểm tra nhiều mục song song (tối đa 16 goroutine) và giữ nguyên thứ tự kết quả.
- `func (c *Checker) checkItem(ctx context.Context, it Item) (out BatchResult)` — checkItem xử lý đúng một mục của batch và không bao giờ để panic thoát ra ngoài.

Vì sao cần: CheckBatch chạy mỗi mục trong goroutine riêng, mà chimw.Recoverer chỉ bắt panic ở
goroutine của request. Trong Go, một panic không ai bắt ở BẤT KỲ goroutine nào sẽ kết thúc cả
process, nên một đầu vào lạ làm một thư viện (phonenumbers, idna, publicsuffix...) panic sẽ đủ để
một request vô danh sập cả server. Các mục của batch độc lập nhau (mỗi mục chỉ ghi vào ô kết quả
của nó), nên cô lập lỗi theo từng mục là an toàn: mục lỗi trả "internal error", các mục còn lại
vẫn có kết quả đúng.

Cố ý KHÔNG dùng chung một helper "an toàn" cho mọi goroutine của dự án: mỗi nơi cần chính sách
khác nhau (job import phải đánh dấu failed, vòng lặp nền nên khởi động lại hoặc để sập), xem
docs/BAO_CAO_TONG_HOP.md.
- `func (c *Checker) sealCache(v cached) ([]byte, error)` — sealCache mã hóa giá trị cache bằng sealer (nếu có) trước khi ghi vào Redis.
- `func (c *Checker) openCache(b []byte, v *cached) error` — openCache giải mã và parse giá trị cache đọc từ Redis.


## `internal/config`

### internal/config/config.go

- `func Load() (Config, error)` — Load: Đọc cấu hình từ các biến môi trường, gán giá trị mặc định và kiểm tra tính hợp lệ.
- `func ParseCIDRs(list string) ([]*net.IPNet, error)` — ParseCIDRs: đọc danh sách CIDR hoặc IP đơn, phân cách bằng dấu phẩy.
- `func retiredDataKeys(environ []string) (map[int16]string, error)` — retiredDataKeys: Thu thập các biến môi trường dạng DATA_KEY_V<n> để nạp danh sách khóa cũ.
- `func (c Config) validate() error` — validate: Kiểm tra tính hợp lệ và các ràng buộc bảo mật bắt buộc của toàn bộ cấu hình.
- `func dbTLSEnforced(dsn string) bool` — dbTLSEnforced: Kiểm tra xem chuỗi kết nối Postgres (DSN) có bắt buộc dùng kết nối mã hóa TLS hay không.
- `func isLoopbackAddr(addr string) bool` — isLoopbackAddr: Kiểm tra xem địa chỉ IP/host được cấu hình có phải là localhost/loopback hay không.
- `func checkPositive(name string, v, max int) error` — checkPositive: Kiểm tra một cấu hình số nằm trong khoảng 1..max; báo lỗi nêu rõ tên biến khi sai.
- `func getenv(key, def string) string` — getenv: Lấy giá trị biến môi trường kiểu chuỗi, trả về giá trị mặc định nếu biến rỗng.
- `func getenvInt(key string, def int) int` — getenvInt: Lấy giá trị biến môi trường kiểu số nguyên, trả về giá trị mặc định nếu không hợp lệ.
- `func getenvFloat(key string, def float64) float64` — getenvFloat: Lấy giá trị biến môi trường kiểu số thực, trả về giá trị mặc định nếu không hợp lệ.
- `func getenvBool(key string, def bool) bool` — getenvBool: Lấy giá trị biến môi trường kiểu boolean, trả về giá trị mặc định nếu không hợp lệ.
- `func getenvDuration(key string, def time.Duration) time.Duration` — getenvDuration: Lấy giá trị biến môi trường kiểu thời lượng (time.Duration), trả về giá trị mặc định nếu không hợp lệ.
- `func (c Config) Warnings() []string` — Warnings: các cảnh báo cấu hình không chặn khởi động nhưng nên được người vận hành biết.
- `func KeyFingerprint(key string) string` — KeyFingerprint: vân tay ngắn (8 byte đầu của SHA-256, dạng hex) của một khóa để đối chiếu với nơi lưu khóa
mà không làm lộ khóa. Khóa rỗng trả về chuỗi rỗng.


## `internal/filter`

### internal/filter/fuse.go

- `func murmur64(h uint64) uint64` — murmur64 is the MurmurHash3 finalizer, used to mix key and seed.
- `func splitmix64(seed *uint64) uint64` — PRNG splitmix64 – sinh số ngẫu nhiên khi khởi tạo BinaryFuse8 filter.
- `func fingerprint(hash uint64) uint8` — Trích 8-bit fingerprint từ hash để lưu vào mảng values[] của BinaryFuse8.
- `func (f *BinaryFuse8) positions(hash uint64) (h0, h1, h2 uint32)` — positions maps a hash to its three slots; they lie in three consecutive segments, so they are always distinct.
- `func (f *BinaryFuse8) init(size uint32)` — Tính kích thước từng segment và cấp phát mảng fingerprint cho BinaryFuse8.
- `func (f *BinaryFuse8) Contains(key uint64) bool` — Contains reports whether key may be in the set (false means definitely not).
- `func (f *BinaryFuse8) SizeBytes() uint64` — SizeBytes is the memory held by the fingerprint array.
- `func DedupeSorted(keys []uint64) []uint64` — DedupeSorted sorts keys in place and removes duplicates, returning the shortened slice.
O(n log n), no extra memory. Binary fuse construction requires unique keys.
- `func BuildBinaryFuse8(keys []uint64) (*BinaryFuse8, error)` — BuildBinaryFuse8 builds a filter from UNIQUE keys (call DedupeSorted first; duplicates make
construction fail). keys is not modified. Construction is O(n) expected time; transient memory is about
15 bytes per key on top of keys (counts, xor-hashes, queue and the peel stack).
- `func (f *BinaryFuse8) WriteTo(w io.Writer) (int64, error)` — WriteTo serialises the filter (little-endian header followed by the fingerprints).
- `func ReadBinaryFuse8(r io.Reader, maxBytes uint64) (*BinaryFuse8, error)` — ReadBinaryFuse8 is the inverse of WriteTo; it validates the geometry so a corrupt input cannot cause
out-of-range reads in Contains.

### internal/filter/layered.go

- `func NewLayered(static *BinaryFuse8, deltaCap uint64) *Layered` — NewLayered wraps a static filter with empty delta/removed layers. deltaCap is the number of items the delta Bloom is
sized for (FPR grows past it, but it never produces false negatives).
- `func DefaultDeltaCapacity(staticItems uint64) uint64` — DefaultDeltaCapacity sizes the delta layer at 5% of the static set (at least MinDeltaCapacity).
- `func (l *Layered) Test(h uint64) bool` — Test reports whether h may be blacklisted (false = definitely not).
- `func (l *Layered) Add(h uint64)` — Add records a hash added after the snapshot.
- `func (l *Layered) Readd(h uint64)` — Readd is Add without counting the item: used when the same change-log row is applied again (a pending row
re-read on the next poll), so it is re-applied in order after any removal without inflating the item count.
- `func (l *Layered) Remove(h uint64)` — Remove records a hash removed after the snapshot.
- `func (l *Layered) Static() *BinaryFuse8` — Static returns the immutable layer.
- `func (l *Layered) Stats() Stats` — Stats returns sizes of the three layers. Bytes counts the static array, the delta bits and ~48 bytes per
removed-map entry (Go map overhead estimate).
- `func (l *Layered) DeltaFillRatio() float64` — DeltaFillRatio is items added to the delta layer divided by the capacity it was sized for. Past 1.0 its
false-positive rate climbs fast (4x capacity measured ~68% FPR in docs/SCALE_TEST.md 11.3), so the snapshot leader
rebuilds before that (see snapshot.Config.DeltaRebuildRatio).
- `func NewManager() *Manager` — NewManager returns a Manager with no filter (not ready).
- `func (m *Manager) Ready() bool` — Ready reports whether a filter is installed. A pod must not receive traffic before this.
- `func (m *Manager) Test(h uint64) bool` — Test is conservative while not ready (returns true so callers fall through to the DB). This is only an internal
safety net: /readyz keeps the pod out of the load balancer until a filter is installed.
- `func (m *Manager) Current() *Layered` — Current returns the active filter (nil if not ready).
- `func (m *Manager) Swap(l *Layered, src Source)` — Swap installs l as the active filter.
- `func (m *Manager) Source() Source` — Source returns where the active filter came from (zero if none).
- `func (m *Manager) Items() uint64` — Items is the number of items in the static layer plus delta adds.
- `func (m *Manager) DeltaPressure() (fill float64, removed int64)` — DeltaPressure returns the active filter's delta fill ratio and removed-set size (0, 0 when not ready).
- `func (m *Manager) SizeBytes() uint64` — SizeBytes is the approximate memory of the active filter.


## `internal/handler`

### internal/handler/admin_auth.go

- `func (h *Handler) deviceCookieName() string` — deviceCookieName trả về tên cookie của thiết bị tin cậy, theo cùng quy tắc với cookie phiên.
- `func (h *Handler) loginPage(w http.ResponseWriter, r *http.Request)` — loginPage hiển thị trang đăng nhập admin.
- `func (h *Handler) loginSubmit(w http.ResponseWriter, r *http.Request)` — loginSubmit xử lý đăng nhập: kiểm tra giới hạn, xác minh mật khẩu, tạo phiên và cookie.
- `func (h *Handler) logout(w http.ResponseWriter, r *http.Request)` — logout xóa phiên hiện tại và cookie, rồi chuyển về trang đăng nhập.

### internal/handler/admin_entries.go

- `func actorOf(id int64, email, ip string) model.Actor` — actorOf tạo model.Actor từ ID, email và IP của admin (dùng để ghi audit).
- `func (h *Handler) listEntries(w http.ResponseWriter, r *http.Request)` — listEntries hiển thị danh sách entry theo bộ lọc và trang.
- `func (h *Handler) searchEntries(w http.ResponseWriter, r *http.Request)` — tìm entry (POST), kèm bộ lọc của danh sách.
- `func (h *Handler) showEntries(w http.ResponseWriter, r *http.Request, q url.Values, raw string)` — dựng bảng cho cả danh sách và tìm kiếm.
- `func newPager(page, total int64, size int) pager` — tính trang hiện tại, tổng số trang và các số trang hiển thị.
- `func (h *Handler) countEntries(ctx context.Context, f store.ListFilter) (int64, error)` — tổng số theo bộ lọc, cache 15 giây khi đếm chậm.
- `func (h *Handler) listPage(ctx context.Context, d *entriesData, f store.ListFilter, page int64, q url.Values) error` — đọc một trang: keyset cho trang kề, OFFSET khi nhảy trang.
- `func (h *Handler) searchPage(ctx context.Context, d *entriesData, f store.ListFilter, raw string, page int64) error` — đọc một trang kết quả tìm: chính xác, chứa chuỗi, nhìn giống.
- `func (h *Handler) renderForm(w http.ResponseWriter, r *http.Request, f entryForm)` — renderForm hiển thị lại form entry kèm lỗi (dùng khi nhập sai).
- `func (h *Handler) renderFormStatus(w http.ResponseWriter, r *http.Request, code int, f entryForm)` — renderFormStatus như renderForm nhưng với mã HTTP tùy chọn (409 khi giá trị trùng entry khác).
- `func (h *Handler) newEntryForm(w http.ResponseWriter, r *http.Request)` — newEntryForm hiển thị form thêm entry mới.
- `func parseEntryForm(r *http.Request) (entryForm, model.EntryInput, error)` — parseEntryForm đọc và kiểm tra dữ liệu form thành entry nhập liệu.
- `func (h *Handler) createEntry(w http.ResponseWriter, r *http.Request)` — createEntry tạo một entry mới từ form, ghi audit rồi chuyển hướng.
- `func entryID(r *http.Request) (int64, bool)` — entryID lấy ID entry từ đường dẫn; trả false nếu không hợp lệ.
- `func (h *Handler) editEntryForm(w http.ResponseWriter, r *http.Request)` — editEntryForm hiển thị form sửa một entry.
- `func (h *Handler) updateEntry(w http.ResponseWriter, r *http.Request)` — updateEntry cập nhật một entry từ form.
- `func (h *Handler) deleteEntry(w http.ResponseWriter, r *http.Request)` — deleteEntry xóa một entry và ghi audit.
- `func (h *Handler) afterWrite(r *http.Request)` — afterWrite đồng bộ changefeed ngay sau khi ghi entry để thay đổi có hiệu lực tức thì.
- `func userMessage(err error) string` — userMessage đổi lỗi thành thông báo ngắn gọn để hiển thị cho người dùng.
- `func (h *Handler) checkPage(w http.ResponseWriter, r *http.Request)` — checkPage hiển thị trang kiểm tra một giá trị.
- `func (h *Handler) checkSubmit(w http.ResponseWriter, r *http.Request)` — checkSubmit xử lý form kiểm tra và hiển thị kết quả.
- `func writeCtx(r *http.Request) (context.Context, context.CancelFunc)` — writeCtx trả context cho thao tác GHI của portal: tách khỏi việc client hủy request (rời trang ngay sau khi bấm Lưu)
nhưng vẫn có hạn chót. Nếu dùng r.Context(), client hủy giữa chừng có thể làm COMMIT đã chạy trên Postgres mà
handler vẫn nhận "context canceled" và trả 500, dù dữ liệu đã lưu.
- `func (h *Handler) annotateWhitelist(ctx context.Context, typ normalize.Type, raw string, res checker.Result) checker.Result` — annotateWhitelist chỉ dùng cho trang "Check thử" của admin. Đường check thật trả "an toàn" ngay khi filter báo không có,
mà số WHITELIST thì không nằm trong filter, nên kết quả không cho biết số đó có entry WHITELIST. Trang admin tra thêm DB
(chỉ khi kết quả là an toàn) để người vận hành thấy rõ. API công khai không bị ảnh hưởng (không thêm truy vấn DB).

### internal/handler/admin_import.go

- `func (j *importJob) view() importView` — view tạo bản hiển thị (importView) của job import để trả về cho trang trạng thái.
- `func newImportJobs() *importJobs` — newImportJobs tạo bộ quản lý các job import (lưu trong bộ nhớ).
- `func (s *importJobs) add(j *importJob)` — add thêm một job import vào bộ quản lý.
- `func (s *importJobs) get(id string) *importJob` — get tìm job import theo ID; trả nil nếu không có.
- `func newCSVIterator(rd io.Reader, defaultType, region string, job *importJob) (*csvIterator, error)` — newCSVIterator tạo iterator đọc file CSV import, nhận diện các cột và kiểu dữ liệu mặc định.
- `func (it *csvIterator) field(rec []string, name string) string` — field lấy giá trị một cột theo tên từ dòng CSV đã đọc.
- `func (it *csvIterator) reject(msg string)` — reject ghi nhận một dòng CSV bị loại kèm lý do.
- `func (it *csvIterator) Next() (store.ImportRow, bool)` — Next trả về dòng CSV hợp lệ kế tiếp để nạp; bỏ qua và đếm các dòng lỗi.
- `func (it *csvIterator) Err() error` — Err trả về lỗi đọc file (nil nếu không có).
- `func (h *Handler) importPage(w http.ResponseWriter, r *http.Request)` — importPage hiển thị trang import.
- `func (h *Handler) importStart(w http.ResponseWriter, r *http.Request)` — importStart nhận file upload, lưu tạm và bắt đầu job import nền.
- `func (h *Handler) guardImport(job *importJob, fn func())` — guardImport chạy một job import và biến panic thành job failed thay vì để nó làm sập toàn bộ process.

runImport chạy trong goroutine riêng nên chimw.Recoverer không thấy được panic của nó, mà trong Go một panic không được recover ở bất kỳ goroutine nào
đều kết thúc chương trình: một file upload lỗi có thể làm sập server với mọi người. Chính sách đúng cho goroutine NÀY là đánh dấu job failed
(các lô đã commit trước panic được giữ, và đã được phản ánh vào job.Inserted/Updated qua callback tiến độ), ghi log kèm stack, và đếm lại.
Các goroutine khác cần chính sách khác (CheckBatch cô lập từng mục; các vòng nền không được chết âm thầm), vì vậy đây không phải
một helper "safe go" dùng chung.
- `func (h *Handler) cleanup(path string)` — cleanup xóa file tạm của một job import sau khi xong.
- `func (h *Handler) runImport(job *importJob, path, defaultType string)` — runImport chạy job import trong goroutine nền, cập nhật tiến độ và trạng thái.
- `func (h *Handler) importStatus(w http.ResponseWriter, r *http.Request)` — importStatus trả về trạng thái và tiến độ của một job import.
- `func csvSafe(s string) string` — csvSafe thêm dấu ' trước giá trị bắt đầu bằng ký tự công thức (= + - @) để chống CSV injection.
- `func (h *Handler) exportCSV(w http.ResponseWriter, r *http.Request)` — exportCSV xuất danh sách entry ra file CSV theo từng lô, có ghi audit bắt đầu và kết thúc.

### internal/handler/admin_inspector.go

- `func (h *Handler) inspectorFeed(w http.ResponseWriter, r *http.Request)` — inspectorFeed trả về danh sách request mới nhất cho Inspector (dạng HTMX).
- `func (h *Handler) inspectorStats(w http.ResponseWriter, r *http.Request)` — inspectorStats trả về số liệu thống kê của Inspector cho một màn hình.
- `func (h *Handler) inspectorDetail(w http.ResponseWriter, r *http.Request)` — inspectorDetail hiển thị chi tiết một request, gồm mã nguồn handler nếu được bật.
- `func (h *Handler) inspectorCloseDetail(w http.ResponseWriter, r *http.Request)` — inspectorCloseDetail đóng khung chi tiết request.
- `func (h *Handler) inspectorClear(w http.ResponseWriter, r *http.Request)` — inspectorClear xóa toàn bộ bản ghi của Inspector.
- `func (h *Handler) inspectorPage(w http.ResponseWriter, r *http.Request)` — inspectorPage hiển thị trang Live Inspector.

### internal/handler/admin_inspector_source.go

- `func buildRouteIndex(r chi.Routes) map[string]routeInfo` — buildRouteIndex ánh xạ "METHOD /route/pattern" tới handler và chuỗi middleware.
- `func funcName(v any) string` — funcName lấy tên hàm runtime của một giá trị hàm (dùng cho Inspector).
- `func shortFuncName(full string) string` — shortFuncName turns "vsf/internal/handler.(*Handler).requireSession-fm"
into "(*Handler).requireSession".
- `func lookupHandlerSource(fullName string) *handlerSource` — lookupHandlerSource phân giải tên hàm runtime như "vsf/internal/handler.(*Handler).listEntries-fm" thành mã nguồn của nó.
Mã nguồn được đọc từ thư mục nơi file này được biên dịch, nên chỉ hoạt động khi server chạy cạnh bản checkout (môi trường phát triển);
nếu không thì chỉ trả về tên.
- `func lookupCached(fullName string) *handlerSource` — lookupCached tra mã nguồn của hàm đã được đệm, để không đọc lại file mỗi lần.

### internal/handler/admin_manage.go

- `func (h *Handler) auditPage(w http.ResponseWriter, r *http.Request)` — auditPage hiển thị trang nhật ký audit.
- `func (h *Handler) usersPage(w http.ResponseWriter, r *http.Request)` — usersPage hiển thị trang quản lý người dùng.
- `func (h *Handler) permissionsPage(w http.ResponseWriter, r *http.Request)` — permissionsPage hiển thị bảng quyền theo vai trò.
- `func (h *Handler) permissionsSave(w http.ResponseWriter, r *http.Request)` — permissionsSave lưu bảng quyền hoặc về mặc định.
- `func (h *Handler) renderUsers(w http.ResponseWriter, r *http.Request, status int, errMsg string)` — renderUsers hiển thị lại trang người dùng kèm trạng thái và thông báo lỗi.
- `func (h *Handler) userCreate(w http.ResponseWriter, r *http.Request)` — userCreate tạo tài khoản admin mới từ form.
- `func (h *Handler) userUpdate(w http.ResponseWriter, r *http.Request)` — userUpdate cập nhật vai trò hoặc trạng thái khóa của một tài khoản.
- `func (h *Handler) apiKeysPage(w http.ResponseWriter, r *http.Request)` — apiKeysPage hiển thị trang quản lý API key.
- `func (h *Handler) renderAPIKeys(w http.ResponseWriter, r *http.Request, d apiKeysData, errMsg string)` — renderAPIKeys hiển thị lại trang API key kèm thông báo lỗi.
- `func (h *Handler) createKey(r *http.Request, name string, rps, maxBatch int, quota int64, exp *time.Time, rotatedFrom *int64) (string, error)` — createKey tạo API key mới với các tham số đã nhập và trả về key đầy đủ (chỉ hiện một lần).
- `func (h *Handler) apiKeyCreate(w http.ResponseWriter, r *http.Request)` — apiKeyCreate xử lý form tạo API key.
- `func (h *Handler) apiKeyRevoke(w http.ResponseWriter, r *http.Request)` — apiKeyRevoke thu hồi một API key.
- `func (h *Handler) apiKeyRotate(w http.ResponseWriter, r *http.Request)` — apiKeyRotate xoay API key: tạo key mới và giữ key cũ trong thời gian ân hạn.
- `func (h *Handler) auditVerify(w http.ResponseWriter, r *http.Request)` — auditVerify duyệt chuỗi hash audit và báo dòng hỏng đầu tiên.

### internal/handler/api.go

- `func requestIDKey() any` — requestIDKey trả về khóa context dùng để lưu request ID.
- `func apiKeyFrom(r *http.Request) *model.APIKey` — apiKeyFrom lấy API key đã xác thực từ context của request.
- `func (h *Handler) apiAuth(next http.Handler) http.Handler` — apiAuth là middleware kiểm tra header X-API-Key; từ chối nếu thiếu hoặc sai key.
- `func (h *Handler) limited(w http.ResponseWriter, r *http.Request, units int) bool` — limited kiểm tra giới hạn tốc độ của key cho số mục của request; trả false và ghi 429 nếu vượt.
- `func (h *Handler) apiCheckOne(w http.ResponseWriter, r *http.Request)` — apiCheckOne xử lý GET /v1/check: kiểm tra một giá trị.
- `func (h *Handler) apiCheckBatch(w http.ResponseWriter, r *http.Request)` — apiCheckBatch xử lý POST /v1/check/batch: kiểm tra nhiều mục trong một request.

### internal/handler/handler.go

- `func New(d Deps) (*Handler, error)` — New tạo Handler từ các phụ thuộc: nạp template, khởi tạo throttle và bộ quản lý job import.
- `func (h *Handler) Router() http.Handler` — Router dựng toàn bộ cây route (công khai, API, admin) cùng middleware tương ứng.
- `func (h *Handler) readyz(w http.ResponseWriter, r *http.Request)` — readyz kiểm tra trạng thái sẵn sàng (Bloom, changefeed, DB) và trả 503 nếu chưa sẵn sàng.
- `func snapshotReport(st snapshot.Status, now time.Time) (map[string]any, map[string]string)` — snapshotReport dựng phần chi tiết snapshot cho /readyz (chỉ loopback thấy) và các cảnh báo kèm theo. Chỉ cảnh báo,
không bao giờ là problem: pod đã có filter thì vẫn phục vụ đúng dù snapshot cũ hoặc leader đang gặp lỗi dựng.
- `func writeJSON(w http.ResponseWriter, status int, v any)` — writeJSON ghi phản hồi JSON với mã trạng thái cho trước.
- `func writeErr(w http.ResponseWriter, status int, msg string)` — writeErr ghi phản hồi lỗi dạng JSON {"error": ...}.
- `func peerIP(r *http.Request) string` — peerIP trả về IP của kết nối trực tiếp (bỏ phần cổng).
- `func inNets(ip net.IP, nets []*net.IPNet) bool` — inNets cho biết IP có thuộc một trong các mạng đã cho hay không.
- `func (h *Handler) clientIP(r *http.Request) string` — clientIP trả về IP client thật. Chỉ khi kết nối đến từ một proxy tin cậy (TRUSTED_PROXIES) mới đọc
X-Forwarded-For, duyệt từ phải sang trái và lấy hop đầu tiên không thuộc proxy tin cậy.
Header do client tự gửi không bao giờ được tin khi peer không nằm trong danh sách.
- `func (h *Handler) metricsAuth(next http.Handler) http.Handler` — metricsAuth bảo vệ /metrics: có METRICS_TOKEN thì cần Bearer đúng; không có thì chỉ nhận loopback.
- `func (h *Handler) actorFrom(r *http.Request) model.Actor` — actorFrom tạo model.Actor cho audit từ IP và phiên đăng nhập hiện tại.
- `func (h *Handler) newPage(r *http.Request, title, active string, data any) pageData` — newPage dựng dữ liệu chung cho trang (tiêu đề, CSRF, quyền của người dùng).
- `func (h *Handler) render(w http.ResponseWriter, status int, page, name string, pd pageData)` — render hiển thị template của trang với mã trạng thái cho trước.
- `func isHTMX(r *http.Request) bool` — isHTMX cho biết request có phải từ HTMX hay không (dựa vào header HX-Request).
- `func (h *Handler) serverError(w http.ResponseWriter, r *http.Request, err error)` — serverError ghi log lỗi và trả 500 cho client mà không lộ chi tiết.

### internal/handler/middleware.go

- `func (h *Handler) securityHeaders(next http.Handler) http.Handler` — securityHeaders thêm các header bảo mật (CSP, nosniff, chống nhúng khung, HSTS khi bật HTTPS).
- `func (w *statusWriter) WriteHeader(code int)` — WriteHeader ghi nhận mã trạng thái lần đầu rồi chuyển tiếp cho writer gốc.
- `func (w *statusWriter) Write(b []byte) (int, error)` — Write ghi nội dung và đặt mã 200 nếu chưa có mã trạng thái.
- `func (w *statusWriter) Flush()` — Flush chuyển tiếp Flush cho writer gốc (dùng khi stream).
- `func (w *statusWriter) Unwrap() http.ResponseWriter` — Unwrap trả về writer gốc để http.ResponseController dùng được.
- `func (h *Handler) instrument(next http.Handler) http.Handler` — instrument đo thời gian và ghi metric, Inspector và log cho mỗi request.
- `func sessionFrom(r *http.Request) *model.Session` — sessionFrom lấy phiên đăng nhập từ context của request (nil nếu không có).
- `func redirectToLogin(w http.ResponseWriter, r *http.Request)` — redirectToLogin chuyển về trang đăng nhập (dùng HX-Redirect nếu là request HTMX).
- `func (h *Handler) requireSession(next http.Handler) http.Handler` — requireSession là middleware yêu cầu có phiên đăng nhập hợp lệ.
- `func requireRole(min model.Role) func(http.Handler) http.Handler` — requireRole trả về middleware yêu cầu vai trò tối thiểu min.
- `func (h *Handler) requirePerm(ids ...string) func(http.Handler) http.Handler` — requirePerm yêu cầu có ít nhất một trong các quyền ids.
- `func sameOrigin(r *http.Request) bool` — sameOrigin kiểm tra Origin của request có cùng nguồn với server hay không (chống CSRF).
- `func (h *Handler) csrfProtect(next http.Handler) http.Handler` — csrfProtect là middleware kiểm tra token CSRF cho các request ghi.
- `func (h *Handler) clearCookie(w http.ResponseWriter)` — clearCookie xóa cookie phiên trên trình duyệt.


## `internal/inspector`

### internal/inspector/inspector.go

- `func New(capacity int) *Inspector` — New tạo Inspector giữ tối đa capacity bản ghi gần nhất.
- `func (ins *Inspector) Record(r Record)` — Record thêm một request vào bộ đệm vòng gần nhất của Inspector.
- `func (ins *Inspector) Clear()` — Clear xóa toàn bộ bản ghi trong Inspector.
- `func (ins *Inspector) GetRecent(limit int, method, status, search, screen string) []Record` — GetRecent trả về các bản ghi gần nhất, lọc theo method, status, từ khóa và màn hình.
- `func (ins *Inspector) GetByID(id uint64) *Record` — GetByID tìm một bản ghi theo ID; trả nil nếu không có.
- `func (ins *Inspector) GetStats(screen string) Stats` — GetStats thống kê các bản ghi (số lượng, thời gian, trạng thái), có thể giới hạn theo màn hình.
- `func formatDuration(d time.Duration) string` — formatDuration định dạng thời lượng để hiển thị (µs, ms hoặc s).
- `func ExtractHeaders(h http.Header) map[string]string` — ExtractHeaders chọn một danh sách header cố định của request (Content-Type, User-Agent, ...) để hiển thị.
- `func RedactBody(path, body string) string` — RedactBody che thông tin nhạy cảm trước khi body request được lưu.
Body đăng nhập bị bỏ hẳn; các body khác có trường nhạy cảm được che.
- `func MaskSensitive(s string) string` — MaskSensitive che dữ liệu mà request đang nói tới, để Inspector cho thấy
đã có một lượt tra cứu mà không lưu chính số điện thoại hoặc URL.
- `func ScreenOf(r *http.Request) string` — ScreenOf trả về trang ("screen") mà một request thuộc về.
Request HTMX thuộc về trang đã kích hoạt nó (HX-Current-URL, rồi tới Referer);
mọi request khác thuộc về chính đường dẫn của nó.


## `internal/metrics`

### internal/metrics/metrics.go

- `func RegisterGauges(bloomItems, bloomBytes, feedLagSeconds, dbInUse, feedTail, feedStalledSeconds func() float64)` — RegisterGauges đăng ký các gauge đọc giá trị sống qua hàm. Gọi lại được: lần gọi sau thay thế lần trước (cần khi một
process khởi động server nhiều lần, như trong test), thay vì panic vì đăng ký trùng.
- `func RegisterFuncs(items []FuncMetric)` — RegisterFuncs registers function-backed metrics. Like RegisterGauges it can be called again (a later call replaces
the earlier registration of the same name).


## `internal/model`

### internal/model/model.go

- `func (in *EntryInput) Validate() error` — Validate kiểm tra dữ liệu nhập của một entry (loại, kiểu khớp, rủi ro, danh mục, ...).
- `func (r Role) Level() int` — Level trả về mức quyền dạng số của vai trò (0 là không hợp lệ).
- `func (r Role) AtLeast(min Role) bool` — AtLeast cho biết vai trò có ít nhất quyền của min hay không.
- `func ValidRole(r Role) bool` — ValidRole cho biết vai trò có hợp lệ (có mức quyền lớn hơn 0) hay không.
- `func (r Role) Allowed(id string, overrides map[string]bool) bool` — Allowed cho biết vai trò có quyền id không.


## `internal/normalize`

### internal/normalize/detect.go (phần tìm kiếm)

- `func PartialNeedles(raw, region string) (url, phone string)` — chuỗi con cần tìm trong URL và trong số E.164.

### internal/normalize/key.go

- `func invalidf(format string, args ...any) error` — invalidf tạo lỗi đầu vào không hợp lệ (bọc ErrInvalid) với nội dung theo định dạng.
- `func SetHasher(h Hasher)` — SetHasher cài hàm băm có khóa dùng cho mọi Key tạo sau đó (khi bật mã hóa lưu trữ).
- `func MakeKey(t Type, m MatchType, value string) Key` — MakeKey tạo Key tra cứu cho loại, kiểu khớp và giá trị, kèm hash và chỉ mục blind.

### internal/normalize/normalize.go

- `func NormalizeEntry(t Type, m MatchType, raw, region string) (Key, error)` — NormalizeEntry chuẩn hóa giá trị khi tạo hoặc nhập entry và trả về Key tương ứng.
- `func Candidates(t Type, raw, region string) (string, []Key, error)` — Candidates trả về giá trị đã chuẩn hóa và danh sách khóa ứng viên để tra cứu.
- `func CanonicalURLValue(m MatchType, stored string) (string, error)` — CanonicalURLValue chuẩn hóa lại giá trị đã lưu của một entry url (chuỗi "host/path[?query]" mà NormalizeEntry tạo trước đó)
theo luật hiện tại. Hàm dùng cho migration dữ liệu một lần sau khi đổi luật path (M9): các dòng lưu theo luật cũ có hash và chỉ mục blind
không còn khớp với những gì Candidates tính ra. Entry domain chỉ giữ host nên được trả về không đổi.

### internal/normalize/phone.go

- `func Phone(raw, region string) (string, error)` — Phone chuẩn hóa số điện thoại về dạng E.164, dùng region khi số không có dấu '+'.

### internal/normalize/url.go

- `func (p URLParts) Host() string` — Host trả về host đã chuẩn hóa của URL.
- `func (p URLParts) Full() string` — Full trả về dạng đầy đủ host + path + query của URL đã chuẩn hóa.
- `func isTracking(name string) bool` — isTracking cho biết tham số query có phải tham số theo dõi (utm_..., fbclid, ...) hay không.
- `func ParseURL(raw string) (URLParts, error)` — ParseURL phân tích và chuẩn hóa một URL (scheme, host, path, query) theo luật blacklist.
- `func domainChain(host string) []string` — domainChain trả về các domain cha của host (ví dụ a.b.com cho a.b.com, b.com).
- `func pathPrefixes(p URLParts) []string` — pathPrefixes trả về các tiền tố path của URL, dùng để khớp kiểu prefix.
- `func canonicalPath(escaped string) string` — canonicalPath đưa path của URL về một dạng chuẩn duy nhất, để nhiều cách viết cùng một path không thể
lọt qua một entry khớp theo path (M9, docs/ATTACK_PUBLIC_API.md). Hàm theo RFC 3986 mục 6.2.2:

 1. các escape % của ký tự không bảo lưu được giải mã (%7e -> ~, %73 -> s), các escape còn lại giữ nguyên;
 2. dot segment được giải quyết ("/a/./b" và "/a/b/../b" -> "/a/b", không bao giờ vượt gốc), và các dấu / lặp hoặc ở cuối được gộp;
 3. kết quả được hạ chữ thường (chỉ ASCII: mọi thứ khác đã được percent-encode).

Hạ chữ thường toàn bộ path là lựa chọn có chủ ý cho blacklist: một trang chỉ khác hoa/thường so với trang bị chặn
nhiều khả năng là cùng một trang (nhiều server và trình chuyển hướng bỏ qua hoa/thường) hơn là một trang vô hại khác,
trong khi giữ nguyên hoa/thường sẽ cho phép một link lách entry chỉ bằng cách đổi một chữ cái. Dấu / đã escape
(%2f) KHÔNG được giải mã, vì làm vậy sẽ đổi cấu trúc path. Query được giữ nguyên.

Kết quả luôn bắt đầu bằng "/" trừ khi path rỗng, không có dấu / cuối, và canonicalPath(canonicalPath(p))
bằng canonicalPath(p): các giá trị lưu trong database là dạng chuẩn và phải giữ như vậy khi chuẩn hóa lại.
- `func isHex(c byte) bool` — isHex cho biết byte có phải chữ số hex hay không.
- `func unhex(c byte) byte` — unhex đổi một chữ số hex thành giá trị 0 đến 15.
- `func isUnreserved(b byte) bool` — isUnreserved cho biết b có phải ký tự không bảo lưu theo RFC 3986 (ALPHA, DIGIT, "-", ".", "_", "~") hay không.
- `func backslashesToSlashes(s string) string` — backslashesToSlashes: trình duyệt coi dấu gạch ngược là dấu / trong phần authority và path của URL http(s)
(http://evil.com\a\b mở ra evil.com/a/b), nên blacklist cũng phải làm vậy. Query và fragment được giữ nguyên.
- `func legacyIPv4(host string) (string, bool)` — legacyIPv4 đổi các cách viết IPv4 kiểu inet_aton cũ (trình duyệt vẫn chấp nhận) sang dạng thập phân có dấu chấm:
"2130706433", "0x7f000001", "0177.0.0.1", "0x7f.1" -> "127.0.0.1". Hàm trả về false với mọi thứ không chỉ gồm
các số như vậy (để domain bình thường không bao giờ bị động đến), hoặc khi bị tràn.
- `func parseIPv4Part(p string) (uint64, bool)` — parseIPv4Part đọc một thành phần IPv4 kiểu inet_aton (thập phân, hex hoặc bát phân).


## `internal/scaletest`

### internal/scaletest/doc.go

- *(không có hàm export)*


## `internal/search`

### internal/search/search.go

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


## `internal/seal`

### internal/seal/seal.go

- `func WithRetiredKeys(keys map[int16]string) Option` — WithRetiredKeys: Thêm danh sách các khóa cũ đã ngừng dùng để vẫn giải mã được dữ liệu quá khứ (Key Rotation).
- `func aeadFor(secret string) (cipher.AEAD, error)` — aeadFor: Dẫn xuất khóa và khởi tạo bộ giải/mã hóa AES-256-GCM từ một chuỗi secret cụ thể.
- `func New(dataKey, pepper string, version int16, opts ...Option) (*Sealer, error)` — New: Khởi tạo Sealer quản lý mã hóa dữ liệu với khóa hiện tại, các khóa cũ (nếu có) và blind-index pepper.
- `func derive(secret, info string) ([]byte, error)` — derive: Dẫn xuất khóa 32 bytes an toàn từ secret gốc bằng thuật toán HKDF-SHA256.
- `func (s *Sealer) Version() int16` — Version: Trả về phiên bản hiện tại của khóa mã hóa.
- `func (s *Sealer) Versions() []int16` — Versions: Liệt kê tất cả các phiên bản khóa đã được cấu hình theo thứ tự tăng dần.
- `func (s *Sealer) HasVersion(version int16) bool` — HasVersion: Kiểm tra xem hệ thống có cấu hình khóa cho phiên bản chỉ định hay không.
- `func (s *Sealer) Seal(plaintext, aad string) ([]byte, error)` — Seal: Mã hóa chuỗi dữ liệu rõ bằng AES-256-GCM với Nonce ngẫu nhiên 12 bytes và dữ liệu xác thực AAD.
- `func (s *Sealer) Open(blob []byte, aad string) (string, error)` — Open: Giải mã dữ liệu bằng DUY NHẤT khóa phiên bản hiện tại (dùng cho Redis cache, dữ liệu tạm).
- `func (s *Sealer) OpenVersion(version int16, blob []byte, aad string) (string, error)` — OpenVersion: Giải mã dữ liệu dựa theo đúng phiên bản khóa đã lưu trong cơ sở dữ liệu.
- `func openWith(aead cipher.AEAD, blob []byte, aad string) (string, error)` — openWith: Hàm trợ giúp bóc tách 12 byte Nonce và giải mã payload bằng AEAD tương ứng.
- `func (s *Sealer) Blind(typ, matchType, value string) []byte` — Blind: Tạo chỉ mục tìm kiếm ẩn danh (blind index) bằng HMAC-SHA256 kèm pepper bí mật.
- `func Hash64(blind []byte) int64` — Hash64: Lấy 8 byte đầu của blind index để tạo số nguyên 64-bit dùng cho partition DB và Bloom filter.
- `func Mask(v string) string` — Mask: Che bớt các ký tự nhạy cảm trong chuỗi (giữ 3 ký tự đầu và 2 ký tự cuối) để hiển thị an toàn.
- `func (s *Sealer) Hasher() func(typ, matchType, value string) (int64, []byte)` — Hasher: Chuyển đổi Sealer thành hàm băm tương thích với interface của normalize.SetHasher.
- `func (s *Sealer) FilterDomain() uint64` — FilterDomain identifies the hash domain of value_hash (which pepper produced it) without revealing the pepper:
the first 8 bytes of HMAC(blind key, "vsf-filter-domain-v1"). Every Blind input is length-prefixed, so this message
can never equal one. A filter snapshot is only usable by a process whose FilterDomain matches the one it was built
under (finding G1). Never 0: 0 marks snapshots written before domains existed.


## `internal/snapshot`

### internal/snapshot/snapshot.go

- `func Encode(w io.Writer, f *filter.BinaryFuse8, domain uint64, xid string, seq int64) (sum uint64, size int64, err error)` — Encode writes f with the cursor header and trailing checksum, returning the checksum and size written.
- `func Decode(r io.Reader) (*Decoded, error)` — Decode reads and verifies a snapshot. The checksum covers the whole file and is verified before the result is
returned, so a corrupted or truncated snapshot is never used.
- `func (t *errTracker) Read(p []byte) (int, error)` — Đọc dữ liệu chunk tiếp theo của snapshot từ Postgres (io.Reader cho streaming).
- `func decode(r io.Reader) (*Decoded, error)` — *(chưa có mô tả)*
- `func (c *countWriter) Write(p []byte) (int, error)` — *(chưa có mô tả)*

### internal/snapshot/syncer.go

- `func (c *Config) defaults()` — Áp giá trị mặc định cho các trường config còn zero trong SyncerConfig.
- `func NewSyncer(st Store, feed Installer, leader Leader, log *slog.Logger, cfg Config) *Syncer` — NewSyncer creates a Syncer.
- `func (s *Syncer) Status() Status` — Status returns the current status (safe for concurrent use).
- `func (s *Syncer) setLeader(v bool)` — Cập nhật trạng thái leader/follower cho Syncer; kích hoạt build snapshot nếu mới lên leader.
- `func isCorrupt(err error) bool` — Kiểm tra snapshot gần nhất có bị đánh dấu corrupt hay không.
- `func (s *Syncer) LoadNewer(ctx context.Context) (bool, error)` — LoadNewer installs the newest usable stored snapshot if it is newer than the one being served. Snapshots are tried
newest to oldest: one that fails its checksum (or cannot be decoded) is flagged corrupt in the store — so nobody
tries it again — and the next older one is used; one older than MaxAge ends the search (all older ones are older
still). Transient errors (database, network) stop the attempt without flagging anything.
Returns (true, nil) if a snapshot was installed, ErrNoSnapshot if there is no usable one.
- `func (s *Syncer) tryLoad(ctx context.Context, id int64) error` — tryLoad decodes, verifies and installs one snapshot.
- `func (s *Syncer) backoff(n int) time.Duration` — backoff returns the delay after n consecutive failures: RetryBase * 2^(n-1) capped at RetryMax, with "equal jitter"
(uniform in [d/2, d]) so that several pods that failed together do not retry together, and never above the cap.
- `func (s *Syncer) fail(kind string, err error)` — Ghi nhận lỗi build/load snapshot; tăng counter metric thất bại.
- `func (s *Syncer) canBuild() bool` — canBuild reports whether the backoff after the last failure has elapsed.
- `func (s *Syncer) hasPending() bool` — Kiểm tra có yêu cầu rebuild snapshot đang chờ xử lý không.
- `func (s *Syncer) BuildAndPublish(ctx context.Context) error` — BuildAndPublish (leader only) scans the table, builds the static layer — which folds in every delta/removed change
up to the cursor — saves it, installs it locally and prunes old snapshots. Build and Save are separate steps: when
Save fails the built layer is kept in RAM and the next call only retries Save (it never rescans the table for that),
unless the held layer has become too old to be a good snapshot. Every failure arms the exponential backoff checked
by Bootstrap and Tick.
- `func (s *Syncer) noteBuilt(t time.Time)` — Ghi lại thời điểm snapshot được build thành công gần nhất.
- `func (s *Syncer) lastBuilt() time.Time` — Trả về thời điểm snapshot được build thành công gần nhất.
- `func (s *Syncer) requestRebuild(ctx context.Context)` — requestRebuild asks the leader for a snapshot. At most one request is pending cluster-wide (see migration 007).
- `func (s *Syncer) rebuildRequested(ctx context.Context) bool` — rebuildRequested reports whether a request is pending (requests > handled).
- `func (s *Syncer) Bootstrap(ctx context.Context) error` — Bootstrap makes the pod ready: newest valid snapshot → replay change_log after its cursor. Without a usable
snapshot only the leader does a full build (honouring the failure backoff); other pods record a rebuild request and
wait for it (logging an error every WaitTimeout), so N pods starting together never scan the table N times.
- `func (s *Syncer) underPressure() (bool, float64, int64)` — underPressure reports whether the served filter's delta or removed layer has grown past its limit and the last
snapshot is at least MinRebuildGap old (so a long import rebuilds every few minutes, not on every tick).
- `func (s *Syncer) Tick(ctx context.Context)` — Tick runs one maintenance step. The leader builds when the interval has passed, when a held build still has to be
saved, when the delta/removed layer is too full (F10, rate-limited by MinRebuildGap), or when some pod asked for a
rebuild — in each case only after the failure backoff has elapsed. Every pod then
installs a newer usable snapshot if there is one.
- `func (s *Syncer) Run(ctx context.Context)` — Run calls Tick every PollEvery until ctx is done, then releases leadership.


## `internal/store`

### internal/store/admins.go

- `func scanAdmin(row rowScanner) (model.Admin, error)` — scanAdmin đọc một dòng admin từ kết quả truy vấn thành model.Admin.
- `func (s *Store) CountAdmins(ctx context.Context) (n int, err error)` — CountAdmins đếm số tài khoản admin hiện có (dùng để nhận biết lần khởi động đầu).
- `func (s *Store) CreateAdmin(ctx context.Context, email, passwordHash string, role model.Role, actor model.Actor) (model.Admin, error)` — CreateAdmin tạo tài khoản admin mới với email và hash mật khẩu đã cho, đồng thời ghi audit.
- `func (s *Store) GetAdminByEmail(ctx context.Context, email string) (model.Admin, error)` — GetAdminByEmail tìm admin theo email; trả ErrNotFound nếu không có.
- `func (s *Store) ListAdmins(ctx context.Context) ([]model.Admin, error)` — ListAdmins liệt kê toàn bộ tài khoản admin.
- `func (s *Store) RolePermissions(ctx context.Context) (map[model.Role]map[string]bool, error)` — RolePermissions trả về các quyền đã chỉnh theo vai trò.
- `func (s *Store) SetRolePermissions(ctx context.Context, perms map[model.Role]map[string]bool, actor model.Actor) error` — SetRolePermissions thay toàn bộ quyền đã chỉnh và ghi audit.
- `func (s *Store) UpdateAdmin(ctx context.Context, id int64, role model.Role, disabled bool, actor model.Actor) error` — UpdateAdmin cập nhật vai trò, trạng thái khóa hoặc mật khẩu của một admin, đồng thời ghi audit.
- `func (s *Store) CreateSession(ctx context.Context, idHash []byte, adminID int64, csrf, ip, ua string, expires time.Time) error` — CreateSession lưu một phiên đăng nhập mới (chỉ lưu hash của token).
- `func (s *Store) GetSession(ctx context.Context, idHash []byte) (model.Session, error)` — GetSession tìm phiên đăng nhập còn hiệu lực theo hash của token.
- `func (s *Store) TouchSession(ctx context.Context, idHash []byte) error` — TouchSession cập nhật thời điểm hoạt động gần nhất của phiên (gia hạn idle timeout).
- `func (s *Store) DeleteSession(ctx context.Context, idHash []byte) error` — DeleteSession xóa một phiên đăng nhập (đăng xuất).
- `func (s *Store) PurgeSessions(ctx context.Context, idle time.Duration) (int64, error)` — PurgeSessions xóa các phiên đã hết hạn khỏi bảng sessions.
- `func (s *Store) ListAudit(ctx context.Context, before int64, limit int) ([]model.AuditLog, int64, error)` — ListAudit liệt kê nhật ký audit theo trang, mới nhất trước.
- `func (s *Store) WriteAudit(ctx context.Context, a model.Actor, action string, detail any) error` — WriteAudit ghi một dòng audit trong transaction riêng của nó.
- `func truncate(s string, n int) string` — truncate cắt chuỗi về tối đa n ký tự byte, dùng để giới hạn độ dài trước khi ghi log/audit.

### internal/store/apikeys.go

- `func scanAPIKey(row rowScanner) (model.APIKey, error)` — scanAPIKey đọc một dòng API key từ kết quả truy vấn.
- `func (s *Store) CreateAPIKey(ctx context.Context, n NewAPIKey, actor model.Actor) (model.APIKey, error)` — CreateAPIKey tạo API key mới (chỉ lưu hash), đồng thời ghi audit.
- `func (s *Store) GetAPIKeyByPrefix(ctx context.Context, prefix string) (model.APIKey, error)` — GetAPIKeyByPrefix tìm API key theo tiền tố hiển thị, dùng khi xác thực.
- `func (s *Store) GetAPIKey(ctx context.Context, id int64) (model.APIKey, error)` — GetAPIKey lấy một API key theo ID.
- `func (s *Store) ListAPIKeys(ctx context.Context) ([]model.APIKey, error)` — ListAPIKeys liệt kê các API key.
- `func (s *Store) RevokeAPIKey(ctx context.Context, id int64, actor model.Actor) error` — RevokeAPIKey thu hồi một API key (đánh dấu vô hiệu).
- `func (s *Store) SetAPIKeyExpiry(ctx context.Context, id int64, at time.Time) error` — SetAPIKeyExpiry đặt ngày hết hạn cho một API key.
- `func (s *Store) TouchAPIKeys(ctx context.Context, ids []int64) error` — TouchAPIKeys cập nhật thời điểm dùng gần nhất cho các API key vừa được sử dụng.

### internal/store/auditchain.go

- `func AuditKeyFrom(auditKey, sessionSecret string) []byte` — AuditKeyFrom trả về khóa HMAC cho chuỗi audit: khóa riêng nếu được cấu hình,
nếu không thì khóa dẫn xuất từ session secret.
- `func (s *Store) SetAuditKey(key []byte)` — SetAuditKey bật nối chuỗi hash cho các dòng audit được ghi từ thời điểm này.
- `func optInt(v *int64) []byte` — optInt chuyển con trỏ số nguyên thành chuỗi byte để đưa vào hash audit (nil thì ghi dấu '-').
- `func auditHash(key, prev []byte, f auditFields) []byte` — auditHash là HMAC-SHA256 trên prev và mọi trường. Mỗi phần được đặt độ dài trước
để ranh giới giữa các trường không thể bị dịch chuyển nhằm tạo va chạm giả.
- `func (s *Store) writeAudit(ctx context.Context, tx pgx.Tx, a model.Actor, action string, entryID int64, detail any) error` — writeAudit ghi một dòng audit trong transaction đã cho, có nối chuỗi hash nếu đã bật khóa audit.
- `func (s *Store) VerifyAuditChain(ctx context.Context) (AuditVerifyResult, error)` — VerifyAuditChain tính lại mọi hash theo thứ tự id. Hàm phát hiện dòng bị sửa,
dòng bị xóa hoặc chèn ở giữa chuỗi, và hash bị gỡ bỏ.
Việc cắt bớt ở cuối bảng không thể phát hiện chỉ bằng chuỗi hash.

### internal/store/changes.go

- `func (s *Store) Head(ctx context.Context) (xid string, seq int64, err error)` — Head trả về xid và seq của dòng change_log an toàn gần nhất (điểm bắt đầu của changefeed).
- `func (s *Store) ChangesSince(ctx context.Context, afterXID string, afterSeq int64, limit int) ([]model.Change, error)` — ChangesSince trả về mọi thay đổi đã commit sau (afterXID, afterSeq), theo thứ tự (xid, seq).

Các dòng có xid nhỏ hơn xmin của database thì là cố định: không transaction nào còn có thể commit dòng nằm trước chúng.
Các dòng có xid lớn hơn hoặc bằng xmin (Change.Pending) cũng đã commit và nhìn thấy được, nhưng một transaction cũ
vẫn đang mở có thể còn commit một dòng nằm TRƯỚC chúng, nên người gọi không được đẩy con trỏ qua một dòng Pending.
Vẫn có thể dùng hash của dòng đó ngay (thêm vào Bloom filter là idempotent), và đó là lý do trả về các dòng này:
trước đây các dòng này bị ẩn cho đến khi xmin tiến lên, nên một transaction mở lâu ở đâu đó làm entry mới không vào được Bloom filter.

ORDER BY phải ghi rõ cột của bảng (change_log.xid): danh sách chọn còn có cột đầu ra tên "xid" (xid::text),
và ORDER BY xid trần sẽ trỏ vào CỘT ĐÓ, tức sắp xếp theo chữ ("100" < "99"). Lỗi này làm bỏ sót dòng ở ranh giới trang
khi xid thêm một chữ số, và buộc bitmap scan cùng sắp xếp top-N trên mọi dòng sau con trỏ ở mỗi trang,
thay vì duyệt index (xid, seq).

Cột Pending được tính trong cùng câu lệnh (một snapshot) với các dòng, nên nhất quán trong một lần gọi.
Vì thứ tự xid là đơn điệu, mọi dòng không Pending luôn đứng trước mọi dòng Pending trong kết quả.
- `func (s *Store) PurgeChanges(ctx context.Context, olderThan time.Duration) (int64, error)` — PurgeChanges xóa các dòng change_log cũ hơn khoảng thời gian đã cho và trả về số dòng đã xóa.

### internal/store/entries.go

- `func (s *Store) scanEntry(row rowScanner, extra ...any) (model.Entry, error)` — scanEntry đọc một dòng được chọn bằng entryCols (cộng thêm các cột phụ nếu có, quét vào extra)
và giải mã các trường đã mã hóa.
- `func (s *Store) scanEntryHash(row rowScanner) (model.Entry, int64, error)` — scanEntryHash đọc một entry kèm value_hash từ một dòng kết quả truy vấn.
- `func opForStatus(status string) int16` — opForStatus: entry BLACKLIST thì hash cần nằm trong filter (add); entry WHITELIST thì không (remove).
- `func (s *Store) CreateEntry(ctx context.Context, key normalize.Key, in model.EntryInput, actor model.Actor) (model.Entry, error)` — CreateEntry tạo một entry blacklist mới (mã hóa dữ liệu, tính chỉ mục) và ghi change_log.
- `func (s *Store) GetEntry(ctx context.Context, id int64) (model.Entry, error)` — GetEntry lấy một entry theo ID; trả ErrNotFound nếu không có.
- `func (s *Store) UpdateEntry(ctx context.Context, id int64, in model.EntryInput, actor model.Actor) (model.Entry, error)` — UpdateEntry cập nhật metadata và (tùy chọn) status của một entry, không đổi giá trị.
- `func (s *Store) UpdateEntryKey(ctx context.Context, id int64, in model.EntryInput, newKey *normalize.Key, actor model.Actor) (model.Entry, error)` — UpdateEntryKey như UpdateEntry nhưng cho phép đổi cả giá trị: newKey (đã chuẩn hóa bằng normalize.NormalizeEntry,
cùng type và match_type với entry hiện tại) thay cho giá trị cũ; nil = giữ nguyên giá trị.

value_hash là khóa partition nên đổi giá trị = chuyển dòng sang partition khác: DELETE dòng cũ + INSERT dòng mới
với cùng id (và created_at/created_by) trong MỘT transaction, nên không bao giờ thấy dòng biến mất hay nhân đôi.
Trùng với entry khác -> ErrDuplicate (handler trả 409), transaction rollback, dòng cũ còn nguyên.

change_log: hash cũ ghi op remove + hash mới ghi op add (BLACKLIST) hoặc remove (WHITELIST). Khi giữ nguyên giá trị:
một dòng theo status mới (BLACKLIST->add, WHITELIST->remove). Luôn có ít nhất một dòng để epoch đổi.
- `func (s *Store) DeleteEntry(ctx context.Context, id int64, actor model.Actor) error` — DeleteEntry xóa một entry và ghi change_log cho hash của nó.
- `func (s *Store) ListEntries(ctx context.Context, f ListFilter) (entries []model.Entry, nextCursor int64, err error)` — ListEntries liệt kê entry theo bộ lọc và trang (keyset; `Back` đọc ngược, `Offset` khi nhảy trang).
- `func (f ListFilter) where() (where []string, args []any)` — điều kiện lọc chung của danh sách và đếm.
- `func (s *Store) CountEntries(ctx context.Context, f ListFilter) (n int64, err error)` — đếm chính xác theo bộ lọc.
- `func (s *Store) EntriesByID(ctx context.Context, ids []int64) ([]model.Entry, error)` — đọc entry theo id, giữ thứ tự.
- `func (s *Store) SearchRowsAfter(ctx context.Context, afterID int64, limit int) ([]model.SearchRow, error)` — đọc một lô dòng cho index tìm kiếm.
- `func (s *Store) SearchRowsByHash(ctx context.Context, hashes []int64) ([]model.SearchRow, error)` — đọc lại các dòng theo value_hash cho index.
- `func (s *Store) searchRows(ctx context.Context, cond string, args ...any) ([]model.SearchRow, error)` — phần chung của hai hàm trên.
- `func (s *Store) FindMatches(ctx context.Context, keys []normalize.Key) ([]model.Entry, error)` — FindMatches tìm các entry khớp với danh sách khóa đã băm, bỏ qua entry đã hết hạn; dùng khi Bloom báo có thể có.
- `func (s *Store) FindMatchesPrimary(ctx context.Context, keys []normalize.Key) ([]model.Entry, error)` — FindMatchesPrimary như FindMatches nhưng đọc primary: checker dùng khi replica có thể đang trễ sau một thay đổi
đã được báo qua Pub/Sub (F6). Không có replica thì tương đương FindMatches.
- `func (s *Store) findMatches(ctx context.Context, db *pgxpool.Pool, keys []normalize.Key) ([]model.Entry, error)` — Truy vấn DB tìm các entry khớp danh sách key; dùng ANY($1) để tránh replan.
- `func (s *Store) AllHashes(ctx context.Context, emit func(uint64)) error` — AllHashes gọi emit với mọi value_hash trong bảng, dùng để dựng lại Bloom filter.
- `func (s *Store) EstimatedCount(ctx context.Context) (int64, error)` — EstimatedCount ước lượng số dòng từ thống kê của PostgreSQL (nhanh, không quét bảng).
- `func (s *Store) ExportBatch(ctx context.Context, typ string, afterID int64, limit int) ([]model.Entry, error)` — ExportBatch lấy một lô entry để xuất CSV, theo thứ tự id và sau một id cho trước.
- `func ParseExpiry(s string) (*time.Time, error)` — ParseExpiry đọc ngày hết hạn từ chuỗi (YYYY-MM-DD hoặc RFC3339); chuỗi rỗng trả về nil.
- `func riskScore16(score int) (int16, error)` — riskScore16 kiểm tra risk_score nằm trong 0..100 rồi đổi sang int16 để ghi vào cột SMALLINT.

### internal/store/filtersnap.go

- `func SetScanOptions(o ScanOptions)` — SetScanOptions configures ScanBlacklistHashes (call at startup).
- `func (s *Store) ScanBlacklistHashes(ctx context.Context, emit func(uint64)) error` — ScanBlacklistHashes emits the value_hash of every row with status BLACKLIST. It walks the 32 partitions one at a
time with keyset pagination on id (short queries, no long-running snapshot, no big sort), pausing between pages, on
the read pool (replica if configured). Only the snapshot leader (or a dev/test full build) calls this.
- `func (p PGSnapshots) Domain() uint64` — Domain is the hash domain of this store's value_hash (G1): derived from DATA_PEPPER via the sealer, or
snapshot.PlainDomain without one. Only snapshots of this domain are listed or loaded.
- `func (p PGSnapshots) domainArg() int64` — domainArg is Domain() as the stored BIGINT bit pattern.
- `func (s *Store) Snapshots() PGSnapshots` — Snapshots returns the Postgres snapshot store.
- `func (p PGSnapshots) Save(ctx context.Context, meta snapshot.Meta, r io.Reader) (int64, error)` — Save writes the snapshot in a single transaction, chunk by chunk, and sets complete only after the last chunk;
a crash or error rolls everything back. The last 8 bytes of the stream (the file's own checksum) are recorded
in the checksum column.
- `func (p PGSnapshots) LatestID(ctx context.Context) (int64, error)` — LatestID returns the id of the newest complete snapshot.
- `func (p PGSnapshots) LoadLatest(ctx context.Context) (snapshot.Meta, io.ReadCloser, error)` — LoadLatest opens the newest usable (complete, not corrupt) snapshot.
- `func (p PGSnapshots) ListUsable(ctx context.Context) ([]int64, error)` — ListUsable returns the ids of complete, non-corrupt snapshots, newest first (cheap: index only).
- `func (p PGSnapshots) Load(ctx context.Context, id int64) (snapshot.Meta, io.ReadCloser, error)` — Load opens one snapshot by id; chunks are fetched one at a time as the reader is consumed. Reads go to the primary:
a replica may not yet have the rows of a just-committed snapshot.
- `func (p PGSnapshots) MarkCorrupt(ctx context.Context, id int64, reason string) error` — MarkCorrupt flags a snapshot so that no pod tries it again.
- `func (p PGSnapshots) RebuildState(ctx context.Context) (requests, handled int64, err error)` — RebuildState returns the rebuild-request counters.
- `func (p PGSnapshots) RequestRebuild(ctx context.Context) (bool, error)` — RequestRebuild records "please build a snapshot" unless a request is already pending. It reports whether a new
request was recorded. Atomic, so any number of pods asking at once results in a single pending request.
- `func (p PGSnapshots) MarkRebuildHandled(ctx context.Context, upTo int64) error` — MarkRebuildHandled sets handled to upTo (never lowers it): the leader passes the `requests` it saw before building.
- `func (c *chunkReader) Read(b []byte) (int, error)` — Đọc dữ liệu chunk tiếp theo của snapshot từ Postgres (io.Reader cho streaming).
- `func (c *chunkReader) Close() error` — Đóng cursor/rows của chunkReader sau khi stream snapshot hoàn tất.
- `func (p PGSnapshots) Prune(ctx context.Context, keep int) (int64, error)` — Prune keeps the newest keep usable snapshots of this domain and deletes older ones, snapshots of another hash
domain (G1) older than a day, plus incomplete rows older than an hour
(left by a writer that died; normally impossible since Save is one transaction).
- `func (s *Store) Leader(key int64) *AdvisoryLeader` — Leader returns an elector bound to the primary pool.
- `func (l *AdvisoryLeader) TryAcquire(ctx context.Context) (bool, error)` — TryAcquire returns true if this process holds the lock (taking it if free). It also verifies an already-held
session is still alive; if not, leadership is dropped and re-attempted.
- `func (l *AdvisoryLeader) Release()` — Release gives up leadership.

### internal/store/import.go

- `func (s *Store) Import(ctx context.Context, it RowIterator, actor model.Actor) (ImportResult, error)` — Import nạp dòng với cỡ lô mặc định. Xem ImportWith.
- `func (s *Store) ImportWith(ctx context.Context, it RowIterator, actor model.Actor, opts ImportOptions) (res ImportResult, err error)` — ImportWith nạp dòng bằng nhiều transaction ngắn thay vì một transaction dài.

Lý do: bản cũ giữ một transaction duy nhất mở cho cả file (đọc CSV, sao chép, gộp, tối đa 2 giờ theo giới hạn job).
Điều này giữ xmin của database lại suốt thời gian đó, nên Postgres không dọn được dòng chết ở bất kỳ đâu, không có tiến độ nào hiện ra,
và lỗi ở giờ thứ hai làm mất hết. Bây giờ mỗi lô được đọc, kiểm tra và mã hóa trong bộ nhớ trước, rồi mới ghi trong một transaction ngắn
(bảng tạm, upsert và các dòng change_log mà changefeed phụ thuộc, tất cả trong cùng transaction), nên transaction chỉ kéo dài vài giây.

Những điều người gọi cần biết:
  - Nếu lỗi xảy ra, các lô đã commit trước đó được giữ nguyên; kết quả trả về cho biết có bao nhiêu lô. Chạy lại đúng file đó là an toàn,
    vì upsert cho cùng kết quả với các dòng đã nạp (chúng chỉ được đếm là Updated ở lần sau).
  - Entry hiện ra (và vào Bloom filter) theo từng lô, không phải đồng loạt ở cuối.
  - Một giá trị lặp lại trong cùng một lô được gộp (dòng sau thắng, như trước); một giá trị lặp qua hai lô thì được đếm là Inserted lần đầu và Updated lần sau.
    Các lô chạy theo thứ tự file, nên dòng sau vẫn thắng.
  - Audit: "entry.import.start" được ghi trước khi nạp bất cứ thứ gì, và "entry.import" (trạng thái done/failed kèm tổng số) ghi ở cuối,
    nên ngay cả khi crash giữa chừng vẫn để lại dấu vết.
- `func (s *Store) readImportBatch(it RowIterator, ord *int64, maxRows, maxBytes int) (rows [][]any, eof bool, err error)` — readImportBatch lấy dòng từ iterator và mã hóa chúng, KHÔNG chạm tới database, cho tới khi lô đầy hoặc hết đầu vào.
Nếu iterator báo lỗi thì lô đang dở bị bỏ.
- `func (s *Store) importBatch(ctx context.Context, rows [][]any, actor model.Actor) (ImportResult, error)` — importBatch ghi một lô đã chuẩn bị trong một transaction ngắn.

### internal/store/keys.go

- `func (s *Store) sampleRows(ctx context.Context, query string, args ...any) ([]sampledRow, error)` — sampleRows lấy mẫu các dòng theo truy vấn đã cho, trả về bản mã và key_version để kiểm tra khóa.
- `func (s *Store) VerifyKeys(ctx context.Context) (KeyCheck, error)` — VerifyKeys kiểm tra các khóa đã cấu hình dựa trên một mẫu dữ liệu đã lưu, và trả lỗi nói rõ cần sửa gì.
Hàm lấy mẫu (bảng có thể hàng trăm triệu dòng): các dòng cũ nhất, mới nhất và vài vị trí ngẫu nhiên,
vì đó là nơi thể hiện ranh giới khi xoay khóa. Với mỗi dòng được lấy mẫu, hàm kiểm tra:

  - có khóa cho key_version của dòng, nếu không thì yêu cầu đặt DATA_KEY_V<n>;
  - cả ba bản mã giải mã được bằng khóa đó, nếu không thì khóa không phải khóa đã mã hóa dữ liệu;
  - chỉ mục tra cứu tính lại từ giá trị đã giải mã phải khớp value_hash/value_blind đã lưu, nếu không thì
    DATA_PEPPER khác pepper đã tạo chỉ mục. Trường hợp này im lặng và tệ nhất: mọi lần tra cứu sẽ trượt,
    nên các giá trị đang bị chặn sẽ bị báo là an toàn.

Bảng rỗng thì coi là đạt.
- `func (s *Store) KeyVersionCounts(ctx context.Context) (map[int16]int64, error)` — KeyVersionCounts trả về số dòng được mã hóa dưới mỗi phiên bản khóa. Hàm quét toàn bảng nên chỉ dành cho báo cáo
trạng thái của công cụ rekey, không dùng khi khởi động.
- `func (s *Store) Rekey(ctx context.Context, actor model.Actor, opts RekeyOptions) (res RekeyResult, err error)` — Rekey mã hóa lại mọi dòng chưa được mã hóa bằng khóa hiện tại, để có thể bỏ khóa cũ. An toàn khi chạy lúc server đang chạy
và có thể chạy lại sau khi bị gián đoạn:

  - mỗi lô là một câu lệnh ngắn, chỉ chạm tới value_enc, note_enc, source_enc và key_version: bản rõ,
    hash và chỉ mục blind giữ nguyên, nên không cần ghi change_log, không xóa cache, không cập nhật Bloom;
    (vì không đổi nội dung nên không cần làm các bước đó)
  - việc ghi được bảo vệ bởi điều kiện "key_version vẫn bằng giá trị cũ", nên dòng mà admin vừa sửa
    (lần sửa đã mã hóa lại bằng khóa hiện tại) sẽ bị bỏ qua thay vì bị ghi đè;
  - dòng được mã hóa dưới một phiên bản khóa chưa cấu hình sẽ dừng việc chạy với lỗi nêu rõ DATA_KEY_V<n>, trước khi
    đoán mò bất cứ điều gì.

Lần chạy thật ghi một dòng audit lúc bắt đầu và một dòng lúc kết thúc (trạng thái done hoặc failed, kèm tổng số).

### internal/store/notify.go

- `func (s *Store) SetChangeNotifier(n ChangeNotifier)` — SetChangeNotifier gắn notifier. Gọi một lần lúc khởi động, trước khi phục vụ request.
- `func logChange(ctx context.Context, tx pgx.Tx, hash int64, op int16, b *changeBatch) error` — logChange ghi một dòng change_log (hash + op) trong transaction đã cho. op: model.OpAdd (hash phải có trong filter)
hoặc model.OpRemove (hash không còn thuộc entry BLACKLIST nào). Mọi thay đổi entry đều phải gọi hàm này
để epoch đổi và cache kết quả cũ bị vô hiệu. Dòng vừa ghi được gom vào b (nếu khác nil) để publish sau commit.
- `func (s *Store) commitAndNotify(ctx context.Context, tx pgx.Tx, b *changeBatch) error` — commitAndNotify commit tx rồi (chỉ khi commit thành công) báo các thay đổi đã gom cho notifier.
Publish nằm SAU commit: pod nhận tín hiệu sẽ đọc change_log và phải thấy được các dòng này.
- `func (s *Store) notify(ctx context.Context, seqMax int64, changes []model.Change)` — notify gọi notifier (nếu có). Context tách khỏi việc hủy của request: request đã thành công, tín hiệu vẫn nên đi.

### internal/store/pepper.go

- `func (s *Store) RotatePepper(ctx context.Context, actor model.Actor, opts PepperRotateOptions) (res PepperRotateResult, err error)` — RotatePepper chuyển mọi dòng từ pepper cũ sang pepper hiện tại của store. Xem các quy tắc vận hành ở phần comment phía trên.
Lần chạy thật ghi một dòng audit lúc bắt đầu và một dòng lúc kết thúc.

### internal/store/sealed.go

- `func (s *Store) SetSealer(sl *seal.Sealer)` — SetSealer bật mã hóa dữ liệu lưu trữ. Hàm cũng cài hàm băm có khóa vào
gói normalize, để khóa tra cứu là HMAC và khớp với dữ liệu đã lưu.
Phải gọi trước Migrate và trước khi đọc hoặc ghi bất kỳ entry nào.
- `func (s *Store) sealNoteSource(note, source string) (noteEnc, sourceEnc []byte, err error)` — sealNoteSource mã hóa hai cột văn bản tự do của một entry.
- `func (s *Store) openEntry(e *model.Entry, version int16, valueEnc, noteEnc, sourceEnc []byte) error` — openEntry giải mã các cột đã mã hóa vào e. version là key_version của dòng: nó chọn khóa, nên các dòng
được mã hóa trước một lần xoay khóa vẫn đọc được miễn khóa đó còn được cấu hình (DATA_KEY_V<n>).
- `func (s *Store) auditView(e model.Entry) model.Entry` — auditView là dạng của entry sẽ đi vào audit_logs.detail. Nhật ký audit không được chứa lại bản rõ,
nên giá trị bị che và văn bản tự do được thay bằng một dấu đánh dấu.

### internal/store/sealmigrate.go

- `func (s *Store) convertToSealed(ctx context.Context) error` — convertToSealed chuyển blacklist_entries từ bố cục plaintext ban đầu sang bố cục mã hóa, trong một transaction:

 1. tạo blacklist_entries_v2 (phân vùng theo value_hash có khóa),
 2. đưa mọi dòng qua Sealer rồi ghi vào bảng mới,
 3. kiểm tra số dòng và giải mã một mẫu để so với bản rõ,
 4. hoán đổi hai bảng và xóa bảng plaintext,
 5. xóa bản rõ khỏi các dòng audit_logs cũ chưa được nối chuỗi.

Mọi lỗi đều rollback toàn bộ và để nguyên bảng plaintext.
Hàm không làm gì nếu bảng đã ở bố cục mới.
- `func createSealedTable(ctx context.Context, tx pgx.Tx) error` — createSealedTable tạo bảng blacklist_entries_v2 với các cột mã hóa, trong transaction đã cho.
- `func (s *Store) copySealed(ctx context.Context, tx pgx.Tx) (int64, error)` — copySealed đọc bảng plaintext theo thứ tự id, theo từng lô phân trang keyset
(COPY không chạy được trên kết nối còn dòng đang mở).
- `func (s *Store) sealRows(rows pgx.Rows) (batch [][]any, last int64, err error)` — sealRows đọc các dòng plaintext cũ và mã hóa thành lô để ghi vào bảng mới.
- `func (s *Store) verifySealed(ctx context.Context, tx pgx.Tx, want int64) error` — verifySealed kiểm tra số dòng và giải mã khoảng 1/997 mẫu, so với bản rõ
và tính lại hash cùng chỉ mục blind của mẫu đó.
- `func swapSealedTable(ctx context.Context, tx pgx.Tx) error` — swapSealedTable đổi tên bảng mã hóa thành blacklist_entries và xóa bảng plaintext cũ.
- `func (s *Store) scrubAudit(ctx context.Context, tx pgx.Tx) (scrubbed, chained int, err error)` — scrubAudit xóa bản rõ bên trong chi tiết của các dòng audit entry.* cũ.
Các dòng đã có entry_hash được giữ nguyên (sửa chúng sẽ phá chuỗi) và chỉ được đếm.
- `func scrubAuditDetail(detail string) ([]byte, bool)` — scrubAuditDetail che value/note/source trong các đối tượng before/after của một tài liệu chi tiết audit.
Hàm trả về true nếu có thay đổi.

### internal/store/store.go

- `func New(ctx context.Context, writeDSN, readDSN string, maxConns int) (*Store, error)` — New mở kết nối tới primary (và replica nếu có), trả về Store đã sẵn sàng.
- `func openPool(ctx context.Context, dsn string, maxConns int) (*pgxpool.Pool, error)` — openPool mở một pool kết nối pgx với số kết nối tối đa đã cho.
- `func (s *Store) Close()` — Close đóng các pool kết nối của Store.
- `func (s *Store) Ping(ctx context.Context) error` — Ping kiểm tra kết nối tới database còn sống hay không.
- `func (s *Store) PoolStats() (inUse, total int32)` — PoolStats trả về số kết nối đang dùng và tổng số kết nối của pool ghi.
- `func (s *Store) Migrate(ctx context.Context) error` — Migrate chạy các bước khởi động theo thứ tự: chuyển bảng sang dạng mã hóa, kiểm tra khóa, rồi chuẩn hóa URL.
- `func (s *Store) LastKeyCheck() KeyCheck` — LastKeyCheck là kết quả kiểm tra khóa mà Migrate tìm được (zero nếu chưa chạy).
- `func isUniqueViolation(err error) bool` — isUniqueViolation cho biết lỗi có phải là vi phạm ràng buộc unique (SQLSTATE 23505) hay không.
- `func mapNotFound(err error) error` — mapNotFound đổi lỗi không có dòng của pgx thành ErrNotFound của gói.

### internal/store/urlmigrate.go

- `func (s *Store) runURLPathMigration(ctx context.Context) error` — runURLPathMigration là điểm vào khi khởi động: chạy canonicalizeURLPaths đúng một lần, và ghi cả việc đã chạy
lẫn một dòng audit kèm tổng số, trong cùng một transaction.
- `func (s *Store) canonicalizeURLPaths(ctx context.Context, scanPage, applyChunk int) (urlPathMigrationResult, error)` — canonicalizeURLPaths chuyển các entry url (prefix và exact) lưu theo luật path cũ sang dạng chuẩn.

Vì sao cần: entry như vậy mang value_hash và value_blind tính từ path cũ còn giữ hoa/thường.
Khi ParseURL đã chuẩn hóa path, Candidates tính ra khóa khác, nên nếu không có bước này thì chính việc đổi luật
làm mọi entry có chữ hoa ngừng khớp. Entry domain và phone không bị ảnh hưởng và không bị đọc.

Với mỗi entry có giá trị chuẩn khác giá trị hiện tại: ghi hash mới, chỉ mục blind mới và bản mã mới (dòng tự chuyển
partition), cùng một dòng change_log cho hash mới trong cùng transaction, vì các instance đang chạy chỉ biết hash
qua change_log. Nếu đã có entry khác giữ khóa chuẩn (hai entry cũ chỉ khác hoa/thường), hai entry được gộp: entry có
risk_score cao hơn được giữ (hòa thì giữ id nhỏ hơn), và expiry của nó là expiry bảo vệ nhiều nhất của cả hai
(không hết hạn thắng mọi ngày; còn lại thì lấy ngày muộn hơn).

Hàm idempotent và chạy tiếp được: entry đã chuẩn thì bỏ qua, và mỗi lần ghi kiểm tra lại dòng dưới khóa,
nên sửa hoặc xóa của admin xảy ra song song với lần quét vẫn được tôn trọng.
- `func protectiveExpiry(a, b *time.Time) *time.Time` — protectiveExpiry trả về expiry bảo vệ lâu nhất: không hết hạn nếu một trong hai entry không bao giờ hết hạn, còn lại lấy ngày muộn hơn.
- `func (s *Store) applyURLMoves(ctx context.Context, moves []urlRowMove, res *urlPathMigrationResult) error` — applyURLMoves ghi một đoạn thay đổi khóa trong một transaction ngắn, bằng một số ít câu lệnh theo tập hợp
(không phải vài câu cho mỗi dòng: đo được khoảng 770 entry/giây, quá chậm với một migration chặn khởi động).

Các lần chuyển cùng kết thúc tại một khóa chuẩn được xử lý trong bộ nhớ cùng dòng (nếu có) đang giữ khóa đó:
risk_score cao nhất được giữ (hòa thì id nhỏ nhất), và expiry là expiry bảo vệ nhiều nhất trong số đó
(không hết hạn thắng mọi ngày; còn lại lấy ngày muộn nhất). Các dòng thua bị xóa trước khi dòng thắng được ghi lại,
vì chỉ mục unique sẽ từ chối hai dòng trên một khóa. Quy tắc này là thứ tự toàn phần, nên tách một nhóm qua nhiều đoạn
cho cùng kết quả như xử lý một lần.

### internal/store/verify.go

- `func (s *Store) SampleActiveBlacklistHashes(ctx context.Context, n int) ([]int64, error)` — SampleActiveBlacklistHashes trả về tối đa khoảng sampleOversample*n value_hash ngẫu nhiên của các dòng
status='BLACKLIST' chưa hết hạn (có thể trùng nếu nhiều dòng cùng hash; người gọi tự khử trùng).

Dùng TABLESAMPLE SYSTEM (chọn ngẫu nhiên theo TRANG dữ liệu, mỗi partition bị lấy mẫu với cùng tỉ lệ) thay vì
ORDER BY random(): random() phải đọc và sắp xếp toàn bộ bảng (trăm triệu dòng), còn SYSTEM chỉ đọc ~p% số trang.
Tỉ lệ p tính từ pg_class.reltuples (ước lượng do autovacuum/ANALYZE duy trì, đọc không tốn gì) sao cho kỳ vọng
~3n dòng: với 1000 mẫu trên 100 triệu dòng (~60 dòng/trang) là ~50 trang, vài trăm KB I/O mỗi chu kỳ.
Không dùng LIMIT nhỏ vì Append duyệt partition tuần tự, LIMIT sẽ dồn mẫu vào các partition đầu; chỉ có LIMIT trần
sampleHardCap*n để an toàn. Lấy mẫu theo trang có tương quan trong trang (các dòng chèn cùng lúc nằm cạnh nhau),
chấp nhận được vì mục tiêu là phát hiện filter hỏng diện rộng/lệch đồng bộ, và hash vốn rải ngẫu nhiên.
- `func (s *Store) ActiveBlacklistVersions(ctx context.Context, hashes []int64) (map[int64]string, error)` — ActiveBlacklistVersions trả về, với mỗi hash trong hashes còn ít nhất một dòng BLACKLIST chưa hết hạn, một chuỗi
"phiên bản" gồm id:xmin của các dòng đó. xmin đổi mỗi khi dòng bị UPDATE/xóa-chèn lại, nên hai lần đọc cho cùng
chuỗi nghĩa là không có ghi nào lên các dòng này giữa hai lần đọc. Dùng index (value_hash, ...) + partition pruning.


## `internal/testutil/pgfault`

### internal/testutil/pgfault/pgfault.go

- `func Start(t testing.TB, target string) *Proxy` — Start mở proxy ở một cổng ngẫu nhiên trên 127.0.0.1, chuyển tiếp tới target (host:port); tự đóng khi test xong.
- `func (p *Proxy) DSN(t testing.TB, base string) string` — DSN trả về DSN giống base nhưng đi qua proxy.
- `func TargetOf(t testing.TB, dsn string) string` — TargetOf trả host:port của một DSN, để truyền cho Start.
- `func (p *Proxy) FailAtRoundTrip(n int)` — FailAtRoundTrip đặt lại bộ đếm và làm đứt mọi kết nối ngay trước vòng đi về thứ n (n >= 1) tính từ lúc gọi.
- `func (p *Proxy) FailAfterRoundTrip(n int)` — FailAfterRoundTrip chuyển vòng đi về thứ n (n >= 1) cho server, rồi làm đứt kết nối đó NGAY: server vẫn xử lý trọn vòng
này (nếu là COMMIT thì giao dịch đã được lưu) nhưng client không bao giờ nhận được phản hồi. Đây là tình huống khó nhất:
thao tác báo lỗi dù dữ liệu đã được ghi. Kết nối được đóng nửa chiều (FIN, không RST) để server không bỏ dở dữ liệu đã nhận.
- `func (p *Proxy) FailAfterServerBytes(n int)` — FailAfterServerBytes làm đứt mọi kết nối khi server đã gửi tổng cộng hơn n byte cho client kể từ lúc gọi
(mô phỏng mất kết nối GIỮA LÚC đang nhận một kết quả lớn).
- `func (p *Proxy) ServerBytes() int` — ServerBytes là tổng số byte server đã gửi cho client kể từ lần FailAfterServerBytes gần nhất; để đo kích thước một kết quả
trước (gọi FailAfterServerBytes với số rất lớn), rồi đặt ngưỡng đứt ở giữa.
- `func (p *Proxy) Heal()` — Heal tắt mọi lỗi đã đặt; proxy tiếp tục chuyển tiếp bình thường. Các kết nối đã bị đứt không tự sống lại.
- `func (p *Proxy) RoundTrips() int` — RoundTrips là số vòng đi về đã thấy kể từ lần FailAtRoundTrip gần nhất.
- `func (p *Proxy) Cuts() int` — Cuts là số lần proxy đã làm đứt kết nối (kể cả lần gọi Cut trực tiếp).
- `func (p *Proxy) Cut()` — Cut làm đứt mọi kết nối đang mở ngay bây giờ.
- `func (p *Proxy) track(c net.Conn)` — Đăng ký kết nối TCP mới vào map để Proxy.Cut() có thể ngắt đồng thời.
- `func (p *Proxy) accept()` — Vòng lắng nghe và chấp nhận kết nối TCP mới; mỗi kết nối tạo 2 goroutine pipe.
- `func (p *Proxy) pipeServerToClient(server, client net.Conn)` — Chuyển tiếp byte từ Postgres server về client; đếm round-trip hoàn chỉnh.
- `func (p *Proxy) pipeClientToServer(client, server net.Conn)` — Chuyển tiếp byte từ client lên Postgres server.


## `internal/verify`

### internal/verify/verify.go

- `func New(f Filter, s Syncer, src Source, cfg Config, log *slog.Logger) *Verifier` — New tạo Verifier.
- `func (v *Verifier) Status() Status` — Status trả bản sao trạng thái hiện tại.
- `func (v *Verifier) Warning(now time.Time) string` — Warning trả chuỗi cảnh báo cho /readyz ("" = không có).
- `func (v *Verifier) Run(ctx context.Context)` — Run chạy RunOnce mỗi Interval cho tới khi ctx hủy.
- `func (v *Verifier) RunOnce(ctx context.Context) ([]uint64, error)` — RunOnce chạy một chu kỳ và trả các hash âm tính giả đã xác nhận.
- `func (v *Verifier) round(ctx context.Context) ([]uint64, int, error)` — round: lấy mẫu -> Test -> chuỗi loại race (xem doc package). Độ phức tạp O(n) phép Test + 2 truy vấn mẫu/đối chiếu;
SyncNow và truy vấn đối chiếu chỉ chạy khi có nghi vấn.
- `func (v *Verifier) syncAndRetest(ctx context.Context, suspects []int64) ([]int64, error)` — Đợi changefeed sync xong rồi kiểm tra lại các hash nghi ngờ (verify sau sửa).
- `func keepIf(in []int64, keep func(int64) bool, reason string) []int64` — keepIf giữ phần tử thỏa keep, đếm phần bị loại vào metric theo lý do.
- `func dedupeSample(raw []int64, n int) []int64` — dedupeSample khử trùng rồi giữ ngẫu nhiên tối đa n phần tử (Fisher–Yates một phần, O(len)).
- `func hashStr(h uint64) string` — Format hash uint64 thành chuỗi hex 16 ký tự để log/debug.


## `web`

### web/embed.go

- *(không có hàm export)*

---

## 🧪 File test (_test.go) — Danh sách hàm test

### 📁 cmd/bench

**cmd/bench/main_test.go** (15 test)
> draw, TestResolveSeed, TestWorkerSeedsDifferAndAreStable, TestSameSeedReplaysDifferentSeedDiffers, TestPickerRangeAndSkew, TestPickerValidation, TestClassify, TestParseLayersAndRatio, TestCacheHitRatioNoLookups, fakeServer, writeCSV, TestRunAgainstAServer, TestRunZipfAndSameSeedIsReproducible, TestRunReportsErrorsAndBadInput, TestFetchLayers

**cmd/bench/mode_test.go** (2 test)
> TestBenchRejectsBadModeAndBatch, TestBenchBatchModeSendsRequestedItems

### 📁 cmd/rekey

**cmd/rekey/errors_test.go** (1 test)
> TestRekeyStopsEarlyOnBadConfigurationOrConnection

**cmd/rekey/interrupt_test.go** (4 test)
> seedManyOldKey, stdoutPipe, TestRekeyPrintsProgressEveryTwentyBatches, TestRekeyCanBeInterruptedAndResumed

**cmd/rekey/main_test.go** (8 test)
> tempDB, seedOldKey, setRekeyEnv, countVersion, TestRekeyFailsWhenOldKeyIsMissingAndWritesNothing, TestRekeyRejectsUnknownFlag, TestRekeyStatusAndDryRunWriteNothing, TestRekeyMovesRowsToCurrentKey

### 📁 cmd/rotate-pepper

**cmd/rotate-pepper/errors_test.go** (1 test)
> TestRotatePepperStopsEarlyOnBadConfigurationOrConnection

**cmd/rotate-pepper/main_test.go** (10 test)
> tempDB, seedOldPepper, setPepperEnv, findable, TestRotatePepperRefusesRealRunWithoutConfirmation, TestRotatePepperRequiresOldPepper, TestRotatePepperRejectsSamePepper, TestRotatePepperDryRunWritesNothing, TestRotatePepperMovesRowsToNewPepper, TestRotatePepperWrongOldPepperChangesNothing

### 📁 cmd/server

**cmd/server/main_test.go** (17 test)
> migratedTemplate, TestMain, testStore, TestBootstrapAdmin, TestBootstrapAdminIsSafeWhenManyPodsStartTogether, TestBackgroundJobsRunAndStop, TestRunFailsFastOnBadConfiguration, TestServeStartsServesAndShutsDown, serveEnv, freeAddr, serveMustFail, TestServeRefusesWrongDataKey, mustKeyForServe, TestServeFailsOnBadReplicaAndBadBootstrapAndBusyPort, TestServeStartsEvenWhenRedisIsDown, TestServeStaysNotReadyWhenTheFilterCannotBeBuilt, TestBackgroundJobsSurviveDatabaseErrors

**cmd/server/network_fault_test.go** (3 test)
> emptyDatabase, waitServe, TestServeStartupCutAtSampledPoints

**cmd/server/redis_test.go** (10 test)
> startHangProxy, Addr, serve, checkPathRedisOps, measure, pct, TestF9LegacyClientHangsOnPausedRedis, TestF9RequestRedisBoundedWhenHung, TestF9BreakerRecoversAfterPause, TestRedisBreakerStates

**cmd/server/supervise_test.go** (5 test)
> quietLog, panicsFor, waitFor, TestSuperviseRestartsLoopAfterPanic, TestSuperviseStopsDuringBackoff

### 📁 internal/apikey

**internal/apikey/apikey_test.go** (11 test)
> GetAPIKeyByPrefix, TouchAPIKeys, newKey, TestGenerateParse, TestAuthenticate, TestLookupCachingAndRevocationLatency, TestIPLookupRateLimit_BlocksRotatingPrefixes, TestIPLookupRateLimit_IndependentPerIP, TestRateLimit, TestRateLimit_MaxBatchGrantsBurstOnly, TestRateLimit_BatchCostsProportionally

**internal/apikey/redis_limit_test.go** (9 test)
> testRedis, randKey, burstKey, TestRedisRateLimitBlocksAfterBurst, TestRedisRateLimitIsSharedBetweenInstances, TestRedisRateLimitRefillsOverTime, TestRedisRateLimitBatchCostsProportionally, TestRedisRateLimitFailsOpenWhenRedisIsDown, TestRedisIPLookupLimitIsShared

**internal/apikey/singleflight_test.go** (6 test)
> GetAPIKeyByPrefix, TouchAPIKeys, hammer, TestConcurrentCacheExpiryNoSpurious429, TestSingleflightDoesNotShareVerdictAcrossSecrets, TestUnknownPrefixesStillRateLimited

### 📁 internal/auth

**internal/auth/auth_test.go** (6 test)
> TestPasswordHashVerify, TestTokens, TestThrottle, TestDeviceToken, TestThrottleCount, flip

**internal/auth/hash_limit_test.go** (1 test)
> TestVerifyPasswordRejectsOversizedHashKey

### 📁 internal/bloom

**internal/bloom/bloom_test.go** (6 test)
> TestNoFalseNegativesAndLowFalsePositives, TestConcurrentAddTest, TestManagerNotReadyIsConservative, TestRebuildKeepsHashesAddedDuringScan, TestRebuildFailureKeepsOldFilter, TestConcurrentRebuildRejected

**internal/bloom/falsepositive_test.go** (2 test)
> TestMeasuredFalsePositiveRate, TestFalsePositiveRateWhenOverfilled

### 📁 internal/cache

**internal/cache/cache_test.go** (4 test)
> TestNoopNeverStoresAnything, redisClient, TestRedisGetSetAndExpiry, TestRedisErrorsAreSwallowed

### 📁 internal/changefeed

**internal/changefeed/changefeed_test.go** (18 test)
> Head, ChangesSince, ScanBlacklistHashes, EstimatedCount, PurgeChanges, quiet, TestInitThenSync, TestLagIsHugeBeforeFirstPoll, newFeed, cursorOf, TestPendingChangesReachBloomButDoNotAdvanceCursor, TestPendingTailIsNotReAddedOrRecounted, TestPendingBecomesSafeAdvancesCursor, TestLateCommitInsideTailIsStillLoaded, TestTailOverflowIsFlagged, TestEpochDependsOnStateNotOnPollHistory, TestEpochDiffersForDifferentTailSets, TestTailExactlyAtCapIsNotOverflow

**internal/changefeed/network_fault_test.go** (5 test)
> newNetEnv, proxied, add, TestRebuildCutMidStreamKeepsTheOldFilter, TestSyncNowCutAtAnyPointNeverLosesAChange

**internal/changefeed/notify_test.go** (24 test)
> hint, TestMessageRemoveIsOnlyAppliedViaCatchUp, TestMessageAddAppliedNowAndStaleAddIgnored, TestWakeCoalesces, TestLargeChangeSetIsSignalOnly, testRedisAddr, newRedis, channelName, startPod, waitFor, phoneKey, createEntry, setStatus, has, TestPubSubTwoPodsPropagateUnder500ms, TestPubSubRapidStatusFlipsEndInOrder, NotifyChanges, TestPubSubLostMessageConvergesViaSafetyPoll, TestPubSubRedisDownThenUpResyncs, TestNoRedisFallsBackToFastPoll, startTCPProxy, serve, down, up

**internal/changefeed/ops_test.go** (5 test)
> push, TestOpRemoveRoutesToRemovedSetAndReAddRestores, TestPendingRemovalDeferredAndOrderKept, TestInstallReplaysAfterCursor, TestSyncNowBeforeReadyDoesNothing

**internal/changefeed/replica_lag_test.go** (2 test)
> TestLaggingReplicaCatchUpRetriesUntilSeqMax, TestCatchUpGivesUp

### 📁 internal/checker

**internal/checker/checker_batch_test.go** (3 test)
> Test, TestCheckBatchSurvivesPanicInOneItem, counterValue

**internal/checker/checker_test.go** (21 test)
> Test, Epoch, FindMatches, newMemCache, Get, Set, newChecker, TestBloomNegativeSkipsEverything, TestDBHitThenCacheHit, TestNegativeResultIsCached, TestEpochChangeInvalidatesCache, set, Epoch, TestSingleflightCollapsesConcurrentRequests, TestInvalidInputAndDBError, TestBatchKeepsOrderAndIsolatesErrors, TestCacheIsSealedAndKeyHidesInput, TestCachedMatchIsIgnoredAfterEntryExpires, TestCheckRegion, TestCheckRegionIsValidatedForEveryType, TestWhitelistBeatsBlacklistRules

**internal/checker/replica_lag_test.go** (6 test)
> Epoch, Pending, FindMatchesPrimary, TestPendingNegativeIsNotCached, TestPendingNegativeRecheckedOnPrimary, TestNotPendingNegativeCachedNoPrimary

### 📁 internal/config

**internal/config/config_test.go** (6 test)
> TestValidate, TestRetiredDataKeys, TestLoadReadsRetiredKeysFromEnvironment, TestParseCIDRs, TestProductionProxyAndMetrics, TestKeyFingerprint

**internal/config/limits_test.go** (3 test)
> setRequiredEnv, TestLoadRejectsNonPositiveNumbers, TestLoadAcceptsValidNumbers

### 📁 internal/filter

**internal/filter/delta_fill_test.go** (3 test)
> TestDeltaOverfillRaisesFPRAndIsReported, TestDefaultDeltaCapacityScalesWithStatic, TestManagerDeltaPressure

**internal/filter/filter_test.go** (8 test)
> randomKeys, TestBinaryFuseOneMillionNoFalseNegativesAndFPR, TestBinaryFuseSmallSizes, TestBinaryFuseDuplicatesFailWithoutDedupe, TestBinaryFuseSerializeRoundTrip, TestLayeredSemantics, TestLayeredOneMillionNoFalseNegatives, TestManagerNotReady

### 📁 internal/handler

**internal/handler/admin_import_scale_test.go** (5 test)
> TestImportOneMillionRowsReportsExactCounts, skipUnlessScale, cleanupImported, firstOf, TestImportCrossBatchDuplicatesAtScale

**internal/handler/admin_import_test.go** (4 test)
> importPanics, quietHandler, TestGuardImportTurnsPanicIntoFailedJob, TestGuardImportKeepsProgressAndLeavesNormalRunAlone

**internal/handler/admin_inspector_test.go** (3 test)
> TestInspector_Endpoints, TestInspector_DetailShowsHandlerSource, TestInspector_DetailMiddlewareAndSourceToggle

**internal/handler/app_branches_test.go** (5 test)
> TestAppUserUpdateRules, itoa, TestAppAPIKeyRotationRules, TestAppReadyzReportsProblems, TestPeerIPAndSameOriginAndDeviceCookieName

**internal/handler/app_errors_test.go** (3 test)
> TestAppImportRejectsBadUploads, TestAppAuditVerifyDetectsTampering, TestAppServerErrorsWhenTheDatabaseIsGone

**internal/handler/app_network_test.go** (7 test)
> newHTTPFaultEnv, counts, settle, warm, TestAppSelfHealsAfterTheDatabaseConnectionIsCut, TestAppCreateEntryUnderEveryNetworkCut, TestAppAPIKeyLookupDuringANetworkCutIsServiceUnavailableNotUnauthorized

**internal/handler/app_render_test.go** (5 test)
> Test, FindMatches, Epoch, TestAppCheckSubmitHidesInternalErrors, TestAppRenderFailuresAreContained

**internal/handler/app_test.go** (24 test)
> newApp, newAppWith, user, client, anon, login, do, send, get, upload, uniq, phone9, waitBlacklisted, TestAppPublicEndpointsAndLogin, TestAppCSRFAndRoles, TestAppEntriesLifecycle, TestAppCheckPage, mustNormalize, TestAppImportAndExport, TestCSVSafe, TestAppUsersAndAudit, TestAppAPIKeysAndCheckAPI, withBody, TestAppInspector

**internal/handler/login_throttle_test.go** (18 test)
> newLoginHandler, TestMain, testSealer, cheapPasswordHash, sharedPasswordHash, sharedDB, dsnDBName, mustCIDRs, loginWith, login, TestLoginThrottleAttackerCannotLockOutVictim, TestLoginThrottleDistributedGuessingHitsEmailCap, TestLoginSuccessResetsPairCounter, TestTrustedDeviceSurvivesDistributedGuessing, TestTrustedDeviceStillNeedsThePassword, TestLoginBackoffSlowsUnknownDevicesOnly, TestLoginAttackAlertFiresOnce, counterValue

**internal/handler/race_off_test.go** (0 test)
> 

**internal/handler/race_on_test.go** (0 test)
> 

**internal/handler/readyz_snapshot_test.go** (1 test)
> TestSnapshotReportWarningsOnly

**internal/handler/security_test.go** (3 test)
> newSecHandler, TestClientIP, TestMetricsAuth

**internal/handler/server_error_test.go** (1 test)
> TestServerErrorClientCanceled

### 📁 internal/inspector

**internal/inspector/inspector_test.go** (7 test)
> TestInspector_RecordAndGetRecent, TestExtractHeaders, TestInspector_ScreenScope, TestScreenOf, TestRedactBody, TestMaskSensitive, TestRedactBodyMasksJSONValues

### 📁 internal/metrics

**internal/metrics/metrics_test.go** (4 test)
> value, TestCountersRegisterAndCount, TestRegisterGaugesReportsLiveValues, TestRegisterGaugesCanBeCalledAgain

### 📁 internal/model

**internal/model/model_test.go** (3 test)
> TestRoleLevelsAndPermissions, TestEntryInputValidate, TestEntryInputValidateStatus

### 📁 internal/normalize

**internal/normalize/checklist_examples_test.go** (3 test)
> hitEntry, TestChecklistDomainEntryBlocksSubdomainWithTracking, TestChecklistPrefixEntryDoesNotBlockSiblingPath

**internal/normalize/ip_canonical_test.go** (2 test)
> TestParseURLCanonicalizesIPHosts, TestCanonicalURLValueDomain

**internal/normalize/normalize_test.go** (7 test)
> TestPhone, TestParseURL, TestDomainChain, TestNormalizeEntry, has, TestCandidatesURL, TestStoredKeyMatchesCandidate

**internal/normalize/url_canonical_test.go** (5 test)
> TestParseURLCanonicalPath, TestParseURLCanonicalPathIsIdempotent, TestEntryAndCandidatesAgreeOnPathVariants, TestParseURLEvasions, TestLegacyIPv4LeavesDomainsAlone

### 📁 internal/scaletest

**internal/scaletest/big_test.go** (2 test)
> TestScaleBig, TestScaleBigScanOnly

**internal/scaletest/chaos_test.go** (23 test)
> ensureSnapshot, phone, in, createUnique, cleanupEntries, spinUntil, has, startProxy, serve, down, up, Read, TestChaosLeaderKilledMidSnapshotWrite, TestChaosLeaderLockFailover, TestChaosCorruptSnapshotFallsBack, TestChaosPubSubLatency, TestChaosRedisDownAndRecover, NotifyChanges, TestChaosSafetyPollCatchesLostMessage, Save, TestChaosSaveFailureRescanLoop, TestChaosCorruptSnapshotWithLiveLeader, TestChaosCorruptNewestFallsBackToOlder

**internal/scaletest/early_rebuild_test.go** (1 test)
> TestRiskImportEarlyRebuild

**internal/scaletest/env_test.go** (22 test)
> envOr, envInt, quiet, totalMem, startMemProbe, Stop, heapNow, mb, pct, summarize, scaleDSN, testSealer, openStore, rawPool, newRedis, redisAddr, ensureSeed, tableReads, resetSnapshots, defaults, newPod, bootstrap

**internal/scaletest/filter_test.go** (2 test)
> TestScaleFilter, runFilterBench

**internal/scaletest/risks_test.go** (7 test)
> riskEnv, envInts, Next, Err, fpr, testNsPerOp, TestRiskImportBetweenSnapshots

**internal/scaletest/startup_test.go** (4 test)
> rowsDefault, verifySample, TestScaleStartup, TestScaleRollingDeploy

### 📁 internal/search

**internal/search/search_test.go**
> TestSearchAndSync, TestSimilar, TestTooLarge, TestSearchMatchesNaive, BenchmarkSearch4M

### 📁 internal/seal

**internal/seal/seal_test.go** (11 test)
> newTest, TestSealOpenRoundTrip, TestOpenRejectsTamperingAndWrongColumn, TestBlind, TestNewValidatesSecrets, TestMask, newRotated, TestOpenVersionSelectsTheRightKey, TestOpenVersionUnknownIsExplicit, TestNewValidatesRetiredKeys, TestBlindIndexDoesNotDependOnDataKey

### 📁 internal/snapshot

**internal/snapshot/domain_test.go** (3 test)
> TestDecodeVersion1HasNoDomain, TestForeignDomainSnapshotSkippedAndRebuilt, TestFileDomainMismatchRefused

**internal/snapshot/pressure_test.go** (5 test)
> fillDelta, TestF10LeaderRebuildsEarlyWhenDeltaFull, TestF10LeaderRebuildsWhenRemovedSetLarge, TestF10PressureRebuildHonoursBackoff, TestF10DisabledByZeroRatio

**internal/snapshot/resilience_test.go** (16 test)
> now, advance, newClockSyncer, leaderOf, TestF1SaveFailureRetriesSaveOnlyWithBackoff, TestF1BuildFailureBacksOff, TestF1BootstrapLeaderHonoursBackoff, buildTwo, corruptSnap, TestF2FallsBackToOlderSnapshotAndFlagsCorrupt, TestF2AllCorruptInstallsNothing, TestF2TransientErrorDoesNotFlag, TestF2StaleIsSkippedNotFlagged, TestF3RebuildRequestStormBuildsOnce, TestF3RequestStillHonoursBackoff, TestF4Status

**internal/snapshot/snapshot_test.go** (30 test)
> keys, build, TestEncodeDecodeRoundTrip, TestDecodeRejectsCorruption, Domain, Save, ListUsable, LatestID, Load, LoadLatest, MarkCorrupt, Prune, RebuildState, RequestRebuild, MarkRebuildHandled, TryAcquire, Release, newFakeFeed, write, BuildStatic, Install, sync, Filter, quiet, TestBootstrapLeaderBuildsOthersLoad, TestBootstrapNonLeaderWaitsForSnapshot, TestStaleSnapshotRefusedAndLeaderRebuilds, TestNewSnapshotSwapsAndResetsDeltaOnlyUpToCursor, TestChecksumMismatchWithMetaRejected, filtermgr

### 📁 internal/store

**internal/store/admin_apikey_test.go** (6 test)
> TestAdminsAndSessions, TestListAuditPaging, TestAPIKeysLifecycle, TestChangeLogHeadAndPurge, TestParseExpiry, TestStoreConnectionHelpers

**internal/store/atomicity_test.go** (3 test)
> renameForTest, countRows, TestWritesAreAtomicWhenASideStepFails

**internal/store/auditchain_test.go** (2 test)
> TestAuditHash, TestVerifyAuditChain_DetectsTampering

**internal/store/commit_failure_test.go** (7 test)
> failCommitOn, wantCommitFailure, TestCommitFailureRollsBackEveryAuditedWrite, TestCommitFailureRollsBackImportAndURLMoves, TestCommitFailureDuringMigrationLeavesNothingBehind, TestCommitFailureDoesNotMarkTheURLMigrationDone, TestCommitFailureKeepsTheLegacyTableIntact

**internal/store/connection_loss_test.go** (3 test)
> Next, Err, TestEveryOperationReportsAnErrorWhenTheDatabaseIsGone

**internal/store/entry_status_test.go** (4 test)
> lastOps, maxSeq, TestStatusTransitionsLogCorrectOps, TestUpdateEntryKeyMovesRow

**internal/store/filtersnap_pepper_test.go** (2 test)
> TestSnapshotNotUsedAfterPepperRotation, TestPGSnapshotsListOnlyOwnDomain

**internal/store/filtersnap_resilience_test.go** (4 test)
> saveSmallSnapshot, TestPGSnapshotMarkCorruptHidesItAndListUsableOrder, TestPGSnapshotMissingChunkIsCorrupt, TestPGRebuildRequestIsRecordedOnce

**internal/store/filtersnap_test.go** (9 test)
> ensureStatusColumn, seedSnapPhones, TestScanBlacklistHashesAllPartitionsSkipsWhitelist, TestPGSnapshotRoundTripMultiChunkAndCorruption, TestPGSnapshotSaveFailureLeavesNothing, TestAdvisoryLeaderSingleHolder, TestAdvisoryLeaderLostSessionHandsOver, TestSyncerEndToEndOnPostgres, ScanBlacklistHashes

**internal/store/findmatches_test.go** (4 test)
> mustCandidates, matchedIDs, TestFindMatches_MultiKeyAndFilters, TestFindMatches_MismatchedKeyPartsDoNotMatch

**internal/store/guards_test.go** (3 test)
> TestStoreWithoutSealerRefusesEverything, TestRotatePepperNeedsOldBlind, TestEntryWritesOnMissingRows

**internal/store/import_batch_test.go** (12 test)
> importRows, openTransactions, visible, auditDetail, auditActions, TestImportCommitsInShortBatches, TestImportMidwayFailureKeepsCommittedBatches, TestImportCrossBatchDuplicatesAndRerun, Next, Err, TestImportIteratorErrorDiscardsPartialBatch, TestImportEmptyInputStillAudited

**internal/store/keys_test.go** (14 test)
> sealerOf, rotate, rawRowOf, readableUnder, seedEntries, TestRotationKeepsOldRowsReadable, TestWritesResealWholeRowUnderCurrentKey, TestURLPathMigrationResealsWholeRow, TestRekeyMovesOldRowsToTheCurrentKey, seedEntries2, TestRekeyDryRunWritesNothingButVerifiesEverything, TestRekeyStopsOnUnknownVersionAndRecordsFailure, TestRekeySkipsRowsEditedMeanwhile, TestVerifyKeys

**internal/store/legacy_convert_test.go** (5 test)
> seedLegacy, TestConvertLegacyLargeTableVerifiesSample, TestConvertLegacyWithoutSealerIsRefused, TestConvertLegacyRollsBackOnABadRow, TestVerifySealedCatchesMismatches

**internal/store/locks_repro_test.go** (1 test)
> TestAdvisoryLockKeysAreDistinct

**internal/store/migrate_fresh_test.go** (7 test)
> freshDatabase, freshStore, appliedMigrations, TestMigrateBuildsAFreshDatabase, TestMigrateStopsOnAFailingMigrationAndRecordsNothing, TestMigrateIsSafeWhenTwoInstancesStartTogether, TestMigrateHonoursACancelledContext

**internal/store/network_fault_test.go** (18 test)
> newFaultEnv, proxied, counts, minus, sweep, waitProxiedGone, resetAll, seedEntry, failIf, TestNetworkFaultCreateAndChangeEntries, TestNetworkFaultAdminAndAPIKeyWrites, TestNetworkFaultImport, TestNetworkFaultRekeyIsResumableFromAnyCut, TestNetworkFaultPepperRotationIsResumableFromAnyCut, TestNetworkFaultURLMigrationIsResumableFromAnyCut, TestNetworkFaultMigrationRecoversFromACut, TestNetworkFaultLegacyConversionIsAllOrNothing, TestNetworkFaultCutWhileStreamingAResult

**internal/store/pepper_test.go** (6 test)
> seedPhones, matches, TestRotatePepperMakesRowsFindableUnderTheNewPepper, TestRotatePepperIsResumableAndIdempotent, TestRotatePepperRejectsAWrongOldPepper, TestRotatePepperIsAudited

**internal/store/pool_limit_test.go** (1 test)
> TestOpenPoolRejectsTooManyConnections

**internal/store/risk_score_test.go** (1 test)
> TestRiskScore16

**internal/store/sealed_test.go** (5 test)
> newTestSealer, TestEntriesAreEncryptedAtRest, TestWithoutSealerIsRefused, TestConvertLegacyTableToSealed, TestScrubAuditDetail

**internal/store/store_test.go** (11 test)
> newTestStore, mustKey, TestEntriesLifecycle, TestListPagination, Next, Err, TestImportAndChanges, TestAdminsSessionsAPIKeys, TestChangesSinceReportsPendingBehindOpenTransaction, TestChangesSinceOrdersXIDNumerically, resetTables

**internal/store/urlmigrate_test.go** (6 test)
> legacyEntry, matchedBy, TestURLPathMigrationMovesLegacyEntries, TestURLPathMigrationMergesCollisions, TestURLPathMigrationRunsOnceAndIsAudited, TestURLPathMigrationV2Rules

### 📁 internal/testutil/pgfault

**internal/testutil/pgfault/pgfault_test.go** (7 test)
> dsn, connect, TestProxyIsTransparentUntilToldToFail, TestFailAtRoundTripCutsExactlyThere, TestCutInsideATransactionRollsItBack, TestFailAfterServerBytesCutsAStreamingResult, TestFailAfterRoundTripLosesTheCommitAcknowledgement

### 📁 internal/verify

**internal/verify/pg_test.go** (5 test)
> newPGEnv, insert, verifier, TestPGVerify, TestPGSampleUsesTableSample

**internal/verify/verify_test.go** (15 test)
> newWorld, Ready, Test, SyncNow, SampleActiveBlacklistHashes, ActiveBlacklistVersions, add, quiet, newV, TestCorrectFilterHasNoFalseNegatives, TestMissingHashIsCaughtAndHealed, TestUnsyncedWriteIsNotAFalseAlarm, TestRowRemovedDuringCheckIsNotAFalseAlarm, TestRowRewrittenBetweenRechecksIsDiscarded, TestDedupeSampleCapsAndDedupes

---

## 🌐 File không phải Go

### web/ — Giao diện người dùng

| File | Mô tả |
|------|-------|
| `web/static/js/entries.js` | Cho phép HTMX swap 409 như 200 trên form thêm entry |
| `web/static/js/inspector.js` | Toggle/pause/expand dock inspector theo thời gian thực |
| `web/static/js/htmx.min.js` | Thư viện HTMX (third-party, không sửa) |
| `web/templates/layout.html` | Template layout chung (nav, flash, scripts) |
| `web/templates/login.html` | Form đăng nhập admin |
| `web/templates/entries.html` | Trang quản lý danh sách entry blacklist |
| `web/templates/import.html` | Trang import CSV hàng loạt |
| `web/templates/audit.html` | Trang xem lịch sử audit |
| `web/templates/check.html` | Trang kiểm tra thủ công một số/URL |
| `web/templates/apikeys.html` | Trang quản lý API key |
| `web/templates/users.html` | Trang quản lý tài khoản admin |
| `web/templates/_check.html` | Partial: kết quả check inline (HTMX) |
| `web/templates/_entries.html` | Partial: danh sách entry inline (HTMX) |
| `web/templates/_import.html` | Partial: kết quả import inline (HTMX) |
| `web/templates/_inspector.html` | Partial: inspector dock inline (HTMX) |

### migrations/ — SQL Migration

| File | Mô tả |
|------|-------|
| `001_init.sql` | Tạo bảng `blacklist_entries` và index cơ bản |
| `002_audit.sql` | Thêm bảng `audit_log` và chuỗi hash audit |
| `003_sealed.sql` | Thêm cột `sealed_value` và `blind_index` (mã hoá tại rest) |
| `004_apikey_batch.sql` | Thêm cột `max_batch` vào bảng `api_keys` |
| `005_entry_status.sql` | Thêm cột `status` (active/removed) vào `blacklist_entries` |
| `006_filtersnap.sql` | Tạo bảng `filter_snapshots` lưu snapshot nhị phân |
| `007_corrupt_rebuild.sql` | Thêm cờ `corrupt` và bảng `rebuild_requests` |
| `008_snap_domain.sql` | Thêm cột `domain` vào `filter_snapshots` để phân vùng |

### scripts/ — Script bash

| File | Mô tả |
|------|-------|
| `scripts/e2e.sh` | End-to-end test: khởi Docker, chạy test, dọn dẹp |
| `scripts/multi-test.sh` | Chạy multitest với nhiều pod song song |
| `scripts/risk-bench-windows.sh` | Benchmark risk trên Windows (PowerShell wrapper) |
| `scripts/risk-multi-test.sh` | Chạy risk test với cấu hình multi-pod |
| `scripts/risk-pg-sampler.sh` | Lấy mẫu metric Postgres trong quá trình risk test |
| `scripts/risk-sampler-summary.sh` | Tổng hợp kết quả sampler thành bảng tóm tắt |
| `scripts/scale-test.sh` | Chạy scale test với tải lớn và nhiều pod |

### deploy/ — Triển khai

| File | Mô tả |
|------|-------|
| `deploy/Dockerfile` | Image Docker chính cho server VSF |
| `deploy/docker-compose.yml` | Cấu hình compose: server + Postgres + Redis |
| `deploy/docker-compose.multi.yml` | Compose multi-pod: 3 server + Postgres + Redis |
| `deploy/docker-compose.scale.yml` | Compose scale test với nhiều replica |

### .github/workflows/ — CI/CD

| File | Mô tả |
|------|-------|
| `ci.yml` | Pipeline CI: `go vet` + `go test` với Postgres và Redis thật |
| `security.yml` | Quét bảo mật: `govulncheck` + `gosec` |

---

*Sinh bởi `scratch/gen_menu.py` — cập nhật lại mỗi khi thêm hàm mới.*
