package config

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Config: Chứa toàn bộ cấu hình hệ thống được nạp từ biến môi trường.
type Config struct {
	AppEnv   string
	HTTPAddr string

	DatabaseURL     string
	ReadDatabaseURL string
	PGMaxConns      int

	RedisAddr     string
	RedisPassword string
	CacheTTL      time.Duration

	// TrustedProxies: các mạng (CIDR) của reverse proxy được phép khai báo IP client qua X-Forwarded-For.
	// Rỗng = không tin header nào, dùng RemoteAddr.
	TrustedProxies []*net.IPNet

	// NoProxy: xác nhận rõ ràng là chạy không qua reverse proxy (TRUSTED_PROXIES_NONE=true).
	// Ở production, phải đặt TRUSTED_PROXIES hoặc cờ này để tránh quên cấu hình.
	NoProxy bool

	// MetricsToken: bearer token cho /metrics. Rỗng = chỉ cho phép gọi từ loopback.
	MetricsToken string

	SessionSecret  string
	CookieSecure   bool
	BootstrapEmail string
	BootstrapPass  string

	AuthDisabled bool

	// AuditKey là khóa HMAC dùng để nối chuỗi hash cho bảng audit_logs.
	// Nếu để rỗng, store sẽ tự dẫn xuất từ SessionSecret (khi đổi SessionSecret sẽ làm hỏng
	// việc xác minh các bản ghi cũ, do đó nên đặt khóa riêng).
	AuditKey string

	// AuditChainShards (AUDIT_CHAIN_SHARDS, 1..64, mặc định 1 = một chuỗi như bản cũ): số chuỗi hash audit song song.
	// Mỗi chuỗi có khóa riêng nên tối đa ngần ấy transaction ghi entry chạy song song (U4). Chỉ tăng khi MỌI pod đã
	// chạy bản có migration 010 (xem RUNBOOK): pod bản cũ còn chạy sẽ nối sai và làm verify báo đứt chuỗi.
	AuditChainShards int

	// DataKey và DataPepper bảo vệ dữ liệu blacklist ở trạng thái lưu trữ (xem internal/seal).
	// Cả hai đều bắt buộc. Mất một trong hai sẽ khiến dữ liệu đã lưu không thể đọc được.
	DataKey        string
	DataPepper     string
	DataKeyVersion int

	// DataKeysRetired lưu trữ các khóa cũ theo phiên bản tương ứng từ các biến DATA_KEY_V<n>.
	// Chúng chỉ dùng để ĐỌC dữ liệu cũ chưa được re-encrypt; dữ liệu mới luôn mã hóa bằng DataKey ở DataKeyVersion.
	DataKeysRetired map[int16]string

	// InspectorShowSource cho phép Live Inspector hiển thị mã nguồn handler trong giao diện admin.
	// Mặc định bật ở development và tắt ở production.
	InspectorShowSource bool
	// InspectorAPI cho phép Live Inspector ghi cả request /v1/* (hot path check). Tắt ở production để đường check nhanh nhất.
	InspectorAPI bool

	DefaultRegion string

	BloomExpectedItems   uint64
	BloomRebuildInterval time.Duration // Deprecated: không còn dùng; filter làm mới qua snapshot (FILTER_SNAPSHOT_INTERVAL)
	// PollInterval (POLL_INTERVAL, mặc định 1s): chu kỳ poll change_log khi KHÔNG có Redis Pub/Sub (không cấu hình
	// hoặc mất kết nối). Khi đang subscribe Redis, feed được đánh thức bởi message và chỉ poll an toàn mỗi
	// SafetyPollInterval (SAFETY_POLL_INTERVAL, mặc định 30s) để phòng message bị mất.
	PollInterval       time.Duration
	SafetyPollInterval time.Duration
	SyncChannel        string // SYNC_CHANNEL, mặc định "vsf:changes"

	// Filter snapshot (package snapshot): leader dựng định kỳ, các pod nạp snapshot thay vì quét bảng.
	FilterSnapshotInterval time.Duration // FILTER_SNAPSHOT_INTERVAL, mặc định 1h
	FilterSnapshotPoll     time.Duration // FILTER_SNAPSHOT_POLL, mặc định 30s: chu kỳ tìm snapshot mới / bầu leader
	FilterSnapshotKeep     int           // FILTER_SNAPSHOT_KEEP, mặc định 3
	FilterBootstrapTimeout time.Duration // FILTER_BOOTSTRAP_TIMEOUT, mặc định 10m: pod chờ leader quá lâu thì log lỗi
	FilterScanBatch        int           // FILTER_SCAN_BATCH, mặc định 5000 dòng/trang khi quét, tối đa 5000 (nhỏ để mỗi query nhẹ cho DB)
	FilterScanPause        time.Duration // FILTER_SCAN_PAUSE, mặc định 2ms nghỉ giữa các trang
	FilterRetryBase        time.Duration // FILTER_RETRY_BASE, mặc định 5s: chờ sau lần dựng/lưu snapshot lỗi đầu tiên (gấp đôi mỗi lần)
	FilterRetryMax         time.Duration // FILTER_RETRY_MAX, mặc định 10m: trần của thời gian chờ đó
	FilterVerifyInterval   time.Duration // FILTER_VERIFY_INTERVAL, mặc định 1m: chu kỳ kiểm tra âm tính giả (0 = tắt)
	FilterVerifySample     int           // FILTER_VERIFY_SAMPLE, mặc định 1000 hash mỗi chu kỳ
	// F10: leader dựng snapshot sớm khi lớp delta/removed phình (vd import lớn giữa hai lần snapshot).
	FilterDeltaRebuildRatio float64       // FILTER_DELTA_REBUILD_RATIO, mặc định 0.7 (số phần tử delta / sức chứa thiết kế; <0 = tắt)
	FilterRemovedRebuildMax int64         // FILTER_REMOVED_REBUILD_MAX, mặc định 1000000 hash trong removed-set (<0 = tắt)
	FilterMinRebuildGap     time.Duration // FILTER_MIN_REBUILD_GAP, mặc định 5m: khoảng cách tối thiểu giữa hai lần dựng sớm
	// FilterFPBits (FILTER_FP_BITS, mặc định 8): độ rộng vân tay của lớp cố định, 8 hoặc 16. 16 giảm dương giả mỗi khóa
	// từ ~0,39% xuống ~0,0015% (URL có nhiều khóa nên lợi nhiều), gấp đôi RAM. Chỉ đặt 16 khi MỌI pod đã chạy bản code
	// đọc được snapshot 16 bit: pod bản cũ sẽ đánh dấu snapshot đó là hỏng.
	FilterFPBits int

	RateLimitRPS int

	// LookalikeProtectedFile (LOOKALIKE_PROTECTED_FILE, tùy chọn): file thêm domain được bảo vệ cho tín hiệu
	// lookalike_of, một domain mỗi dòng, "#" là chú thích. Cộng vào danh sách nhúng sẵn (internal/lookalike/data).
	LookalikeProtectedFile string

	// Sơ loại URL và hàng đợi cho bộ phận AI (packages urlrisk, urlreview).
	URLRiskEnabled      bool          // URL_RISK_ENABLED: mặc định tắt
	URLReviewSampleRate float64       // URL_REVIEW_SAMPLE_RATE: tỉ lệ URL không có dấu hiệu vẫn được đưa vào hàng đợi
	URLReviewTTL        time.Duration // URL_REVIEW_TTL: thời gian sống của một dòng
	URLReviewMaxPending int           // URL_REVIEW_MAX_PENDING: số dòng chưa xử lý tối đa
	URLReviewLease      time.Duration // URL_REVIEW_LEASE: thời gian một URL đã giao cho AI không giao lại

	// AI verdicts (POST /v1/ai/verdicts). 0 = mặc định (xem AILimits).
	AIMaxBatch     int // AI_MAX_BATCH: số mục tối đa mỗi lô (mặc định 1000, trần 10000)
	AIMaxBodyBytes int // AI_MAX_BODY_BYTES: kích thước body tối đa (mặc định 8 MiB)
	AIWriteWorkers int // AI_WRITE_WORKERS: số mục ghi song song trong một lô (mặc định 4, trần 32)
	// SearchIndexMaxRows (SEARCH_INDEX_MAX_ROWS, mặc định 10 triệu, 0 = tắt): index tìm một phần giá trị trong RAM cho trang
	// admin. Bảng lớn hơn mức này thì index tự tắt, trang admin quay về tìm chính xác.
	SearchIndexMaxRows int

	// AIPGMaxConns (AI_PG_MAX_CONNS, mặc định 4, 0 = dùng chung pool PG_MAX_CONNS như trước): pool Postgres RIÊNG cho
	// ghi AI (U3), để ghi hàng loạt không chiếm kết nối của đường check. Cộng thêm vào tổng kết nối mỗi pod.
	AIPGMaxConns int

	// CheckBatchWorkers (CHECK_BATCH_WORKERS, mặc định 0 = 4 × GOMAXPROCS): trần TOÀN CỤC số mục /v1/check/batch chạy
	// đồng thời trên một pod, mọi request cộng lại (U6). Mỗi request vẫn chạy tối đa 16 mục song song.
	CheckBatchWorkers int

	// Kafka (package aibus). KafkaBrokers rỗng = không dùng Kafka, mọi thứ chạy như trước.
	KafkaBrokers      []string // KAFKA_BROKERS: "host:port,host:port"
	KafkaCreateTopics bool     // KAFKA_CREATE_TOPICS (mặc định true): tạo topic còn thiếu khi khởi động
	// Đăng nhập và mã hóa tới Kafka. APP_ENV=production bắt buộc có cả hai (xem validateKafka).
	KafkaSASLMechanism string // KAFKA_SASL_MECHANISM: SCRAM-SHA-512 | SCRAM-SHA-256 | PLAIN | "" (không đăng nhập)
	KafkaUsername      string // KAFKA_USERNAME
	KafkaPassword      string // KAFKA_PASSWORD (không bao giờ ghi ra log)
	KafkaTLS           bool   // KAFKA_TLS
	KafkaTLSCAFile     string // KAFKA_TLS_CA_FILE: CA (PEM) ký chứng chỉ của broker; rỗng = CA của hệ điều hành
	KafkaTLSServerName string // KAFKA_TLS_SERVER_NAME: tên trên chứng chỉ, nếu khác host trong KAFKA_BROKERS
	// Nhật ký request: mọi lượt check được gửi vào topic check.requests SAU khi trả response, rồi ghi DB ở nền.
	RequestLogEnabled       bool // REQUEST_LOG_ENABLED (mặc định false, cần KAFKA_BROKERS)
	RequestLogRetentionDays int  // REQUEST_LOG_RETENTION_DAYS (mặc định 7)
	RequestLogPGMaxConns    int  // REQUEST_LOG_PG_MAX_CONNS (mặc định 2): pool Postgres riêng của consumer nhật ký
	RequestLogBuffer        int  // REQUEST_LOG_BUFFER (mặc định 65536): sự kiện chờ gửi trong RAM, đầy thì bỏ (đếm)
	// Hàng đợi đĩa cho sự kiện Kafka chưa nhận (Kafka chết): gửi lại khi Kafka lên. MaxMB 0 = tắt.
	RequestLogSpoolDir   string // REQUEST_LOG_SPOOL_DIR (mặc định <thư mục tạm>/vsf-request-log-spool/<HTTP_ADDR>)
	RequestLogSpoolMaxMB int    // REQUEST_LOG_SPOOL_MAX_MB (mặc định 1024)
	// AITransport: "http" (GET /v1/ai/queue + POST /v1/ai/verdicts, như trước) hoặc "kafka" (topic url.review.*).
	AITransport string // AI_TRANSPORT
	// AIKafkaAPIKeyID (AI_KAFKA_API_KEY_ID): API key (scope ai_write) đại diện cho bộ phận AI khi kết luận đến qua Kafka:
	// tên key là người tạo entry ("ai:<tên>"), thu hồi key thì consumer từ chối mọi kết luận.
	AIKafkaAPIKeyID int64
}

