package server

import (
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fasteda/drive/internal/authutil"
	"github.com/fasteda/drive/internal/store"
	"github.com/google/uuid"
)

func (a *App) handleShareLanding(w http.ResponseWriter, r *http.Request) {
	token := chiURLParam(r, "token")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Fasteda Drive · 外链</title>
<link rel="icon" type="image/png" href="/brand/mark.png">
<link href="https://fonts.googleapis.com/css2?family=Fraunces:opsz,wght@9..144,650&family=Outfit:wght@400;500;600&display=swap" rel="stylesheet">
<style>
:root{--ink:#12201a;--accent:#0b6b52;--paper:#e8efe9;--line:#cfdad2;--muted:#6b7c72;--accent-soft:#d7ebe3}
*{box-sizing:border-box}body{margin:0;min-height:100vh;font-family:Outfit,PingFang SC,sans-serif;background:
radial-gradient(ellipse 80% 60% at 10% 20%,rgba(11,107,82,.16),transparent 55%),
linear-gradient(155deg,#dfeae2 0%,#c5d6cb 48%,#b7c9be 100%);color:var(--ink);display:grid;place-items:center;padding:1.5rem}
.box{width:min(100%,440px);background:#fff;border:1px solid var(--line);border-radius:12px;padding:1.6rem 1.5rem;box-shadow:0 12px 40px rgba(18,32,26,.1)}
.brand{display:flex;align-items:center;gap:.55rem;margin-bottom:.85rem}
.brand .g{width:2rem;height:2rem;flex:none}
h1{font-family:Fraunces,serif;font-size:1.45rem;margin:0 0 .35rem}
.muted{color:var(--muted);font-size:.9rem}
label{display:block;font-size:.8rem;margin:1rem 0 .35rem;color:#3d4f46}
input{width:100%;padding:.7rem .8rem;border:1px solid #a8b9ae;border-radius:8px;font:inherit}
input:focus{outline:none;border-color:var(--accent);box-shadow:0 0 0 3px var(--accent-soft)}
button{margin-top:1rem;width:100%;padding:.75rem;border:0;border-radius:8px;background:var(--accent);color:#fff;font:inherit;font-weight:600;cursor:pointer}
button:hover{background:#085541}
button:disabled{opacity:.55;cursor:not-allowed}
.err{display:none;margin-top:.75rem;padding:.55rem .7rem;border-radius:8px;background:#fef3f2;border:1px solid #fecdca;color:#b42318;font-size:.88rem}
.err.show{display:block}
.file{margin-top:1rem;padding:.85rem;background:#f3f8f5;border-radius:8px;position:relative;overflow:hidden}
a{color:var(--accent)}
.wm{pointer-events:none;position:absolute;inset:0;z-index:2;overflow:hidden}
.box.wide{width:min(100%,960px)}
.file .pv-note{margin:.5rem 0 0;font-size:.85rem;color:var(--muted)}
.file pre{white-space:pre-wrap;max-height:60vh;overflow:auto;background:#fff;border:1px solid var(--line);border-radius:8px;padding:.7rem;font-size:.85rem;margin:.6rem 0 0}
.pdf-tb{display:flex;gap:.4rem;align-items:center;flex-wrap:wrap;font-size:.84rem;color:var(--muted);margin:.6rem 0 .4rem}
.pdf-tb .pdf-t{margin-right:auto}
.pdf-tb .pdf-zl{min-width:3.4rem;text-align:center;color:var(--ink);font-variant-numeric:tabular-nums}
.pdf-tb .pdf-pn{min-width:4.6rem;text-align:center;color:var(--ink);font-variant-numeric:tabular-nums}
.pdf-b{margin:0 !important;width:auto !important;padding:.2rem .6rem !important;font-size:.82rem !important;background:#fff !important;color:var(--ink) !important;border:1px solid var(--line) !important;border-radius:6px !important;min-width:2rem}
.pdf-b:hover{background:var(--accent-soft) !important}
.pdf-viewer{position:relative;z-index:1;height:clamp(380px,64vh,760px);overflow:auto;overscroll-behavior:contain;background:#dfe7e2;padding:.8rem;border-radius:8px;border:1px solid var(--line);scrollbar-width:auto;scrollbar-color:#8fa89b #dfe7e2}
.pdf-viewer::-webkit-scrollbar{width:12px;height:12px}
.pdf-viewer::-webkit-scrollbar-track{background:#dfe7e2;border-radius:6px}
.pdf-viewer::-webkit-scrollbar-thumb{background:#8fa89b;border-radius:6px;border:3px solid #dfe7e2}
.pdf-viewer .pg{width:calc(var(--pdfz,1) * 100%);margin:0 auto .8rem;background:#fff;border-radius:4px;box-shadow:0 1px 4px rgba(18,32,26,.14);overflow:hidden;position:relative;color:var(--muted);font-size:.85rem;padding:.5rem}
.pdf-viewer .pg:not(.ok){aspect-ratio:612 / 792}
.pdf-viewer .pg img{display:block;width:100%;user-select:none;-webkit-user-drag:none}
.edit-btn{margin-top:.75rem !important;display:inline-block;width:auto !important;padding:.5rem .9rem !important;text-decoration:none;text-align:center}
</style></head><body><div class="box" id="box">
<div class="brand"><img class="g" src="/brand/mark.png" alt="Fasteda"><strong>Fasteda Drive</strong></div>
<h1>外链访问</h1>
<p class="muted">安全预览共享文件</p>
<div id="meta" class="muted">加载中…</div>
<div id="pwWrap" class="hidden" style="display:none">
<label>访问密码</label><input id="pw" type="password" placeholder="如需要请输入密码">
</div>
<button id="go" type="button">打开文件</button>
<div class="err" id="err"></div>
<div class="file hidden" id="file"></div>
</div>
<script>
const token=` + "`" + token + "`" + `;
const esc=s=>String(s||'').replace(/[<>&]/g,c=>({'<':'&lt;','>':'&gt;','&':'&amp;'}[c]));
/* 水印层：一个 SVG 平铺图案，整体按 angle 旋转，间距 gap_x / gap_y，字号 font_size（与服务端烧录布局一致：奇数行错开半格） */
let __wmN=0;
function wmSvg(wm){
  const raw=String((wm&&(wm.rendered||wm.text))||''); if(!raw) return '';
  const num=(v,d,lo,hi)=>{ v=Number(v); if(!isFinite(v)) v=d; return Math.min(hi,Math.max(lo,v)); };
  const fs=num(wm.font_size,14,8,96), gx=num(wm.gap_x,60,0,600), gy=num(wm.gap_y,50,0,600), ang=num(wm.angle,-28,-180,180);
  const g=document.createElement('canvas').getContext('2d'); g.font=fs+'px sans-serif';
  const cw=Math.ceil(g.measureText(raw).width)+4+gx, ch=Math.ceil(fs*1.3)+gy;
  const id='wmp'+(++__wmN), t=raw.replace(/[&<>"]/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c]));
  const tx=(x,y)=>'<text x="'+x+'" y="'+y+'">'+t+'</text>';
  return '<svg aria-hidden="true" style="position:absolute;inset:0;width:100%;height:100%;pointer-events:none;user-select:none"><defs>'
    +'<pattern id="'+id+'" patternUnits="userSpaceOnUse" width="'+(2*cw)+'" height="'+(2*ch)+'" patternTransform="rotate('+ang+')">'
    +'<g font-size="'+fs+'" font-family="sans-serif" fill="#12201a" fill-opacity=".6">'
    +tx(0,fs)+tx(cw,fs)+tx(cw/2,ch+fs)+tx(cw*1.5,ch+fs)+tx(-cw/2,ch+fs)
    +'</g></pattern></defs><rect width="100%" height="100%" fill="url(#'+id+')"/></svg>';
}

async function loadMeta(){
  const r=await fetch('/api/v1/shares/'+token); const j=await r.json();
  if(!r.ok){ meta.textContent=j.error||'链接无效'; go.disabled=true; return; }
  const pl=j.permission==='edit'?'读写':'只读';
  meta.textContent=j.name+' · '+pl+(j.allow_download?' · 可下载':' · 禁止下载');
  window.__meta=j;
  if(j.password_required){ pwWrap.style.display='block'; }
}
// 缩放以“实际大小”为基准（100% = PDF 原始尺寸）。pz=0 表示适应宽度。
// pz 是 .pg 宽度相对视口宽度的倍数；实际大小的倍数 = pz / actualRatio。
const PZ=[0.5,0.75,1,1.25,1.5,2,2.5,3]; let pz=0;
function pdfActualRatio(){
  const V=document.getElementById('pdfV'), im=V&&V.querySelector('.pg img');
  if(!im||!im.naturalWidth||!V.clientWidth) return 0;
  // PNG 按 160dpi 渲染 → 换算为 72dpi 的 CSS 像素，再加 .pg 的 8px×2 内边距
  return (im.naturalWidth*72/160+16)/V.clientWidth;
}
function pdfCur(){ return pz||1; }
function pdfApply(){
  const V=document.getElementById('pdfV'); if(!V) return;
  V.style.setProperty('--pdfz', String(pdfCur()));
  const zl=document.getElementById('pdfZl'), a=pdfActualRatio();
  if(zl) zl.textContent = pz ? Math.round((a? pz/a : pz)*100)+'%' : '适应宽度';
  pdfPn();
}
function pdfZ(d){
  const a=pdfActualRatio();
  if(d===0){ pz=0; }
  else if(d===9){ if(!a) return; pz=a; }
  else {
    const cur = pz ? (a? pz/a : pz) : (a? 1/a : 1);
    let target;
    if(d>0){ target = PZ.find(x=>x>cur+0.001) || PZ[PZ.length-1]; }
    else { let j=-1; PZ.forEach((x,k)=>{ if(x<cur-0.001) j=k; }); target = j<0 ? PZ[0] : PZ[j]; }
    pz = a ? target*a : target;
  }
  pdfApply();
}
function pdfPn(){
  const V=document.getElementById('pdfV'), el=document.getElementById('pdfPn'); if(!V||!el) return;
  const pages=V.querySelectorAll('.pg'); if(!pages.length) return;
  const mid=V.getBoundingClientRect().top+V.clientHeight*0.35; let cur=1;
  pages.forEach((p,i)=>{ if(p.getBoundingClientRect().top<=mid) cur=i+1; });
  el.textContent='第 '+cur+' / '+pages.length+' 页';
}
function pdfMount(pv, n, tok){
  const V=document.getElementById('pdfV');
  V.innerHTML=Array.from({length:n},(_,k)=>'<div class="pg" data-n="'+(k+1)+'">第 '+(k+1)+' 页加载中…</div>').join('');
  const io=new IntersectionObserver(async es=>{
    for(const e of es){
      if(!e.isIntersecting) continue;
      const pg=e.target; if(pg.dataset.loaded) continue;
      pg.dataset.loaded='1'; io.unobserve(pg);
      try{
        const u=(pv.page_url||'').replace('{page}',pg.dataset.n);
        const r=await fetch(u,{headers:{Authorization:'Bearer '+tok}});
        if(!r.ok) throw new Error(String(r.status));
        const img=new Image(); img.draggable=false; img.alt='第 '+pg.dataset.n+' 页';
        img.onload=()=>{ pg.classList.add('ok'); pg.textContent=''; pg.appendChild(img); pdfPn(); };
        img.src=URL.createObjectURL(await r.blob());
      }catch(err){ pg.textContent='第 '+pg.dataset.n+' 页加载失败'; }
    }
  },{root:V, rootMargin:'400px 0px'});
  V.querySelectorAll('.pg').forEach(p=>io.observe(p));
  V.addEventListener('scroll', pdfPn, {passive:true});
  V.addEventListener('wheel', e=>{ if(e.ctrlKey||e.metaKey){ e.preventDefault(); pdfZ(e.deltaY<0?1:-1); } }, {passive:false});
  V.tabIndex=0;
  V.addEventListener('keydown', e=>{
    const step=V.clientHeight*0.8;
    if(e.key==='PageDown'){ V.scrollTop+=step; e.preventDefault(); }
    else if(e.key==='PageUp'){ V.scrollTop-=step; e.preventDefault(); }
    else if(e.key==='Home'){ V.scrollTop=0; e.preventDefault(); }
    else if(e.key==='End'){ V.scrollTop=V.scrollHeight; e.preventDefault(); }
    else if((e.ctrlKey||e.metaKey)&&(e.key==='+'||e.key==='=')){ e.preventDefault(); pdfZ(1); }
    else if((e.ctrlKey||e.metaKey)&&e.key==='-'){ e.preventDefault(); pdfZ(-1); }
  });
  pdfApply();
}
const EDITABLE_MODES=['builtin_text','wasm_office','web_office','document_server'];
function withShareToken(url, tok){
  // 用 hash 传外链 JWT，避免写入服务端访问日志 / Referer
  if(!url||!tok) return url;
  return url+'#share_token='+encodeURIComponent(tok);
}
async function ensureOfficeUrl(j){
  if(window.__editUrl!==undefined) return window.__editUrl;
  window.__editUrl=null; window.__editMode=null;
  try{
    const sr=await fetch('/api/v1/nodes/'+j.node_id+'/office/session',{method:'POST',headers:{Authorization:'Bearer '+j.token,'Content-Type':'application/json'},body:'{}'});
    const sj=sr.ok?await sr.json():null;
    if(sj && EDITABLE_MODES.includes(sj.editor_mode) && sj.editor_url){
      window.__editUrl=withShareToken(sj.editor_url, j.token);
      window.__editMode=sj.mode||j.permission||'view';
    }
  }catch(e){}
  return window.__editUrl;
}
async function showFile(j){
  const p=await fetch('/api/v1/nodes/'+j.node_id+'/preview',{headers:{Authorization:'Bearer '+j.token},credentials:'same-origin'});
  const pv=await p.json();
  file.classList.remove('hidden'); file.style.display='block';
  let html='<strong>'+esc(window.__meta?.name||'')+'</strong><br>';
  let pdfPages=0;
  let hasInline=false;
  if(pv.kind==='text' && pv.text!=null){ html+='<pre>'+esc(pv.text)+'</pre>'; hasInline=true; }
  else if(pv.kind==='image'){ html+='<img alt="" src="'+pv.url+'" style="max-width:100%;border-radius:8px;margin-top:.5rem">'; hasInline=true; }
  else if(pv.kind==='pdf' && pv.viewer==='pages' && pv.pages>0){
    pdfPages=Math.min(pv.pages,100); hasInline=true;
    document.getElementById('box').classList.add('wide');
    html+='<div class="pdf-tb"><span class="pdf-t">共 '+pdfPages+' 页 · 内嵌预览</span><span class="pdf-pn" id="pdfPn">第 1 / '+pdfPages+' 页</span><button type="button" class="pdf-b" onclick="pdfZ(-1)" aria-label="缩小">−</button><span class="pdf-zl" id="pdfZl">适应宽度</span><button type="button" class="pdf-b" onclick="pdfZ(1)" aria-label="放大">+</button><button type="button" class="pdf-b" onclick="pdfZ(0)">适应宽度</button><button type="button" class="pdf-b" onclick="pdfZ(9)">100%</button></div><div class="pdf-viewer" id="pdfV" oncontextmenu="return false"></div>';
  }
  else if(pv.viewer!=='rendering'){ html+='<p class="muted">'+(esc(pv.message)||'请使用在线打开查看')+'</p>'; }
  if(pv.viewer==='rendering'){
    file.innerHTML=html+'<p class="muted">'+esc(pv.message)+'</p>';
    setTimeout(()=>showFile(j), 2500);
    return;
  }
  // view/edit 外链均可创建在线会话（只读时 mode=view）；编辑页用 share_token，避免覆盖登录 Cookie
  await ensureOfficeUrl(j);
  if(window.__editUrl){
    const isEdit=window.__editMode==='edit'||j.permission==='edit';
    if(isEdit){
      html+='<p class="pv-note">此外链为读写权限，可在线编辑（保存会写回原文件，并记入版本历史）。</p><button type="button" class="edit-btn" id="shareEdit">在线编辑</button>';
    } else {
      html+='<p class="pv-note">可在线预览（只读'+(j.allow_download?'':' · 禁止下载')+'）。</p><button type="button" class="edit-btn" id="shareEdit">在线打开</button>';
    }
  }
  if(j.allow_download){ const d=await fetch('/api/v1/nodes/'+j.node_id+'/download',{headers:{Authorization:'Bearer '+j.token},credentials:'same-origin'}); const dj=await d.json(); if(d.ok) html+='<p><a href="'+dj.url+'">下载原文件</a></p>'; }
  else html+='<p class="muted">此链接禁止下载原文件</p>';
  const wm=pv.watermark;
  if(wm && wm.enabled && wm.on_share!==false){
    html+='<div class="wm" style="opacity:'+(wm.opacity||0.12)+'">'+wmSvg(wm)+'</div>';
  }
  file.innerHTML=html;
  if(pdfPages) pdfMount(pv, pdfPages, j.token);
  const eb=document.getElementById('shareEdit');
  if(eb) eb.onclick=()=>window.open(window.__editUrl,'_blank');
  // 无内嵌预览时自动打开在线编辑器（popup 可能被拦，按钮仍可用）
  if(window.__editUrl && !hasInline){ try{ window.open(window.__editUrl,'_blank'); }catch(e){} }
}
go.onclick=async()=>{
  err.classList.remove('show');
  const r=await fetch('/api/v1/shares/'+token+'/open',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({password:pw?.value||''})});
  const j=await r.json();
  if(!r.ok){ err.textContent=j.error||'无法打开'; err.classList.add('show'); return; }
  await showFile(j);
};
loadMeta();
</script></body></html>`))
}

func (a *App) handleCreateShare(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	perm, _, err := a.effectivePerm(c.TenantID, c.UserID, id, nil)
	if err != nil || !perm.Allows(PermManage) {
		writeErr(w, 403, "forbidden")
		return
	}
	var enabled int
	_ = a.Store.DB.QueryRow(`SELECT share_links_enabled FROM tenant_settings WHERE tenant_id=?`, c.TenantID).Scan(&enabled)
	if enabled == 0 {
		writeErr(w, 403, "share links disabled")
		return
	}
	if !a.workspaceAllowsShare(id) {
		writeErr(w, 403, "share links disabled for workspace")
		return
	}
	var req struct {
		Permission    string `json:"permission"`
		Password      string `json:"password"`
		ExpireHours   int    `json:"expire_hours"`
		MaxVisits     *int   `json:"max_visits"`
		AllowDownload *bool  `json:"allow_download"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid")
		return
	}
	if req.Permission == "" {
		req.Permission = "view"
	}
	if req.Permission != "view" && req.Permission != "edit" {
		writeErr(w, 400, "permission must be view or edit")
		return
	}
	allow := 1
	if req.AllowDownload != nil && !*req.AllowDownload {
		allow = 0
	}
	token, _ := authutil.RandomToken(24)
	shareID := uuid.NewString()
	var exp any
	if req.ExpireHours > 0 {
		exp = time.Now().Add(time.Duration(req.ExpireHours) * time.Hour).UTC().Format(time.RFC3339Nano)
	}
	var pwHash any
	if req.Password != "" {
		h, _ := authutil.HashPassword(req.Password)
		pwHash = h
	}
	var maxVisits any
	if req.MaxVisits != nil {
		maxVisits = *req.MaxVisits
	}
	_, err = a.Store.DB.Exec(`INSERT INTO share_links(id,tenant_id,token_hash,node_id,permission,password_hash,expire_at,max_visits,visit_count,allow_download,revoked,created_by,created_at,public_token)
		VALUES(?,?,?,?,?,?,?,?,0,?,?,?,?,NULL)`,
		shareID, c.TenantID, authutil.SHA256Hex(token), id, req.Permission, pwHash, exp, maxVisits, allow, 0, c.UserID, store.Now())
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	a.audit(c.TenantID, c.UserID, "share.create", "node", id, shareID)
	writeJSON(w, 201, map[string]any{
		"id": shareID, "token": token,
		"url":        "/share/" + token,
		"public_url": strings.TrimRight(a.Cfg.PublicURL, "/") + "/share/" + token,
		"permission": req.Permission, "allow_download": allow == 1,
	})
}

func (a *App) handleListShares(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	rows, err := a.Store.DB.Query(`
		SELECT s.id, s.node_id, s.permission, s.allow_download, s.expire_at, s.visit_count, s.max_visits,
		       s.created_at, n.name, n.type
		FROM share_links s
		JOIN nodes n ON n.id = s.node_id
		WHERE s.tenant_id=? AND s.revoked=0 AND s.created_by=?
		ORDER BY s.created_at DESC
		LIMIT 200`, c.TenantID, c.UserID)
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, nodeID, perm, created, name, typ string
		var allow int
		var exp sql.NullString
		var visits sql.NullInt64
		var maxVisits sql.NullInt64
		_ = rows.Scan(&id, &nodeID, &perm, &allow, &exp, &visits, &maxVisits, &created, &name, &typ)
		item := map[string]any{
			"id": id, "node_id": nodeID, "name": name, "type": typ,
			"permission": perm, "allow_download": allow == 1,
			"visit_count": visits.Int64, "created_at": created,
		}
		if exp.Valid {
			item["expire_at"] = exp.String
		}
		if maxVisits.Valid {
			item["max_visits"] = maxVisits.Int64
		}
		items = append(items, item)
	}
	if items == nil {
		items = []map[string]any{}
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (a *App) handleRevokeShare(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	sid := chiURLParam(r, "shareID")
	var createdBy string
	err := a.Store.DB.QueryRow(`SELECT created_by FROM share_links WHERE id=? AND tenant_id=?`, sid, c.TenantID).Scan(&createdBy)
	if err != nil {
		writeErr(w, 404, "not found")
		return
	}
	if createdBy != c.UserID && !a.requireTenantAdmin(c) {
		writeErr(w, 403, "forbidden")
		return
	}
	res, err := a.Store.DB.Exec(`UPDATE share_links SET revoked=1 WHERE id=? AND tenant_id=?`, sid, c.TenantID)
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		writeErr(w, 404, "not found")
		return
	}
	a.audit(c.TenantID, c.UserID, "share.revoke", "share", sid, "")
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) handleShareMeta(w http.ResponseWriter, r *http.Request) {
	token := chiURLParam(r, "token")
	var id, nodeID, perm string
	var allow, revoked int
	var exp, pw sql.NullString
	var max, visits sql.NullInt64
	err := a.Store.DB.QueryRow(`SELECT id,node_id,permission,allow_download,revoked,expire_at,password_hash,max_visits,visit_count FROM share_links WHERE token_hash=?`,
		authutil.SHA256Hex(token)).Scan(&id, &nodeID, &perm, &allow, &revoked, &exp, &pw, &max, &visits)
	if err != nil || revoked == 1 {
		writeErr(w, 404, "invalid link")
		return
	}
	if exp.Valid {
		t, _ := time.Parse(time.RFC3339Nano, exp.String)
		if time.Now().After(t) {
			writeErr(w, 410, "expired")
			return
		}
	}
	if max.Valid && visits.Valid && visits.Int64 >= max.Int64 {
		writeErr(w, 410, "visit limit")
		return
	}
	var name, typ string
	_ = a.Store.DB.QueryRow(`SELECT name,type FROM nodes WHERE id=?`, nodeID).Scan(&name, &typ)
	writeJSON(w, 200, map[string]any{
		"share_id": id, "node_id": nodeID, "name": name, "type": typ,
		"permission": perm, "allow_download": allow == 1, "password_required": pw.Valid && pw.String != "",
	})
}

func (a *App) handleShareOpen(w http.ResponseWriter, r *http.Request) {
	token := chiURLParam(r, "token")
	var req struct {
		Password string `json:"password"`
	}
	_ = readJSON(r, &req)
	var id, tenantID, nodeID, perm string
	var allow, revoked int
	var exp, pw sql.NullString
	var max, visits sql.NullInt64
	err := a.Store.DB.QueryRow(`SELECT id,tenant_id,node_id,permission,allow_download,revoked,expire_at,password_hash,max_visits,visit_count FROM share_links WHERE token_hash=?`,
		authutil.SHA256Hex(token)).Scan(&id, &tenantID, &nodeID, &perm, &allow, &revoked, &exp, &pw, &max, &visits)
	if err != nil || revoked == 1 {
		writeErr(w, 404, "invalid link")
		return
	}
	if exp.Valid {
		t, _ := time.Parse(time.RFC3339Nano, exp.String)
		if time.Now().After(t) {
			writeErr(w, 410, "expired")
			return
		}
	}
	if max.Valid && visits.Int64 >= max.Int64 {
		writeErr(w, 410, "visit limit")
		return
	}
	if pw.Valid && pw.String != "" && !authutil.CheckPassword(pw.String, req.Password) {
		writeErr(w, 401, "bad password")
		return
	}
	_, _ = a.Store.DB.Exec(`UPDATE share_links SET visit_count=visit_count+1 WHERE id=?`, id)
	// issue share-scoped JWT bound to tenant and node
	claims := authutil.Claims{
		UserID:      "share:" + id,
		TenantID:    tenantID,
		Email:       "share@link",
		ShareMode:   true,
		SharePerm:   perm,
		ShareID:     id,
		ShareNodeID: nodeID,
	}
	tok, err := authutil.IssueShareJWT(a.Cfg.JWTSecret, claims, 2*time.Hour)
	if err != nil {
		writeErr(w, 500, "token error")
		return
	}
	a.audit(tenantID, claims.UserID, "share.access", "share", id, nodeID)
	writeJSON(w, 200, map[string]any{
		"token": tok, "node_id": nodeID, "permission": perm, "allow_download": allow == 1,
	})
}

func (a *App) handleListRevisions(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	perm, _, err := a.effectivePerm(c.TenantID, c.UserID, id, a.shareCtx(c))
	if err != nil || !perm.Allows(PermView) {
		writeErr(w, 403, "forbidden")
		return
	}
	rows, err := a.Store.DB.Query(`SELECT id,version_no,editor_id,message,source,created_at,blob_key FROM revisions WHERE node_id=? ORDER BY version_no DESC`, id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var rid, editor, msg, source, created, blob string
		var ver int
		_ = rows.Scan(&rid, &ver, &editor, &msg, &source, &created, &blob)
		items = append(items, map[string]any{"id": rid, "version_no": ver, "editor_id": editor, "message": msg, "source": source, "created_at": created, "blob_key": blob})
	}
	if items == nil {
		items = []map[string]any{}
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (a *App) handleRestoreRevision(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	revID := chiURLParam(r, "revID")
	perm, _, err := a.effectivePerm(c.TenantID, c.UserID, id, nil)
	if err != nil || !perm.Allows(PermEdit) {
		writeErr(w, 403, "forbidden")
		return
	}
	var blob string
	var ver int
	err = a.Store.DB.QueryRow(`SELECT blob_key,version_no FROM revisions WHERE id=? AND node_id=?`, revID, id).Scan(&blob, &ver)
	if err != nil {
		writeErr(w, 404, "revision not found")
		return
	}
	var maxVer int
	_ = a.Store.DB.QueryRow(`SELECT COALESCE(MAX(version_no),0) FROM revisions WHERE node_id=?`, id).Scan(&maxVer)
	newRev := uuid.NewString()
	now := store.Now()
	st, _ := os.Stat(a.Store.BlobPath(blob))
	size := int64(0)
	if st != nil {
		size = st.Size()
	}
	tx, _ := a.Store.DB.Begin()
	defer tx.Rollback()
	_, _ = tx.Exec(`INSERT INTO revisions(id,tenant_id,node_id,blob_key,version_no,editor_id,message,source,created_at)
		VALUES(?,?,?,?,?,?,?,?,?)`, newRev, c.TenantID, id, blob, maxVer+1, c.UserID, "restore from "+revID, "restore", now)
	_, _ = tx.Exec(`UPDATE nodes SET current_revision_id=?, content_hash=?, size=?, updated_at=?, updated_by=? WHERE id=?`,
		newRev, blob, size, now, c.UserID, id)
	// bump office sessions
	_, _ = tx.Exec(`UPDATE office_edit_sessions SET version_key=? WHERE node_id=?`, uuid.NewString(), id)
	_ = tx.Commit()
	a.audit(c.TenantID, c.UserID, "version.restore", "node", id, revID)
	writeJSON(w, 200, map[string]any{"revision_id": newRev, "force_reload": true})
}

func (a *App) handleRevisionDownload(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	revID := chiURLParam(r, "revID")
	perm, allowDL, err := a.effectivePerm(c.TenantID, c.UserID, id, a.shareCtx(c))
	if err != nil || !perm.Allows(PermView) || !allowDL {
		writeErr(w, 403, "forbidden")
		return
	}
	var blob, name string
	var ver int
	err = a.Store.DB.QueryRow(`SELECT r.blob_key,r.version_no,n.name FROM revisions r JOIN nodes n ON n.id=r.node_id WHERE r.id=? AND r.node_id=?`, revID, id).
		Scan(&blob, &ver, &name)
	if err != nil || blob == "" {
		writeErr(w, 404, "revision not found")
		return
	}
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	dlName := fmt.Sprintf("%s_v%d%s", base, ver, ext)
	writeJSON(w, 200, map[string]any{
		"url":         a.signBlobURL(blob, dlName, 10*time.Minute),
		"name":        dlName,
		"version_no":  ver,
		"revision_id": revID,
	})
}
