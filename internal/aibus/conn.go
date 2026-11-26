package aibus

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/sasl"
	"github.com/twmb/franz-go/pkg/sasl/plain"
	"github.com/twmb/franz-go/pkg/sasl/scram"
)

// Settings là cách kết nối tới Kafka: địa chỉ, đăng nhập (SASL) và mã hóa đường truyền (TLS).
type Settings struct {
	Brokers []string
	// SASLMechanism: "" (không đăng nhập), "SCRAM-SHA-512", "SCRAM-SHA-256" hoặc "PLAIN" (chỉ cho phép cùng TLS).
	SASLMechanism string
	Username      string
	Password      string
	TLS           bool
	CAFile        string // PEM; rỗng = tin các CA của hệ điều hành
	ServerName    string // rỗng = lấy theo host của broker
}

// Conn gói các tùy chọn kết nối dùng cho MỌI client Kafka của tiến trình (gửi, nhận, tạo topic).
type Conn struct {
	Brokers []string
	opts    []kgo.Opt
	secure  bool
}

// Plain là kết nối không đăng nhập, không TLS (test, máy dev cũ).
func Plain(brokers ...string) Conn { return Conn{Brokers: brokers} }

// Secure cho biết kết nối có cả đăng nhập lẫn TLS.
func (c Conn) Secure() bool { return c.secure }

// Opts trả tùy chọn kgo cho một client mới: broker, đăng nhập, TLS, rồi extra.
func (c Conn) Opts(extra ...kgo.Opt) []kgo.Opt {
	out := make([]kgo.Opt, 0, len(c.opts)+len(extra)+1)
	out = append(out, kgo.SeedBrokers(c.Brokers...))
	out = append(out, c.opts...)

	return append(out, extra...)
}

// NewConn kiểm tra Settings và dựng Conn. Mật khẩu không bao giờ nằm trong thông báo lỗi.
func NewConn(s Settings) (Conn, error) {
	c := Conn{Brokers: s.Brokers}

	if s.TLS {
		cfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: s.ServerName}

		if s.CAFile != "" {
			pem, err := os.ReadFile(s.CAFile) // #nosec G304 -- path from operator configuration
			if err != nil {
				return c, fmt.Errorf("kafka CA file: %w", err)
			}

			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(pem) {
				return c, fmt.Errorf("kafka CA file %s: no PEM certificate found", s.CAFile)
			}

			cfg.RootCAs = pool
		}

		c.opts = append(c.opts, kgo.DialTLSConfig(cfg))
	}

	mech, err := saslMechanism(s)
	if err != nil {
		return c, err
	}

	if mech != nil {
		c.opts = append(c.opts, kgo.SASL(mech))
	}

	c.secure = s.TLS && mech != nil

	return c, nil
}

func saslMechanism(s Settings) (sasl.Mechanism, error) {
	m := strings.ToUpper(strings.TrimSpace(s.SASLMechanism))
	if m == "" {
		if s.Username != "" || s.Password != "" {
			return nil, errors.New("kafka username/password set but no SASL mechanism (KAFKA_SASL_MECHANISM)")
		}

		return nil, nil
	}

	if s.Username == "" || s.Password == "" {
		return nil, fmt.Errorf("kafka SASL %s needs a username and a password", m)
	}

	switch m {
	case "SCRAM-SHA-512":
		return scram.Auth{User: s.Username, Pass: s.Password}.AsSha512Mechanism(), nil
	case "SCRAM-SHA-256":
		return scram.Auth{User: s.Username, Pass: s.Password}.AsSha256Mechanism(), nil
	case "PLAIN":
		// PLAIN gửi mật khẩu nguyên văn: chỉ chấp nhận trên kết nối TLS.
		if !s.TLS {
			return nil, errors.New("kafka SASL PLAIN sends the password in clear: it needs KAFKA_TLS=true")
		}

		return plain.Auth{User: s.Username, Pass: s.Password}.AsMechanism(), nil
	default:
		return nil, fmt.Errorf("unknown kafka SASL mechanism %q (SCRAM-SHA-512, SCRAM-SHA-256, PLAIN)", m)
	}
}