// Giá trị của AITransport.
const (
	AITransportHTTP  = "http"
	AITransportKafka = "kafka"
)

const (
	defaultAIMaxBatch     = 1000
	maxAIMaxBatch         = 10_000
	defaultAIMaxBodyBytes = 8 << 20
	defaultAIWriteWorkers = 4
	defaultAIPGMaxConns   = 4
	maxAIWriteWorkers     = 32
)

// AILimits trả các giới hạn của endpoint AI đã áp mặc định (Config dựng tay trong test để trống các trường này).
func (c Config) AILimits() (maxBatch, maxBody, workers int) {
	maxBatch, maxBody, workers = c.AIMaxBatch, c.AIMaxBodyBytes, c.AIWriteWorkers

	if maxBatch <= 0 {
		maxBatch = defaultAIMaxBatch
	}

	if maxBody <= 0 {
		maxBody = defaultAIMaxBodyBytes
	}

	if workers <= 0 {
		workers = defaultAIWriteWorkers
	}

	return min(maxBatch, maxAIMaxBatch), maxBody, min(workers, maxAIWriteWorkers)
}

// BatchWorkers trả trần toàn cục của CheckBatch đã áp mặc định (4 × GOMAXPROCS, tối thiểu 16 để một request batch
// đơn lẻ không chậm hơn trước).
func (c Config) BatchWorkers() int {
	if c.CheckBatchWorkers > 0 {
		return c.CheckBatchWorkers
	}

	return max(16, 4*runtime.GOMAXPROCS(0))
}

