package handler

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"vsf/internal/apikey"
	"vsf/internal/auth"
	"vsf/internal/checker"
	"vsf/internal/model"
	"vsf/internal/store"
)

type auditData struct {
	Logs    []model.AuditLog
	NextURL string
}

// auditPage hiển thị trang nhật ký audit.
func (h *Handler) auditPage(w http.ResponseWriter, r *http.Request) {
	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	logs, next, err := h.Store.ListAudit(r.Context(), before, 50)
	if err != nil {
		h.serverError(w, r, err)
		return
	}

	d := auditData{Logs: logs}

	if next > 0 {
		d.NextURL = "/admin/audit?" + url.Values{"before": {strconv.FormatInt(next, 10)}}.Encode()
	}

	pd := h.newPage(r, "Audit log", "audit", d)

	if isHTMX(r) {
		h.render(w, http.StatusOK, "audit", "audit_table", pd)
		return
	}

	h.render(w, http.StatusOK, "audit", "layout", pd)
}

type usersData struct {
	Users []model.Admin
	Roles []model.Role
}

var allRoles = []model.Role{model.RoleViewer, model.RoleEditor, model.RoleAdmin}

// usersPage hiển thị trang quản lý người dùng.
func (h *Handler) usersPage(w http.ResponseWriter, r *http.Request) {
	h.renderUsers(w, r, http.StatusOK, "")
}

// renderUsers hiển thị lại trang người dùng kèm trạng thái và thông báo lỗi.
func (h *Handler) renderUsers(w http.ResponseWriter, r *http.Request, status int, errMsg string) {
	users, err := h.Store.ListAdmins(r.Context())
	if err != nil {
		h.serverError(w, r, err)
		return
	}

	pd := h.newPage(r, "Người dùng", "users", usersData{Users: users, Roles: allRoles})
	pd.Error = errMsg
	h.render(w, status, "users", "layout", pd)
}

// userCreate tạo tài khoản admin mới từ form.
func (h *Handler) userCreate(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}

	email := strings.ToLower(strings.TrimSpace(r.PostFormValue("email")))
	password := r.PostFormValue("password")
	role := model.Role(r.PostFormValue("role"))

	switch {
	case !strings.Contains(email, "@") || len(email) > 200:
		h.renderUsers(w, r, http.StatusOK, "Email không hợp lệ.")
		return

	case len(password) < auth.MinPasswordLen:
		h.renderUsers(w, r, http.StatusOK, "Mật khẩu tối thiểu "+strconv.Itoa(auth.MinPasswordLen)+" ký tự.")
		return

	case !model.ValidRole(role):
		h.renderUsers(w, r, http.StatusOK, "Vai trò không hợp lệ.")
		return
	}

	hash, err := auth.HashPassword(password)
	if err != nil {
		h.serverError(w, r, err)
		return
	}

	if _, err := h.Store.CreateAdmin(r.Context(), email, hash, role, h.actorFrom(r)); err != nil {
		if errors.Is(err, store.ErrDuplicate) {
			h.renderUsers(w, r, http.StatusOK, "Email này đã tồn tại.")
			return
		}

		h.serverError(w, r, err)
		return
	}

	http.Redirect(w, r, "/admin/users?flash=user_created", http.StatusSeeOther)
}

// userUpdate cập nhật vai trò hoặc trạng thái khóa của một tài khoản.
func (h *Handler) userUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}

	role := model.Role(r.PostFormValue("role"))
	disabled := r.PostFormValue("disabled") == "1"

	if !model.ValidRole(role) {
		h.renderUsers(w, r, http.StatusOK, "Vai trò không hợp lệ.")
		return
	}

	if me := sessionFrom(r); me != nil && me.AdminID == id && (disabled || role != model.RoleAdmin) {
		h.renderUsers(w, r, http.StatusOK, "Không thể tự khóa hoặc tự hạ quyền chính mình.")
		return
	}

	if err := h.Store.UpdateAdmin(r.Context(), id, role, disabled, h.actorFrom(r)); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}

		h.serverError(w, r, err)
		return
	}

	http.Redirect(w, r, "/admin/users?flash=user_updated", http.StatusSeeOther)
}

// permRoles là các vai trò chỉnh được quyền; admin luôn có mọi quyền.
var permRoles = []model.Role{model.RoleViewer, model.RoleEditor}

type permCell struct {
	Role    model.Role
	Allowed bool
}

type permRow struct {
	model.Permission
	NeedsLabel string
	Cells      []permCell
}

type permissionsData struct {
	Roles []model.Role
	Rows  []permRow
}

