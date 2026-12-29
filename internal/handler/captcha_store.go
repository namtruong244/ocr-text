package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

var (
	ErrCaptchaNotFound = errors.New("không tìm thấy captcha")
)

// CaptchaRecord là bản ghi lưu trữ cho mỗi captcha game gửi tới.
type CaptchaRecord struct {
	ID        string    `json:"id"`
	Nick      string    `json:"nick"`
	Prompt    string    `json:"prompt"`
	Image     string    `json:"image"`
	CreatedAt time.Time `json:"created_at"`
	Answer    string    `json:"answer,omitempty"`
}

// PendingCaptcha là dữ liệu trả về từ GET /pending cho phần người giải.
type PendingCaptcha struct {
	ID     string `json:"id"`
	Nick   string `json:"nick"`
	Prompt string `json:"prompt"`
	Image  string `json:"image"`
	Age    int    `json:"age"`
}

// CaptchaStore lưu các captcha đang chờ/đã giải trên RAM, có TTL (mặc định 10 phút)
// và hỗ trợ tùy chọn lưu ra file JSON ghi nguyên tử khi cấu hình filePath.
type CaptchaStore struct {
	mu       sync.RWMutex
	records  map[string]CaptchaRecord
	ttl      time.Duration
	filePath string
	now      func() time.Time
}

// NewCaptchaStore khởi tạo store. Nếu filePath != "" sẽ đọc lại các bản ghi còn hạn.
func NewCaptchaStore(ttl time.Duration, filePath string) (*CaptchaStore, error) {
	return newCaptchaStoreWithClock(ttl, filePath, time.Now)
}

func newCaptchaStoreWithClock(ttl time.Duration, filePath string, nowFn func() time.Time) (*CaptchaStore, error) {
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	s := &CaptchaStore{
		records:  make(map[string]CaptchaRecord),
		ttl:      ttl,
		filePath: filePath,
		now:      nowFn,
	}
	if filePath != "" {
		if err := s.loadFromDisk(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// CreateIfAbsent lưu captcha mới nếu id chưa tồn tại (hoặc đã hết hạn TTL).
// Nếu id đã tồn tại và còn hạn, giữ nguyên bản ghi cũ (không ghi đè answer/created_at)
// và trả về created=false cùng bản ghi hiện có.
func (s *CaptchaStore) CreateIfAbsent(rec CaptchaRecord) (existing CaptchaRecord, created bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	pruned := s.pruneLocked(now)

	if cur, ok := s.records[rec.ID]; ok {
		if pruned {
			_ = s.persistLocked()
		}
		return cur, false, nil
	}

	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now.UTC()
	}
	s.records[rec.ID] = rec
	if err := s.persistLocked(); err != nil {
		return rec, true, err
	}
	return rec, true, nil
}

// Get trả về bản ghi còn hạn theo id (không xóa khi đọc để hỗ trợ game gọi GET nhiều lần).
func (s *CaptchaStore) Get(id string) (CaptchaRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	pruned := s.pruneLocked(now)
	rec, ok := s.records[id]
	if pruned {
		_ = s.persistLocked()
	}
	return rec, ok
}

// SetAnswer lưu kết quả giải cho id còn hạn.
func (s *CaptchaStore) SetAnswer(id, answer string) (CaptchaRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	pruned := s.pruneLocked(now)

	rec, ok := s.records[id]
	if !ok {
		if pruned {
			_ = s.persistLocked()
		}
		return CaptchaRecord{}, ErrCaptchaNotFound
	}
	rec.Answer = answer
	s.records[id] = rec
	if err := s.persistLocked(); err != nil {
		return rec, err
	}
	return rec, nil
}

// ListPending trả về danh sách captcha chưa có kết quả, sắp xếp cũ nhất trước.
func (s *CaptchaStore) ListPending() []PendingCaptcha {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	if s.pruneLocked(now) {
		_ = s.persistLocked()
	}

	out := make([]PendingCaptcha, 0)
	type item struct {
		createdAt time.Time
		pending   PendingCaptcha
	}
	items := make([]item, 0)
	for _, rec := range s.records {
		if rec.Answer != "" {
			continue
		}
		age := int(now.Sub(rec.CreatedAt).Seconds())
		if age < 0 {
			age = 0
		}
		items = append(items, item{
			createdAt: rec.CreatedAt,
			pending: PendingCaptcha{
				ID:     rec.ID,
				Nick:   rec.Nick,
				Prompt: rec.Prompt,
				Image:  rec.Image,
				Age:    age,
			},
		})
	}
	sort.Slice(items, func(i, j int) bool {
		if !items[i].createdAt.Equal(items[j].createdAt) {
			return items[i].createdAt.Before(items[j].createdAt)
		}
		return items[i].pending.ID < items[j].pending.ID
	})
	for _, it := range items {
		out = append(out, it.pending)
	}
	return out
}

func (s *CaptchaStore) pruneLocked(now time.Time) bool {
	if s.ttl <= 0 {
		return false
	}
	removed := false
	for id, rec := range s.records {
		if !rec.CreatedAt.IsZero() && now.Sub(rec.CreatedAt) >= s.ttl {
			delete(s.records, id)
			removed = true
		}
	}
	return removed
}

func (s *CaptchaStore) loadFromDisk() error {
	raw, err := os.ReadFile(s.filePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("không đọc được file lưu captcha %s: %w", s.filePath, err)
	}
	if len(raw) == 0 {
		return nil
	}
	var list []CaptchaRecord
	if err := json.Unmarshal(raw, &list); err != nil {
		return fmt.Errorf("file lưu captcha %s không phải JSON hợp lệ: %w", s.filePath, err)
	}
	now := s.now()
	for _, rec := range list {
		if rec.ID == "" {
			continue
		}
		if !rec.CreatedAt.IsZero() && now.Sub(rec.CreatedAt) >= s.ttl {
			continue
		}
		s.records[rec.ID] = rec
	}
	return nil
}

func (s *CaptchaStore) persistLocked() error {
	if s.filePath == "" {
		return nil
	}
	dir := filepath.Dir(s.filePath)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("không tạo được thư mục lưu captcha %s: %w", dir, err)
		}
	}
	list := make([]CaptchaRecord, 0, len(s.records))
	for _, rec := range s.records {
		list = append(list, rec)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].CreatedAt.Before(list[j].CreatedAt) })

	data, err := json.Marshal(list)
	if err != nil {
		return fmt.Errorf("không serialize được dữ liệu captcha: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".captcha-store-*.tmp")
	if err != nil {
		return fmt.Errorf("không tạo được file tạm lưu captcha: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return fmt.Errorf("không ghi được file tạm lưu captcha: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("không đóng được file tạm lưu captcha: %w", err)
	}
	if err := os.Rename(tmpName, s.filePath); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("không thay thế được file lưu captcha %s: %w", s.filePath, err)
	}
	return nil
}