// Load: Đọc cấu hình từ các biến môi trường, gán giá trị mặc định và kiểm tra tính hợp lệ.
// Biến môi trường sai định dạng (vd DATA_KEY_VERSION=2a) làm Load thất bại, liệt kê mọi biến sai trong một lần,
// thay vì âm thầm dùng giá trị mặc định.
func Load() (Config, error) {
	var errs []error

	c, err := load(&errs)
	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
	}

	return c, err
}

// load đọc cấu hình; lỗi định dạng biến môi trường được gom vào errs.
func load(errs *[]error) (Config, error) {
	bloomItems := getenvInt(errs, "BLOOM_EXPECTED_ITEMS", 10_000_000)
	if err := checkPositive("BLOOM_EXPECTED_ITEMS", bloomItems, math.MaxInt32); err != nil {
		return Config{}, err
	}

	c := Config{
		AppEnv:               getenv("APP_ENV", "development"),
		HTTPAddr:             getenv("HTTP_ADDR", "127.0.0.1:8080"),
		DatabaseURL:          getenv("DATABASE_URL", "postgres://vsf:vsf@localhost:5433/vsf?sslmode=disable"),
		ReadDatabaseURL:      getenv("READ_DATABASE_URL", ""),
		PGMaxConns:           getenvInt(errs, "PG_MAX_CONNS", 32),
		RedisAddr:            getenv("REDIS_ADDR", ""),
		CacheTTL:             getenvDuration(errs, "CACHE_TTL", 10*time.Minute),
		SessionSecret:        getenv("SESSION_SECRET", ""),
		CookieSecure:         getenvBool(errs, "COOKIE_SECURE", false),
		BootstrapEmail:       getenv("BOOTSTRAP_ADMIN_EMAIL", ""),
		BootstrapPass:        getenv("BOOTSTRAP_ADMIN_PASSWORD", ""),
		AuthDisabled:         getenvBool(errs, "AUTH_DISABLED", false),
		DefaultRegion:        strings.ToUpper(getenv("DEFAULT_REGION", "VN")),
		BloomExpectedItems:   uint64(bloomItems), // #nosec G115 -- bloomItems đã được kiểm tra 1..MaxInt32 ở trên
		BloomRebuildInterval: getenvDuration(errs, "BLOOM_REBUILD_INTERVAL", 24*time.Hour),
		PollInterval:         getenvDuration(errs, "POLL_INTERVAL", time.Second),
		SafetyPollInterval:   getenvDuration(errs, "SAFETY_POLL_INTERVAL", 30*time.Second),
		SyncChannel:          getenv("SYNC_CHANNEL", "vsf:changes"),

		FilterSnapshotInterval:  getenvDuration(errs, "FILTER_SNAPSHOT_INTERVAL", time.Hour),
		FilterSnapshotPoll:      getenvDuration(errs, "FILTER_SNAPSHOT_POLL", 30*time.Second),
		FilterSnapshotKeep:      getenvInt(errs, "FILTER_SNAPSHOT_KEEP", 3),
		FilterBootstrapTimeout:  getenvDuration(errs, "FILTER_BOOTSTRAP_TIMEOUT", 10*time.Minute),
		FilterScanBatch:         getenvInt(errs, "FILTER_SCAN_BATCH", 5000),
		FilterScanPause:         getenvDuration(errs, "FILTER_SCAN_PAUSE", 2*time.Millisecond),
		FilterRetryBase:         getenvDuration(errs, "FILTER_RETRY_BASE", 5*time.Second),
		FilterRetryMax:          getenvDuration(errs, "FILTER_RETRY_MAX", 10*time.Minute),
		FilterVerifyInterval:    getenvDuration(errs, "FILTER_VERIFY_INTERVAL", time.Minute),
		FilterVerifySample:      getenvInt(errs, "FILTER_VERIFY_SAMPLE", 1000),
		FilterDeltaRebuildRatio: getenvFloat(errs, "FILTER_DELTA_REBUILD_RATIO", 0.7),
		FilterRemovedRebuildMax: int64(getenvInt(errs, "FILTER_REMOVED_REBUILD_MAX", 1_000_000)),
		FilterMinRebuildGap:     getenvDuration(errs, "FILTER_MIN_REBUILD_GAP", 5*time.Minute),
		FilterFPBits:            getenvInt(errs, "FILTER_FP_BITS", 8),

		RateLimitRPS: getenvInt(errs, "RATE_LIMIT_RPS", 100),

		SearchIndexMaxRows: getenvInt(errs, "SEARCH_INDEX_MAX_ROWS", 10_000_000),

		LookalikeProtectedFile: getenv("LOOKALIKE_PROTECTED_FILE", ""),

		URLRiskEnabled:      getenvBool(errs, "URL_RISK_ENABLED", false),
		URLReviewSampleRate: getenvFloat(errs, "URL_REVIEW_SAMPLE_RATE", 0.001),
		URLReviewTTL:        getenvDuration(errs, "URL_REVIEW_TTL", 72*time.Hour),
		URLReviewMaxPending: getenvInt(errs, "URL_REVIEW_MAX_PENDING", 100_000),
		URLReviewLease:      getenvDuration(errs, "URL_REVIEW_LEASE", 15*time.Minute),

		AIMaxBatch:     getenvInt(errs, "AI_MAX_BATCH", defaultAIMaxBatch),
		AIMaxBodyBytes: getenvInt(errs, "AI_MAX_BODY_BYTES", defaultAIMaxBodyBytes),
		AIWriteWorkers: getenvInt(errs, "AI_WRITE_WORKERS", defaultAIWriteWorkers),
		AIPGMaxConns:   getenvInt(errs, "AI_PG_MAX_CONNS", defaultAIPGMaxConns),

		CheckBatchWorkers: getenvInt(errs, "CHECK_BATCH_WORKERS", 0),

		KafkaCreateTopics:       getenvBool(errs, "KAFKA_CREATE_TOPICS", true),
		KafkaSASLMechanism:      strings.ToUpper(getenv("KAFKA_SASL_MECHANISM", "")),
		KafkaUsername:           getenv("KAFKA_USERNAME", ""),
		KafkaPassword:           getenv("KAFKA_PASSWORD", ""),
		KafkaTLS:                getenvBool(errs, "KAFKA_TLS", false),
		KafkaTLSCAFile:          getenv("KAFKA_TLS_CA_FILE", ""),
		KafkaTLSServerName:      getenv("KAFKA_TLS_SERVER_NAME", ""),
		RequestLogEnabled:       getenvBool(errs, "REQUEST_LOG_ENABLED", false),
		RequestLogRetentionDays: getenvInt(errs, "REQUEST_LOG_RETENTION_DAYS", 7),
		RequestLogPGMaxConns:    getenvInt(errs, "REQUEST_LOG_PG_MAX_CONNS", 2),
		RequestLogBuffer:        getenvInt(errs, "REQUEST_LOG_BUFFER", 65536),
		RequestLogSpoolMaxMB:    getenvInt(errs, "REQUEST_LOG_SPOOL_MAX_MB", 1024),
		AITransport:             strings.ToLower(getenv("AI_TRANSPORT", AITransportHTTP)),
		AIKafkaAPIKeyID:         int64(getenvInt(errs, "AI_KAFKA_API_KEY_ID", 0)),
	}

	// Mỗi tiến trình (theo địa chỉ nghe) một thư mục: nhiều server trên một máy không ghi lẫn nhau, và server khởi động lại
	// cùng địa chỉ thì gửi tiếp phần còn lại.
	c.RequestLogSpoolDir = getenv("REQUEST_LOG_SPOOL_DIR",
		filepath.Join(os.TempDir(), "vsf-request-log-spool", strings.NewReplacer(":", "_", "/", "_", "\\", "_").Replace(c.HTTPAddr)))

	for _, b := range strings.Split(getenv("KAFKA_BROKERS", ""), ",") {
		if b = strings.TrimSpace(b); b != "" {
			c.KafkaBrokers = append(c.KafkaBrokers, b)
		}
	}
	c.RedisPassword = getenv("REDIS_PASSWORD", "")
	c.MetricsToken = getenv("METRICS_TOKEN", "")

	proxies, err := ParseCIDRs(getenv("TRUSTED_PROXIES", ""))
	if err != nil {
		return c, err
	}

	c.TrustedProxies = proxies
	c.NoProxy = getenvBool(errs, "TRUSTED_PROXIES_NONE", false)
	if err := checkPositive("PG_MAX_CONNS", c.PGMaxConns, 1000); err != nil {
		return c, err
	}
	if err := checkPositive("RATE_LIMIT_RPS", c.RateLimitRPS, math.MaxInt32); err != nil {
		return c, err
	}
	if !(c.URLReviewSampleRate >= 0 && c.URLReviewSampleRate <= 1) {
		return c, fmt.Errorf("URL_REVIEW_SAMPLE_RATE phải trong 0..1, nhận %v", c.URLReviewSampleRate)
	}

	if err := checkPositive("URL_REVIEW_MAX_PENDING", c.URLReviewMaxPending, 10_000_000); err != nil {
		return c, err
	}

	if err := checkPositive("AI_MAX_BATCH", c.AIMaxBatch, maxAIMaxBatch); err != nil {
		return c, err
	}
	if err := checkPositive("AI_MAX_BODY_BYTES", c.AIMaxBodyBytes, 256<<20); err != nil {
		return c, err
	}
	if err := checkPositive("AI_WRITE_WORKERS", c.AIWriteWorkers, maxAIWriteWorkers); err != nil {
		return c, err
	}
	if c.AIPGMaxConns < 0 || c.AIPGMaxConns > 1000 {
		return c, fmt.Errorf("AI_PG_MAX_CONNS must be between 0 and 1000, got %d", c.AIPGMaxConns)
	}
	if c.CheckBatchWorkers < 0 || c.CheckBatchWorkers > 100_000 {
		return c, fmt.Errorf("CHECK_BATCH_WORKERS must be between 0 and 100000, got %d", c.CheckBatchWorkers)
	}
	if err := c.validateKafka(); err != nil {
		return c, err
	}
	if c.FilterFPBits != 8 && c.FilterFPBits != 16 {
		return c, fmt.Errorf("FILTER_FP_BITS phải là 8 hoặc 16, nhận %d", c.FilterFPBits)
	}
	c.AuditKey = getenv("AUDIT_HMAC_KEY", "")
	c.AuditChainShards = getenvInt(errs, "AUDIT_CHAIN_SHARDS", 1)
	if err := checkPositive("AUDIT_CHAIN_SHARDS", c.AuditChainShards, 64); err != nil { // 64 = store.MaxAuditShards
		return c, err
	}
	c.DataKey = getenv("DATA_KEY", "")
	c.DataPepper = getenv("DATA_PEPPER", "")
	c.DataKeyVersion = getenvInt(errs, "DATA_KEY_VERSION", 1)
	c.InspectorShowSource = getenvBool(errs, "INSPECTOR_SHOW_SOURCE", c.AppEnv == "development")
	c.InspectorAPI = getenvBool(errs, "INSPECTOR_API", c.AppEnv == "development")

	retired, err := retiredDataKeys(os.Environ())
	if err != nil {
		return c, err
	}

	c.DataKeysRetired = retired

	return c, c.validate()
}

