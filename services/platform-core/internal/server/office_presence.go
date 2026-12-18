package server

// 在线编辑“在场”：浏览器每隔几秒上报一次心跳，服务端在内存里记录
// 每份文档当前有哪些人打开了编辑器、谁在改动，并回传完整名单，用于在编辑界面顶部显示。
// 仅为提示信息（不落库、重启即清空），不参与权限或保存逻辑。

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

const presenceTTL = 25 * time.Second

type presenceEntry struct {
	UserID   string
	Name     string
	Email    string
	CanEdit  bool
	Editing  bool
	LastSeen time.Time
	LastEdit time.Time
}

type presenceHub struct {
	mu    sync.Mutex
	nodes map[string]map[string]*presenceEntry // nodeID -> clientID -> entry
}

type presenceUser struct {
	UserID  string `json:"user_id"`
	Name    string `json:"name"`
	Email   string `json:"email"`
	CanEdit bool   `json:"can_edit"`
	Editing bool   `json:"editing"` // 最近 60 秒内有未保存的改动
	Self    bool   `json:"self"`
	Tabs    int    `json:"tabs"`
}

func (h *presenceHub) touch(nodeID, clientID string, e presenceEntry, now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.nodes == nil {
		h.nodes = map[string]map[string]*presenceEntry{}
	}
	m := h.nodes[nodeID]
	if m == nil {
		m = map[string]*presenceEntry{}
		h.nodes[nodeID] = m
	}
	cur := m[clientID]
	if cur == nil {
		cur = &presenceEntry{}
		m[clientID] = cur
	}
	prevEdit := cur.LastEdit
	*cur = e
	cur.LastSeen = now
	cur.LastEdit = prevEdit
	if e.Editing {
		cur.LastEdit = now
	}
	// 顺手清理其他过期项
	for id, x := range m {
		if now.Sub(x.LastSeen) > presenceTTL {
			delete(m, id)
		}
	}
}

func (h *presenceHub) leave(nodeID, clientID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if m := h.nodes[nodeID]; m != nil {
		delete(m, clientID)
		if len(m) == 0 {
			delete(h.nodes, nodeID)
		}
	}
}

func (h *presenceHub) list(nodeID, selfUser string, now time.Time) []presenceUser {
	h.mu.Lock()
	defer h.mu.Unlock()
	byUser := map[string]*presenceUser{}
	for id, x := range h.nodes[nodeID] {
		if now.Sub(x.LastSeen) > presenceTTL {
			delete(h.nodes[nodeID], id)
			continue
		}
		u := byUser[x.UserID]
		if u == nil {
			u = &presenceUser{UserID: x.UserID, Name: x.Name, Email: x.Email, Self: x.UserID == selfUser}
			byUser[x.UserID] = u
		}
		u.Tabs++
		u.CanEdit = u.CanEdit || x.CanEdit
		if x.Editing || (!x.LastEdit.IsZero() && now.Sub(x.LastEdit) < 60*time.Second) {
			u.Editing = true
		}
	}
	out := make([]presenceUser, 0, len(byUser))
	for _, u := range byUser {
		out = append(out, *u)
	}
	// 自己排最前，其余按名称
	sort.Slice(out, func(i, j int) bool {
		if out[i].Self != out[j].Self {
			return out[i].Self
		}
		return strings.ToLower(out[i].Name+out[i].UserID) < strings.ToLower(out[j].Name+out[j].UserID)
	})
	return out
}

// handleOfficePresence：POST /api/v1/nodes/{id}/office/presence
// body: {"client":"<随机ID>","editing":bool,"leave":bool}
// 返回在场名单与当前最新版本号（用于提示“他人已保存了新版本”）。
func (a *App) handleOfficePresence(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	share := a.shareCtx(c)
	perm, _, err := a.effectivePerm(c.TenantID, c.UserID, id, share)
	if err != nil || !perm.Allows(PermView) {
		writeErr(w, 403, "forbidden")
		return
	}
	var body struct {
		Client  string `json:"client"`
		Editing bool   `json:"editing"`
		Leave   bool   `json:"leave"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Client) < 6 || len(body.Client) > 64 {
		writeErr(w, 400, "bad request")
		return
	}
	key := c.UserID + ":" + body.Client // 客户端 ID 绑定用户，防止互相顶掉
	if body.Leave {
		a.presence.leave(id, key)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var name, email string
	_ = a.Store.DB.QueryRow(`SELECT COALESCE(display_name,''),COALESCE(email,'') FROM users WHERE id=?`, c.UserID).Scan(&name, &email)
	if strings.HasPrefix(c.UserID, "share:") {
		name = "外链访客"
	}
	if name == "" {
		name = email
	}
	if name == "" {
		name = "用户"
	}
	canEdit := perm.Allows(PermEdit) && (share == nil || parsePerm(share.Permission).Allows(PermEdit))
	now := time.Now()
	a.presence.touch(id, key, presenceEntry{
		UserID: c.UserID, Name: name, Email: email, CanEdit: canEdit, Editing: body.Editing && canEdit,
	}, now)
	var curRev string
	_ = a.Store.DB.QueryRow(`SELECT COALESCE(current_revision_id,'') FROM nodes WHERE id=? AND tenant_id=?`, id, c.TenantID).Scan(&curRev)
	writeJSON(w, 200, map[string]any{
		"users":       a.presence.list(id, c.UserID, now),
		"revision_id": curRev,
	})
}
