package handler

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"vsf/internal/lookalike"
	"vsf/internal/model"
	"vsf/internal/urlreview"
	"vsf/internal/urlrisk"
)

// Luồng đầy đủ trên Postgres thật: check -> cảnh báo -> hàng đợi (đã che tham số) -> AI kéo -> AI trả kết quả theo
// queue_id -> URL gốc bị chặn.

type queueResp struct {
	Items []aiQueueItem `json:"items"`
	Lease int           `json:"lease_seconds"`
}

type checkResp struct {
	Blacklisted, Whitelisted bool
	Risk                     *struct {
		Level   string
		Score   float64
		Reasons []string
	}
}

func (e *aiE2E) check(t *testing.T, value string) (checkResp, string) {
	t.Helper()

	r := e.a.anon().do("GET", "/v1/check?type=url&value="+url.QueryEscape(value), nil, map[string]string{"X-API-Key": e.checkKey})

	var res checkResp
	if r.Code != 200 || json.Unmarshal([]byte(r.Body), &res) != nil {
		t.Fatalf("check %q: %d %s", value, r.Code, r.Body)
	}

	return res, r.Body
}

func (e *aiE2E) pull(t *testing.T, key, query string) (int, queueResp, string) {
	t.Helper()

	req, _ := http.NewRequest("GET", e.a.srv.URL+"/v1/ai/queue"+query, nil)
	req.Header.Set("X-API-Key", key)
	r := e.a.anon().send(req)

	var out queueResp
	if r.Code == 200 {
		if err := json.Unmarshal([]byte(r.Body), &out); err != nil {
			t.Fatalf("bad json: %v %s", err, r.Body)
		}
	}

	return r.Code, out, r.Body
}

