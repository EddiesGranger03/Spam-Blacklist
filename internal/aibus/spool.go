package aibus

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// spool giữ trên đĩa các sự kiện nhật ký mà Kafka chưa nhận (Kafka chết, chậm, bộ đệm client đầy), để gửi lại khi
// Kafka lên. Sự kiện đã được niêm phong trước khi tới đây: đĩa không bao giờ chứa giá trị rõ.
//
// Bố cục: một file "current.spool" đang ghi và các đoạn đã đóng "seg-<thời điểm>.spool". Mỗi bản ghi là độ dài
// (uint32 big-endian) rồi tới nội dung. Mỗi lần gửi lại, file đang ghi được đóng thành một đoạn, rồi các đoạn được gửi
// theo thứ tự; đoạn gửi xong thì xóa. Tổng dung lượng bị chặn ở max: quá thì sự kiện bị bỏ và đếm.
type spool struct {
	dir string
	max int64

	mu   sync.Mutex
	f    *os.File
	w    *bufio.Writer
	cur  int64 // byte trong file đang ghi
	size int64 // tổng byte trên đĩa (các đoạn + file đang ghi)
}

const (
	spoolCurrent   = "current.spool"
	spoolMaxRecord = 1 << 20 // bản ghi lớn hơn chắc chắn là hỏng (một sự kiện ~250 byte)
	replayChunk    = 1000
)

// openSpool mở thư mục spool. File đang ghi còn lại từ lần chạy trước (pod khởi động lại) thành một đoạn để gửi lại.
func openSpool(dir string, max int64) (*spool, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}

	s := &spool{dir: dir, max: max}

	if st, err := os.Stat(s.path(spoolCurrent)); err == nil && st.Size() > 0 {
		if err := os.Rename(s.path(spoolCurrent), s.path(segmentName())); err != nil {
			return nil, err
		}
	}

	segs, err := s.segments()
	if err != nil {
		return nil, err
	}

	for _, name := range segs {
		if st, err := os.Stat(s.path(name)); err == nil {
			s.size += st.Size()
		}
	}

	if err := s.openCurrent(); err != nil {
		return nil, err
	}

	return s, nil
}

func (s *spool) path(name string) string { return filepath.Join(s.dir, name) }

// segmentName theo thời điểm (nano giây, đủ 20 chữ số) để thứ tự tên = thứ tự ghi.
var lastSeg int64

func segmentName() string {
	n := max(time.Now().UnixNano(), lastSeg+1)
	lastSeg = n

	return fmt.Sprintf("seg-%020d.spool", n)
}

func (s *spool) openCurrent() error {
	f, err := os.OpenFile(s.path(spoolCurrent), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}

	s.f, s.w, s.cur = f, bufio.NewWriterSize(f, 64<<10), 0

	return nil
}

// add ghi một bản ghi; false khi spool đã đầy (hoặc không ghi được).
func (s *spool) add(v []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	n := int64(4 + len(v))
	if s.w == nil || len(v) > spoolMaxRecord || s.size+n > s.max {
		return false
	}

	var hdr [4]byte

	binary.BigEndian.PutUint32(hdr[:], uint32(len(v))) // #nosec G115 -- len(v) <= spoolMaxRecord

	if _, err := s.w.Write(hdr[:]); err != nil {
		return false
	}

	if _, err := s.w.Write(v); err != nil {
		return false
	}

	s.cur += n
	s.size += n

	return true
}

// flush đẩy bộ đệm xuống file (gọi mỗi giây: pod chết đột ngột chỉ mất tối đa ~1 s sự kiện đang chờ ghi đĩa).
func (s *spool) flush() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.w != nil {
		_ = s.w.Flush()
	}
}

// bytes trả tổng dung lượng đang giữ.
func (s *spool) bytes() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.size
}