// permissionsPage hiển thị bảng quyền theo vai trò.
func (h *Handler) permissionsPage(w http.ResponseWriter, r *http.Request) {
	perms, err := h.Store.RolePermissions(r.Context())
	if err != nil {
		h.serverError(w, r, err)
		return
	}

	d := permissionsData{Roles: permRoles}
	labels := map[string]string{}

	for _, p := range model.Permissions {
		labels[p.ID] = p.Label
		row := permRow{Permission: p, NeedsLabel: labels[p.Needs]}

		for _, role := range permRoles {
			row.Cells = append(row.Cells, permCell{Role: role, Allowed: role.Allowed(p.ID, perms[role])})
		}

		d.Rows = append(d.Rows, row)
	}

	h.render(w, http.StatusOK, "permissions", "layout", h.newPage(r, "Phân quyền", "permissions", d))
}

// permissionsSave lưu bảng quyền (mỗi ô được tick gửi perm=vai_trò:quyền), hoặc về mặc định khi có reset.
func (h *Handler) permissionsSave(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}

	perms := map[model.Role]map[string]bool{}

	if r.PostFormValue("reset") == "" {
		for _, role := range permRoles {
			m := map[string]bool{}

			// Quyền được Needs đứng trước, nên thiếu nó thì quyền phụ thuộc cũng được lưu là tắt.
			for _, p := range model.Permissions {
				m[p.ID] = slices.Contains(r.PostForm["perm"], string(role)+":"+p.ID) && (p.Needs == "" || m[p.Needs])
			}

			perms[role] = m
		}
	}

	if err := h.Store.SetRolePermissions(r.Context(), perms, h.actorFrom(r)); err != nil {
		h.serverError(w, r, err)
		return
	}

	http.Redirect(w, r, "/admin/permissions?flash=permissions", http.StatusSeeOther)
}

type apiKeysData struct {
	Keys      []model.APIKey
	NewKey    string
	NewFor    string
	AllScopes []string
}

// apiKeysPage hiển thị trang quản lý API key.
func (h *Handler) apiKeysPage(w http.ResponseWriter, r *http.Request) {
	h.renderAPIKeys(w, r, apiKeysData{}, "")
}

// renderAPIKeys hiển thị lại trang API key kèm thông báo lỗi.
func (h *Handler) renderAPIKeys(w http.ResponseWriter, r *http.Request, d apiKeysData, errMsg string) {
	keys, err := h.Store.ListAPIKeys(r.Context())
	if err != nil {
		h.serverError(w, r, err)
		return
	}

	d.Keys, d.AllScopes = keys, model.Scopes
	pd := h.newPage(r, "API keys", "apikeys", d)
	pd.Error = errMsg
	h.render(w, http.StatusOK, "apikeys", "layout", pd)
}

// createKey tạo API key mới với các tham số đã nhập và trả về key đầy đủ (chỉ hiện một lần).
func (h *Handler) createKey(r *http.Request, name string, rps, maxBatch int, quota int64, exp *time.Time, rotatedFrom *int64,
	scopes []string) (string, error) {
	full, prefix, hash, err := apikey.Generate()
	if err != nil {
		return "", err
	}

	_, err = h.Store.CreateAPIKey(r.Context(), store.NewAPIKey{Name: name, Prefix: prefix, KeyHash: hash,
		RPSLimit: rps, MaxBatch: maxBatch, DailyQuota: quota, ExpiresAt: exp, RotatedFrom: rotatedFrom, Scopes: scopes}, h.actorFrom(r))
	return full, err
}

// apiKeyCreate xử lý form tạo API key.
func (h *Handler) apiKeyCreate(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}

	name := strings.TrimSpace(r.PostFormValue("name"))
	rps, err1 := strconv.Atoi(strings.TrimSpace(r.PostFormValue("rps_limit")))
	quota, err2 := strconv.ParseInt(strings.TrimSpace(r.PostFormValue("daily_quota")), 10, 64)
	if name == "" || len(name) > 100 || err1 != nil || err2 != nil || rps < 1 || quota < 0 {
		h.renderAPIKeys(w, r, apiKeysData{}, "Nhập tên, RPS (≥1) và hạn mức/ngày (≥0, 0 = không giới hạn).")
		return
	}

	// Scope (mặc định check) quyết định trần của max_batch, xem formMaxBatch.
	scopes, msg := h.formScopes(r, true)
	if msg != "" {
		h.renderAPIKeys(w, r, apiKeysData{}, msg)
		return
	}

	maxBatch, msg := h.formMaxBatch(r, scopes)
	if msg != "" {
		h.renderAPIKeys(w, r, apiKeysData{}, msg)
		return
	}

	var exp *time.Time

	if days, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue("expires_days"))); err == nil && days > 0 {
		t := time.Now().Add(time.Duration(days) * 24 * time.Hour)
		exp = &t
	}

	full, err := h.createKey(r, name, rps, maxBatch, quota, exp, nil, scopes)
	if err != nil {
		h.serverError(w, r, err)
		return
	}

	h.renderAPIKeys(w, r, apiKeysData{NewKey: full, NewFor: name}, "")
}