func TestURLReviewQueueEndToEnd(t *testing.T) {
	e := newAIE2E(t)

	det, err := lookalike.New(lookalike.DefaultDomains())
	if err != nil {
		t.Fatal(err)
	}

	q := urlreview.New(e.a.st, slog.New(slog.NewTextHandler(io.Discard, nil)), urlreview.Config{Flush: 30 * time.Millisecond})
	e.a.h.Checker.SetLookalike(det)
	e.a.h.Checker.SetRisk(urlrisk.New(det, lookalike.DefaultDomains()), q)
	e.a.h.TrustedHost = det.Protected

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	go func() { defer close(done); q.Run(ctx) }()

	t.Cleanup(func() { cancel(); <-done })

	tag := strings.ToLower(uniq("rv"))
	bad := "shopee-trungthuong-" + tag + ".example/nhanqua"
	secret := "SECRET" + tag
	clean := "https://" + tag + "blog.example.org/bai-viet"

	// 1) Check: cảnh báo, KHÔNG chặn; URL sạch không có trường risk.
	res, _ := e.check(t, "https://"+bad+"?token="+secret+"&url=https%3A%2F%2Fevil-"+tag+".test%2Fx")
	if res.Blacklisted || res.Risk == nil || res.Risk.Level != "dangerous" || len(res.Risk.Reasons) == 0 {
		t.Fatalf("check risky: %+v", res)
	}

	if res, body := e.check(t, clean); res.Risk != nil || strings.Contains(body, `"risk"`) {
		t.Fatalf("clean URL carries a warning: %s", body)
	}

	for range 3 { // lặp lại với token khác: cùng một dòng
		e.check(t, "https://"+bad+"?token=other"+tag+"&url=https%3A%2F%2Fevil-"+tag+".test%2Fy")
	}

	// Trang "Check thử" của admin hiện cảnh báo. Nó đi đúng đường check thật nên cũng được đưa vào hàng đợi: dùng cùng
	// link (khác giá trị tham số) để gộp vào cùng một dòng.
	adminURL := "https://" + bad + "?token=admin&url=https%3A%2F%2Fevil-" + tag + ".test%2Fz"
	if r := e.adm.do("POST", "/admin/check", url.Values{"type": {"url"}, "value": {adminURL}}, htmx); r.Code != 200 ||
		!strings.Contains(r.Body, "CẢNH BÁO: NGUY HIỂM") || strings.Contains(r.Body, "BỊ BLACKLIST") {
		t.Fatalf("admin check page: %d %.600s", r.Code, r.Body)
	}

	// 2) Quyền và tham số.
	if code, _, body := e.pull(t, e.checkKey, ""); code != 403 {
		t.Fatalf("check key pulled the queue: %d %s", code, body)
	}

	if code, _, _ := e.pull(t, e.aiKey, "?limit=501"); code != 400 {
		t.Fatalf("limit 501 accepted: %d", code)
	}

	// 3) AI kéo: URL đã che, đúng mục tiêu chặn, đếm lượt; không lộ token.
	time.Sleep(200 * time.Millisecond)

	var mine *aiQueueItem

	code, out, body := e.pull(t, e.aiKey, "?limit=500")
	if code != 200 || out.Lease != 900 {
		t.Fatalf("pull: %d %s", code, body)
	}

	for i := range out.Items {
		if strings.Contains(out.Items[i].URL, tag+".example") {
			if mine != nil {
				t.Fatalf("the same link produced two rows: %s", body)
			}

			mine = &out.Items[i]
		}

		if strings.Contains(out.Items[i].URL, tag+"blog") {
			t.Fatalf("a clean URL was queued: %s", body)
		}
	}

	if mine == nil || mine.Target != bad || mine.MatchType != "exact" || mine.Level != "dangerous" || mine.Hits != 5 ||
		mine.URL != bad+"?token=***&url=link:evil-"+tag+".test" {
		t.Fatalf("item = %+v (%s)", mine, body)
	}

	if strings.Contains(strings.ToLower(body), strings.ToLower(secret)) {
		t.Fatal("a parameter value left the server")
	}

	var plain int
	if err := e.a.pool.QueryRow(context.Background(), `SELECT count(*) FROM url_review_queue
		WHERE position($1::bytea in url_enc) > 0 OR position($1::bytea in target_enc) > 0`, []byte(tag)).Scan(&plain); err != nil || plain != 0 {
		t.Fatalf("URL stored in clear text: %d %v", plain, err)
	}

	// Đang trong lease: không giao lại.
	if _, again, _ := e.pull(t, e.aiKey, "?limit=500"); containsID(again, mine.QueueID) {
		t.Fatal("a leased item was handed out again")
	}

	// 4) AI trả kết quả theo queue_id (url gửi kèm bị bỏ qua) -> URL gốc với token bất kỳ bị chặn.
	status, ans, raw := e.post(t, e.aiKey, items(
		map[string]any{"queue_id": mine.QueueID, "url": "https://should-be-ignored.test/", "verdict": "phishing", "confidence": 0.97},
		map[string]any{"queue_id": 1 << 60, "verdict": "phishing", "confidence": 0.5},
	))
	if status != 200 || ans.Results[0].Status != "created" || ans.Results[0].Value != bad || ans.Results[0].MatchType != "exact" ||
		ans.Results[1].Status != "invalid" || !strings.Contains(ans.Results[1].Reason, "queue_id") ||
		!strings.Contains(raw, `"queue_id":`) {
		t.Fatalf("verdict: %d %s", status, raw)
	}

	e.a.waitBlacklisted(e.checkKey, "url", "https://"+bad+"?token=brand-new", true)

	if res, _ := e.check(t, "https://"+bad+"?token=zzz"); !res.Blacklisted || res.Risk != nil {
		t.Fatalf("after verdict: %+v", res)
	}

	if bl, _ := e.checkURL(t, "", "https://should-be-ignored.test/"); bl {
		t.Fatal("the url of a queue_id item was used")
	}

	var verdict string
	if err := e.a.pool.QueryRow(context.Background(), `SELECT verdict FROM url_review_queue WHERE id=$1 AND done_at IS NOT NULL`,
		mine.QueueID).Scan(&verdict); err != nil || verdict != "phishing" {
		t.Fatalf("row not completed: %q %v", verdict, err)
	}

	// Gửi lại cùng kết quả: idempotent.
	if status, again, raw := e.post(t, e.aiKey, items(map[string]any{"queue_id": mine.QueueID, "verdict": "phishing", "confidence": 0.97})); status != 200 || again.Results[0].Status != "skipped" {
		t.Fatalf("resend: %d %s", status, raw)
	}

	// 5) Dịch vụ dùng chung / domain tin cậy: AI kết luận độc hại vẫn không tự chặn, admin được báo.
	shared := "https://google.com@sites.google.com/?x=" + tag
	if res, _ := e.check(t, shared); res.Risk == nil {
		t.Fatalf("userinfo URL not warned: %+v", res)
	}

	trusted := "https://evil.test@accounts.google.com/verify-" + tag + "?otp=1"
	e.check(t, trusted)
	time.Sleep(200 * time.Millisecond)

	_, out, body = e.pull(t, e.aiKey, "?limit=500")

	for _, it := range out.Items {
		if !strings.Contains(it.Target, "google.com") {
			continue
		}

		status, ans, raw := e.post(t, e.aiKey, items(map[string]any{"queue_id": it.QueueID, "verdict": "phishing", "confidence": 0.99}))
		if status != 200 || ans.Results[0].Status != "skipped" || !strings.HasPrefix(ans.Results[0].Reason, "needs_review") {
			t.Fatalf("trusted host %s auto-handled: %d %s", it.Target, status, raw)
		}
	}

	if !strings.Contains(body, "accounts.google.com/verify-"+tag) {
		t.Fatalf("trusted-host URL missing from the queue: %s", body)
	}

	if bl, _ := e.checkURL(t, "", "https://accounts.google.com/verify-"+tag); bl {
		t.Fatal("AI blocked a trusted domain")
	}

	// 6) URL đã có trong DB (whitelist) không được đưa vào hàng đợi.
	white := "paypal-support-" + tag + ".example"
	if _, err := e.a.st.CreateEntry(context.Background(), mustNormalize(t, "url", "domain", white),
		model.EntryInput{Status: model.StatusWhitelist, Category: "other", RiskScore: 0}, model.Actor{Email: "t"}); err != nil {
		t.Fatal(err)
	}

	e.check(t, "https://"+white+"/login")
	time.Sleep(200 * time.Millisecond)

	if _, out, body := e.pull(t, e.aiKey, "?limit=500"); strings.Contains(body, white) {
		t.Fatalf("whitelisted URL queued: %+v", out)
	}
}

