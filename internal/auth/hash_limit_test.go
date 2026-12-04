package auth

import (
	"encoding/base64"
	"strings"
	"sync"
	"testing"
	"time"
)

// Chuỗi hash có phần khóa dài bất thường phải bị từ chối trước khi tính argon2 với độ dài đó.
func TestVerifyPasswordRejectsOversizedHashKey(t *testing.T) {
	good, err := HashPassword("Correct-Horse-9")
	if err != nil {
		t.Fatal(err)
	}

	if !VerifyPassword("Correct-Horse-9", good) {
		t.Fatal("hash hợp lệ phải xác minh được")
	}

	parts := strings.Split(good, "$")
	if len(parts) != 6 {
		t.Fatalf("định dạng hash không như mong đợi: %q", good)
	}

	// Thay phần khóa bằng 1 KB: vẫn là base64 hợp lệ nhưng vượt giới hạn 64 byte.
	parts[5] = base64.RawStdEncoding.EncodeToString(make([]byte, 1024))
	oversized := strings.Join(parts, "$")

	if VerifyPassword("Correct-Horse-9", oversized) {
		t.Fatal("hash có khóa 1 KB phải bị từ chối")
	}

	parts[5] = ""
	if VerifyPassword("Correct-Horse-9", strings.Join(parts, "$")) {
		t.Fatal("hash có khóa rỗng phải bị từ chối")
	}
}

// Chuỗi hash sai định dạng ở từng phần phải trả false, không panic.
func TestVerifyPasswordMalformedEncodings(t *testing.T) {
	good, err := HashPassword("Correct-Horse-9")
	if err != nil {
		t.Fatal(err)
	}

	p := strings.Split(good, "$")
	join := func(i int, v string) string {
		q := append([]string(nil), p...)
		q[i] = v
		return strings.Join(q, "$")
	}

	cases := map[string]string{
		"rỗng":              "",
		"thiếu phần":        "$argon2id$v=19$m=65536,t=2,p=2$abc",
		"thừa phần":         good + "$x",
		"thuật toán khác":   join(1, "argon2i"),
		"version sai":       join(2, "v=18"),
		"version không số":  join(2, "v=x"),
		"tham số hỏng":      join(3, "m=x,t=2,p=2"),
		"p tràn uint8":      join(3, "m=65536,t=2,p=256"),
		"salt không base64": join(4, "!!!"),
		"key không base64":  join(5, "!!!"),
		"mật khẩu sai":      good,
	}

	for name, enc := range cases {
		t.Run(name, func(t *testing.T) {
			pw := "Correct-Horse-9"
			if name == "mật khẩu sai" {
				pw = "Correct-Horse-8"
			}

			if VerifyPassword(pw, enc) {
				t.Fatalf("%q phải bị từ chối", enc)
			}
		})
	}
}

// Tham số argon2 bằng 0 hoặc vượt trần trong hash lưu trữ: VerifyPassword phải trả false, không panic,
// không cấp phát RAM theo m tùy ý.
func TestVerifyPasswordZeroCostParamsDoNotPanic(t *testing.T) {
	good, _ := HashPassword("Correct-Horse-9")
	p := strings.Split(good, "$")

	for _, params := range []string{"m=65536,t=0,p=2", "m=65536,t=2,p=0", "m=4294967295,t=2,p=2", "m=65536,t=4294967295,p=2", "m=1,t=2,p=2"} {
		t.Run(params, func(t *testing.T) {
			q := append([]string(nil), p...)
			q[3] = params

			var panicked any
			var ok bool
			func() {
				defer func() { panicked = recover() }()
				ok = VerifyPassword("Correct-Horse-9", strings.Join(q, "$"))
			}()

			if panicked != nil {
				t.Fatalf("tham số %s làm VerifyPassword panic: %v", params, panicked)
			}
			if ok {
				t.Fatalf("tham số %s phải bị từ chối", params)
			}
		})
	}
}

