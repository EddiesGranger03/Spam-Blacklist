package handler

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// Đo độ trễ GET /v1/check qua HTTP thật (router + API key + checker + filter + Postgres, chỉ mục blind HMAC như production,
// cache tắt nên mọi lần "bị chặn" đều xuống DB). Chỉ chạy khi VSF_LATENCY=1 để không làm chậm CI:
//
//	VSF_LATENCY=1 go test ./internal/handler -run TestURLCheckLatencyReport -v
func TestURLCheckLatencyReport(t *testing.T) {
	if os.Getenv("VSF_LATENCY") != "1" {
		t.Skip("set VSF_LATENCY=1 to measure")
	}

	e := newURLE2E(t)
	host := uniq("lat") + ".com"
	phone := phone9()
	deep := strings.TrimSuffix(strings.Repeat("seg/", 16), "/")
	long := strings.Repeat("a/", (2048-len("clean-"+host)-1)/2)

	if r := e.create("phone", "", phone, "BLACKLIST"); r.Code != 204 {
		t.Fatalf("phone entry: %d", r.Code)
	}

	e.mustCreate(t, "prefix", host+"/seg")
	e.mustCreate(t, "prefix", host+"/a")
	e.a.waitBlacklisted("", "url", host+"/a/b", true)

	cases := []struct{ name, typ, value string }{
		{"phone hit (DB)", "phone", phone},
		{"phone safe", "phone", "0987000111"},
		{"url short hit (DB)", "url", "https://www." + host + "/seg/x?utm_source=1"},
		{"url short safe", "url", "https://www.clean-" + host + "/seg/x"},
		{"url 16 levels hit (DB)", "url", host + "/" + deep},
		{"url 16 levels safe", "url", "clean-" + host + "/" + deep},
		{"url 2048 chars hit (DB)", "url", host + "/" + long},
		{"url 2048 chars safe", "url", "clean-" + host + "/" + long},
	}

	client := &http.Client{Timeout: 10 * time.Second}
	const n = 2000

	var report strings.Builder

	// Trên Windows đồng hồ của Go nhảy theo tick (~0,5 ms) nên p50/p99 bị lượng tử hóa; mean (tổng thời gian / n) chính xác.
	fmt.Fprintf(&report, "\n| case | mean | p50 | p99 | max |\n|---|---|---|---|---|\n")

	for _, c := range cases {
		target := e.a.srv.URL + "/v1/check?type=" + c.typ + "&value=" + url.QueryEscape(c.value)
		lat := make([]time.Duration, 0, n)

		var began time.Time

		for i := 0; i < n+50; i++ {
			if i == 50 {
				began = time.Now()
			}

			req, _ := http.NewRequest("GET", target, nil)
			req.Header.Set("X-API-Key", e.key)

			start := time.Now()

			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}

			_ = resp.Body.Close()

			if resp.StatusCode != 200 {
				t.Fatalf("%s: HTTP %d", c.name, resp.StatusCode)
			}

			if i >= 50 { // warm-up
				lat = append(lat, time.Since(start))
			}
		}

		mean := time.Since(began) / n

		slices.Sort(lat)
		fmt.Fprintf(&report, "| %s | %s | %s | %s | %s |\n", c.name, round(mean), round(lat[n/2]), round(lat[n*99/100]), round(lat[n-1]))
	}

	t.Log(report.String())
}

func round(d time.Duration) string { return fmt.Sprintf("%.3f ms", float64(d.Microseconds())/1000) }
