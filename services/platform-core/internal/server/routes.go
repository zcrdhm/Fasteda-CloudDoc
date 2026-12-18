package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

func (a *App) routes() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID, middleware.RealIP, middleware.Logger, middleware.Recoverer, a.securityHeadersMiddleware)

	r.Get("/healthz", a.handleHealth)
	r.Get("/brand/mark.png", handleBrandMark)
	r.Get("/favicon.ico", handleBrandMark)
	r.Get("/favicon.png", handleBrandMark)
	r.Get("/api/v1/health", a.handleHealth)

	r.Get("/api/v1/setup/status", a.handleSetupStatus)
	r.Post("/api/v1/setup/init", a.handleSetupInit)

	r.Post("/api/v1/auth/register", a.handleRegister)
	r.Post("/api/v1/auth/login", a.handleLogin)
	r.Post("/api/v1/auth/login/directory", a.handleDirectoryLogin)
	r.Get("/api/v1/auth/connectors", a.handlePublicConnectors)

	r.Get("/api/v1/shares/{token}", a.handleShareMeta)
	r.Post("/api/v1/shares/{token}/open", a.handleShareOpen)
	r.Get("/share/{token}", a.handleShareLanding)

	r.Get("/api/v1/client/info", a.handleClientInfo)
	r.Get("/downloads/{file}", a.handleClientDownload)
	r.Post("/api/v1/client/pair/redeem", a.handleClientPairRedeem)
	r.Get("/api/v1/client/install.sh", a.handleClientInstallSh)

	r.Get("/api/v1/blobs/{hash}", a.handleGetBlob)
	r.Put("/api/v1/uploads/{uploadID}/blob", a.handlePutBlob)
	r.Patch("/api/v1/uploads/{uploadID}/chunk", a.handleUploadChunk)
	r.Get("/api/v1/uploads/{uploadID}/status", a.handleUploadStatus)

	r.Post("/api/v1/office/callback", a.handleOfficeCallback)
	r.Get("/api/v1/office/files/{id}", a.handleOfficeFile)
	r.Get("/wopi/files/{id}", a.handleWopiCheckFileInfo)
	r.Get("/wopi/files/{id}/contents", a.handleWopiGetFile)
	r.Post("/wopi/files/{id}/contents", a.handleWopiPutFile)

	r.Group(func(r chi.Router) {
		r.Use(a.authMiddleware)
		r.Get("/api/v1/me", a.handleMe)
		r.Patch("/api/v1/me", a.handleUpdateMe)
		r.Post("/api/v1/auth/logout", a.handleLogout)
		r.Get("/api/v1/me/sessions", a.handleListMySessions)
		r.Post("/api/v1/me/sessions/revoke-others", a.handleRevokeOtherSessions)
		r.Delete("/api/v1/me/sessions/{id}", a.handleRevokeMySession)
		r.Get("/api/v1/notifications", a.handleListNotifications)
		r.Post("/api/v1/notifications/read", a.handleMarkNotificationsRead)
		r.Get("/api/v1/workspaces", a.handleListWorkspaces)
		r.Post("/api/v1/workspaces", a.handleCreateWorkspace)
		r.Patch("/api/v1/workspaces/{wsID}", a.handleUpdateWorkspace)
		r.Get("/api/v1/workspaces/{wsID}/members", a.handleListWorkspaceMembers)
		r.Post("/api/v1/workspaces/{wsID}/members", a.handleInviteMember)
		r.Post("/api/v1/workspaces/{wsID}/members/batch", a.handleBatchMembers)
		r.Get("/api/v1/admin/workspaces/{wsID}/org-grants", a.handleListOrgGrants)
		r.Put("/api/v1/admin/workspaces/{wsID}/org-grants", a.handlePutOrgGrant)
		r.Delete("/api/v1/admin/workspaces/{wsID}/org-grants/{orgID}", a.handleDeleteOrgGrant)
		r.Delete("/api/v1/workspaces/{wsID}/members/{userID}", a.handleRemoveWorkspaceMember)
		r.Get("/api/v1/policies", a.handleGetPolicies)
		r.Put("/api/v1/policies", a.handleUpdatePolicies)
		r.Get("/api/v1/admin/server-settings", a.handleGetServerSettings)
		r.Put("/api/v1/admin/server-settings", a.handlePutServerSettings)
		r.Get("/api/v1/admin/users", a.handleListTenantUsers)
		r.Post("/api/v1/admin/users", a.handleAdminCreateUser)
		r.Patch("/api/v1/admin/users/{userID}", a.handleAdminUpdateUser)
		r.Put("/api/v1/admin/users/{userID}/orgs", a.handleSetUserOrg)
		r.Get("/api/v1/admin/storage", a.handleListStorage)
		r.Post("/api/v1/admin/storage", a.handleCreateStorage)
		r.Put("/api/v1/admin/storage/{id}", a.handleUpdateStorage)
		r.Delete("/api/v1/admin/storage/{id}", a.handleDeleteStorage)
		r.Post("/api/v1/admin/storage/{id}/check", a.handleCheckStorage)
		r.Get("/api/v1/admin/directory-accounts", a.handleListDirectoryAccounts)
		r.Post("/api/v1/admin/directory-accounts/batch", a.handleDirectoryAccountsBatch)
		r.Get("/api/v1/admin/quotas", a.handleAdminQuotas)
		r.Get("/api/v1/admin/workspaces", a.handleAdminListWorkspaces)
		r.Get("/api/v1/admin/workspaces/{wsID}/watermark", a.handleAdminGetWatermark)
		r.Put("/api/v1/admin/workspaces/{wsID}/watermark", a.handleAdminPutWatermark)
		r.Get("/api/v1/admin/org-units", a.handleListOrgUnits)
		r.Post("/api/v1/admin/org-units", a.handleCreateOrgUnit)
		r.Patch("/api/v1/admin/org-units/{orgID}", a.handleUpdateOrgUnit)
		r.Delete("/api/v1/admin/org-units/{orgID}", a.handleDeleteOrgUnit)
		r.Get("/api/v1/admin/org-units/{orgID}/members", a.handleOrgUnitMembers)
		r.Post("/api/v1/admin/org-units/{orgID}/members/batch", a.handleOrgUnitMembersBatch)
		r.Get("/api/v1/users/search", a.handleSearchUsers)
		r.Get("/api/v1/recents", a.handleListRecents)
		r.Get("/api/v1/favorites", a.handleListFavorites)
		r.Get("/api/v1/shared-with-me", a.handleSharedWithMe)
		r.Get("/api/v1/search", a.handleGlobalSearch)
		r.Get("/api/v1/nav-counts", a.handleNavCounts)
		r.Post("/api/v1/trash/empty", a.handleEmptyTrash)
		r.Get("/api/v1/nodes/{id}/activity", a.handleNodeActivity)
		r.Get("/api/v1/nodes/{id}", a.handleNodeMeta)
		r.Get("/api/v1/nodes/{id}/children", a.handleListChildren)
		r.Post("/api/v1/nodes/{id}/mkdir", a.handleMkdir)
		r.Post("/api/v1/nodes/{id}/create-doc", a.handleCreateDoc)
		r.Post("/api/v1/nodes/{id}/favorite", a.handleAddFavorite)
		r.Delete("/api/v1/nodes/{id}/favorite", a.handleRemoveFavorite)
		r.Get("/api/v1/nodes/{id}/acl", a.handleGetACL)
		r.Delete("/api/v1/nodes/{id}/acl/{entryID}", a.handleDeleteACLEntry)
		r.Post("/api/v1/nodes/{id}/uploads", a.handleInitUpload)
		r.Post("/api/v1/uploads/{uploadID}/complete", a.handleCompleteUpload)
		r.Post("/api/v1/nodes/{id}/dedupe/challenge", a.handleDedupeChallenge)
		r.Post("/api/v1/nodes/{id}/dedupe/verify", a.handleDedupeVerify)
		r.Get("/api/v1/nodes/{id}/download", a.handleDownload)
		r.Get("/api/v1/nodes/{id}/preview", a.handlePreview)
		r.Get("/api/v1/nodes/{id}/pdf/pages/{page}", a.handlePDFPage)
		r.Post("/api/v1/nodes/batch/move", a.handleBatchMove)
		r.Post("/api/v1/nodes/batch/trash", a.handleBatchTrash)
		r.Post("/api/v1/nodes/batch/purge", a.handleBatchPurge)
		r.Post("/api/v1/nodes/batch/zip", a.handleBatchZip)
		r.Post("/api/v1/nodes/batch/restore", a.handleBatchRestore)
		r.Post("/api/v1/nodes/{id}/trash", a.handleTrash)
		r.Post("/api/v1/nodes/{id}/move", a.handleMove)
		r.Post("/api/v1/nodes/{id}/rename", a.handleRename)
		r.Post("/api/v1/nodes/{id}/copy", a.handleCopyNode)
		r.Post("/api/v1/nodes/{id}/restore", a.handleRestoreTrash)
		r.Delete("/api/v1/nodes/{id}/purge", a.handlePurgeNode)
		r.Get("/api/v1/trash", a.handleListTrash)
		r.Get("/api/v1/workspaces/{wsID}/search", a.handleWorkspaceSearch)
		r.Get("/api/v1/workspaces/{wsID}/stamp", a.handleWorkspaceStamp)
		r.Put("/api/v1/nodes/{id}/acl", a.handleSetACL)
		r.Get("/api/v1/shares", a.handleListShares)
		r.Post("/api/v1/nodes/{id}/shares", a.handleCreateShare)
		r.Post("/api/v1/shares/id/{shareID}/revoke", a.handleRevokeShare)
		r.Patch("/api/v1/shares/id/{shareID}", a.handleUpdateShare)
		r.Get("/api/v1/nodes/{id}/revisions", a.handleListRevisions)
		r.Get("/api/v1/nodes/{id}/revisions/{revID}/download", a.handleRevisionDownload)
		r.Post("/api/v1/nodes/{id}/revisions/{revID}/restore", a.handleRestoreRevision)
		r.Post("/api/v1/nodes/{id}/office/session", a.handleOfficeSession)
		r.Put("/api/v1/nodes/{id}/office/content", a.handleOfficeContentPut)
		r.Post("/api/v1/nodes/{id}/office/presence", a.handleOfficePresence)
		r.Get("/api/v1/nodes/{id}/text", a.handleTextGet)
		r.Put("/api/v1/nodes/{id}/text", a.handleTextPut)
		r.Get("/api/v1/nodes/{id}/sheet", a.handleSheetGet)
		r.Put("/api/v1/nodes/{id}/sheet", a.handleSheetPut)
		r.Get("/api/v1/directory-connectors", a.handleListConnectors)
		r.Post("/api/v1/directory-connectors", a.handleCreateConnector)
		r.Post("/api/v1/directory-connectors/test", a.handleTestConnector)
		r.Put("/api/v1/directory-connectors/{id}", a.handleUpdateConnector)
		r.Delete("/api/v1/directory-connectors/{id}", a.handleDeleteConnector)
		r.Post("/api/v1/directory-connectors/{id}/sync", a.handleSyncConnector)
		r.Post("/api/v1/directory-connectors/{id}/import", a.handleImportConnectorUsers)
		r.Get("/api/v1/directory/bindings", a.handleListMyBindings)
		r.Post("/api/v1/directory/bind", a.handleDirectoryBind)
		r.Post("/api/v1/directory/unbind", a.handleDirectoryUnbind)
		r.Get("/api/v1/audit", a.handleAuditList)
		r.Post("/api/v1/client/pair", a.handleClientPair)
		r.Get("/api/v1/client/package", a.handleClientPackage)
		r.Get("/api/v1/client/devices", a.handleClientDevices)
		r.Get("/api/v1/api-tokens", a.handleListAPITokens)
		r.Post("/api/v1/api-tokens", a.handleCreateAPIToken)
		r.Delete("/api/v1/api-tokens/{tokenID}", a.handleRevokeAPIToken)
		r.Post("/api/v1/api-tokens/{tokenID}/revoke", a.handleRevokeAPIToken)
		r.Get("/api/v1/yjs/{docID}", a.handleYjsGet)
		r.Put("/api/v1/yjs/{docID}", a.handleYjsPut)
		r.Get("/api/v1/quota", a.handleQuota)
	})

	candidates := []string{
		filepath.Join(a.Cfg.DataDir, "web"),
		"apps/web/dist",
		filepath.Join("..", "..", "apps", "web", "dist"),
		filepath.Join(filepath.Dir(a.Cfg.DataDir), "apps", "web", "dist"),
	}
	webDir := ""
	for _, c := range candidates {
		if st, err := os.Stat(filepath.Join(c, "index.html")); err == nil && !st.IsDir() {
			webDir = c
			break
		}
	}
	r.Get("/office-builtin/{id}", a.handleBuiltinEditorPage)
	r.Get("/office/{id}", a.handleOnlyOfficeEditorPage)
	r.Get("/office-web/{id}", a.handleWebOfficeEditorPage)
	r.Get("/office-wasm/{id}", a.handleWasmOfficeEditorPage)
	r.Get("/office-runtime/*", a.handleOfficeRuntime)
	r.Get("/office-collabora/{id}", a.handleCollaboraEditorPage)
	if webDir != "" {
		fileServer := http.FileServer(http.Dir(webDir))
		r.Get("/*", func(w http.ResponseWriter, req *http.Request) {
			if strings.HasPrefix(req.URL.Path, "/api/") || strings.HasPrefix(req.URL.Path, "/healthz") || strings.HasPrefix(req.URL.Path, "/brand/") || strings.HasPrefix(req.URL.Path, "/office-builtin/") || strings.HasPrefix(req.URL.Path, "/office-web/") || strings.HasPrefix(req.URL.Path, "/office-wasm/") || strings.HasPrefix(req.URL.Path, "/office-runtime/") || strings.HasPrefix(req.URL.Path, "/office/") || strings.HasPrefix(req.URL.Path, "/office-collabora/") || strings.HasPrefix(req.URL.Path, "/share/") || strings.HasPrefix(req.URL.Path, "/wopi/") {
				http.NotFound(w, req)
				return
			}
			p := filepath.Join(webDir, filepath.Clean(req.URL.Path))
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				fileServer.ServeHTTP(w, req)
				return
			}
			http.ServeFile(w, req, filepath.Join(webDir, "index.html"))
		})
	} else {
		r.Get("/", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><html><body><h1>Fasteda Drive API</h1><p>Web UI not built.</p></body></html>`))
		})
	}
	return r
}

func (a *App) handleOnlyOfficeEditorPage(w http.ResponseWriter, r *http.Request) {
	id := chiURLParam(r, "id")
	sess := r.URL.Query().Get("session")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Fasteda Drive · OnlyOffice</title>
<style>
html,body{height:100%;margin:0;background:#1e1e1e;color:#eee;font-family:system-ui,sans-serif}
#bar{height:44px;display:flex;align-items:center;justify-content:space-between;padding:0 12px;background:#111;border-bottom:1px solid #333}
#bar a{color:#9fdfc7;text-decoration:none;font-size:14px}
#placeholder{height:calc(100% - 44px)}
#error{padding:24px;max-width:560px;margin:40px auto;background:#2a2a2a;border-radius:8px;line-height:1.5}
</style></head><body>
<div id="bar"><strong>Fasteda Drive</strong><a href="/">返回空间</a></div>
<div id="placeholder"></div>
<div id="error" style="display:none"></div>
<script>
const nodeId=` + "`" + id + "`" + `;
const sessionQ=` + "`" + sess + "`" + `;
const shareTok=(function(){ const q=new URLSearchParams(location.search).get('share_token'); if(q) return q; const h=(location.hash||'').replace(/^#/,''); return new URLSearchParams(h).get('share_token')||''; })();
function showErr(msg){ document.getElementById('placeholder').style.display='none'; const e=document.getElementById('error'); e.style.display='block'; e.textContent=msg; }
async function main(){
  const headers={'Content-Type':'application/json'};
  if(shareTok) headers['Authorization']='Bearer '+shareTok;
  const s=await fetch('/api/v1/nodes/'+nodeId+'/office/session',{method:'POST',credentials:'same-origin',headers,body:'{}'});
  const sj=await s.json();
  if(!s.ok){ showErr(sj.error||'无法创建编辑会话'); return; }
  if(sj.editor_mode!=='document_server' || !sj.onlyoffice){ showErr(sj.message||'OnlyOffice 未就绪'); return; }
  document.title='Fasteda Drive · '+(sj.filename||'文档');
  const scriptUrl=sj.onlyoffice.script_url;
  await new Promise((resolve,reject)=>{
    const sc=document.createElement('script'); sc.src=scriptUrl; sc.onload=resolve; sc.onerror=()=>reject(new Error('无法加载 DocsAPI: '+scriptUrl)); document.head.appendChild(sc);
  }).catch(err=>showErr(err.message));
  if(!window.DocsAPI){ showErr('DocsAPI 未加载，请确认 Document Server 已启动'); return; }
  new DocsAPI.DocEditor('placeholder', sj.onlyoffice.config);
}
main();
</script></body></html>`))
}