// Hai lần băm cùng mật khẩu phải khác nhau (salt ngẫu nhiên) nhưng đều xác minh được; mật khẩu rỗng/unicode cũng vậy.
func TestHashPasswordSaltAndEdgeInputs(t *testing.T) {
	for _, pw := range []string{"", "mật-khẩu-tiếng-Việt-🔒", strings.Repeat("a", 4096)} {
		a, err := HashPassword(pw)
		if err != nil {
			t.Fatal(err)
		}

		b, _ := HashPassword(pw)
		if a == b {
			t.Fatal("hai hash cùng mật khẩu không được trùng nhau")
		}

		if !VerifyPassword(pw, a) || !VerifyPassword(pw, b) {
			t.Fatalf("mật khẩu %.10q phải xác minh được", pw)
		}

		if VerifyPassword(pw+"x", a) {
			t.Fatal("mật khẩu khác phải bị từ chối")
		}
	}
}

// BurnTime không panic và tốn thời gian tương đương một lần xác minh thật (ngăn dò email qua timing).
func TestBurnTimeComparableToVerify(t *testing.T) {
	h, _ := HashPassword("Correct-Horse-9")

	start := time.Now()
	VerifyPassword("wrong-password", h)
	real := time.Since(start)

	start = time.Now()
	BurnTime("wrong-password")
	burn := time.Since(start)

	if burn < real/4 {
		t.Fatalf("BurnTime quá nhanh (%v so với %v): lộ timing email không tồn tại", burn, real)
	}
}

// Token thiết bị: đầu vào hỏng, secret/email khác, thời gian tương lai và đúng ranh giới maxAge.
func TestVerifyDeviceEdgeCases(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	tok := SignDevice("secret", "a@b.c", now)

	cases := []struct {
		name  string
		token string
		email string
		at    time.Time
		want  bool
	}{
		{"hợp lệ", tok, "a@b.c", now, true},
		{"đúng ranh giới maxAge", tok, "a@b.c", now.Add(time.Hour), true},
		{"quá maxAge 1s", tok, "a@b.c", now.Add(time.Hour + time.Second), false},
		{"lệch tương lai 59s", tok, "a@b.c", now.Add(-59 * time.Second), true},
		{"tương lai quá 1 phút", tok, "a@b.c", now.Add(-2 * time.Minute), false},
		{"email khác", tok, "A@b.c", now, false},
		{"rỗng", "", "a@b.c", now, false},
		{"không có dấu chấm", "1700000000", "a@b.c", now, false},
		{"ts không số", "abc." + strings.Split(tok, ".")[1], "a@b.c", now, false},
		{"mac rỗng", "1700000000.", "a@b.c", now, false},
		{"mac cắt ngắn", tok[:len(tok)-1], "a@b.c", now, false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := VerifyDevice("secret", c.email, c.token, c.at, time.Hour); got != c.want {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}

	if VerifyDevice("other-secret", "a@b.c", tok, now, time.Hour) {
		t.Fatal("secret khác phải bị từ chối")
	}
}

// Throttle an toàn khi gọi đồng thời (chạy với -race) và đếm đúng.
func TestThrottleConcurrent(t *testing.T) {
	th := NewThrottle(1000, time.Minute)

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				th.Fail("k")
				th.Allowed("k")
				th.Count("other")
			}
		}()
	}
	wg.Wait()

	if n := th.Count("k"); n != 500 {
		t.Fatalf("Count = %d, want 500", n)
	}

	th.Reset("k")
	if !th.Allowed("k") || th.Count("k") != 0 {
		t.Fatal("Reset phải xóa bộ đếm")
	}
}

// Throttle max=0 chặn ngay từ đầu (cấu hình sai không được mở cửa).
func TestThrottleZeroMaxBlocks(t *testing.T) {
	if NewThrottle(0, time.Minute).Allowed("k") {
		t.Fatal("max=0 phải chặn")
	}
}
