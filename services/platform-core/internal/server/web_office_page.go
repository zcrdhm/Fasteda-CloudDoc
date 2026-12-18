package server

import "net/http"

func (a *App) handleWebOfficeEditorPage(w http.ResponseWriter, r *http.Request) {
	id := chiURLParam(r, "id")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<link rel="icon" type="image/png" href="/brand/mark.png">
<title>Fasteda Drive · 表格</title>
<style>
html,body{height:100%;margin:0;font-family:system-ui,PingFang SC,sans-serif;background:#e8efe9;color:#12201a}
#bar{height:48px;display:flex;gap:8px;align-items:center;padding:0 12px;background:#fff;border-bottom:1px solid #cfdad2}
#bar strong{margin-right:auto;font-size:15px}
button,a.btn{font:inherit;border:1px solid #a8b9ae;background:#fff;border-radius:8px;padding:6px 12px;cursor:pointer;text-decoration:none;color:inherit}
button.primary{background:#0b6b52;border-color:#0b6b52;color:#fff}
#wrap{height:calc(100% - 48px);overflow:auto;padding:12px}
table{border-collapse:collapse;background:#fff}
td{border:1px solid #cfdad2;padding:6px 8px;min-width:72px;empty-cells:show}
td[contenteditable]:focus{outline:2px solid #0b6b52;outline-offset:-2px}
#status{font-size:12px;color:#6b7c72}
</style></head><body>
<div id="bar"><strong id="title">表格</strong><span id="status">加载中…</span>
<a class="btn" href="/">返回</a><button class="primary" id="save" type="button">保存版本</button></div>
<div id="wrap"><div id="grid"></div></div>
<script>
const nodeId=` + "`" + id + "`" + `;
const shareTok=(function(){ const q=new URLSearchParams(location.search).get('share_token'); if(q) return q; const h=(location.hash||'').replace(/^#/,''); return new URLSearchParams(h).get('share_token')||''; })();
function authHeaders(extra){ const h=Object.assign({},extra||{}); if(shareTok) h['Authorization']='Bearer '+shareTok; return h; }
let sheetName='Sheet1', canEdit=true;
function esc(s){return String(s??'').replace(/[&<>]/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;'}[c]));}
function render(rows){
  let html='<table><tbody>';
  rows.forEach((row,r)=>{
    html+='<tr>';
    row.forEach((v,c)=>{ html+='<td'+(canEdit?' contenteditable="true"':'')+' data-r="'+r+'" data-c="'+c+'">'+esc(v)+'</td>'; });
    html+='</tr>';
  });
  html+='</tbody></table>'; grid.innerHTML=html;
}
function collect(){
  const tds=[...grid.querySelectorAll('td')]; let maxR=0,maxC=0; const map={};
  tds.forEach(td=>{const r=+td.dataset.r,c=+td.dataset.c; maxR=Math.max(maxR,r); maxC=Math.max(maxC,c); map[r+','+c]=td.innerText;});
  const rows=[]; for(let r=0;r<=maxR;r++){const row=[]; for(let c=0;c<=maxC;c++) row.push(map[r+','+c]||''); rows.push(row);} return rows;
}
async function boot(){
  const r=await fetch('/api/v1/nodes/'+nodeId+'/sheet',{credentials:'same-origin',headers:authHeaders()});
  const j=await r.json();
  if(!r.ok){ status.textContent=j.error||'加载失败'; return; }
  title.textContent=j.name; sheetName=j.sheet; canEdit=!!j.can_edit; render(j.rows||[]);
  status.textContent='工作表 '+sheetName+(canEdit?' · 可编辑':' · 只读');
  if(!canEdit) save.disabled=true;
}
save.onclick=async()=>{
  status.textContent='保存中…';
  const r=await fetch('/api/v1/nodes/'+nodeId+'/sheet',{method:'PUT',credentials:'same-origin',headers:authHeaders({'Content-Type':'application/json'}),body:JSON.stringify({sheet:sheetName,rows:collect()})});
  const j=await r.json();
  status.textContent=r.ok?('已保存 '+(j.revision_id||'')): (j.error||'失败');
};
boot();
</script></body></html>`))
}
