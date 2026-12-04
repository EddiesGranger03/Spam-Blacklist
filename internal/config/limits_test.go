package config

import (
	"strings"
	"testing"
)

// setRequiredEnv đặt các biến bắt buộc để Load chạy được; test từng số sẽ ghi đè biến cần kiểm tra.
func setRequiredEnv(t *testing.T) {
	t.Helper()

	t.Setenv("SESSION_SECRET", "test-session-secret-0123456789abcdef")
	t.Setenv("DATA_KEY", testDataKey)
	t.Setenv("DATA_PEPPER", testPepper)
}

// Số cấu hình âm hoặc bằng 0 phải bị từ chối, và thông báo nêu đúng tên biến.
// Trước đây giá trị âm bị ép kiểu thành số không dấu rất lớn (BLOOM_EXPECTED_ITEMS) hoặc bị ép kiểu int32 không kiểm tra.
func TestLoadRejectsNonPositiveNumbers(t *testing.T) {
	cases := map[string]string{
		"PG_MAX_CONNS":         "0",
		"BLOOM_EXPECTED_ITEMS": "-5",
		"RATE_LIMIT_RPS":       "0",
	}

	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv(name, value)

			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("%s=%s phải bị từ chối với thông báo nêu %s, nhận được: %v", name, value, name, err)
			}
		})
	}
}

// Giá trị hợp lệ thì Load không báo lỗi.
func TestLoadAcceptsValidNumbers(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("PG_MAX_CONNS", "32")
	t.Setenv("BLOOM_EXPECTED_ITEMS", "1000000")
	t.Setenv("RATE_LIMIT_RPS", "100")

	c, err := Load()
	if err != nil {
		t.Fatalf("giá trị hợp lệ bị từ chối: %v", err)
	}

	if c.BloomExpectedItems != 1000000 || c.PGMaxConns != 32 || c.RateLimitRPS != 100 {
		t.Fatalf("giá trị đọc sai: %+v", c)
	}
}

// Giá trị config sai miền phải bị từ chối với thông báo nêu tên biến.
func TestLoadRejectsOutOfRangeValues(t *testing.T) {
	cases := []struct{ name, value string }{
		{"PG_MAX_CONNS", "1001"},
		{"URL_REVIEW_SAMPLE_RATE", "1.5"},
		{"URL_REVIEW_SAMPLE_RATE", "-0.1"},
		{"URL_REVIEW_SAMPLE_RATE", "NaN"},
		{"URL_REVIEW_MAX_PENDING", "0"},
		{"AI_MAX_BATCH", "0"},
		{"AI_MAX_BODY_BYTES", "-1"},
		{"AI_WRITE_WORKERS", "33"},
		{"AI_PG_MAX_CONNS", "-1"},
		{"CHECK_BATCH_WORKERS", "100001"},
		{"FILTER_FP_BITS", "12"},
		{"AUDIT_CHAIN_SHARDS", "65"},
		{"DATA_KEY_VERSION", "0"},
		{"DATA_KEY_VERSION", "32768"},
		{"REQUEST_LOG_RETENTION_DAYS", "91"},
		{"REQUEST_LOG_PG_MAX_CONNS", "0"},
		{"REQUEST_LOG_BUFFER", "0"},
		{"REQUEST_LOG_SPOOL_MAX_MB", "-1"},
		{"AI_TRANSPORT", "grpc"},
		{"APP_ENV", "staging"},
		{"METRICS_TOKEN", "short"},
		{"TRUSTED_PROXIES", "not-an-ip"},
		{"DATA_KEY_V0", "x"},
	}

	for _, c := range cases {
		t.Run(c.name+"="+c.value, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv(c.name, c.value)

			_, err := Load()
			want := strings.TrimSuffix(c.name, "_V0")
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("%s=%s phải bị từ chối nêu %s, nhận: %v", c.name, c.value, want, err)
			}
		})
	}
}

// Kafka: tính năng cần Kafka mà thiếu broker, transport kafka thiếu key id, production thiếu SASL/TLS đều lỗi.
func TestLoadKafkaRules(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
	}{
		{"request log không broker", map[string]string{"REQUEST_LOG_ENABLED": "true"}},
		{"ai kafka thiếu key id", map[string]string{"AI_TRANSPORT": "kafka", "KAFKA_BROKERS": "k:9092"}},
		{"ai kafka không broker", map[string]string{"AI_TRANSPORT": "kafka", "AI_KAFKA_API_KEY_ID": "1"}},
		{"production thiếu TLS", map[string]string{"APP_ENV": "production", "KAFKA_BROKERS": "k:9092", "KAFKA_SASL_MECHANISM": "plain"}},
		{"production thiếu SASL", map[string]string{"APP_ENV": "production", "KAFKA_BROKERS": "k:9092", "KAFKA_TLS": "true"}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			setRequiredEnv(t)
			for k, v := range c.env {
				t.Setenv(k, v)
			}

			if _, err := Load(); err == nil {
				t.Fatal("phải lỗi")
			}
		})
	}

	t.Run("broker có khoảng trắng và phần tử rỗng", func(t *testing.T) {
		setRequiredEnv(t)
		t.Setenv("KAFKA_BROKERS", " a:1 , ,b:2,")
		c, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		if len(c.KafkaBrokers) != 2 || c.KafkaBrokers[0] != "a:1" || c.KafkaBrokers[1] != "b:2" {
			t.Fatalf("KafkaBrokers = %q", c.KafkaBrokers)
		}
	})
}