// ParseCIDRs: đọc danh sách CIDR hoặc IP đơn, phân cách bằng dấu phẩy.
func ParseCIDRs(list string) ([]*net.IPNet, error) {
	var out []*net.IPNet

	for _, item := range strings.Split(list, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}

		if !strings.Contains(item, "/") {
			ip := net.ParseIP(item)
			if ip == nil {
				return nil, fmt.Errorf("TRUSTED_PROXIES: %q không phải IP hoặc CIDR hợp lệ", item)
			}

			if ip.To4() != nil {
				item += "/32"
			} else {
				item += "/128"
			}
		}

		_, n, err := net.ParseCIDR(item)
		if err != nil {
			return nil, fmt.Errorf("TRUSTED_PROXIES: %q không phải IP hoặc CIDR hợp lệ", item)
		}

		out = append(out, n)
	}

	return out, nil
}

var retiredKeyVar = regexp.MustCompile(`^DATA_KEY_V(\d+)$`)

// retiredDataKeys: Thu thập các biến môi trường dạng DATA_KEY_V<n> để nạp danh sách khóa cũ.
func retiredDataKeys(environ []string) (map[int16]string, error) {
	out := map[int16]string{}

	for _, kv := range environ {
		name, value, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}

		m := retiredKeyVar.FindStringSubmatch(strings.ToUpper(name))
		if m == nil {
			continue
		}

		n, err := strconv.Atoi(m[1])
		if err != nil || n < 1 || n > math.MaxInt16 {
			return nil, fmt.Errorf("%s: phiên bản khóa phải là số từ 1 đến %d", name, math.MaxInt16)
		}

		if value == "" {
			continue // Biến rỗng tương đương với chưa thiết lập
		}

		if _, dup := out[int16(n)]; dup { // #nosec G109 G115 -- n đã được kiểm tra 1..MaxInt16 ở đoạn trên
			return nil, fmt.Errorf("%s bị khai báo hai lần", name)
		}

		out[int16(n)] = value // #nosec G109 G115 -- n đã được kiểm tra 1..MaxInt16 ở đoạn trên
	}

	return out, nil
}