func containsID(q queueResp, id int64) bool {
	for _, it := range q.Items {
		if it.QueueID == id {
			return true
		}
	}

	return false
}

// Nhiều AI worker kéo cùng lúc không bao giờ nhận trùng; hết lease thì được giao lại, tối đa 5 lần.
func TestClaimReviewsConcurrentAndRetry(t *testing.T) {
	e := newAIE2E(t)
	ctx := context.Background()

	if _, err := e.a.pool.Exec(ctx, `DELETE FROM url_review_queue`); err != nil {
		t.Fatal(err)
	}

	det, _ := lookalike.New(lookalike.DefaultDomains())
	q := urlreview.New(e.a.st, slog.New(slog.NewTextHandler(io.Discard, nil)), urlreview.Config{Flush: 10 * time.Millisecond})
	an := urlrisk.New(det, lookalike.DefaultDomains())

	for i := range 300 {
		u := "cdn" + strings.Repeat("a", i%7) + ".example/" + strings.Repeat("b", i/7) + "/x.exe"
		q.Offer(u, an.Assess(urlrisk.Input{Host: "cdn.example", Path: "/x.exe"}))
	}

	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})

	go func() { defer close(done); q.Run(runCtx) }()

	time.Sleep(500 * time.Millisecond)
	stop()
	<-done

	var rows int
	if err := e.a.pool.QueryRow(ctx, `SELECT count(*) FROM url_review_queue`).Scan(&rows); err != nil || rows != 300 {
		t.Fatalf("rows=%d %v", rows, err)
	}

	var (
		mu   sync.Mutex
		seen = map[int64]int{}
		wg   sync.WaitGroup
	)

	for range 6 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for {
				got, err := e.a.st.ClaimReviews(ctx, 20, time.Minute, 1)
				if err != nil {
					t.Error(err)
					return
				}

				if len(got) == 0 {
					return
				}

				mu.Lock()
				for _, it := range got {
					seen[it.ID]++
				}
				mu.Unlock()
			}
		}()
	}

	wg.Wait()

	if len(seen) != 300 {
		t.Fatalf("claimed %d distinct rows", len(seen))
	}

	for id, n := range seen {
		if n != 1 {
			t.Fatalf("row %d handed out %d times", id, n)
		}
	}

	// Hết lease -> giao lại; quá 5 lần thì thôi.
	total := 0

	for range 8 {
		if _, err := e.a.pool.Exec(ctx, `UPDATE url_review_queue SET leased_until = now() - interval '1 second'`); err != nil {
			t.Fatal(err)
		}

		got, err := e.a.st.ClaimReviews(ctx, 500, time.Minute, 1)
		if err != nil {
			t.Fatal(err)
		}

		total += len(got)
	}

	if total != 4*300 {
		t.Fatalf("redelivered %d times, want %d", total, 4*300)
	}

	// Trần số dòng chờ: bỏ phần thừa.
	if _, err := e.a.st.PurgeReviews(ctx, 100); err != nil {
		t.Fatal(err)
	}

	if err := e.a.pool.QueryRow(ctx, `SELECT count(*) FROM url_review_queue WHERE done_at IS NULL`).Scan(&rows); err != nil || rows != 100 {
		t.Fatalf("after cap: %d %v", rows, err)
	}

	if _, err := e.a.pool.Exec(ctx, `UPDATE url_review_queue SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}

	if _, err := e.a.st.PurgeReviews(ctx, 100); err != nil {
		t.Fatal(err)
	}

	if err := e.a.pool.QueryRow(ctx, `SELECT count(*) FROM url_review_queue`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("expired rows kept: %d %v", rows, err)
	}
}