// AUTH_DISABLED chỉ hợp lệ khi HTTP_ADDR là loopback.
func TestLoadAuthDisabledRequiresLoopback(t *testing.T) {
	for addr, ok := range map[string]bool{
		"127.0.0.1:8080": true, "localhost:1": true, "[::1]:80": true,
		"0.0.0.0:8080": false, ":8080": false, "10.0.0.1:80": false, "garbage": false,
	} {
		t.Run(addr, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv("AUTH_DISABLED", "true")
			t.Setenv("HTTP_ADDR", addr)

			if _, err := Load(); (err == nil) != ok {
				t.Fatalf("HTTP_ADDR=%s: err=%v, muốn ok=%v", addr, err, ok)
			}
		})
	}
}

// Giá trị sai định dạng phải làm Load thất bại (fail-fast) và liệt kê MỌI biến sai trong một lần. Trước đây chúng bị
// âm thầm thay bằng mặc định: gõ nhầm DATA_KEY_VERSION=2a khiến dữ liệu mới bị gắn version 1.
func TestLoadRejectsUnparsableValues(t *testing.T) {
	setRequiredEnv(t)
	bad := map[string]string{
		"DATA_KEY_VERSION":       "2a",
		"PG_MAX_CONNS":           "abc",
		"COOKIE_SECURE":          "yes",
		"CACHE_TTL":              "10",
		"URL_REVIEW_SAMPLE_RATE": "x",
	}
	for k, v := range bad {
		t.Setenv(k, v)
	}

	_, err := Load()
	if err == nil {
		t.Fatal("Load phải từ chối biến môi trường sai định dạng")
	}

	for k := range bad {
		if !strings.Contains(err.Error(), k+"=") {
			t.Errorf("lỗi phải nêu %s, nhận: %v", k, err)
		}
	}
}

// Từng biến sai đơn lẻ cũng bị từ chối (mỗi kiểu helper một case).
func TestLoadRejectsSingleUnparsableValue(t *testing.T) {
	for k, v := range map[string]string{"DATA_KEY_VERSION": "2a", "COOKIE_SECURE": "yes", "CACHE_TTL": "10", "URL_REVIEW_SAMPLE_RATE": "x"} {
		t.Run(k, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv(k, v)
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), k) {
				t.Fatalf("%s=%q phải bị từ chối, nhận err=%v", k, v, err)
			}
		})
	}
}

// AILimits/BatchWorkers áp mặc định khi trường trống và kẹp trần.
func TestAILimitsAndBatchWorkersDefaults(t *testing.T) {
	b, body, w := Config{}.AILimits()
	if b != defaultAIMaxBatch || body != defaultAIMaxBodyBytes || w != defaultAIWriteWorkers {
		t.Fatalf("mặc định sai: %d %d %d", b, body, w)
	}

	b, _, w = Config{AIMaxBatch: maxAIMaxBatch + 1, AIWriteWorkers: 1000}.AILimits()
	if b != maxAIMaxBatch || w != maxAIWriteWorkers {
		t.Fatalf("phải kẹp trần: %d %d", b, w)
	}

	if (Config{}).BatchWorkers() < 16 || (Config{CheckBatchWorkers: 3}).BatchWorkers() != 3 {
		t.Fatal("BatchWorkers sai")
	}
}

// DSN có sslmode trùng lặp: URL lấy giá trị đầu, dạng key=value lấy giá trị cuối (giống libpq).
func TestDBTLSEnforcedDuplicates(t *testing.T) {
	cases := map[string]bool{
		"postgres://h/db?sslmode=disable&sslmode=require": false,
		"host=h sslmode=require sslmode=disable":          false,
		"host=h sslmode=disable sslmode=verify-full":      true,
		"postgres://h/db?sslmode=REQUIRE":                 false,
		"postgres://h/db":                                 false,
		"%%%://bad":                                       false,
	}
	for dsn, want := range cases {
		if got := dbTLSEnforced(dsn); got != want {
			t.Fatalf("dbTLSEnforced(%q) = %v, want %v", dsn, got, want)
		}
	}
}
