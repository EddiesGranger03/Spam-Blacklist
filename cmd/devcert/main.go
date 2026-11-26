// Command devcert tạo CA và chứng chỉ TLS tự ký cho Kafka trên máy dev (deploy/docker-compose.yml). KHÔNG dùng cho
// production: ở đó chứng chỉ do hạ tầng cấp.
//
//	go run ./cmd/devcert [-out deploy/kafka/certs] [-force]
//
// Tạo ca.pem (client tin CA này: KAFKA_TLS_CA_FILE) và broker.pem (khóa PKCS#8 + chứng chỉ, Kafka đọc dạng PEM).
// Chứng chỉ broker có tên localhost, kafka và 127.0.0.1, hạn 2 năm. Đã có file thì không làm gì (trừ -force).
package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"flag"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"
)

func main() {
	out := flag.String("out", filepath.Join("deploy", "kafka", "certs"), "output directory")
	force := flag.Bool("force", false, "overwrite existing files")
	flag.Parse()

	if err := run(*out, *force); err != nil {
		fmt.Fprintln(os.Stderr, "devcert:", err)
		os.Exit(1)
	}
}

func run(dir string, force bool) error {
	caPath, brokerPath := filepath.Join(dir, "ca.pem"), filepath.Join(dir, "broker.pem")

	if !force {
		if _, err := os.Stat(brokerPath); err == nil {
			fmt.Println("devcert: certificates already exist in", dir)
			return nil
		}
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	now := time.Now()

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}

	caTmpl := &x509.Certificate{SerialNumber: serial(), Subject: pkix.Name{CommonName: "VSF dev Kafka CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(2, 0, 0), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}

	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return err
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}

	tmpl := &x509.Certificate{SerialNumber: serial(), Subject: pkix.Name{CommonName: "kafka"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(2, 0, 0),
		DNSNames: []string{"localhost", "kafka"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}

	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		return err
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
	if err != nil {
		return err
	}

	pk, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}

	broker := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pk})
	broker = append(broker, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
	broker = append(broker, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})...)

	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0o600); err != nil {
		return err
	}

	// Kafka chạy trong container bằng user khác: file khóa phải đọc được. Chỉ là chứng chỉ dev, thư mục đã bị gitignore.
	if err := os.WriteFile(brokerPath, broker, 0o644); err != nil { // #nosec G306 -- dev-only key read by the Kafka container user
		return err
	}

	fmt.Println("devcert: wrote", caPath, "and", brokerPath)

	return nil
}

func serial() *big.Int {
	n, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		panic(err)
	}

	return n
}