// validate: Kiểm tra tính hợp lệ và các ràng buộc bảo mật bắt buộc của toàn bộ cấu hình.
func (c Config) validate() error {
	if c.AppEnv != "development" && c.AppEnv != "production" {
		return fmt.Errorf("APP_ENV phải là development hoặc production, nhận được %q", c.AppEnv)
	}

	if c.SessionSecret == "" {
		return fmt.Errorf("SESSION_SECRET là bắt buộc")
	}

	if c.AppEnv == "production" {
		if len(c.SessionSecret) < 32 {
			return fmt.Errorf("SESSION_SECRET phải có ít nhất 32 ký tự ở môi trường production")
		}

		if !c.CookieSecure {
			return fmt.Errorf("COOKIE_SECURE phải là true ở môi trường production")
		}

		if c.AuthDisabled {
			return fmt.Errorf("AUTH_DISABLED không được phép bật ở môi trường production")
		}

		// Quên TRUSTED_PROXIES sau reverse proxy làm mọi client có chung IP của proxy
		// (throttle đăng nhập và rate limit gộp chung), nên bắt buộc khai báo rõ ràng.
		switch {
		case len(c.TrustedProxies) == 0 && !c.NoProxy:
			return fmt.Errorf("production yêu cầu đặt TRUSTED_PROXIES (CIDR của reverse proxy) hoặc TRUSTED_PROXIES_NONE=true nếu chạy không qua proxy")
		case len(c.TrustedProxies) > 0 && c.NoProxy:
			return fmt.Errorf("TRUSTED_PROXIES và TRUSTED_PROXIES_NONE=true mâu thuẫn nhau, chỉ đặt một trong hai")
		}

		for name, dsn := range map[string]string{"DATABASE_URL": c.DatabaseURL, "READ_DATABASE_URL": c.ReadDatabaseURL} {
			if dsn != "" && !dbTLSEnforced(dsn) {
				return fmt.Errorf("%s bắt buộc phải sử dụng sslmode=require, verify-ca hoặc verify-full ở production", name)
			}
		}
	}

	// Token metrics quá ngắn dễ bị dò; rỗng vẫn hợp lệ (khi đó /metrics chỉ nhận loopback).
	if c.MetricsToken != "" && len(c.MetricsToken) < 16 {
		return fmt.Errorf("METRICS_TOKEN phải có ít nhất 16 ký tự (hoặc để rỗng để chỉ cho phép loopback)")
	}

	if len(c.DataKey) < 32 || len(c.DataPepper) < 32 {
		return fmt.Errorf("DATA_KEY và DATA_PEPPER là bắt buộc và mỗi khóa phải có ít nhất 32 ký tự")
	}

	if c.DataKey == c.DataPepper {
		return fmt.Errorf("DATA_KEY và DATA_PEPPER phải là hai chuỗi khác nhau")
	}

	// Phiên bản khóa được lưu dưới dạng SMALLINT trong DB: nếu vượt quá MaxInt16 sẽ bị cắt ngắn gây lỗi dữ liệu.
	if c.DataKeyVersion < 1 || c.DataKeyVersion > math.MaxInt16 {
		return fmt.Errorf("DATA_KEY_VERSION phải là số từ 1 đến %d, nhận được %d", math.MaxInt16, c.DataKeyVersion)
	}

	if c.AuthDisabled && !isLoopbackAddr(c.HTTPAddr) {
		return fmt.Errorf("AUTH_DISABLED yêu cầu HTTP_ADDR phải gắn vào localhost, nhận được %q", c.HTTPAddr)
	}

	return nil
}