// apiKeyRevoke thu hồi một API key.
func (h *Handler) apiKeyRevoke(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	k, err := h.Store.GetAPIKey(r.Context(), id)
	if err == nil {
		err = h.Store.RevokeAPIKey(r.Context(), id, h.actorFrom(r))
	}

	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}

		h.serverError(w, r, err)
		return
	}

	h.APIKeys.Invalidate(k.Prefix)
	http.Redirect(w, r, "/admin/apikeys?flash=key_revoked", http.StatusSeeOther)
}

// apiKeyRotate xoay API key: tạo key mới và giữ key cũ trong thời gian ân hạn.
func (h *Handler) apiKeyRotate(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}

	grace := 7

	if g, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue("grace_days"))); err == nil && g >= 0 && g <= 90 {
		grace = g
	}

	old, err := h.Store.GetAPIKey(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) || (err == nil && old.Status != "active") {
		http.NotFound(w, r)
		return
	} else if err != nil {
		h.serverError(w, r, err)
		return
	}

	full, err := h.createKey(r, old.Name, old.RPSLimit, old.MaxBatch, old.DailyQuota, old.ExpiresAt, &old.ID, old.Scopes)
	if err != nil {
		h.serverError(w, r, err)
		return
	}

	cut := time.Now().Add(time.Duration(grace) * 24 * time.Hour)
	if old.ExpiresAt == nil || cut.Before(*old.ExpiresAt) {
		if err := h.Store.SetAPIKeyExpiry(r.Context(), old.ID, cut); err != nil {
			h.serverError(w, r, err)
			return
		}
	}

	h.APIKeys.Invalidate(old.Prefix)
	h.renderAPIKeys(w, r, apiKeysData{NewKey: full, NewFor: old.Name + " (xoay từ #" + strconv.FormatInt(old.ID, 10) + ")"}, "")
}

// formScopes đọc các ô scope của form (name="scopes", nhiều giá trị). Form tạo key không gửi scope nào (client cũ, script)
// = mặc định {check} như key cũ; form đổi quyền không chọn gì = lỗi (key sẽ không gọi được gì).
func (h *Handler) formScopes(r *http.Request, defaultCheck bool) ([]string, string) {
	scopes := r.PostForm["scopes"]
	if len(scopes) == 0 {
		if defaultCheck {
			return []string{model.ScopeCheck}, ""
		}

		return nil, "Chọn ít nhất một quyền (scope) cho key."
	}

	for _, sc := range scopes {
		if !slices.Contains(model.Scopes, sc) {
			return nil, "Quyền không hợp lệ: " + sc
		}
	}

	return scopes, ""
}

// formMaxBatch đọc max_batch: để trống hoặc 0 = giữ như cũ (burst bằng rps_limit); 1..trần = cho phép 1 lần gọi batch tới
// ngần ấy mục (tốc độ duy trì vẫn bị rps_limit chặn). Trần là checker.MaxBatch cho key chỉ check; key có ai_write được
// tới AI_MAX_BATCH vì lô verdict của AI lớn hơn nhiều.
func (h *Handler) formMaxBatch(r *http.Request, scopes []string) (int, string) {
	limit := checker.MaxBatch
	if slices.Contains(scopes, model.ScopeAIWrite) {
		aiMax, _, _ := h.Cfg.AILimits()
		limit = max(limit, aiMax)
	}

	v := strings.TrimSpace(r.PostFormValue("max_batch"))
	if v == "" {
		return 0, ""
	}

	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || n > limit {
		return 0, "Cỡ batch tối đa phải từ 0 đến " + strconv.Itoa(limit) + " (0 = bằng RPS)."
	}

	return n, ""
}

// apiKeyScopes đổi quyền (scope) và cỡ batch tối đa của một API key (chỉ role admin, có audit "apikey.scopes").
func (h *Handler) apiKeyScopes(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}

	scopes, msg := h.formScopes(r, false)
	if msg == "" {
		var maxBatch int
		if maxBatch, msg = h.formMaxBatch(r, scopes); msg == "" {
			var k model.APIKey

			k, err = h.Store.SetAPIKeyScopes(r.Context(), id, scopes, maxBatch, h.actorFrom(r))
			if err == nil {
				h.APIKeys.Invalidate(k.Prefix)
				http.Redirect(w, r, "/admin/apikeys?flash=key_scopes", http.StatusSeeOther)

				return
			}
		}
	}

	switch {
	case msg != "":
		h.renderAPIKeys(w, r, apiKeysData{}, msg)
	case errors.Is(err, store.ErrNotFound):
		http.NotFound(w, r)
	case errors.Is(err, store.ErrInvalidScope):
		h.renderAPIKeys(w, r, apiKeysData{}, "Quyền không hợp lệ.")
	default:
		h.serverError(w, r, err)
	}
}

// auditVerify duyệt chuỗi hash audit và báo dòng hỏng đầu tiên.
func (h *Handler) auditVerify(w http.ResponseWriter, r *http.Request) {
	res, err := h.Store.VerifyAuditChain(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, res)
}
