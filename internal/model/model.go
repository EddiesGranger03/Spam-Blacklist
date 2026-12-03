package model

import (
	"fmt"
	"slices"
	"time"

	"vsf/internal/normalize"
)

var Categories = []string{"spam", "scam", "phishing", "malware", "telemarketing", "other"}

// CategoryNone là category của entry WHITELIST (không mang nhãn mối đe dọa). Cố ý không nằm trong Categories, vì danh sách
// đó là các lựa chọn cho entry BLACKLIST.
const CategoryNone = "none"

// Entry status. A WHITELIST entry is an explicit exception that wins over BLACKLIST rules.
const (
	StatusBlacklist = "BLACKLIST"
	StatusWhitelist = "WHITELIST"
)

// ChangeOp: what the filter must do with a change_log hash.
const (
	OpAdd    int16 = 1 // hash may now be present: add it to the filter
	OpRemove int16 = 2 // hash no longer belongs to a BLACKLIST entry: remove it from the filter
)

type Entry struct {
	ID        int64      `json:"id"`
	Type      string     `json:"type"`
	MatchType string     `json:"match_type"`
	Value     string     `json:"value"`
	Status    string     `json:"status"`
	Category  string     `json:"category"`
	RiskScore int        `json:"risk_score"`
	Source    string     `json:"source"`
	Note      string     `json:"note"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	CreatedBy string     `json:"created_by"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

type EntryInput struct {
	// Status: "" means BLACKLIST on create and "keep the current status" on update.
	Status    string
	Category  string
	RiskScore int
	Source    string
	Note      string
	ExpiresAt *time.Time
}

// Validate kiểm tra dữ liệu nhập của một entry (loại, kiểu khớp, rủi ro, danh mục, ...).
//
// WHITELIST: category/risk được ép về none/0. Status rỗng cho phép "none" vì khi update nó nghĩa là "giữ status hiện tại",
// chỉ store mới biết status cuối cùng và quyết định (xem store.applyStatusRule).
func (in *EntryInput) Validate() error {
	if in.Status != "" && in.Status != StatusBlacklist && in.Status != StatusWhitelist {
		return fmt.Errorf("%w: status must be BLACKLIST or WHITELIST", normalize.ErrInvalid)
	}

	if in.Status == StatusWhitelist {
		in.Category, in.RiskScore = CategoryNone, 0
	}

	if in.Category == "" {
		in.Category = "spam"
	}

	if in.Category == CategoryNone {
		if in.Status == StatusBlacklist {
			return fmt.Errorf("%w: a BLACKLIST entry needs a real category, not %q", normalize.ErrInvalid, CategoryNone)
		}
	} else if !slices.Contains(Categories, in.Category) {
		return fmt.Errorf("%w: unknown category %q", normalize.ErrInvalid, in.Category)
	}

	if in.RiskScore < 0 || in.RiskScore > 100 {
		return fmt.Errorf("%w: risk_score must be between 0 and 100", normalize.ErrInvalid)
	}

	if len(in.Source) > 200 {
		return fmt.Errorf("%w: source is too long (max 200)", normalize.ErrInvalid)
	}

	if len(in.Note) > 2000 {
		return fmt.Errorf("%w: note is too long (max 2000)", normalize.ErrInvalid)
	}

	return nil
}

type Role string

const (
	RoleViewer Role = "viewer"
	RoleEditor Role = "editor"
	RoleAdmin  Role = "admin"
)

// Level trả về mức quyền dạng số của vai trò (0 là không hợp lệ).
func (r Role) Level() int {
	switch r {
	case RoleViewer:
		return 1

	case RoleEditor:
		return 2

	case RoleAdmin:
		return 3
	}

	return 0
}

// AtLeast cho biết vai trò có ít nhất quyền của min hay không.
func (r Role) AtLeast(min Role) bool { return r.Level() >= min.Level() && r.Level() > 0 }

// ValidRole cho biết vai trò có hợp lệ (có mức quyền lớn hơn 0) hay không.
func ValidRole(r Role) bool { return r.Level() > 0 }

// Các quyền bật/tắt được theo vai trò trên trang Phân quyền.
const (
	PermEntriesView   = "entries.view"
	PermEntriesEdit   = "entries.edit"
	PermEntriesDelete = "entries.delete"
	PermCheck         = "check"
	PermImport        = "import"
	PermExport        = "export"
	PermAudit         = "audit"
	PermAIView        = "ai.view"
	PermAIHandle      = "ai.handle"
	PermAPIKeys       = "apikeys"
)

// Permission mô tả một quyền. Default là vai trò thấp nhất có sẵn quyền khi chưa ai chỉnh; Needs là quyền phải có kèm.
type Permission struct {
	ID, Screen, Label string
	Default           Role
	Needs             string
}

// Permissions theo thứ tự hiển thị; quyền được Needs đứng trước quyền cần nó.
var Permissions = []Permission{
	{ID: PermEntriesView, Screen: "Blacklist", Label: "Xem và tìm danh sách", Default: RoleViewer},
	{ID: PermEntriesEdit, Screen: "Blacklist", Label: "Thêm, sửa", Default: RoleEditor, Needs: PermEntriesView},
	{ID: PermEntriesDelete, Screen: "Blacklist", Label: "Xóa", Default: RoleEditor, Needs: PermEntriesView},
	{ID: PermCheck, Screen: "Check thử", Label: "Dùng Check thử", Default: RoleViewer},
	{ID: PermImport, Screen: "Import/Export", Label: "Import CSV (thêm và cập nhật hàng loạt)", Default: RoleEditor},
	{ID: PermExport, Screen: "Import/Export", Label: "Export CSV (tải toàn bộ dữ liệu)", Default: RoleEditor},
	{ID: PermAudit, Screen: "Audit log", Label: "Xem audit log", Default: RoleEditor},
	{ID: PermAIView, Screen: "AI", Label: "Xem thông báo AI", Default: RoleEditor},
	{ID: PermAIHandle, Screen: "AI", Label: "Xử lý thông báo (xác nhận, gỡ entry, chuyển WHITELIST)", Default: RoleEditor, Needs: PermAIView},
	{ID: PermAPIKeys, Screen: "API keys", Label: "Xem, tạo, thu hồi API key", Default: RoleAdmin},
}

// Allowed cho biết vai trò r có quyền id không. overrides là các quyền admin đã chỉnh cho vai trò đó; quyền không có trong
// overrides dùng mặc định. Admin luôn có mọi quyền, quyền lạ thì không ai khác có.
func (r Role) Allowed(id string, overrides map[string]bool) bool {
	if r == RoleAdmin {
		return true
	}

	for _, p := range Permissions {
		if p.ID != id {
			continue
		}

		ok, set := overrides[id]
		if !set {
			ok = r.AtLeast(p.Default)
		}

		return ok && ValidRole(r) && (p.Needs == "" || r.Allowed(p.Needs, overrides))
	}

	return false
}

type Actor struct {
	ID    int64
	Email string
	IP    string
}

type Admin struct {
	ID           int64     `json:"id"`
	Email        string    `json:"email"`
	PasswordHash string    `json:"-"`
	Role         Role      `json:"role"`
	Disabled     bool      `json:"disabled"`
	CreatedAt    time.Time `json:"created_at"`
}

type Session struct {
	IDHash     []byte
	AdminID    int64
	Email      string
	Role       Role
	Perms      map[string]bool // quyền admin đã chỉnh cho Role (role_permissions)
	Disabled   bool
	CSRFToken  string
	CreatedAt  time.Time
	LastSeenAt time.Time
	ExpiresAt  time.Time
}

type APIKey struct {
	ID          int64      `json:"id"`
	Name        string     `json:"name"`
	Prefix      string     `json:"prefix"`
	KeyHash     []byte     `json:"-"`
	Status      string     `json:"status"`
	RPSLimit    int        `json:"rps_limit"`
	MaxBatch    int        `json:"max_batch"` // 0 = burst bằng rps_limit; >0 = cho phép 1 lần gọi tới ngần ấy mục
	DailyQuota  int64      `json:"daily_quota"`
	Scopes      []string   `json:"scopes"` // quyền gọi API: ScopeCheck (mặc định), ScopeAIWrite
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	RotatedFrom *int64     `json:"rotated_from,omitempty"`
	CreatedBy   string     `json:"created_by"`
	CreatedAt   time.Time  `json:"created_at"`
	LastUsedAt  *time.Time `json:"last_used_at,omitempty"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
}

// Scope của API key: quyết định key được gọi endpoint nào. Key cũ mặc định chỉ có ScopeCheck (migration 009).
const (
	ScopeCheck   = "check"    // GET /v1/check, POST /v1/check/batch
	ScopeAIWrite = "ai_write" // POST /v1/ai/verdicts: ghi kết quả đánh giá của AI vào blacklist
)

// Scopes là danh sách scope hợp lệ, theo thứ tự hiển thị.
var Scopes = []string{ScopeCheck, ScopeAIWrite}

// HasScope cho biết key có scope s hay không. O(len(Scopes)), không cấp phát: chạy trên đường check.
func (k *APIKey) HasScope(s string) bool { return slices.Contains(k.Scopes, s) }

// AINotification là một mục admin cần xem trên trang /admin/ai: AI đã thêm/cập nhật entry, hoặc đề xuất của AI bị bỏ
// qua (admin thắng AI, entry WHITELIST, verdict safe cho URL đang bị chặn, ...).
type AINotification struct {
	ID         int64     `json:"id"`
	APIKeyID   int64     `json:"api_key_id"`
	KeyName    string    `json:"key_name"`
	EntryID    *int64    `json:"entry_id,omitempty"`
	Type       string    `json:"type"`
	MatchType  string    `json:"match_type"`
	Value      string    `json:"value"`
	Reason     string    `json:"reason"`
	Verdict    string    `json:"verdict"`
	Confidence float32   `json:"confidence"`
	Model      string    `json:"model"`
	ExternalID string    `json:"external_id"`
	Action     string    `json:"action"`
	Hits       int       `json:"hits"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`

	AcknowledgedBy *string    `json:"acknowledged_by,omitempty"`
	AcknowledgedAt *time.Time `json:"acknowledged_at,omitempty"`
	Resolution     *string    `json:"resolution,omitempty"`

	// EntryStatus: status hiện tại của entry_id ("" = không có entry hoặc entry đã bị xóa). Không lưu, đọc lúc liệt kê.
	EntryStatus string `json:"entry_status,omitempty"`
}

type AuditLog struct {
	ID         int64     `json:"id"`
	ActorID    *int64    `json:"actor_id,omitempty"`
	ActorEmail string    `json:"actor_email"`
	Action     string    `json:"action"`
	EntryID    *int64    `json:"entry_id,omitempty"`
	Detail     string    `json:"detail"`
	IP         string    `json:"ip"`
	CreatedAt  time.Time `json:"created_at"`
}

type Change struct {
	Seq  int64
	XID  string
	Hash int64
	// Op: OpAdd (1) adds the hash, OpRemove (2) removes it (change_log.op). 0 = legacy row without op, treated as add.
	Op int16

	// Pending: dòng đã commit và nhìn thấy được, nhưng xid của nó chưa nhỏ hơn xmin của database
	// (có transaction cũ hơn vẫn đang mở), nên changefeed không được đẩy con trỏ qua nó:
	// một transaction commit sau có thể vẫn tạo ra dòng đứng trước dòng này. Hash vẫn an toàn để thêm vào Bloom filter ngay.
	// Giá trị zero (false) nghĩa là "an toàn".
	Pending bool
}

// SearchRow is one entry as the in-memory search index (internal/search) reads it. Value is decrypted: keep it in RAM only.
type SearchRow struct {
	ID, Hash               int64
	Type, Status, Category string
	Value                  string
}