// dbTLSEnforced: Kiểm tra xem chuỗi kết nối Postgres (DSN) có bắt buộc dùng kết nối mã hóa TLS hay không.
func dbTLSEnforced(dsn string) bool {
	mode := ""

	if strings.Contains(dsn, "://") {
		if u, err := url.Parse(dsn); err == nil {
			mode = u.Query().Get("sslmode")
		}
	} else {
		for _, kv := range strings.Fields(dsn) {
			if v, ok := strings.CutPrefix(kv, "sslmode="); ok {
				mode = v
			}
		}
	}

	switch mode {
	case "require", "verify-ca", "verify-full":
		return true
	}

	return false
}

// isLoopbackAddr: Kiểm tra xem địa chỉ IP/host được cấu hình có phải là localhost/loopback hay không.
func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		return false
	}

	if host == "localhost" {
		return true
	}

	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// checkPositive: Kiểm tra một cấu hình số nằm trong khoảng 1..max; báo lỗi nêu rõ tên biến khi sai.
func checkPositive(name string, v, max int) error {
	if v < 1 || v > max {
		return fmt.Errorf("%s phải nằm trong khoảng 1 đến %d, nhận được %d", name, max, v)
	}

	return nil
}

// getenv: Lấy giá trị biến môi trường kiểu chuỗi, trả về giá trị mặc định nếu biến rỗng.
func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}

	return def
}

