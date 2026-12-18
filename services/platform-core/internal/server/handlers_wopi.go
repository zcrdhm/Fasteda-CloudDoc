package server

import (
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/fasteda/drive/internal/authutil"
	"github.com/fasteda/drive/internal/filetype"
	"github.com/fasteda/drive/internal/store"
	"github.com/google/uuid"
)

func (a *App) wopiSession(r *http.Request, nodeID string) (userID, perm, versionKey string, ok bool) {
	tok := r.URL.Query().Get("access_token")
	if tok == "" {
		if ah := r.Header.Get("Authorization"); strings.HasPrefix(strings.ToLower(ah), "bearer ") {
			tok = strings.TrimSpace(ah[7:])
		}
	}
	if tok == "" {
		return "", "", "", false
	}
	var exp string
	err := a.Store.DB.QueryRow(`SELECT user_id,permission,version_key,expires_at FROM office_edit_sessions WHERE id=? AND node_id=?`, tok, nodeID).
		Scan(&userID, &perm, &versionKey, &exp)
	if err != nil || isSessionExpired(exp) {
		return "", "", "", false
	}
	return userID, perm, versionKey, true
}

func (a *App) handleWopiCheckFileInfo(w http.ResponseWriter, r *http.Request) {
	id := chiURLParam(r, "id")
	userID, perm, _, ok := a.wopiSession(r, id)
	if !ok {
		writeErr(w, 401, "unauthorized")
		return
	}
	var name, hash, owner string
	var size int64
	if err := a.Store.DB.QueryRow(`SELECT name,content_hash,COALESCE(size,0),COALESCE(created_by,'') FROM nodes WHERE id=? AND status='active'`, id).
		Scan(&name, &hash, &size, &owner); err != nil {
		writeErr(w, 404, "not found")
		return
	}
	canWrite := perm == "edit"
	writeJSON(w, 200, map[string]any{
		"BaseFileName":            name,
		"Size":                    size,
		"OwnerId":                 owner,
		"UserId":                  userID,
		"UserFriendlyName":        userID,
		"Version":                 hash,
		"UserCanWrite":            canWrite,
		"UserCanNotWriteRelative": true,
		"SupportsUpdate":          canWrite,
		"SupportsLocks":           false,
		"EnableOwnerTermination":  true,
	})
}

func (a *App) handleWopiGetFile(w http.ResponseWriter, r *http.Request) {
	id := chiURLParam(r, "id")
	if _, _, _, ok := a.wopiSession(r, id); !ok {
		writeErr(w, 401, "unauthorized")
		return
	}
	var hash, name string
	if err := a.Store.DB.QueryRow(`SELECT content_hash,name FROM nodes WHERE id=?`, id).Scan(&hash, &name); err != nil || !store.IsValidBlobHash(hash) {
		writeErr(w, 404, "missing")
		return
	}
	p, err := a.Store.SafeBlobPath(hash)
	if err != nil {
		writeErr(w, 404, "missing")
		return
	}
	w.Header().Set("Content-Type", filetype.MimeOf(name))
	http.ServeFile(w, r, p)
}