// rotate đóng file đang ghi thành một đoạn (nếu có dữ liệu) và mở file mới.
func (s *spool) rotate() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.w == nil || s.cur == 0 {
		return nil
	}

	if err := s.w.Flush(); err != nil {
		return err
	}

	if err := s.f.Close(); err != nil {
		return err
	}

	s.w = nil

	if err := os.Rename(s.path(spoolCurrent), s.path(segmentName())); err != nil {
		return errors.Join(err, s.openCurrentKeep())
	}

	return s.openCurrent()
}

// openCurrentKeep mở lại file đang ghi mà không xóa nội dung (khi đổi tên thất bại).
func (s *spool) openCurrentKeep() error {
	f, err := os.OpenFile(s.path(spoolCurrent), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}

	s.f, s.w = f, bufio.NewWriterSize(f, 64<<10)

	return nil
}

func (s *spool) segments() ([]string, error) {
	ents, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}

	var out []string

	for _, e := range ents {
		if n := e.Name(); strings.HasPrefix(n, "seg-") && strings.HasSuffix(n, ".spool") {
			out = append(out, n)
		}
	}

	sort.Strings(out)

	return out, nil
}

// replay gửi lại mọi đoạn bằng send (từng phần replayChunk bản ghi). Đoạn gửi xong bị xóa. send lỗi: phần chưa gửi
// được ghi lại vào chính đoạn đó (phần đã gửi không gửi lại) và replay dừng. Trả số bản ghi đã gửi.
func (s *spool) replay(send func([][]byte) error) (int, error) {
	if err := s.rotate(); err != nil {
		return 0, err
	}

	segs, err := s.segments()
	if err != nil {
		return 0, err
	}

	total := 0

	for _, name := range segs {
		p := s.path(name)

		recs, size, err := readSpool(p)
		if err != nil {
			return total, err
		}

		for i := 0; i < len(recs); i += replayChunk {
			chunk := recs[i:min(i+replayChunk, len(recs))]

			if err := send(chunk); err != nil {
				return total, errors.Join(err, s.keepRest(p, size, recs[i:]))
			}

			total += len(chunk)
		}

		if err := os.Remove(p); err != nil {
			return total, err
		}

		s.mu.Lock()
		s.size -= size
		s.mu.Unlock()
	}

	return total, nil
}

// keepRest thay đoạn p (size byte) bằng các bản ghi chưa gửi.
func (s *spool) keepRest(p string, size int64, rest [][]byte) error {
	tmp := p + ".tmp"

	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600) // #nosec G304 -- path built from the spool dir
	if err != nil {
		return err
	}

	w := bufio.NewWriter(f)

	var n int64

	for _, v := range rest {
		var hdr [4]byte

		binary.BigEndian.PutUint32(hdr[:], uint32(len(v))) // #nosec G115 -- read back with the same bound
		_, _ = w.Write(hdr[:])
		_, _ = w.Write(v)
		n += int64(4 + len(v))
	}

	if err := errors.Join(w.Flush(), f.Close()); err != nil {
		return err
	}

	if err := os.Rename(tmp, p); err != nil {
		return err
	}

	s.mu.Lock()
	s.size -= size - n
	s.mu.Unlock()

	return nil
}

// readSpool đọc mọi bản ghi của một đoạn. Đuôi hỏng (pod chết giữa lúc ghi) bị bỏ qua.
func readSpool(p string) ([][]byte, int64, error) {
	f, err := os.Open(p) // #nosec G304 -- path built from the spool dir
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}

	r := bufio.NewReader(f)

	var out [][]byte

	for {
		var hdr [4]byte
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			break
		}

		n := binary.BigEndian.Uint32(hdr[:])
		if n > spoolMaxRecord {
			break
		}

		v := make([]byte, n)
		if _, err := io.ReadFull(r, v); err != nil {
			break
		}

		out = append(out, v)
	}

	return out, st.Size(), nil
}

// close ghi nốt bộ đệm và đóng file. Dữ liệu còn trên đĩa được gửi lại ở lần chạy sau.
func (s *spool) close() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.w != nil {
		_ = s.w.Flush()
		_ = s.f.Close()
		s.w = nil
	}
}