// getenvInt: Lấy giá trị biến môi trường kiểu số nguyên; giá trị sai định dạng được ghi vào errs (Load sẽ từ chối khởi động).
func getenvInt(errs *[]error, key string, def int) int {
	v := os.Getenv(key)
	if v == "" {
		return def
	}

	n, err := strconv.Atoi(v)
	if err != nil {
		*errs = append(*errs, fmt.Errorf("%s=%q không hợp lệ (cần kiểu int): %w", key, v, err))
		return def
	}

	return n
}

// getenvFloat: Lấy giá trị biến môi trường kiểu số thực; giá trị sai định dạng được ghi vào errs (Load sẽ từ chối khởi động).
func getenvFloat(errs *[]error, key string, def float64) float64 {
	v := os.Getenv(key)
	if v == "" {
		return def
	}

	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		*errs = append(*errs, fmt.Errorf("%s=%q không hợp lệ (cần kiểu float64): %w", key, v, err))
		return def
	}

	return f
}

// getenvBool: Lấy giá trị biến môi trường kiểu boolean; giá trị sai định dạng được ghi vào errs (Load sẽ từ chối khởi động).
func getenvBool(errs *[]error, key string, def bool) bool {
	v := os.Getenv(key)
	if v == "" {
		return def
	}

	b, err := strconv.ParseBool(v)
	if err != nil {
		*errs = append(*errs, fmt.Errorf("%s=%q không hợp lệ (cần kiểu bool): %w", key, v, err))
		return def
	}

	return b
}