func (a *App) handleWopiPutFile(w http.ResponseWriter, r *http.Request) {
	id := chiURLParam(r, "id")
	userID, perm, _, ok := a.wopiSession(r, id)
	if !ok {
		writeErr(w, 401, "unauthorized")
		return
	}
	if perm != "edit" {
		writeErr(w, 403, "readonly")
		return
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, 200<<20))
	if err != nil || len(data) == 0 {
		writeErr(w, 400, "empty")
		return
	}
	var tenantID, wsID string
	var oldSize int64
	if err := a.Store.DB.QueryRow(`SELECT tenant_id,workspace_id,size FROM nodes WHERE id=?`, id).Scan(&tenantID, &wsID, &oldSize); err != nil {
		writeErr(w, 404, "not found")
		return
	}
	delta := int64(len(data)) - oldSize
	if delta > 0 && wsID != "" {
		var limit, used, reserved int64
		if err := a.Store.DB.QueryRow(`SELECT limit_bytes,used_bytes,reserved_bytes FROM quotas WHERE workspace_id=?`, wsID).Scan(&limit, &used, &reserved); err == nil {
			if used+reserved+delta > limit {
				writeErr(w, 403, "quota exceeded")
				return
			}
		}
	}
	hash := authutil.HashBytes(data)
	if err := a.Store.WriteBlob(a.Store.WorkspaceStorage(wsID), hash, data); err != nil {
		log.Printf("storage write failed: %v", err)
		writeErr(w, 500, "storage error")
		return
	}
	var maxVer int
	_ = a.Store.DB.QueryRow(`SELECT COALESCE(MAX(version_no),0) FROM revisions WHERE node_id=?`, id).Scan(&maxVer)
	revID := uuid.NewString()
	now := store.Now()
	tx, _ := a.Store.DB.Begin()
	defer tx.Rollback()
	_, _ = tx.Exec(`INSERT INTO revisions(id,tenant_id,node_id,blob_key,version_no,editor_id,message,source,created_at)
		VALUES(?,?,?,?,?,?,?,?,?)`, revID, tenantID, id, hash, maxVer+1, userID, "collabora save", "wopi", now)
	_, _ = tx.Exec(`UPDATE nodes SET current_revision_id=?, content_hash=?, size=?, updated_at=?, updated_by=? WHERE id=?`,
		revID, hash, len(data), now, userID, id)
	if wsID != "" && delta != 0 {
		_, _ = tx.Exec(`UPDATE quotas SET used_bytes=MAX(0, used_bytes+?) WHERE workspace_id=? AND tenant_id=?`, delta, wsID, tenantID)
	}
	_ = tx.Commit()
	a.audit(tenantID, userID, "office.save", "node", id, revID)
	w.Header().Set("X-WOPI-ItemVersion", hash)
	writeJSON(w, 200, map[string]any{"LastModifiedTime": time.Now().UTC().Format(time.RFC3339)})
}

func (a *App) handleCollaboraEditorPage(w http.ResponseWriter, r *http.Request) {
	id := chiURLParam(r, "id")
	sess := r.URL.Query().Get("session")
	_ = sess
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<link rel="icon" type="image/png" href="/brand/mark.png">
<title>Fasteda Drive · Collabora</title>
<style>
html,body{height:100%;margin:0;background:#1a1a1a;color:#eee;font-family:system-ui,sans-serif}
#bar{height:44px;display:flex;align-items:center;justify-content:space-between;padding:0 12px;background:#111;border-bottom:1px solid #333}
#bar a{color:#9fdfc7;text-decoration:none}
iframe{border:0;width:100%;height:calc(100% - 44px)}
#error{padding:24px;max-width:560px;margin:40px auto;background:#2a2a2a;border-radius:8px;line-height:1.5}
</style></head><body>
<div id="bar"><strong>Fasteda Drive</strong><a href="/">返回空间</a></div>
<iframe id="frame" title="Collabora" allow="clipboard-read; clipboard-write"></iframe>
<div id="error" style="display:none"></div>
<script>
const nodeId=` + "`" + id + "`" + `;
function showErr(msg){ document.getElementById('frame').style.display='none'; const e=document.getElementById('error'); e.style.display='block'; e.textContent=msg; }
async function main(){
  const s=await fetch('/api/v1/nodes/'+nodeId+'/office/session',{method:'POST',credentials:'same-origin',headers:{'Content-Type':'application/json'},body:'{}'});
  const sj=await s.json();
  if(!s.ok){ showErr(sj.error||'无法创建编辑会话'); return; }
  if(sj.editor_mode!=='document_server' || !sj.collabora){ showErr(sj.message||'Collabora 未就绪'); return; }
  const ds=String(sj.collabora.ds_url||'').replace(/\/$/,'');
  const wopi=encodeURIComponent(sj.collabora.wopi_src);
  const access=encodeURIComponent(sj.collabora.access_token);
  let editorUrl='';
  try{
    const disc=await fetch(ds+'/hosting/discovery');
    const xml=await disc.text();
    const ext=(sj.filename||'').split('.').pop().toLowerCase();
    const re=new RegExp('<action[^>]*ext=\"'+ext+'\"[^>]*urlsrc=\"([^\"]+)\"','i');
    const m=xml.match(re) || xml.match(/urlsrc=\"([^\"]+)\"/i);
    if(m) editorUrl=m[1];
  }catch(e){}
  if(!editorUrl){ showErr('无法解析 Collabora discovery，请确认 Document Server 已启动'); return; }
  const sep=editorUrl.includes('?')?'&':'?';
  document.getElementById('frame').src=editorUrl+sep+'WOPISrc='+wopi+'&access_token='+access;
  document.title='Fasteda Drive · '+(sj.filename||'文档');
}
main();
</script></body></html>`))
}
