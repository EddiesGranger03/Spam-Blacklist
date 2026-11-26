package aibus

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func fill(t *testing.T, s *spool, from, to int) {
	t.Helper()

	for i := from; i < to; i++ {
		if !s.add([]byte(fmt.Sprintf("ev-%05d", i))) {
			t.Fatalf("add %d refused", i)
		}
	}
}

// Gửi lỗi giữa chừng: phần đã gửi không gửi lại, phần còn lại không mất; thứ tự giữ nguyên.
func TestSpoolReplayKeepsOrderAndResumes(t *testing.T) {
	s, err := openSpool(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()

	fill(t, s, 0, 2500)

	var got []string

	calls := 0
	n, err := s.replay(func(v [][]byte) error {
		calls++
		if calls == 2 {
			return errors.New("kafka down")
		}

		for _, x := range v {
			got = append(got, string(x))
		}

		return nil
	})

	if err == nil || n != 1000 || len(got) != 1000 || s.bytes() == 0 {
		t.Fatalf("first replay: n=%d got=%d err=%v bytes=%d", n, len(got), err, s.bytes())
	}

	fill(t, s, 2500, 2600) // sự kiện mới trong lúc Kafka vẫn chết

	n, err = s.replay(func(v [][]byte) error {
		for _, x := range v {
			got = append(got, string(x))
		}

		return nil
	})

	if err != nil || n != 1600 || len(got) != 2600 || s.bytes() != 0 {
		t.Fatalf("second replay: n=%d got=%d err=%v bytes=%d", n, len(got), err, s.bytes())
	}

	for i, g := range got {
		if g != fmt.Sprintf("ev-%05d", i) {
			t.Fatalf("order broken at %d: %s", i, g)
		}
	}
}

// Đầy thì từ chối (bỏ và đếm), không ghi vượt trần.
func TestSpoolRespectsMax(t *testing.T) {
	s, err := openSpool(t.TempDir(), 100)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()

	ok := 0

	for range 50 {
		if s.add([]byte("0123456789")) { // 14 byte mỗi bản ghi
			ok++
		}
	}

	if ok != 7 || s.bytes() > 100 {
		t.Fatalf("accepted %d, bytes %d", ok, s.bytes())
	}
}

// Pod khởi động lại: dữ liệu của lần chạy trước (kể cả file đang ghi, đuôi hỏng) được gửi lại.
func TestSpoolSurvivesRestartAndTornTail(t *testing.T) {
	dir := t.TempDir()

	s, err := openSpool(dir, 1<<20)
	if err != nil {
		t.Fatal(err)
	}

	fill(t, s, 0, 10)
	s.close()

	// Pod chết giữa lúc ghi một bản ghi: đuôi chỉ có header.
	f, err := os.OpenFile(filepath.Join(dir, spoolCurrent), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}

	_, _ = f.Write([]byte{0, 0, 0, 9, 'x'})
	_ = f.Close()

	s, err = openSpool(dir, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()

	if s.bytes() == 0 {
		t.Fatal("previous run's data not found")
	}

	var got int

	if _, err := s.replay(func(v [][]byte) error { got += len(v); return nil }); err != nil || got != 10 || s.bytes() != 0 {
		t.Fatalf("got=%d err=%v bytes=%d", got, err, s.bytes())
	}
}