// getenvDuration: Lấy giá trị biến môi trường kiểu thời lượng (time.Duration); giá trị sai định dạng được ghi vào errs (Load sẽ từ chối khởi động).
func getenvDuration(errs *[]error, key string, def time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return def
	}

	d, err := time.ParseDuration(v)
	if err != nil {
		*errs = append(*errs, fmt.Errorf("%s=%q không hợp lệ (cần kiểu time.Duration): %w", key, v, err))
		return def
	}

	return d
}

// Warnings: các cảnh báo cấu hình không chặn khởi động nhưng nên được người vận hành biết.
func (c Config) Warnings() []string {
	var out []string

	if c.AppEnv == "production" && c.MetricsToken == "" {
		out = append(out, "METRICS_TOKEN chưa đặt: /metrics chỉ nhận request từ loopback, hệ thống giám sát bên ngoài sẽ không thu thập được")
	}

	return out
}

// KeyFingerprint: vân tay ngắn (8 byte đầu của SHA-256, dạng hex) của một khóa để đối chiếu với nơi lưu khóa
// mà không làm lộ khóa. Khóa rỗng trả về chuỗi rỗng.
func KeyFingerprint(key string) string {
	if key == "" {
		return ""
	}

	sum := sha256.Sum256([]byte(key))

	return hex.EncodeToString(sum[:8])
}

// validateKafka kiểm tra các thiết lập Kafka: tính năng cần Kafka mà thiếu KAFKA_BROKERS là lỗi khởi động, không âm thầm tắt.
func (c Config) validateKafka() error {
	if err := checkPositive("REQUEST_LOG_RETENTION_DAYS", c.RequestLogRetentionDays, 90); err != nil {
		return err
	}
	if err := checkPositive("REQUEST_LOG_PG_MAX_CONNS", c.RequestLogPGMaxConns, 100); err != nil {
		return err
	}
	if err := checkPositive("REQUEST_LOG_BUFFER", c.RequestLogBuffer, 10_000_000); err != nil {
		return err
	}
	if c.RequestLogSpoolMaxMB < 0 || c.RequestLogSpoolMaxMB > 1<<20 {
		return fmt.Errorf("REQUEST_LOG_SPOOL_MAX_MB phải trong 0..%d, nhận %d", 1<<20, c.RequestLogSpoolMaxMB)
	}

	switch c.AITransport {
	case AITransportHTTP:
	case AITransportKafka:
		if c.AIKafkaAPIKeyID <= 0 {
			return fmt.Errorf("AI_TRANSPORT=kafka cần AI_KAFKA_API_KEY_ID (id của API key có scope ai_write)")
		}
	default:
		return fmt.Errorf("AI_TRANSPORT phải là %q hoặc %q, nhận %q", AITransportHTTP, AITransportKafka, c.AITransport)
	}

	if len(c.KafkaBrokers) == 0 && (c.RequestLogEnabled || c.AITransport == AITransportKafka) {
		return fmt.Errorf("REQUEST_LOG_ENABLED=true hoặc AI_TRANSPORT=kafka cần KAFKA_BROKERS")
	}

	// Production: nhật ký request và kết luận của AI đi qua Kafka, nên Kafka phải có đăng nhập và TLS.
	if c.AppEnv == "production" && len(c.KafkaBrokers) > 0 && (c.KafkaSASLMechanism == "" || !c.KafkaTLS) {
		return fmt.Errorf("APP_ENV=production với KAFKA_BROKERS cần KAFKA_SASL_MECHANISM (+ KAFKA_USERNAME/KAFKA_PASSWORD) và KAFKA_TLS=true")
	}

	return nil
}
