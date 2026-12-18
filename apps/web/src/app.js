    let rootId = '', currentId = '', selectedFile = null;
    let stack = []; // {id, name}
    let authMode = 'account';
    let busy = false;
    let itemsById = {};
    let ctxTarget = null;
    let isAdmin = false;
    let isDirectoryUser = false;
    let shareTargetId = null;
    let selectedIds = new Set();
    let lastClickedId = null;
    let dragNodeIds = [];
    let workspaces = [];
    let currentWs = null;
    let currentWsRole = 'owner';
    let canWrite = true;
    let adminMemberWsId = '';
    let watermarkPolicy = null;

    function setAuthMode(mode) {
      authMode = mode;
      const account = mode === 'account';
      tabAccount.classList.toggle('active', account);
      tabDir.classList.toggle('active', !account);
      tabAccount.setAttribute('aria-selected', account ? 'true' : 'false');
      tabDir.setAttribute('aria-selected', account ? 'false' : 'true');
      accountPane.classList.toggle('hidden', !account);
      dirPane.classList.toggle('hidden', account);
      loginTitle.textContent = account ? '欢迎回来' : '企业目录登录';
      loginSub.textContent = account ? '使用账号进入你的空间' : '使用已绑定的 AD / IPA 账号';
      clearLoginError();
      if (!account) loadLoginConnectors();
    }

    async function loadLoginConnectors() {
      const sel = document.getElementById('connId');
      if (!sel) return;
      const prev = sel.value;
      try {
        const res = await fetch('/api/v1/auth/connectors', {credentials:'same-origin'});
        const data = await res.json().catch(()=>({}));
        const items = Array.isArray(data.items) ? data.items : [];
        sel.innerHTML = '<option value="">请选择企业目录</option>' + items.map(c =>
          `<option value="${esc(c.id)}">${esc(c.label)} · ${esc(c.short_id)}</option>`).join('');
        if (prev && items.some(c => c.id === prev)) sel.value = prev;
        else if (items.length) sel.value = items[0].id;
        if (!items.length) showLoginError('尚未配置企业目录，请使用账号登录');
      } catch (e) {
        showLoginError('无法加载企业目录列表：' + e.message);
      }
    }

    function showLoginError(msg) {
      loginError.textContent = msg;
      loginError.classList.add('show');
    }
    function clearLoginError() {
      loginError.textContent = '';
      loginError.classList.remove('show');
    }

    function setBusy(on) {
      busy = on;
      const btnSetup = document.getElementById('btnSetup');
      [btnLogin, btnRegister, btnDirLogin, btnSetup].forEach(b => { if (b) b.disabled = on; });
      if (btnLogin) btnLogin.textContent = on && authMode === 'account' ? '登录中…' : '登录';
      if (btnDirLogin) btnDirLogin.textContent = on && authMode === 'directory' ? '验证中…' : '目录登录';
      if (btnSetup) btnSetup.textContent = on && authMode === 'setup' ? '初始化中…' : '完成初始化并登录';
    }

    function applySetupMode(on, defaultEmail) {
      const sp = document.getElementById('setupPane');
      const tabs = document.getElementById('authTabs');
      if (!sp) return;
      if (on) {
        authMode = 'setup';
        loginTitle.textContent = '初始化 Fasteda Drive';
        loginSub.textContent = '首次运行，请设置系统管理员账号和密码';
        if (tabs) tabs.classList.add('hidden');
        accountPane.classList.add('hidden');
        dirPane.classList.add('hidden');
        sp.classList.remove('hidden');
        const se = document.getElementById('setupEmail');
        if (se && !se.value) se.value = defaultEmail || 'admin@fasteda.local';
      } else {
        loginTitle.textContent = '欢迎回来';
        loginSub.textContent = '使用账号进入你的空间';
        if (tabs) tabs.classList.remove('hidden');
        sp.classList.add('hidden');
        setAuthMode('account');
      }
    }

    async function checkSetupStatus() {
      try {
        const res = await fetch('/api/v1/setup/status', { credentials: 'same-origin' });
        if (!res.ok) return;
        const d = await res.json();
        if (d && d.needs_setup) {
          applySetupMode(true, d.default_email);
        }
      } catch (_) {}
    }

    async function doSetupInit() {
      clearLoginError();
      const org = (document.getElementById('setupOrg').value || '').trim() || 'Default';
      const em = (document.getElementById('setupEmail').value || '').trim();
      const name = (document.getElementById('setupName').value || '').trim() || 'Administrator';
      const pw = document.getElementById('setupPass').value || '';
      const pw2 = document.getElementById('setupPass2').value || '';
      if (!em || !em.includes('@')) return showLoginError('请输入有效的管理员邮箱');
      if (pw.length < 8) return showLoginError('管理员密码至少需要 8 位');
      if (pw !== pw2) return showLoginError('两次输入的密码不一致');
      setBusy(true);
      try {
        await api('/api/v1/setup/init', {
          method: 'POST',
          body: JSON.stringify({ email: em, display_name: name, password: pw, org_name: org, remember: true })
        });
        applySetupMode(false);
        await boot();
        toast('初始化完成，欢迎使用 Fasteda Drive');
      } catch (e) {
        if (e.status === 409) {
          applySetupMode(false);
          showLoginError('系统已完成初始化，请直接登录');
        } else {
          showLoginError(e.message || '初始化失败');
        }
      } finally { setBusy(false); }
    }

    async function api(path, opts={}) {
      const headers = Object.assign({'Content-Type':'application/json'}, opts.headers||{});
      const res = await fetch(path, Object.assign({credentials:'same-origin'}, opts, {headers}));
      const text = await res.text();
      let data; try { data = JSON.parse(text); } catch { data = {raw:text}; }
      if (!res.ok) {
        const err = new Error(data.error || ('请求失败 (' + res.status + ')'));
        err.status = res.status; err.data = data;
        throw err;
      }
      return data;
    }

    function toast(msg, ok=true) {
      const el = document.getElementById('toast');
      el.textContent = msg;
      el.classList.toggle('bad', !ok);
      el.classList.add('show');
      clearTimeout(el._t);
      el._t = setTimeout(() => el.classList.remove('show'), 3200);
    }

    let dlgResolver = null;
    function showDialog({ title, message, mode='alert', defaultValue='', okText='确定', cancelText='取消', danger=false }) {
      return new Promise((resolve) => {
        dlgResolver = resolve;
        dlgTitle.textContent = title || (mode === 'confirm' ? '请确认' : mode === 'prompt' ? '请输入' : '提示');
        dlgMsg.textContent = message || '';
        dlgFieldWrap.classList.toggle('hidden', mode !== 'prompt');
        dlgCancel.style.display = mode === 'alert' ? 'none' : '';
        dlgCancel.textContent = cancelText;
        dlgOk.textContent = okText;
        dlgOk.className = 'btn ' + (danger ? 'btn-danger' : 'btn-primary');
        if (mode === 'prompt') {
          dlgInput.value = defaultValue || '';
          setTimeout(() => { dlgInput.focus(); dlgInput.select(); }, 30);
        } else {
          setTimeout(() => dlgOk.focus(), 30);
        }
        appDialog.classList.add('show');
      });
    }
    function closeDialog(result) {
      appDialog.classList.remove('show');
      const r = dlgResolver; dlgResolver = null;
      if (r) r(result);
    }
    dlgOk.onclick = () => {
      const mode = !dlgFieldWrap.classList.contains('hidden') ? 'prompt' : (dlgCancel.style.display === 'none' ? 'alert' : 'confirm');
      if (mode === 'prompt') closeDialog(dlgInput.value);
      else if (mode === 'alert') closeDialog(true);
      else closeDialog(true);
    };
    dlgCancel.onclick = () => closeDialog(false);
    appDialog.addEventListener('click', (e) => { if (e.target === appDialog) closeDialog(false); });
    document.addEventListener('keydown', (e) => {
      if (!appDialog.classList.contains('show')) return;
      if (e.key === 'Escape') { e.preventDefault(); closeDialog(false); }
      if (e.key === 'Enter' && !e.isComposing) {
        if (document.activeElement && document.activeElement.tagName === 'TEXTAREA') return;
        e.preventDefault(); dlgOk.click();
      }
    });
    function showAlert(message, title='提示') { return showDialog({ title, message, mode:'alert', okText:'知道了' }); }
    function showConfirm(message, title='请确认', opts={}) {
      return showDialog({ title, message, mode:'confirm', okText: opts.okText||'确定', cancelText: opts.cancelText||'取消', danger: !!opts.danger });
    }
    function showPrompt(message, defaultValue='', title='请输入') {
      return showDialog({ title, message, mode:'prompt', defaultValue, okText:'确定' }).then(v => {
        if (v === false || v === null) return null;
        return String(v);
      });
    }

    let transferItems = [];
    function showTransfer(){ transferPanel.classList.add('show'); renderTransfer(); }
    function hideTransfer(){ transferPanel.classList.remove('show'); }
    function renderTransfer() {
      if (!transferItems.length) {
        transferList.innerHTML = '<div class="empty" style="padding:1rem">暂无传输任务</div>';
        return;
      }
      transferList.innerHTML = transferItems.map((t,i) => {
        const cls = t.status==='error'?'err':(t.status==='done'?'ok':'');
        const meta = t.status==='done' ? (t.error||'完成') : (t.status==='error' ? (t.error||'失败') : (Math.round(t.progress||0)+'%'));
        return `<div class="transfer-item ${cls}"><div class="tname">${esc(t.name)}</div><div class="tmeta">${meta}</div>
          <div class="tprog"><i style="width:${Math.min(100,t.progress||0)}%"></i></div></div>`;
      }).join('');
    }
    function clearTransferDone() {
      transferItems = transferItems.filter(t => t.status !== 'done' && t.status !== 'error');
      renderTransfer();
      if (!transferItems.length) hideTransfer();
    }
    function addTransfer(name) {
      const item = { id: 't'+Date.now()+Math.random(), name, progress:0, status:'uploading' };
      transferItems.unshift(item);
      showTransfer(); renderTransfer();
      return item;
    }
    function updateTransfer(item, progress, status, error) {
      if (!item) return;
      if (progress != null) item.progress = progress;
      if (status) item.status = status;
      if (error) item.error = error;
      renderTransfer();
    }



    function fmtSize(n) {
      n = Number(n) || 0;
      if (n < 1024) return n + ' B';
      if (n < 1048576) return (n/1024).toFixed(1) + ' KB';
      if (n < 1073741824) return (n/1048576).toFixed(1) + ' MB';
      if (n < 1099511627776) {
        const g = n / 1073741824;
        return (Number.isInteger(g) ? String(g) : g.toFixed(2).replace(/\.?0+$/, '')) + ' GB';
      }
      const t = n / 1099511627776;
      return (Number.isInteger(t) ? String(t) : t.toFixed(2).replace(/\.?0+$/, '')) + ' TB';
    }

    async function doLogin() {
      clearLoginError();
      if (!email.value.trim() || !password.value) return showLoginError('请输入邮箱和密码');
      setBusy(true);
      try {
        const tf = document.getElementById('tenantField');
        const ts = document.getElementById('loginTenant');
        const payload = {email:email.value.trim(), password:password.value, remember: !!(document.getElementById('keepLogin') && document.getElementById('keepLogin').checked)};
        if (tf && !tf.classList.contains('hidden') && ts && ts.value) {
          payload.tenant_id = ts.value;
        }
        const res = await fetch('/api/v1/auth/login', {
          method:'POST',
          credentials:'same-origin',
          headers:{'Content-Type':'application/json'},
          body: JSON.stringify(payload)
        });
        const data = await res.json().catch(()=>({}));
        if (!res.ok) {
          if (res.status === 409 && Array.isArray(data.tenants) && data.tenants.length && tf && ts) {
            ts.innerHTML = data.tenants.map(t => `<option value="${esc(t.id)}">${esc(t.name || t.id)}</option>`).join('');
            tf.classList.remove('hidden');
            showLoginError('该邮箱属于多个组织，请选择组织后再次点击登录');
            return;
          }
          throw new Error(data.error || ('HTTP ' + res.status));
        }
        if (tf) tf.classList.add('hidden');
        await boot();
      } catch (e) {
        showLoginError(e.message === 'invalid credentials' ? '邮箱或密码不正确' : e.message);
      } finally { setBusy(false); }
    }

    async function doRegister() {
      clearLoginError();
      if (!email.value.trim() || !password.value) return showLoginError('请输入邮箱和密码');
      if (password.value.length < 6) return showLoginError('密码至少 6 位');
      setBusy(true);
      try {
        await api('/api/v1/auth/register', {method:'POST', body: JSON.stringify({email:email.value.trim(), password:password.value, display_name:email.value.trim()})});
        await boot();
      } catch (e) {
        showLoginError(e.message === 'email exists' ? '该邮箱已注册，请直接登录' : e.message);
      } finally { setBusy(false); }
    }

    async function dirLogin() {
      clearLoginError();
      if (!connId.value.trim() || !dirUser.value.trim() || !dirPass.value) {
        return showLoginError('请填写连接器、用户名与密码');
      }
      setBusy(true);
      try {
        await api('/api/v1/auth/login/directory', {method:'POST', body: JSON.stringify({connector_id:connId.value.trim(), username:dirUser.value.trim(), password:dirPass.value, remember: !!(document.getElementById('keepLoginDir') && document.getElementById('keepLoginDir').checked)})});
        await boot();
      } catch (e) {
        showLoginError(e.message === 'invalid credentials' ? '目录认证失败，请确认已绑定且密码正确' : e.message);
      } finally { setBusy(false); }
    }

    async function logout(){
      try { await api('/api/v1/auth/logout', {method:'POST', body:'{}'}); } catch(_){}
      try { sessionStorage.removeItem('fasteda_route'); } catch(_){}
      history.replaceState(null, '', location.pathname);
      location.reload();
    }

    function kindLabel(k) {
      if (k === 'personal') return '我的文件';
      if (k === 'company') return '企业公共库';
      if (k === 'team') return '团队空间';
      return k || '';
    }
    function roleCanWrite(role) {
      return role === 'owner' || role === 'admin' || role === 'editor' || role === 'member';
    }
    function applyWorkspace(ws) {
      if (!ws) return;
      currentWs = ws;
      currentWsRole = ws.role || 'viewer';
      canWrite = roleCanWrite(currentWsRole);
      rootId = ws.root_id;
      currentId = rootId;
      stack = [{ id: rootId, name: ws.name || kindLabel(ws.kind) }];
      clearSelection();
      renderSpaceList();
      syncWriteUI();
      refreshQuota();
      refreshNavBadges();
    }
    function renderSpaceList() {
      const el = document.getElementById('spaceList');
      if (!el) return;
      const groups = [
        { kind: 'personal', title: '我的文件' },
        { kind: 'team', title: '团队空间' },
        { kind: 'company', title: '企业公共库' },
      ];
      let html = '';
      groups.forEach(g => {
        const items = workspaces.filter(w => w.kind === g.kind);
        items.forEach(w => {
          const active = currentWs && currentWs.id === w.id;
          html += `<button type="button" class="space-item${active?' active':''}" onclick="switchWorkspace('${w.id}')">
            <span>${esc(w.name || g.title)}</span>
            <span class="space-kind">${esc(g.title)} · ${esc(w.role||'')}</span>
          </button>`;
        });
      });
      if (!html) html = '<p class="muted" style="padding:0.35rem 0.85rem;font-size:0.8rem">暂无空间</p>';
      el.innerHTML = html;
    }
    function syncWriteUI() {
      const lock = !canWrite;
      document.querySelectorAll('.drive-actions .btn, .drive-actions label.btn').forEach(b => {
        b.style.opacity = lock ? '0.45' : '';
        b.style.pointerEvents = lock ? 'none' : '';
      });
    }
    async function switchWorkspace(id) {
      const ws = workspaces.find(w => w.id === id);
      if (!ws) return;
      applyWorkspace(ws);
      tab('files');
      await refresh();
    }
    let meProfile = null;
    let notifTimer = null;
    let currentTab = 'files';
    let restoringRoute = false;

    function parseRouteHash() {
      const h = (location.hash || '').replace(/^#/, '');
      const p = new URLSearchParams(h);
      const tabName = p.get('tab') || '';
      const ws = p.get('ws') || '';
      const dir = p.get('dir') || '';
      if (tabName || ws || dir) return { tab: tabName || 'files', ws, dir };
      try {
        const saved = JSON.parse(sessionStorage.getItem('fasteda_route') || 'null');
        if (saved && typeof saved === 'object') return saved;
      } catch (_) {}
      return { tab: 'files', ws: '', dir: '' };
    }

    function saveRouteHash(pushHistory) {
      if (restoringRoute || !currentWs) return;
      const p = new URLSearchParams();
      p.set('tab', currentTab || 'files');
      if (currentTab === 'admin' && adminSubCur) p.set('sub', adminSubCur);
      if (currentWs.id) p.set('ws', currentWs.id);
      if (currentTab === 'files' && currentId && currentId !== rootId) {
        p.set('dir', currentId);
      }
      const nextHash = '#' + p.toString();
      if (location.hash !== nextHash) {
        if (pushHistory) history.pushState(null, '', nextHash);
        else history.replaceState(null, '', nextHash);
      }
      try {
        sessionStorage.setItem('fasteda_route', JSON.stringify({
          tab: currentTab || 'files',
          ws: currentWs.id || '',
          dir: currentId || '',
          stack: stack || []
        }));
      } catch (_) {}
    }

    async function restoreFolderStack(ws, targetDirId) {
      if (!targetDirId || targetDirId === ws.root_id) return;
      try {
        const saved = JSON.parse(sessionStorage.getItem('fasteda_route') || 'null');
        if (saved && saved.ws === ws.id && saved.dir === targetDirId && Array.isArray(saved.stack) && saved.stack.length && saved.stack[0].id === ws.root_id) {
          stack = saved.stack;
          currentId = targetDirId;
          return;
        }
      } catch (_) {}
      // Reconstruct breadcrumb path by walking parent_id up to workspace root
      const chain = [];
      let cur = targetDirId;
      for (let guard = 0; guard < 32 && cur && cur !== ws.root_id; guard++) {
        try {
          const meta = await api('/api/v1/nodes/' + encodeURIComponent(cur));
          if (!meta || meta.type !== 'folder' || meta.status !== 'active') return;
          chain.unshift({ id: meta.id, name: meta.name });
          cur = meta.parent_id;
        } catch (_) {
          return;
        }
      }
      if (cur === ws.root_id && chain.length) {
        stack = [{ id: ws.root_id, name: ws.name || kindLabel(ws.kind) }, ...chain];
        currentId = targetDirId;
      }
    }

    async function boot() {
      const me = await api('/api/v1/me');
      meProfile = me;
      who.textContent = me.display_name ? (me.display_name + ' · ' + me.email) : me.email;
      isAdmin = !!me.is_admin;
      isDirectoryUser = !!me.directory_user;
      watermarkPolicy = me.watermark || null;
      workspaces = me.workspaces || [];
      const route = parseRouteHash();
      const prefer = workspaces.find(w => w.id === route.ws) || workspaces.find(w => w.kind === 'personal') || workspaces[0];
      if (!prefer) throw new Error('no workspace');
      restoringRoute = true;
      applyWorkspace(prefer);
      if (route.dir && route.dir !== prefer.root_id) {
        await restoreFolderStack(prefer, route.dir);
      }
      loginView.classList.add('hidden'); appView.classList.remove('hidden');
      applyAccountNavVisibility();
      const dirForm = document.getElementById('dirAdminForm');
      const dirHint = document.getElementById('dirAdminHint');
      if (dirForm) dirForm.classList.toggle('hidden', !isAdmin);
      if (dirHint) dirHint.textContent = isAdmin
        ? '管理员在此配置 Windows AD / FreeIPA 连接器（主机、Bind DN、Base DN、过滤器）。用户在登录页用「企业目录」登录。'
        : '仅管理员可新增连接器。当前可查看本租户已配置的目录。';
      const validTabs = ['files','recents','favorites','shared','trash','shares','account','audit','dir','api','admin'];
      let targetTab = validTabs.includes(route.tab) ? route.tab : 'files';
      if ((targetTab === 'admin' || targetTab === 'audit') && !isAdmin) targetTab = 'files';
      if (isDirectoryUser && (targetTab === 'account' || targetTab === 'dir')) targetTab = 'files';
      tab(targetTab);
      restoringRoute = false;
      saveRouteHash(false);
      if (targetTab === 'files') await refresh();
      refreshNotifications();
      if (notifTimer) clearInterval(notifTimer);
      notifTimer = setInterval(refreshNotifications, 45000);
    }

    window.addEventListener('popstate', async () => {
      if (!meProfile || loginView && !loginView.classList.contains('hidden')) return;
      const route = parseRouteHash();
      restoringRoute = true;
      const ws = workspaces.find(w => w.id === route.ws) || currentWs;
      if (ws && (!currentWs || ws.id !== currentWs.id)) {
        applyWorkspace(ws);
      } else if (ws) {
        rootId = ws.root_id;
        currentId = ws.root_id;
        stack = [{ id: ws.root_id, name: ws.name || kindLabel(ws.kind) }];
      }
      if (ws && route.dir && route.dir !== ws.root_id) {
        await restoreFolderStack(ws, route.dir);
      }
      const validTabs = ['files','recents','favorites','shared','trash','shares','account','audit','dir','api','admin'];
      let targetTab = validTabs.includes(route.tab) ? route.tab : 'files';
      if ((targetTab === 'admin' || targetTab === 'audit') && !isAdmin) targetTab = 'files';
      if (isDirectoryUser && (targetTab === 'account' || targetTab === 'dir')) targetTab = 'files';
      tab(targetTab);
      restoringRoute = false;
      if (targetTab === 'files') await refresh();
    });

    function applyAccountNavVisibility() {
      const hideLocal = !!isDirectoryUser;
      ['accountNavBtn', 'dirNavBtn', 'accountHeaderBtn'].forEach(id => {
        const el = document.getElementById(id);
        if (el) el.classList.toggle('hidden', hideLocal);
      });
      const adminBtn = document.getElementById('adminNavBtn');
      if (adminBtn) adminBtn.classList.toggle('hidden', !isAdmin);
      const auditBtn = document.getElementById('auditNavBtn');
      if (auditBtn) auditBtn.classList.toggle('hidden', !isAdmin);
    }

    function fileIcon(it) {
      if (it.type === 'folder') return '<span class="ico ico-folder" title="文件夹"><svg viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><path d="M10 4H4a2 2 0 0 0-2 2v12a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-8l-2-2z"/></svg></span>';
      const name = (it.name || '').toLowerCase();
      const kind = it.kind || 'binary';
      if (/\.(xlsx?|ods)$/.test(name)) return '<span class="ico ico-xls">XLS</span>';
      if (/\.(pptx?|odp)$/.test(name)) return '<span class="ico ico-ppt">PPT</span>';
      if (/\.(docx?|odt|wps|rtf)$/.test(name) || kind === 'office') return '<span class="ico ico-doc">DOC</span>';
      if (kind === 'pdf' || /\.pdf$/.test(name)) return '<span class="ico ico-pdf">PDF</span>';
      if (kind === 'image') return '<span class="ico ico-img">IMG</span>';
      if (kind === 'text') {
        const m = /\.([a-z0-9]+)$/.exec(name);
        const lab = m ? m[1].slice(0, 4).toUpperCase() : 'TXT';
        return '<span class="ico ico-txt">' + lab + '</span>';
      }
      return '<span class="ico ico-bin">FILE</span>';
    }
    function fmtMtime(s) {
      if (!s) return '—';
      const t = String(s).replace('T', ' ').replace(/\.\d+.*/, '');
      return t.length > 16 ? t.slice(0, 16) : t;
    }
    function fmtShareExpire(iso) {
      if (!iso) return '长期';
      const t = new Date(iso);
      if (Number.isNaN(t.getTime())) return fmtMtime(iso);
      const ms = t.getTime() - Date.now();
      const when = fmtMtime(iso);
      if (ms <= 0) return when + ' · 已过期';
      const mins = Math.max(1, Math.floor(ms / 60000));
      let left;
      if (mins < 60) left = '剩余 ' + mins + ' 分钟';
      else if (mins < 1440) left = '剩余 ' + Math.floor(mins / 60) + ' 小时';
      else {
        const days = Math.floor(mins / 1440);
        const hours = Math.floor((mins % 1440) / 60);
        left = hours ? ('剩余 ' + days + ' 天 ' + hours + ' 小时') : ('剩余 ' + days + ' 天');
      }
      return when + ' · ' + left;
    }
    function renderCrumb() {
      crumb.innerHTML = stack.map((s, i) => {
        const last = i === stack.length - 1;
        const safe = esc(s.name);
        if (last) return `<span class="crumb-seg current">${safe}</span>`;
        return `<button type="button" class="crumb-seg" onclick="goToStack(${i})">${safe}</button><span class="crumb-sep">›</span>`;
      }).join('');
    }
    function upRowHTML() {
      if (stack.length < 2) return '';
      const parent = esc(stack[stack.length - 2].name);
      return `<tr class="up-row" id="upRow" tabindex="0" title="返回上级目录">
        <td class="col-check"></td>
        <td colspan="4"><div class="up-cell">
          <span class="ico-up"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M9 14 4 9l5-5"/><path d="M20 20v-7a4 4 0 0 0-4-4H4"/></svg></span>
          <span class="up-text">返回上级</span><span class="up-hint">${parent}</span>
        </div></td>
      </tr>`;
    }
    function bindUpRow() {
      const tr = document.getElementById('upRow');
      if (!tr) return;
      const back = () => goToStack(stack.length - 2);
      tr.addEventListener('click', back);
      tr.addEventListener('keydown', (e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); back(); } });
      const parentId = stack[stack.length - 2].id;
      tr.addEventListener('dragover', (e) => { e.preventDefault(); e.dataTransfer.dropEffect = 'move'; tr.classList.add('drop-target'); });
      tr.addEventListener('dragleave', () => tr.classList.remove('drop-target'));
      tr.addEventListener('drop', async (e) => {
        e.preventDefault(); tr.classList.remove('drop-target');
        let ids = dragNodeIds;
        try { const raw = e.dataTransfer.getData('application/x-fasteda-nodes'); if (raw) ids = JSON.parse(raw); } catch {}
        ids = (ids || []).filter(Boolean);
        if (ids.length) await moveNodesTo(ids, parentId);
      });
    }
    function goToStack(i) {
      if (i < 0 || i >= stack.length - 1) return;
      stack = stack.slice(0, i + 1);
      currentId = stack[stack.length - 1].id;
      hideContextMenu();
      clearSelection();
      saveRouteHash(true);
      refresh();
    }

    function syncSelectionUI() {
      const ids = [...selectedIds].filter(id => itemsById[id]);
      selectedIds = new Set(ids);
      fileBody.querySelectorAll('tr.file-row').forEach(tr => {
        const on = selectedIds.has(tr.dataset.id);
        tr.classList.toggle('selected-row', on);
        const c = tr.querySelector('.row-check');
        if (c) c.checked = on;
      });
      const n = selectedIds.size;
      const checkAll = document.getElementById('checkAll');
      const rows = fileBody.querySelectorAll('tr.file-row');
      if (checkAll) checkAll.checked = n > 0 && n === rows.length;
      if (n === 0) {
        selectedFile = null;
        selectedBanner.classList.remove('show');
        return;
      }
      const first = itemsById[[...selectedIds][0]];
      selectedFile = first ? { id: first.id, name: first.name } : null;
      selectedBannerText.textContent = n === 1 ? ('已选中：' + (first && first.name || '')) : ('已选中 ' + n + ' 项');
      selectedBanner.classList.add('show');
      if (n === 1 && first) {
        if (detailOpen) showNodeDetail(first.id);
        else renderDetail(first);
      }
    }
    function clearSelection() {
      selectedIds.clear();
      lastClickedId = null;
      syncSelectionUI();
    }
    function setSelection(ids, anchor) {
      selectedIds = new Set(ids);
      if (anchor) lastClickedId = anchor;
      syncSelectionUI();
    }
    function toggleInSelection(id) {
      if (selectedIds.has(id)) selectedIds.delete(id);
      else selectedIds.add(id);
      lastClickedId = id;
      syncSelectionUI();
    }
    function selectRange(toId) {
      const order = [...fileBody.querySelectorAll('tr.file-row')].map(tr => tr.dataset.id);
      const a = lastClickedId && order.includes(lastClickedId) ? lastClickedId : toId;
      const i = order.indexOf(a), j = order.indexOf(toId);
      if (i < 0 || j < 0) { selectedIds.add(toId); lastClickedId = toId; syncSelectionUI(); return; }
      const [lo, hi] = i < j ? [i, j] : [j, i];
      for (let k = lo; k <= hi; k++) selectedIds.add(order[k]);
      lastClickedId = toId;
      syncSelectionUI();
    }

    async function refresh() {
      const sort = (document.getElementById('sortSelect')||{}).value || 'name';
      const typ = (document.getElementById('typeFilter')||{}).value || '';
      let url = '/api/v1/nodes/'+currentId+'/children?sort='+encodeURIComponent(sort);
      if (typ) url += '&type='+encodeURIComponent(typ);
      const data = await api(url);
      renderCrumb();
      const items = data.items || [];
      itemsById = {};
      items.forEach(it => { itemsById[it.id] = it; });
      selectedIds = new Set([...selectedIds].filter(id => itemsById[id]));
      if (!items.length) {
        fileBody.innerHTML = upRowHTML() + '<tr><td colspan="5"><div class="empty empty-upload" id="emptyUpload" role="button" tabindex="0"><strong>此文件夹为空</strong>点击此处选择文件/文件夹上传，或将文件拖拽到此区域</div></td></tr>';
        bindUpRow();
        const empty = document.getElementById('emptyUpload');
        if (empty) {
          empty.addEventListener('click', () => openUploadPick());
          empty.addEventListener('keydown', (e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); openUploadPick(); } });
        }
        syncSelectionUI();
        return;
      }
      fileBody.innerHTML = upRowHTML() + items.map(it => {
        const safeName = esc(it.name);
        const isFolder = it.type === 'folder';
        const sel = selectedIds.has(it.id) ? ' selected-row' : '';
        const checked = selectedIds.has(it.id) ? ' checked' : '';
        const starOn = it.favorited ? ' on' : '';
        return `<tr class="file-row${it.type==='folder'?' is-folder':''}${sel}" data-id="${it.id}" data-type="${it.type}" draggable="true">
          <td class="col-check"><input type="checkbox" class="check row-check" data-id="${it.id}"${checked} /></td>
          <td><div class="name-cell">${fileIcon(it)}<button type="button" class="fname" title="打开">${safeName}</button>
            <button type="button" class="star-btn${starOn}" data-act="star" title="收藏">${it.favorited?'★':'☆'}</button></div></td>
          <td class="col-mtime">${fmtMtime(it.updated_at)}</td>
          <td class="col-size">${isFolder ? '—' : fmtSize(it.size)}</td>
          <td class="col-ops"><div class="row-ops">
            <button type="button" class="btn-share" data-act="collab">共享</button>
            <button type="button" class="btn-more" data-act="more" title="更多">⋯</button>
          </div></td>
        </tr>`;
      }).join('');
      bindUpRow();
      fileBody.querySelectorAll('tr.file-row').forEach(tr => {
        const id = tr.dataset.id;
        const isFolder = tr.dataset.type === 'folder';
        tr.querySelector('.row-check').addEventListener('click', (e) => {
          e.stopPropagation();
          if (e.shiftKey) selectRange(id);
          else toggleInSelection(id);
        });
        tr.addEventListener('click', (e) => {
          if (e.target.closest('button, input, a')) return;
          if (e.shiftKey) selectRange(id);
          else if (e.ctrlKey || e.metaKey) toggleInSelection(id);
          else setSelection([id], id);
        });
        tr.addEventListener('dblclick', (e) => {
          if (e.target.closest('input')) return;
          openItem(id);
        });
        tr.addEventListener('contextmenu', (e) => {
          e.preventDefault();
          if (!selectedIds.has(id)) setSelection([id], id);
          showContextMenu(e.clientX, e.clientY, id);
        });
        const fname = tr.querySelector('.fname');
        if (fname) fname.addEventListener('click', (e) => { e.stopPropagation(); openItem(id); });
        tr.querySelectorAll('[data-act]').forEach(btn => {
          btn.addEventListener('click', (e) => {
            e.stopPropagation();
            const act = btn.getAttribute('data-act');
            if (act === 'share' || act === 'collab') openCollabModal(id);
            else if (act === 'star') {
              const it = itemsById[id];
              toggleFavorite(id, !(it && it.favorited));
            }
            else if (act === 'more') {
              if (!selectedIds.has(id)) setSelection([id], id);
              const r = btn.getBoundingClientRect();
              showContextMenu(r.left, r.bottom + 4, id);
            }
          });
        });
        tr.addEventListener('dragstart', (e) => {
          if (!selectedIds.has(id)) setSelection([id], id);
          dragNodeIds = [...selectedIds];
          tr.classList.add('dragging');
          e.dataTransfer.setData('application/x-fasteda-nodes', JSON.stringify(dragNodeIds));
          e.dataTransfer.effectAllowed = 'move';
        });
        tr.addEventListener('dragend', () => {
          tr.classList.remove('dragging');
          fileBody.querySelectorAll('.drop-target').forEach(el => el.classList.remove('drop-target'));
          dragNodeIds = [];
        });
        if (isFolder) {
          tr.addEventListener('dragover', (e) => {
            e.preventDefault();
            e.dataTransfer.dropEffect = 'move';
            if (!dragNodeIds.includes(id)) tr.classList.add('drop-target');
          });
          tr.addEventListener('dragleave', () => tr.classList.remove('drop-target'));
          tr.addEventListener('drop', async (e) => {
            e.preventDefault();
            tr.classList.remove('drop-target');
            let ids = dragNodeIds;
            try {
              const raw = e.dataTransfer.getData('application/x-fasteda-nodes');
              if (raw) ids = JSON.parse(raw);
            } catch {}
            ids = (ids || []).filter(x => x && x !== id);
            if (!ids.length) return;
            await moveNodesTo(ids, id);
          });
        }
      });
      syncSelectionUI();
    }

    function enter(id, name){ stack.push({ id, name: name || id }); currentId=id; hideContextMenu(); clearSelection(); saveRouteHash(true); refresh(); }
    function goUp(){ if(stack.length>1){ stack.pop(); currentId=stack[stack.length-1].id; clearSelection(); refresh(); } }

    function openItem(id) {
      const it = itemsById[id];
      if (!it) return;
      hideContextMenu();
      if (it.type === 'folder') {
        enter(it.id, it.name);
        return;
      }
      selectFileQuiet(it.id, it.name);
      if (it.can_builtin_edit || it.needs_document_server) {
        openEditor(it.id);
      } else {
        previewFile(it.id);
      }
    }

    function hideContextMenu(){ ctxMenu.classList.remove('show'); ctxTarget=null; }
    function showContextMenu(x, y, id) {
      const it = itemsById[id];
      if (!it) return;
      ctxTarget = it;
      selectFileQuiet(it.id, it.name);
      const isFolder = it.type === 'folder';
      const isOffice = !isFolder && (it.kind === 'office' || it.needs_document_server || it.can_builtin_edit);
      let html = '';
      if (!isFolder) {
        html += `<button type="button" onclick="menuAction('share')">分享</button>`;
        html += `<button type="button" onclick="menuAction('copyLink')">复制链接</button>`;
        html += `<div class="sep"></div>`;
      }
      html += `<button type="button" onclick="menuAction('open')">打开</button>`;
      html += `<button type="button" onclick="menuAction('move')">移动到…</button>`;
      if (!isFolder) {
        if (!isOffice) html += `<button type="button" onclick="menuAction('preview')">预览</button>`;
        html += `<button type="button" onclick="menuAction('edit')">${isOffice ? '在线编辑' : '编辑'}</button>`;
        html += `<div class="sep"></div>`;
        html += `<button type="button" onclick="menuAction('revisions')">历史版本</button>`;
        html += `<button type="button" onclick="menuAction('download')">下载</button>`;
      }
      html += `<button type="button" onclick="menuAction('star')">${it.favorited?'取消收藏':'收藏'}</button>`;
      html += `<button type="button" onclick="menuAction('collab')">共享给同事</button>`;
      html += `<button type="button" onclick="menuAction('detail')">详情</button>`;
      html += `<button type="button" onclick="menuAction('zip')">打包下载</button>`;
      if (canWrite) {
        html += `<button type="button" onclick="menuAction('rename')">重命名</button>`;
        html += `<button type="button" onclick="menuAction('copy')">创建副本</button>`;
      }
      html += `<div class="sep"></div>`;
      html += `<button type="button" class="danger" onclick="menuAction('trash')">${selectedIds.size > 1 ? ('删除所选 '+selectedIds.size+' 项') : (isFolder ? '删除' : '删除文件')}</button>`;
      ctxMenu.innerHTML = html;
      ctxMenu.classList.add('show');
      const pad = 8;
      const rect = ctxMenu.getBoundingClientRect();
      let left = x, top = y;
      if (left + rect.width > window.innerWidth - pad) left = window.innerWidth - rect.width - pad;
      if (top + rect.height > window.innerHeight - pad) top = window.innerHeight - rect.height - pad;
      if (left < pad) left = pad;
      if (top < pad) top = pad;
      ctxMenu.style.left = left + 'px';
      ctxMenu.style.top = top + 'px';
    }
    function menuAction(act) {
      const it = ctxTarget; hideContextMenu();
      if (!it) return;
      if (act === 'open') openItem(it.id);
      else if (act === 'preview') previewFile(it.id);
      else if (act === 'edit') openEditor(it.id);
      else if (act === 'download') download(it.id);
      else if (act === 'share') openShareModal(it.id);
      else if (act === 'copyLink') copyShareLink(it.id);
      else if (act === 'move') { if (!selectedIds.has(it.id)) setSelection([it.id], it.id); openMoveModal(); }
      else if (act === 'revisions') openRevisions(it.id);
      else if (act === 'star') toggleFavorite(it.id, !it.favorited);
      else if (act === 'collab') openCollabModal(it.id);
      else if (act === 'detail') { showNodeDetail(it.id); }
      else if (act === 'zip') zipNodes([it.id]);
      else if (act === 'rename') renameNode(it.id, it.name);
      else if (act === 'copy') copyNode(it.id);
      else if (act === 'trash') {
        if (selectedIds.size > 1) bulkTrash();
        else trash(it.id);
      }
    }
    function closeShareModal(){
      shareModal.classList.remove('show');
      shareTargetId = null;
      document.getElementById('shareResult').classList.add('hidden');
      document.getElementById('shareLinkOut').value = '';
      document.getElementById('sharePassword').value = '';
      document.getElementById('btnCreateShare').disabled = false;
      document.getElementById('btnCreateShare').textContent = '创建链接';
    }
    function setExpirePreset(hours, btn) {
      document.querySelectorAll('#expireChips .expire-chip').forEach(el => el.classList.remove('active'));
      if (btn) btn.classList.add('active');
      const custom = document.getElementById('expireCustom');
      if (hours === 'custom') {
        custom.classList.add('show');
        const v = Number(shareExpireCustom.value) || 72;
        shareExpire.value = String(Math.max(1, v));
        shareExpireCustom.focus();
        return;
      }
      custom.classList.remove('show');
      shareExpire.value = String(hours);
    }
    function readExpireHours() {
      const active = document.querySelector('#expireChips .expire-chip.active');
      if (active && active.dataset.hours === 'custom') {
        const v = Number(shareExpireCustom.value);
        if (!Number.isFinite(v) || v < 1) throw new Error('请输入有效的自定义小时数');
        return Math.floor(v);
      }
      const h = Number(shareExpire.value);
      return Number.isFinite(h) ? Math.max(0, Math.floor(h)) : 72;
    }
    function openShareModal(id) {
      const it = itemsById[id];
      if (!it || it.type === 'folder') return toast('请选择文件进行分享', false);
      shareTargetId = id;
      setSelection([id], id);
      shareModalName.textContent = it.name;
      document.querySelector('input[name="sharePerm"][value="view"]').checked = true;
      document.getElementById('allowDl').checked = false;
      document.getElementById('sharePassword').value = '';
      document.getElementById('shareResult').classList.add('hidden');
      document.getElementById('btnCreateShare').disabled = false;
      document.getElementById('btnCreateShare').textContent = '创建链接';
      const chip72 = document.querySelector('#expireChips .expire-chip[data-hours="72"]');
      setExpirePreset(72, chip72);
      shareExpireCustom.value = '72';
      shareModal.classList.add('show');
    }
    function copyShareLinkOut() {
      const link = document.getElementById('shareLinkOut').value;
      if (!link) return;
      copyText(link).then(()=>toast('链接已复制')).catch(()=>toast('复制失败', false));
    }
    async function createShareFromModal(){
      if (!shareTargetId) return;
      try {
        const hours = readExpireHours();
        const password = document.getElementById('sharePassword').value || '';
        const allow = document.getElementById('allowDl').checked;
        const permEl = document.querySelector('input[name="sharePerm"]:checked');
        const permission = (permEl && permEl.value) || 'view';
        const body = { permission, allow_download: allow, expire_hours: hours };
        if (password) body.password = password;
        const s = await api('/api/v1/nodes/'+shareTargetId+'/shares', {method:'POST', body:JSON.stringify(body)});
        const link = s.public_url || (location.origin + (s.url || ('/share/'+s.token)));
        document.getElementById('shareResult').classList.remove('hidden');
        document.getElementById('shareLinkOut').value = link;
        document.getElementById('btnCreateShare').disabled = true;
        document.getElementById('btnCreateShare').textContent = '已创建';
        try { await copyText(link); toast('外链已创建并复制'); }
        catch { toast('外链已创建，请点击复制'); }
      } catch(e){ toast(e.message,false); }
    }
    function copyText(text) {
      if (!text) return Promise.reject(new Error('empty'));
      if (navigator.clipboard && window.isSecureContext) {
        return navigator.clipboard.writeText(text);
      }
      return new Promise((resolve, reject) => {
        const ta = document.createElement('textarea');
        ta.value = text;
        ta.setAttribute('readonly', '');
        ta.style.position = 'fixed';
        ta.style.left = '-9999px';
        document.body.appendChild(ta);
        ta.select();
        try {
          const ok = document.execCommand('copy');
          document.body.removeChild(ta);
          if (ok) resolve();
          else reject(new Error('copy failed'));
        } catch (e) {
          document.body.removeChild(ta);
          reject(e);
        }
      });
    }
    async function copyShareLink(id) {
      const it = itemsById[id];
      if (!it || it.type === 'folder') return toast('请选择文件', false);
      try {
        const d = await api('/api/v1/shares');
        const mine = (d.items || []).filter(s => s.node_id === id && s.public_url);
        let link = '';
        if (mine.length) {
          mine.sort((a, b) => String(b.created_at).localeCompare(String(a.created_at)));
          link = mine[0].public_url;
        } else {
          const s = await api('/api/v1/nodes/'+id+'/shares', {method:'POST', body:JSON.stringify({permission:'view', allow_download:false, expire_hours:72})});
          link = s.public_url || (location.origin + (s.url || ('/share/'+s.token)));
        }
        await copyText(link);
        toast('链接已复制');
      } catch (e) {
        toast(e.message || '复制失败', false);
      }
    }
    function closeMoveModal(){ moveModal.classList.remove('show'); }
    async function openMoveModal() {
      if (!canWrite) return toast('当前空间为只读', false);
      const ids = [...selectedIds];
      if (!ids.length) return toast('请先选择文件或文件夹', false);
      moveModalHint.textContent = '将 ' + ids.length + ' 项移动到：';
      const folders = Object.values(itemsById).filter(it => it.type === 'folder' && !ids.includes(it.id));
      let html = '';
      if (stack.length > 1) {
        const parent = stack[stack.length - 2];
        html += `<button type="button" class="btn" style="display:block;width:100%;text-align:left;margin:0;border:0;border-bottom:1px solid var(--line);border-radius:0;padding:0.7rem 0.85rem" onclick="confirmMoveTo('${parent.id}')">↑ 上级「${esc(parent.name)}」</button>`;
      }
      if (folders.length) {
        html += folders.map(f => `<button type="button" class="btn" style="display:block;width:100%;text-align:left;margin:0;border:0;border-bottom:1px solid var(--line);border-radius:0;padding:0.7rem 0.85rem" onclick="confirmMoveTo('${f.id}')">${fileIcon(f)} <span style="margin-left:0.35rem">${esc(f.name)}</span></button>`).join('');
      } else if (stack.length <= 1) {
        html += '<div class="empty">当前目录没有可移动到的子文件夹，请先新建文件夹</div>';
      }
      moveTargetList.innerHTML = html || '<div class="empty">没有可用目标</div>';
      moveModal.classList.add('show');
    }
    async function confirmMoveTo(parentId) {
      const ids = [...selectedIds];
      closeMoveModal();
      await moveNodesTo(ids, parentId);
    }
    async function moveNodesTo(ids, parentId) {
      ids = [...new Set(ids)].filter(Boolean);
      if (!ids.length || !parentId) return;
      if (ids.includes(parentId)) return toast('不能移动到自身', false);
      try {
        const r = await api('/api/v1/nodes/batch/move', {method:'POST', body:JSON.stringify({ids, parent_id: parentId})});
        const n = (r.moved || []).length;
        const fail = (r.failed || []).length;
        if (fail) toast('已移动 '+n+' 项，失败 '+fail+' 项', false);
        else toast('已移动 '+n+' 项');
        clearSelection();
        await refresh();
      } catch(e){ toast(e.message,false); }
    }
    async function bulkTrash() {
      if (!canWrite) return toast('当前空间为只读', false);
      const ids = [...selectedIds];
      if (!ids.length) return;
      if (!await showConfirm('确定将选中的 '+ids.length+' 项移入回收站？', '删除确认', {danger:true, okText:'移入回收站'})) return;
      try {
        const r = await api('/api/v1/nodes/batch/trash', {method:'POST', body:JSON.stringify({ids})});
        const n = (r.trashed || []).length;
        const fail = (r.failed || []).length;
        if (fail) toast('已删除 '+n+' 项，失败 '+fail+' 项', false);
        else toast('已删除 '+n+' 项');
        clearSelection();
        await refresh();
      } catch(e){ toast(e.message,false); }
    }
    async function loadShares(){
      try {
        const d = await api('/api/v1/shares');
        const items = d.items || [];
        shareBody.innerHTML = items.length ? items.map(s => {
          const link = s.public_url || s.url || '';
          const safeLink = esc(link);
          const safeName = esc(s.name || s.node_id);
          const meta = ((s.permission==='edit')?'读写':'只读') + (s.allow_download ? ' · 可下载' : ' · 禁下载');
          const visits = (s.visit_count||0) + (s.max_visits!=null ? ('/'+s.max_visits) : '');
          const when = fmtMtime(s.created_at);
          const exp = fmtShareExpire(s.expire_at);
          const expLate = !s.expire_at ? false : (new Date(s.expire_at).getTime() <= Date.now());
          const enc = encodeURIComponent(link);
          const nameEnc = encodeURIComponent(s.name || '');
          return `<tr>
            <td><strong>${safeName}</strong></td>
            <td style="font-size:0.8rem;word-break:break-all">${link
              ? `<a href="${safeLink}" target="_blank" rel="noopener">${safeLink}</a>
                 <button type="button" class="btn btn-sm" style="margin-left:0.35rem" data-copy="${enc}" onclick="copyEncoded(this)">复制</button>`
              : '<span class="muted">仅创建时展示一次</span>'}</td>
            <td class="muted">${esc(meta)}</td>
            <td class="muted">${visits}</td>
            <td class="muted"${expLate ? ' style="color:var(--danger)"' : ''}>${esc(exp)}</td>
            <td class="muted">${when}</td>
            <td style="white-space:nowrap">
              <button type="button" class="btn btn-sm" onclick="openShareEdit('${s.id}','${nameEnc}','${s.permission||'view'}',${s.allow_download?1:0})">编辑</button>
              <button type="button" class="btn btn-sm" onclick="revokeShare('${s.id}')">撤销</button>
            </td>
          </tr>`;
        }).join('') : '<tr><td colspan="7"><div class="empty"><strong>暂无外链</strong>在文件页对文件点击「分享」创建</div></td></tr>';
      } catch(e){ toast(e.message,false); }
    }
    function openShareEdit(id, nameEnc, perm, allowDl) {
      shareEditId.value = id;
      shareEditName.textContent = decodeURIComponent(nameEnc || '');
      shareEditPerm.value = perm || 'view';
      shareEditAllowDl.checked = !!allowDl;
      shareEditExpire.value = '';
      shareEditPass.value = '';
      shareEditClearPass.checked = false;
      shareEditModal.classList.add('show');
    }
    function closeShareEditModal(){ shareEditModal.classList.remove('show'); }
    async function saveShareEdit() {
      const id = shareEditId.value;
      if (!id) return;
      const body = {
        permission: shareEditPerm.value,
        allow_download: !!shareEditAllowDl.checked,
      };
      const hours = shareEditExpire.value;
      if (hours !== '' && hours != null) body.expire_hours = Number(hours);
      if (shareEditClearPass.checked) body.clear_password = true;
      else if (shareEditPass.value) body.password = shareEditPass.value;
      try {
        await api('/api/v1/shares/id/'+id, {method:'PATCH', body:JSON.stringify(body)});
        toast('外链已更新');
        closeShareEditModal();
        loadShares();
      } catch(e){ toast(e.message,false); }
    }
    function copyEncoded(btn){
      const v = decodeURIComponent(btn.getAttribute('data-copy') || '');
      copyText(v).then(()=>toast('已复制')).catch(()=>toast('复制失败', false));
    }
    async function revokeShare(id){
      if (!await showConfirm('确定撤销此外链？', '撤销外链', {danger:true, okText:'撤销'})) return;
      try {
        await api('/api/v1/shares/id/'+id+'/revoke', {method:'POST', body:'{}'});
        toast('已撤销'); loadShares();
      } catch(e){ toast(e.message,false); }
    }
    function toggleCheckAll(el) {
      if (el.checked) {
        const ids = [...fileBody.querySelectorAll('tr.file-row')].map(tr => tr.dataset.id);
        setSelection(ids, ids[0] || null);
      } else clearSelection();
    }
    document.addEventListener('click', (e) => {
      if (!ctxMenu.contains(e.target)) hideContextMenu();
    });
    document.addEventListener('keydown', (e) => {
      if (e.key !== 'Escape') return;
      hideContextMenu();
      if (previewModal.classList.contains('show') && !appDialog.classList.contains('show')) closePreview();
    });

    function closePreview(){
      window.__previewId = null;
      clearTimeout(window.__previewPoll);
      previewModal.classList.remove('show');
      const dlg = document.getElementById('previewDialog');
      if (dlg) dlg.classList.remove('modal-pdf');
      const dl = document.getElementById('previewDownloadBtn');
      if (dl){ dl.style.display='none'; dl.onclick=null; }
    }
    function watermarkOverlayHTML(wm) {
      if (!wm || !wm.enabled) return '';
      const svg = wmSvg(wm);
      if (!svg) return '';
      const op = (typeof wm.opacity === 'number' ? wm.opacity : 0.12);
      return '<div class="wm-layer" style="opacity:'+op+'">'+svg+'</div>';
    }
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

    function pdfPageURL(tmpl, page){
      return String(tmpl || '').replace('{page}', String(page));
    }
    const PDF_ZOOM_STEPS = [0.5, 0.75, 1, 1.25, 1.5, 2, 2.5, 3];
    let pdfZoom = 0; // 0 = 适应宽度，否则为倍率
    function pdfCurZoom(){ return pdfZoom || 1; }
    function pdfApplyZoom(){
      const v = document.querySelector('.pdf-viewer');
      if (!v) return;
      v.style.setProperty('--pdfz', String(pdfCurZoom()));
      const lbl = document.getElementById('pdfZoomLbl');
      if (lbl) lbl.textContent = pdfZoom ? Math.round(pdfZoom*100)+'%' : '适应宽度';
      const fit = document.getElementById('pdfFitBtn');
      if (fit) fit.classList.toggle('on', !pdfZoom);
      pdfUpdatePageNo();
    }
    function pdfSetZoom(z){
      const cur = pdfCurZoom();
      let next = z;
      if (typeof z === 'string') {
        const idx = PDF_ZOOM_STEPS.findIndex(x => x > cur + 0.001);
        if (z === 'in') next = idx < 0 ? PDF_ZOOM_STEPS[PDF_ZOOM_STEPS.length-1] : PDF_ZOOM_STEPS[idx];
        else {
          let j = -1; PDF_ZOOM_STEPS.forEach((x,k)=>{ if (x < cur - 0.001) j = k; });
          next = j < 0 ? PDF_ZOOM_STEPS[0] : PDF_ZOOM_STEPS[j];
        }
      }
      pdfZoom = next;
      pdfApplyZoom();
    }
    function pdfFit(){ pdfZoom = 0; pdfApplyZoom(); }
    function pdfGoPage(delta){
      const v = document.querySelector('.pdf-viewer');
      if (!v) return;
      const pages = [...v.querySelectorAll('.pdf-page')];
      if (!pages.length) return;
      const top = v.getBoundingClientRect().top;
      let idx = 0;
      pages.forEach((p, i) => { if (p.getBoundingClientRect().top - top < 8) idx = i; });
      const target = pages[Math.max(0, Math.min(pages.length - 1, idx + delta))];
      v.scrollTop += target.getBoundingClientRect().top - top - 8;
    }
    function pdfPrev(){ pdfGoPage(-1); }
    function pdfNext(){ pdfGoPage(1); }
    function pdfUpdatePageNo(){
      const v = document.querySelector('.pdf-viewer');
      const el = document.getElementById('pdfPageNo');
      if (!v || !el) return;
      const pages = v.querySelectorAll('.pdf-page');
      if (!pages.length) return;
      const mid = v.getBoundingClientRect().top + v.clientHeight * 0.35;
      let cur = 1;
      pages.forEach((p, i) => { if (p.getBoundingClientRect().top <= mid) cur = i + 1; });
      el.textContent = '第 ' + cur + ' / ' + pages.length + ' 页';
    }
    function pdfBindViewer(){
      const v = document.querySelector('.pdf-viewer');
      if (!v) return;
      v.addEventListener('scroll', pdfUpdatePageNo, { passive: true });
      // Ctrl + 滚轮缩放（与浏览器页面缩放区分）
      v.addEventListener('wheel', (e) => {
        if (!(e.ctrlKey || e.metaKey)) return;
        e.preventDefault();
        pdfSetZoom(e.deltaY < 0 ? 'in' : 'out');
      }, { passive: false });
      v.tabIndex = 0;
      v.addEventListener('keydown', (e) => {
        const step = v.clientHeight * 0.8;
        if (e.key === 'PageDown') { v.scrollTop += step; e.preventDefault(); }
        else if (e.key === 'PageUp') { v.scrollTop -= step; e.preventDefault(); }
        else if (e.key === 'Home') { v.scrollTop = 0; e.preventDefault(); }
        else if (e.key === 'End') { v.scrollTop = v.scrollHeight; e.preventDefault(); }
        else if ((e.ctrlKey || e.metaKey) && (e.key === '+' || e.key === '=')) { e.preventDefault(); pdfSetZoom('in'); }
        else if ((e.ctrlKey || e.metaKey) && e.key === '-') { e.preventDefault(); pdfSetZoom('out'); }
      });
      v.focus({ preventScroll: true });
      pdfApplyZoom();
    }
    function renderPDFPreview(pv){
      const dlg = document.getElementById('previewDialog');
      if (dlg) dlg.classList.add('modal-pdf');
      if (pv.viewer !== 'pages' || !(pv.pages > 0)) {
        return '<p class="muted">'+(esc(pv.message) || '无法在线预览此 PDF。')+'</p>';
      }
      const n = Math.min(Number(pv.pages)||0, 100);
      const pages = [];
      for (let i=1;i<=n;i++){
        pages.push('<div class="pdf-page" data-page="'+i+'"><img alt="第 '+i+' 页" loading="lazy" draggable="false" onload="this.parentNode.classList.add(\'ok\');pdfUpdatePageNo()" src="'+esc(pdfPageURL(pv.page_url, i))+'"></div>');
      }
      const bar = '<div class="pdf-toolbar">'
        + '<span class="pdf-title">共 '+n+' 页 · 系统内嵌预览</span>'
        + '<span class="pdf-pageno" id="pdfPageNo">第 1 / '+n+' 页</span>'
        + '<button type="button" class="btn" onclick="pdfSetZoom(\'out\')" title="缩小（Ctrl+滚轮 / Ctrl+-）" aria-label="缩小">−</button>'
        + '<span class="pdf-zoom-lbl" id="pdfZoomLbl">适应宽度</span>'
        + '<button type="button" class="btn" onclick="pdfSetZoom(\'in\')" title="放大（Ctrl+滚轮 / Ctrl+=）" aria-label="放大">+</button>'
        + '<button type="button" class="btn" id="pdfFitBtn" onclick="pdfFit()" title="按宽度铺满">适应宽度</button>'
        + '<button type="button" class="btn" onclick="pdfPrev()" title="上一页（PageUp）" aria-label="上一页">↑</button>'
        + '<button type="button" class="btn" onclick="pdfNext()" title="下一页（PageDown）" aria-label="下一页">↓</button>'
        + '<button type="button" class="btn" onclick="pdfSetZoom(1)" title="原始比例">100%</button>'
        + '</div>';
      return bar + '<div class="pdf-viewer" oncontextmenu="return false">'+pages.join('')+'</div>';
    }
    async function previewFile(id){
      window.__previewId = id;
      clearTimeout(window.__previewPoll);
      try {
        const pv = await api('/api/v1/nodes/'+id+'/preview');
        previewTitle.textContent = pv.name || '预览';
        let inner = '';
        const dlg = document.getElementById('previewDialog');
        if (dlg) dlg.classList.remove('modal-pdf');
        if (pv.kind === 'pdf' && pv.viewer === 'rendering') {
          inner = '<p class="muted">'+esc(pv.message || '正在生成页面…')+'</p>';
          window.__previewPoll = setTimeout(() => { if (window.__previewId === id) previewFile(id); }, 2500);
        }
        else if (pv.kind === 'text' && pv.text != null) inner = '<pre>'+esc(pv.text)+'</pre>';
        else if (pv.kind === 'image') inner = '<img alt="" src="'+pv.url+'">';
        else if (pv.kind === 'pdf') inner = renderPDFPreview(pv);
        else inner = '<p class="muted">'+(pv.message || '无法在线预览，请下载。')+'</p>';
        const wm = (pv.watermark && pv.watermark.enabled && pv.watermark.on_preview !== false) ? pv.watermark : null;
        // PDF 页图服务端已烧水印；CSS 层再叠一层中文可读水印（位图字形对中文较弱）
        previewBody.innerHTML = '<div class="preview-wrap'+(pv.kind==='pdf'?' pdf-wrap':'')+'">'+inner+watermarkOverlayHTML(wm)+'</div>';
        if (pv.kind === 'pdf') { pdfZoom = 0; pdfBindViewer(); }
        const dl = document.getElementById('previewDownloadBtn');
        if (dl){
          if (pv.allow_download){
            dl.style.display = '';
            dl.onclick = async () => {
              try {
                const d = await api('/api/v1/nodes/'+id+'/download');
                if (d && d.url) location.href = d.url;
                else toast('无法下载', false);
              } catch(e){ toast(e.message, false); }
            };
          } else {
            dl.style.display = 'none';
            dl.onclick = null;
          }
        }
        previewModal.classList.add('show');
        if (pv.kind === 'pdf') pdfUpdatePageNo();
      } catch(e){ toast(e.message,false); }
    }
    function esc(s){ return String(s).replace(/[&<>]/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;'}[c])); }

    async function mkdir(){
      if (!canWrite) return toast('当前空间为只读，无法新建', false);
      const name = await showPrompt('请输入文件夹名称', '', '新建文件夹');
      if(name==null) return;
      if(!String(name).trim()) return toast('名称不能为空', false);
      try {
        await api('/api/v1/nodes/'+currentId+'/mkdir', {method:'POST', body:JSON.stringify({name:String(name).trim()})});
        toast('文件夹已创建'); refresh();
      } catch(e) { toast(e.message, false); }
    }

    function closeUploadPick(){ uploadPickModal.classList.remove('show'); }
    function openUploadPick(){ uploadPickModal.classList.add('show'); }
    function pickUploadFiles(){ closeUploadPick(); fileInput.click(); }
    function pickUploadFolder(){ closeUploadPick(); folderInput.click(); }

    async function ensureFolderPath(parts) {
      let parent = currentId;
      for (const name of parts) {
        if (!name) continue;
        const children = await api('/api/v1/nodes/'+parent+'/children');
        const found = (children.items || []).find(it => it.type === 'folder' && it.name === name);
        if (found) { parent = found.id; continue; }
        const created = await api('/api/v1/nodes/'+parent+'/mkdir', {method:'POST', body:JSON.stringify({name})});
        parent = created.id;
      }
      return parent;
    }

    // 同名冲突：弹窗让用户选择 覆盖（新版本）/ 自动重命名 / 跳过；可勾选应用到本次其余同名文件
    let conflictResolver = null;
    function askNameConflict(name, suggested, canOverwrite) {
      return new Promise((resolve) => {
        conflictResolver = resolve;
        document.getElementById('conflictName').textContent = name;
        document.getElementById('conflictNew').textContent = suggested || '';
        document.getElementById('conflictAll').checked = false;
        const ow = document.getElementById('conflictOverwrite');
        ow.disabled = !canOverwrite;
        ow.title = canOverwrite ? '' : '同名项是文件夹，不能覆盖';
        document.getElementById('conflictModal').classList.add('show');
        setTimeout(() => document.querySelector('#conflictModal [data-act="rename"]').focus(), 30);
      });
    }
    function resolveNameConflict(act) {
      document.getElementById('conflictModal').classList.remove('show');
      const all = document.getElementById('conflictAll').checked;
      const r = conflictResolver; conflictResolver = null;
      if (r) r({ act, all });
    }
    document.addEventListener('keydown', (e) => {
      if (e.key === 'Escape' && document.getElementById('conflictModal').classList.contains('show')) resolveNameConflict('skip');
    });

    // ctx.batch：本次上传中用户勾选"应用到其余同名文件"后的策略（overwrite | rename | skip）
    async function uploadOneFile(file, parentId, filename, ctx = {}) {
      const name = filename || file.name;
      const t = addTransfer(name);
      try {
        updateTransfer(t, 5);
        const buf = await file.arrayBuffer();
        updateTransfer(t, 20);
        const hashBuf = await crypto.subtle.digest('SHA-256', buf);
        const hash = [...new Uint8Array(hashBuf)].map(b=>b.toString(16).padStart(2,'0')).join('');
        updateTransfer(t, 35);
        let mode = '', up = null;
        for (;;) {
          try {
            up = await api('/api/v1/nodes/'+parentId+'/uploads', {method:'POST', body:JSON.stringify({filename:name, size:file.size, content_hash:hash, conflict:mode})});
            break;
          } catch (e) {
            if (!(e.status === 409 && e.data && e.data.code === 'name_conflict')) throw e;
            const existingIsFile = e.data.existing_type === 'file';
            let choice = ctx.batch || '';
            if (choice === 'overwrite' && !existingIsFile) choice = ''; // 同名是文件夹：不能覆盖，重新询问
            if (!choice) {
              const r = await askNameConflict(name, e.data.suggested_name, existingIsFile);
              choice = r.act;
              if (r.all) ctx.batch = r.act;
            }
            if (choice === 'skip') {
              updateTransfer(t, 100, 'done', '已跳过（同名）');
              return 'skipped';
            }
            mode = choice;
          }
        }
        updateTransfer(t, 50);
        const url = '/api/v1/uploads/'+up.upload_id+'/blob?token='+up.upload_token;
        const put = await fetch(url, {method:'PUT', body:buf});
        if (!put.ok) throw new Error('上传失败: '+name);
        updateTransfer(t, 85);
        const done = await api('/api/v1/uploads/'+up.upload_id+'/complete', {method:'POST', body:'{}'});
        let note = '完成';
        if (done.renamed) note = '已保存为 '+done.name;
        else if (done.overwritten) note = '已覆盖（新版本）';
        updateTransfer(t, 100, 'done', note);
        return done.renamed ? 'renamed' : (done.overwritten ? 'overwritten' : 'ok');
      } catch (e) {
        updateTransfer(t, 100, 'error', e.message || '失败');
        throw e;
      }
    }

    async function uploadFromInput(input){
      const files = [...(input.files || [])];
      input.value = '';
      if (!files.length) return;
      await uploadFileList(files);
    }

    async function uploadFileList(files) {
      if (!canWrite) return toast('当前空间为只读，无法上传', false);
      if (!files.length) return;
      showTransfer();
      toast('正在上传 '+files.length+' 个文件…');
      let ok = 0, fail = 0, skipped = 0;
      const ctx = { batch: '' };
      const folderCache = {};
      for (const file of files) {
        try {
          const rel = file.webkitRelativePath || file.name;
          const parts = rel.split('/').filter(Boolean);
          const filename = parts.pop();
          let parentId = currentId;
          if (parts.length) {
            const key = parts.join('/');
            if (!folderCache[key]) folderCache[key] = await ensureFolderPath(parts);
            parentId = folderCache[key];
          }
          const r = await uploadOneFile(file, parentId, filename, ctx);
          if (r === 'skipped') skipped++; else ok++;
        } catch (e) {
          fail++;
          console.warn(e);
        }
      }
      const extra = skipped ? '，跳过 '+skipped+' 个同名文件' : '';
      if (fail) toast('上传完成：成功 '+ok+'，失败 '+fail+extra, false);
      else toast('已上传 '+ok+' 个文件'+extra);
      await refresh();
    }

    function isExternalFileDrag(e) {
      const types = e.dataTransfer && e.dataTransfer.types ? [...e.dataTransfer.types] : [];
      return types.includes('Files') && !types.includes('application/x-fasteda-nodes');
    }
    (function setupDropZone(){
      const zone = document.getElementById('fileDropZone');
      const overlay = document.getElementById('dropOverlay');
      if (!zone) return;
      let dragDepth = 0;
      zone.addEventListener('dragenter', (e) => {
        if (!isExternalFileDrag(e)) return;
        e.preventDefault();
        dragDepth++;
        zone.classList.add('drag-over');
        overlay.classList.remove('hidden');
      });
      zone.addEventListener('dragover', (e) => {
        if (!isExternalFileDrag(e)) return;
        e.preventDefault();
        e.dataTransfer.dropEffect = 'copy';
      });
      zone.addEventListener('dragleave', (e) => {
        if (!isExternalFileDrag(e)) return;
        dragDepth = Math.max(0, dragDepth - 1);
        if (dragDepth === 0) {
          zone.classList.remove('drag-over');
          overlay.classList.add('hidden');
        }
      });
      zone.addEventListener('drop', async (e) => {
        if (!isExternalFileDrag(e)) return;
        e.preventDefault();
        e.stopPropagation();
        dragDepth = 0;
        zone.classList.remove('drag-over');
        overlay.classList.add('hidden');
        const files = [...(e.dataTransfer.files || [])];
        if (files.length) await uploadFileList(files);
      });
    })();

    function selectFileQuiet(id, name){
      setSelection([id], id);
      selectedFile = { id, name };
    }
    function selectFile(id, name){
      selectFileQuiet(id, name);
    }

    async function download(id){
      try {
        const d = await api('/api/v1/nodes/'+id+'/download');
        const a = document.createElement('a');
        a.href = d.url;
        a.download = '';
        a.rel = 'noopener';
        document.body.appendChild(a);
        a.click();
        a.remove();
      } catch(e){ toast(e.message,false); }
    }

    async function openEditor(id){
      try {
        const s = await api('/api/v1/nodes/'+id+'/office/session', {method:'POST', body:'{}'});
        if (s.editor_mode === 'document_server' || s.editor_mode === 'wasm_office' || s.editor_mode === 'web_office' || s.editor_mode === 'builtin_text') {
          window.open(s.editor_url, '_blank');
          return;
        }
        previewTitle.textContent = s.filename || '无法在线编辑';
        previewBody.innerHTML = '<p class="muted">'+(s.message || '此文件不支持在线编辑。')+'</p>' +
          (s.download_url ? ('<p style="margin-top:0.75rem"><a class="btn btn-primary" href="'+s.download_url+'">下载原文件</a></p>') : '');
        previewModal.classList.add('show');
      } catch(e){ toast(e.message,false); }
    }

    let revNodeId = null;
    function closeRevModal(){ revModal.classList.remove('show'); revNodeId = null; }
    async function openRevisions(id){
      const it = itemsById[id];
      if (!it || it.type === 'folder') return toast('请选择文件查看版本', false);
      revNodeId = id;
      revModalName.textContent = it.name;
      revList.innerHTML = '<div class="empty">加载中…</div>';
      revModal.classList.add('show');
      try {
        const d = await api('/api/v1/nodes/'+id+'/revisions');
        const items = d.items || [];
        if (!items.length) {
          revList.innerHTML = '<div class="empty">暂无历史版本</div>';
          return;
        }
        const currentHash = it.content_hash || '';
        revList.innerHTML = items.map((r, idx) => {
          const isCur = (currentHash && r.blob_key === currentHash) || idx === 0;
          const badge = isCur ? ' · 当前' : '';
          return `<div class="rev-row" data-rev="${r.id}">
            <div class="rev-meta">
              <strong>版本 ${r.version_no}${badge}</strong>
              <span class="muted">${fmtMtime(r.created_at)} · ${esc(r.source||'')} · ${esc(r.message||'')}</span>
            </div>
            <div class="rev-actions">
              <button type="button" class="btn btn-sm" onclick="openRevisionVersion('${id}','${r.id}')">打开/下载</button>
              <button type="button" class="btn btn-sm btn-primary" onclick="restoreRevision('${id}','${r.id}',${r.version_no})">恢复</button>
            </div>
          </div>`;
        }).join('');
      } catch(e){
        revList.innerHTML = '<div class="empty">'+(e.message||'加载失败')+'</div>';
      }
    }
    async function openRevisionVersion(nodeId, revId){
      try {
        const d = await api('/api/v1/nodes/'+nodeId+'/revisions/'+revId+'/download');
        const a = document.createElement('a');
        a.href = d.url;
        a.download = d.name || '';
        a.rel = 'noopener';
        document.body.appendChild(a);
        a.click();
        a.remove();
        toast('已下载版本 v'+(d.version_no||'')+'，可用本地软件打开');
      } catch(e){ toast(e.message,false); }
    }
    async function restoreRevision(nodeId, revId, ver){
      if (!await showConfirm('确定恢复到版本 '+ver+'？将生成新的当前版本。', '恢复版本', {okText:'恢复'})) return;
      try {
        await api('/api/v1/nodes/'+nodeId+'/revisions/'+revId+'/restore', {method:'POST', body:'{}'});
        toast('已恢复到版本 '+ver);
        await openRevisions(nodeId);
        await refresh();
      } catch(e){ toast(e.message,false); }
    }

    async function trash(id){
      if (!canWrite) return toast('当前空间为只读', false);
      if (!await showConfirm('确定将此项移入回收站？', '删除确认', {danger:true, okText:'移入回收站'})) return;
      try {
        await api('/api/v1/nodes/'+id+'/trash', {method:'POST', body:'{}'});
        selectedIds.delete(id);
        toast('已移入回收站'); refresh(); refreshQuota();
      } catch(e){ toast(e.message,false); }
    }

    async function loadAudit(){
      try {
        const d = await api('/api/v1/audit');
        const items = d.items || [];
        auditBody.innerHTML = items.length
          ? items.map(i=>`<tr><td class="muted">${(i.created_at||'').replace('T',' ').slice(0,19)}</td><td>${i.action||''}</td><td class="muted">${i.resource_id||''}</td><td>${i.detail||''}</td></tr>`).join('')
          : '<tr><td colspan="4"><div class="empty">暂无审计记录</div></td></tr>';
      } catch(e){ toast(e.message,false); }
    }

    let connectorsById = {};
    function syncConnPortFromTLS() {
      const tls = connTLS.checked;
      const cur = Number(connPort.value);
      // Auto-switch when empty or still on the other mode's default.
      if (!cur || cur === 389 || cur === 636) {
        connPort.value = tls ? 636 : 389;
      }
    }
    function resetConnForm() {
      connEditId.value = '';
      connFormTitle.textContent = '添加目录连接器';
      connType.value = 'windows_ad';
      connHost.value = '';
      connTLS.checked = true;
      connPort.value = 636;
      connBindDN.value = '';
      connBindPass.value = '';
      connBindPass.placeholder = '服务账号密码；编辑时留空表示不修改';
      connBaseDN.value = '';
      connFilter.value = '';
      if (connAutoSync) connAutoSync.checked = true;
      if (connSyncInterval) connSyncInterval.value = 60;
      if (connJitProvision) connJitProvision.checked = true;
      connMissingPolicy.value = 'mark';
      connEnabled.checked = true;
      connEnabledWrap.classList.add('hidden');
      btnCancelConnEdit.style.display = 'none';
      btnSaveConn.textContent = '测试并保存';
    }
    function editConnector(id) {
      const c = connectorsById[id];
      if (!c) return;
      connEditId.value = id;
      connFormTitle.textContent = '编辑目录连接器';
      connType.value = c.type || 'windows_ad';
      connHost.value = c.host || '';
      connTLS.checked = !!c.use_tls;
      connPort.value = c.port || (c.use_tls ? 636 : 389);
      connBindDN.value = c.bind_dn || '';
      connBindPass.value = '';
      connBindPass.placeholder = '留空则保留原密码';
      connBaseDN.value = c.base_dn || '';
      connFilter.value = c.user_filter || '';
      if (connAutoSync) connAutoSync.checked = !!c.auto_sync;
      if (connSyncInterval) connSyncInterval.value = c.sync_interval_min || 60;
      if (connJitProvision) connJitProvision.checked = c.jit_provision !== false;
      connMissingPolicy.value = c.missing_policy || 'mark';
      connEnabled.checked = !!c.enabled;
      connEnabledWrap.classList.remove('hidden');
      btnCancelConnEdit.style.display = '';
      btnSaveConn.textContent = '测试并保存修改';
      dirAdminForm.scrollIntoView({ behavior: 'smooth', block: 'nearest' });
    }
    async function deleteConnector(id) {
      if (!isAdmin) return toast('仅管理员可操作', false);
      const c = connectorsById[id];
      const n = c && c.account_count != null ? Number(c.account_count) : 0;
      const tip = n > 0
        ? '确定删除连接器「'+(c&&c.host||id)+'」？该目录同步 / 导入的约 '+n+' 个账号也会一并删除（管理员与手动关联的本地账号会保留）。'
        : '确定删除连接器「'+(c&&c.host||id)+'」？该目录同步 / 导入的账号也会一并删除。';
      if (!await showConfirm(tip, '删除连接器', {danger:true, okText:'删除'})) return;
      try {
        const res = await api('/api/v1/directory-connectors/'+id, {method:'DELETE'});
        const gone = res && res.deleted_users != null ? Number(res.deleted_users) : 0;
        toast(gone > 0 ? ('已删除连接器，并删除 '+gone+' 个目录账号') : '已删除连接器');
        if (connEditId.value === id) resetConnForm();
        loadConns();
        if (typeof loadDirAccounts === 'function') loadDirAccounts();
      } catch(e){ toast(e.message,false); }
    }
    async function syncConnector(id) {
      if (!isAdmin) return toast('仅管理员可同步', false);
      const c = connectorsById[id];
      const label = (c && (c.host || c.id)) || id;
      if (!await showConfirm('确定立即从「'+label+'」同步目录用户？同步期间请勿关闭页面。', '立即同步', {okText:'开始同步'})) return;
      const btns = [...document.querySelectorAll('button')].filter(b => (b.getAttribute('onclick')||'') === "syncConnector('"+id+"')");
      btns.forEach(b => { b.disabled = true; b.dataset.prev = b.textContent; b.textContent = '正在同步…'; });
      toast('正在同步目录用户，请稍候…');
      try {
        const res = await api('/api/v1/directory-connectors/'+id+'/sync', {method:'POST', body:'{}'});
        const summary = res.summary || ('共 ' + (res.total||0) + ' 人');
        toast('同步完成：' + summary);
        loadConns();
        if (typeof loadDirAccounts === 'function') loadDirAccounts();
      } catch(e){ toast(e.message, false); }
      finally {
        btns.forEach(b => { b.disabled = false; b.textContent = b.dataset.prev || '立即同步'; });
      }
    }
    function openImportDir(id) {
      const c = connectorsById[id];
      if (!c) return;
      document.getElementById('importConnId').value = id;
      document.getElementById('importConnLabel').textContent = (c.type === 'freeipa' ? 'FreeIPA' : 'Windows AD') + ' · ' + (c.host || '');
      document.getElementById('dirImportCard').classList.remove('hidden');
      document.getElementById('importCsvText').focus();
    }
    async function submitImportDirUsers() {
      const id = document.getElementById('importConnId').value;
      const csv = document.getElementById('importCsvText').value.trim();
      if (!id || !csv) return toast('请输入要导入的用户行', false);
      try {
        const res = await api('/api/v1/directory-connectors/'+id+'/import', {method:'POST', body: JSON.stringify({csv})});
        toast('导入完成：' + (res.summary || ''));
        document.getElementById('importCsvText').value = '';
        document.getElementById('dirImportCard').classList.add('hidden');
        loadConns();
      } catch(e){ toast(e.message, false); }
    }
    async function loadConns(){
      try {
        const d = await api('/api/v1/directory-connectors');
        const items = d.items || [];
        connectorsById = {};
        items.forEach(c => { connectorsById[c.id] = c; });
        if (typeof dirAccConn !== 'undefined' && dirAccConn) {
          const cur = dirAccConn.value;
          dirAccConn.innerHTML = '<option value="">全部连接器</option>' + items.map(c => `<option value="${esc(c.id)}">${esc(typeLabelOf(c.type))} · ${esc(c.host||'')}</option>`).join('');
          dirAccConn.value = cur;
        }
        if (items[0] && bindConnId && !bindConnId.value) bindConnId.value = items[0].id;
        const typeLabel = { windows_ad: 'Windows AD', freeipa: 'FreeIPA' };
        connBody.innerHTML = items.length ? items.map(c => {
          const ops = isAdmin
            ? `<button type="button" class="btn btn-sm btn-primary" onclick="syncConnector('${c.id}')">立即同步</button>
               <button type="button" class="btn btn-sm" onclick="openImportDir('${c.id}')">导入</button>
               <button type="button" class="btn btn-sm" onclick="editConnector('${c.id}')">编辑</button>
               <button type="button" class="btn btn-sm" onclick="deleteConnector('${c.id}')">删除</button>`
            : '';
          const syncPolicy = (c.auto_sync ? `自动同步 · 每 ${c.sync_interval_min||60} 分钟` : '手动同步')
            + (c.jit_provision !== false ? '<br><span class="muted">首次登录自动开户</span>' : '')
            + '<br><span class="muted">离职账号：' + (c.missing_policy === 'disable' ? '自动停用' : '仅标记') + '</span>';
          const lastSync = c.last_sync_at
            ? `<div>${esc(fmtMtime(c.last_sync_at))}</div><div class="muted" style="font-size:0.78rem">${esc(c.last_sync_summary||'')}</div>`
            : '<span class="muted">尚未同步</span>';
          return `<tr>
          <td>
            <div style="font-weight:600">${esc(typeLabel[c.type] || c.type)}</div>
            <div class="muted" style="font-size:0.82rem">${esc(c.host||'')}:${c.port||''}${c.use_tls?' · TLS':''}</div>
            <div style="font-size:0.8rem;margin-top:2px"><a href="javascript:void(0)" onclick="filterDirAccounts('${esc(c.id)}')" style="color:var(--accent);text-decoration:none">已同步账号 ${c.account_count||0} 个 →</a></div>
            <div class="muted" style="font-size:0.74rem;margin-top:2px">ID: <code>${esc((c.id||'').slice(0,8))}</code> <a href="javascript:void(0)" onclick="copyConnId('${esc(c.id)}')" style="color:var(--accent);text-decoration:none;margin-left:4px">复制</a></div>
          </td>
          <td class="muted" style="font-size:0.82rem;word-break:break-all">${esc(c.base_dn||'—')}</td>
          <td style="font-size:0.82rem">${syncPolicy}</td>
          <td style="font-size:0.82rem">${lastSync}</td>
          <td>${c.enabled ? '<span style="color:var(--accent);font-weight:600">启用</span>' : '<span class="muted">停用</span>'}</td>
          <td style="white-space:nowrap;text-align:right">${ops}</td>
        </tr>`;
        }).join('') : '<tr><td colspan="6"><div class="empty">尚未配置目录连接器</div></td></tr>';
      } catch(e){ toast(e.message,false); }
    }

    function typeLabelOf(t){ return t === 'freeipa' ? 'FreeIPA' : 'Windows AD'; }
    // ——— 通用翻页条 ———
    function renderPager(el, { page, pageSize, total, totalPages, onPage, onSize }) {
      if (!el) return;
      const tot = Number(total) || 0;
      const ps = Number(pageSize) || 20;
      const tp = Math.max(1, Number(totalPages) || Math.ceil(tot / ps) || 1);
      const cur = Math.min(Math.max(1, Number(page) || 1), tp);
      if (tot === 0) { el.innerHTML = ''; return; }
      el.innerHTML = `<div class="pager-bar">
        <span class="muted">共 <b>${tot}</b> 条 · 第 <b>${cur}</b> / ${tp} 页</span>
        <div class="pager-ctrl">
          <select class="toolbar-select" data-pg-size title="每页条数">
            ${[20, 50, 100].map(n => `<option value="${n}"${n === ps ? ' selected' : ''}>${n} 条/页</option>`).join('')}
          </select>
          <button type="button" class="btn btn-sm" data-pg-act="first" ${cur <= 1 ? 'disabled' : ''}>首页</button>
          <button type="button" class="btn btn-sm" data-pg-act="prev" ${cur <= 1 ? 'disabled' : ''}>上一页</button>
          ${tp > 1 ? `<input type="number" min="1" max="${tp}" value="${cur}" data-pg-jump title="输入页码后回车跳转" /><button type="button" class="btn btn-sm" data-pg-act="go">跳转</button>` : ''}
          <button type="button" class="btn btn-sm" data-pg-act="next" ${cur >= tp ? 'disabled' : ''}>下一页</button>
          <button type="button" class="btn btn-sm" data-pg-act="last" ${cur >= tp ? 'disabled' : ''}>末页</button>
        </div>
      </div>`;
      const sel = el.querySelector('[data-pg-size]');
      if (sel) sel.onchange = () => onSize && onSize(Number(sel.value) || 20);
      const jump = () => {
        const inp = el.querySelector('[data-pg-jump]');
        if (!inp) return;
        const v = Math.min(Math.max(1, parseInt(inp.value, 10) || 1), tp);
        if (v !== cur) onPage && onPage(v);
      };
      const inp = el.querySelector('[data-pg-jump]');
      if (inp) inp.onkeydown = e => { if (e.key === 'Enter') { e.preventDefault(); jump(); } };
      el.querySelectorAll('[data-pg-act]').forEach(btn => {
        btn.onclick = () => {
          const act = btn.dataset.pgAct;
          if (act === 'first' && cur > 1) onPage(1);
          else if (act === 'prev' && cur > 1) onPage(cur - 1);
          else if (act === 'next' && cur < tp) onPage(cur + 1);
          else if (act === 'last' && cur < tp) onPage(tp);
          else if (act === 'go') jump();
        };
      });
    }

    const dirAccSelected = new Set();
    let dirAccTimer = null, dirAccPage = 1, dirAccPageSize = 20;
    function dirAccFilterChange(){ dirAccPage = 1; dirAccSelected.clear(); loadDirAccounts(); }
    function dirAccDebounce(){ clearTimeout(dirAccTimer); dirAccTimer = setTimeout(() => { dirAccPage = 1; dirAccSelected.clear(); loadDirAccounts(); }, 250); }
    function filterDirAccounts(cid){
      dirAccConn.value = cid; dirAccStatus.value = ''; dirAccPage = 1; dirAccSelected.clear();
      loadDirAccounts();
      dirAccountsCard.scrollIntoView({behavior:'smooth', block:'start'});
    }
    function dirAccUpdateSel(){
      dirAccSel.textContent = dirAccSelected.size;
      const cbs = [...dirAccBody.querySelectorAll('input[data-uid]')];
      dirAccAll.checked = cbs.length > 0 && cbs.every(cb => dirAccSelected.has(cb.dataset.uid));
      dirAccAll.indeterminate = !dirAccAll.checked && cbs.some(cb => dirAccSelected.has(cb.dataset.uid));
    }
    function dirAccToggle(id, on){ if (on) dirAccSelected.add(id); else dirAccSelected.delete(id); dirAccUpdateSel(); }
    function dirAccToggleAll(on){
      dirAccBody.querySelectorAll('input[data-uid]').forEach(cb => { cb.checked = on; if (on) dirAccSelected.add(cb.dataset.uid); else dirAccSelected.delete(cb.dataset.uid); });
      dirAccUpdateSel();
    }
    async function loadDirAccounts(){
      if (!isAdmin) return;
      try {
        const qs = new URLSearchParams();
        if (dirAccConn.value) qs.set('connector_id', dirAccConn.value);
        if (dirAccStatus.value) qs.set('status', dirAccStatus.value);
        if (dirAccQ.value.trim()) qs.set('q', dirAccQ.value.trim());
        qs.set('page', String(dirAccPage));
        qs.set('page_size', String(dirAccPageSize));
        const d = await api('/api/v1/admin/directory-accounts?' + qs);
        const items = d.items || [];
        if (items.length === 0 && dirAccPage > 1 && (d.total || 0) > 0) {
          dirAccPage = d.total_pages || 1;
          return loadDirAccounts();
        }
        const st = d.stats || {};
        dirAccStats.innerHTML = [['总计', st.total, ''], ['正常', st.active, 'active'], ['已停用', st.disabled, 'disabled'], ['目录中已不存在', st.missing, 'missing']]
          .map(([l, n, k]) => `<a href="javascript:void(0)" onclick="dirAccStatus.value='${k}';dirAccFilterChange()" style="padding:0.3rem 0.7rem;border:1px solid var(--line-strong);border-radius:999px;font-size:0.82rem;text-decoration:none;color:inherit;${k && n ? (k==='missing'?'border-color:var(--warn);color:var(--warn);':'') : ''}">${l} <b>${n||0}</b></a>`).join('');
        const srcLabel = { sync: '目录同步', import: '批量导入', jit: '首次登录开户', bind: '手动关联' };
        dirAccBody.innerHTML = items.length ? items.map(x => {
          const badge = [];
          if (x.disabled) badge.push(`<span style="color:var(--danger);font-weight:600">已停用${x.auto_disabled?'（自动）':''}</span>`);
          else badge.push('<span style="color:var(--accent);font-weight:600">正常</span>');
          if (x.status === 'missing') badge.push('<span style="color:var(--warn);font-size:0.78rem">目录中已不存在</span>');
          const quota = x.limit_bytes ? `${fmtSize(x.used_bytes)} / ${fmtSize(x.limit_bytes)}` : fmtSize(x.used_bytes);
          const pct = x.limit_bytes ? Math.min(100, Math.round(x.used_bytes * 100 / x.limit_bytes)) : 0;
          const self = x.user_id === (meProfile && meProfile.id);
          return `<tr>
            <td><input type="checkbox" data-uid="${esc(x.user_id)}" ${dirAccSelected.has(x.user_id)?'checked':''} onchange="dirAccToggle('${esc(x.user_id)}', this.checked)" /></td>
            <td><div style="font-weight:600">${esc(x.display_name||x.directory_username)}</div>
              <div class="muted" style="font-size:0.78rem">${esc(x.directory_username)} · ${esc(x.email)}</div></td>
            <td style="font-size:0.82rem">${esc(typeLabelOf(x.connector_type))}<div class="muted" style="font-size:0.75rem">${esc(x.connector_host)} · ${esc(srcLabel[x.source]||x.source)}</div></td>
            <td style="font-size:0.82rem">${esc(x.departments||'—')}</td>
            <td style="font-size:0.82rem">${badge.join('<br>')}</td>
            <td style="font-size:0.82rem">${x.last_login_at ? esc(fmtMtime(x.last_login_at)) : '<span class="muted">从未登录</span>'}${x.last_seen_at ? `<div class="muted" style="font-size:0.75rem">目录确认 ${esc(fmtMtime(x.last_seen_at))}</div>` : ''}</td>
            <td style="font-size:0.82rem">${esc(quota)}${x.limit_bytes ? `<div style="height:4px;background:#e5e7eb;border-radius:3px;margin-top:3px"><div style="height:4px;width:${pct}%;background:${pct>90?'var(--danger)':'var(--accent)'};border-radius:3px"></div></div>` : ''}</td>
            <td style="white-space:nowrap;text-align:right">
              <button type="button" class="btn btn-sm" ${self?'disabled':''} onclick="dirAccOne('${esc(x.user_id)}','${x.disabled?'enable':'disable'}')">${x.disabled?'启用':'停用'}</button>
            </td></tr>`;
        }).join('') : '<tr><td colspan="8"><div class="empty">暂无目录账号。请先「立即同步」或「导入」。</div></td></tr>';
        dirAccUpdateSel();
        renderPager(dirAccPager, {
          page: dirAccPage, pageSize: dirAccPageSize, total: d.total || 0, totalPages: d.total_pages || 0,
          onPage: p => { dirAccPage = p; loadDirAccounts(); },
          onSize: s => { dirAccPageSize = s; dirAccPage = 1; loadDirAccounts(); }
        });
      } catch(e){ toast(e.message,false); }
    }
    function dirAccOne(id, action){ dirAccSelected.clear(); dirAccSelected.add(id); dirAccBatch(action); }
    async function dirAccBatch(action){
      const ids = [...dirAccSelected];
      if (!ids.length) return toast('请先勾选账号', false);
      const body = { action, user_ids: ids };
      const name = { enable:'启用', disable:'停用', unbind:'解除关联', set_quota:'设置配额' }[action];
      if (action === 'set_quota') {
        const v = await showPrompt('为选中的 ' + ids.length + ' 个账号设置个人空间配额（GB）', '10', '设置配额');
        if (v === false || v === null || v === undefined) return;
        const n = Number(v);
        if (!(n > 0)) return toast('请输入大于 0 的数字', false);
        body.limit_gb = n;
      } else {
        const msg = action === 'unbind'
          ? '确定解除选中 ' + ids.length + ' 个账号与目录的关联？账号及其文件保留，但不能再用目录密码登录（重新同步会再次关联）。'
          : '确定' + name + '选中的 ' + ids.length + ' 个账号？' + (action === 'disable' ? '被停用的用户会立即无法访问。' : '');
        if (!await showConfirm(msg, name + '账号', {danger: action !== 'enable', okText: name})) return;
      }
      try {
        const r = await api('/api/v1/admin/directory-accounts/batch', {method:'POST', body: JSON.stringify(body)});
        const sk = (r.skipped||[]).length;
        toast(name + '完成：' + r.updated + ' 个' + (sk ? '，跳过 ' + sk + ' 个（' + r.skipped[0].reason + '）' : ''), !sk || r.updated > 0);
        dirAccSelected.clear();
        loadDirAccounts(); loadConns();
      } catch(e){ toast(e.message,false); }
    }
    function copyConnId(id){
      const done = () => toast('已复制连接器 ID');
      if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(id).then(done, () => { if (bindConnId) bindConnId.value = id; toast('已填入关联表单'); });
      } else if (bindConnId) { bindConnId.value = id; toast('已填入关联表单'); }
      if (bindConnId) bindConnId.value = id;
    }

    function connectorPayload() {
      const typ = connType.value;
      const host = connHost.value.trim();
      const bind = connBindDN.value.trim();
      let filter = connFilter.value.trim();
      if (!filter) filter = typ === 'freeipa' ? '(uid={username})' : '(sAMAccountName={username})';
      const editId = connEditId.value.trim();
      const body = {
        type: typ, host,
        port: Number(connPort.value) || (connTLS.checked ? 636 : 389),
        use_tls: connTLS.checked,
        bind_dn: bind,
        bind_password: connBindPass.value,
        base_dn: connBaseDN.value.trim(),
        user_filter: filter,
        auto_sync: connAutoSync ? connAutoSync.checked : false,
        sync_interval_min: connSyncInterval ? (Number(connSyncInterval.value) || 60) : 60,
        jit_provision: connJitProvision ? connJitProvision.checked : true,
        missing_policy: connMissingPolicy.value,
      };
      if (editId) {
        body.id = editId;
        body.enabled = connEnabled.checked;
      }
      return body;
    }
    function setConnBusy(on) {
      btnTestConn.disabled = on;
      btnSaveConn.disabled = on;
      if (on) {
        btnSaveConn.dataset.prev = btnSaveConn.textContent;
        btnSaveConn.textContent = '正在测试连接…';
      } else if (btnSaveConn.dataset.prev) {
        btnSaveConn.textContent = btnSaveConn.dataset.prev;
      }
    }
    async function testConnector() {
      if (!isAdmin) return toast('仅管理员可配置', false);
      const body = connectorPayload();
      if (!body.host) return toast('请填写主机', false);
      if (body.bind_dn && !/@/.test(body.bind_dn) && !/=/.test(body.bind_dn)) {
        return toast('Bind DN 请使用 user@domain 或标准 DN（如 CN=…,DC=…）', false);
      }
      setConnBusy(true);
      try {
        const d = await api('/api/v1/directory-connectors/test', {method:'POST', body: JSON.stringify(body)});
        toast(d.message || '连接成功');
      } catch (e) { toast(e.message, false); }
      finally { setConnBusy(false); }
    }
    async function saveConnector(){
      if (!isAdmin) return toast('仅管理员可配置', false);
      const body = connectorPayload();
      if (!body.host) return toast('请填写主机', false);
      if (body.bind_dn && !/@/.test(body.bind_dn) && !/=/.test(body.bind_dn)) {
        return toast('Bind DN 请使用 user@domain 或标准 DN（如 CN=…,DC=…）', false);
      }
      const editId = connEditId.value.trim();
      const saveBody = Object.assign({}, body);
      delete saveBody.id;
      setConnBusy(true);
      let ok = false;
      try {
        if (editId) {
          await api('/api/v1/directory-connectors/'+editId, {method:'PUT', body:JSON.stringify(saveBody)});
        } else {
          await api('/api/v1/directory-connectors', {method:'POST', body:JSON.stringify(saveBody)});
        }
        ok = true;
      } catch(e){ toast(e.message,false); }
      finally { setConnBusy(false); }
      if (!ok) return;
      toast(editId ? '连接成功，已保存修改' : '连接成功，已添加');
      resetConnForm();
      loadConns();
    }

    function apiExampleText() {
      return 'curl -H "Authorization: Bearer <token>" \\\n  ' + location.origin + '/api/v1/me';
    }
    async function loadApiTokens() {
      const ex = document.getElementById('apiExample');
      if (ex && !ex.textContent) ex.textContent = apiExampleText();
      const body = document.getElementById('apiTokenBody');
      if (!body) return;
      try {
        const d = await api('/api/v1/api-tokens');
        const items = d.items || [];
        if (!items.length) {
          body.innerHTML = '<tr><td colspan="5"><div class="empty" style="padding:1.25rem"><strong>还没有 Token</strong>在右侧创建一个，即可从脚本调用接口</div></td></tr>';
          return;
        }
        body.innerHTML = items.map(it => {
          const dead = !!it.revoked;
          const expired = !dead && it.expires_at && new Date(it.expires_at).getTime() < Date.now();
          const status = dead ? '<span class="api-status off">已撤销</span>' : (expired ? '<span class="api-status off">已过期</span>' : '<span class="api-status on">有效</span>');
          const act = (dead || expired) ? '' : `<button type="button" class="btn btn-sm" style="width:auto;color:var(--danger)" data-id="${esc(it.id)}" data-name="${esc(it.name||'').replace(/"/g,'&quot;')}" onclick="revokeApiToken(this.dataset.id, this.dataset.name)">撤销</button>`;
          return `<tr><td>${esc(it.name||'—')}</td><td class="muted">${esc(fmtMtime(it.created_at))}</td><td class="muted">${esc(fmtMtime(it.expires_at))}</td><td>${status}</td><td>${act}</td></tr>`;
        }).join('');
      } catch (e) {
        body.innerHTML = '<tr><td colspan="5" class="muted">' + esc(e.message || '加载失败') + '</td></tr>';
      }
    }
    async function createToken() {
      const name = (document.getElementById('apiTokenName').value || '').trim();
      if (!name) return toast('请填写 Token 名称', false);
      const days = Number(document.getElementById('apiTokenDays').value) || 90;
      try {
        const d = await api('/api/v1/api-tokens', {method:'POST', body:JSON.stringify({name, expire_days: days})});
        document.getElementById('apiTokenValue').textContent = d.token || '';
        document.getElementById('apiTokenMeta').textContent = (d.name || name) + ' · 有效至 ' + fmtMtime(d.expires_at);
        document.getElementById('apiTokenReveal').classList.remove('hidden');
        document.getElementById('apiTokenName').value = '';
        toast('Token 已创建，请立即复制');
        loadApiTokens();
      } catch (e) { toast(e.message, false); }
    }
    async function revokeApiToken(id, name) {
      const ok = await showDialog({ title: '撤销 Token', message: '撤销「' + name + '」后，使用它的脚本和设备会立即无法访问。此操作不能恢复。', mode: 'confirm', okText: '撤销', danger: true });
      if (!ok) return;
      try {
        await api('/api/v1/api-tokens/' + id, {method:'DELETE'});
        toast('已撤销');
        loadApiTokens();
      } catch (e) { toast(e.message, false); }
    }


    let searchMode = false;
    let trashSelected = new Set();

    async function refreshQuota() {
      if (!currentWs) return;
      try {
        const q = currentWs.quota || await api('/api/v1/quota?workspace_id='+encodeURIComponent(currentWs.id));
        const used = Number(q.used_bytes||0), limit = Number(q.limit_bytes||1);
        const pct = Math.min(100, Math.round(used / Math.max(limit,1) * 100));
        quotaText.textContent = fmtSize(used) + ' / ' + fmtSize(limit);
        quotaFill.style.width = pct + '%';
        quotaFill.style.background = pct > 90 ? 'var(--danger)' : 'var(--accent)';
        if (currentWs.quota) {
          // also fetch fresh
          const fresh = await api('/api/v1/quota?workspace_id='+encodeURIComponent(currentWs.id));
          currentWs.quota = fresh;
          const u2 = Number(fresh.used_bytes||0), l2 = Number(fresh.limit_bytes||1);
          const p2 = Math.min(100, Math.round(u2 / Math.max(l2,1) * 100));
          quotaText.textContent = fmtSize(u2) + ' / ' + fmtSize(l2);
          quotaFill.style.width = p2 + '%';
        }
      } catch(e) {
        quotaText.textContent = '—';
        quotaFill.style.width = '0%';
      }
    }

    async function doSearch() {
      if (!currentWs) return;
      const q = (searchInput.value || '').trim();
      if (!q) { clearSearch(); return; }
      try {
        const d = await api('/api/v1/workspaces/'+currentWs.id+'/search?q='+encodeURIComponent(q));
        const items = d.items || [];
        searchMode = true;
        searchBanner.style.display = 'flex';
        searchBanner.classList.add('show');
        searchBannerText.textContent = '搜索「'+q+'」· '+items.length+' 项';
        itemsById = {};
        items.forEach(it => { itemsById[it.id] = it; });
        if (!items.length) {
          fileBody.innerHTML = '<tr><td colspan="5"><div class="empty">未找到匹配文件</div></td></tr>';
        } else {
          fileBody.innerHTML = items.map(it => {
            const open = it.type==='folder'
              ? `onclick="openSearchHit('${it.id}','${esc(it.name)}',true)"`
              : `onclick="openSearchHit('${it.id}','${esc(it.name)}',false)"`;
            return `<tr class="file-row" data-id="${it.id}">
              <td class="col-check"></td>
              <td ${open} style="cursor:pointer">${fileIcon(it)} <span style="margin-left:0.35rem">${esc(it.name)}</span></td>
              <td class="col-mtime muted">${fmtMtime(it.updated_at)}</td>
              <td class="col-size muted">${it.type==='folder'?'—':fmtSize(it.size)}</td>
              <td class="col-ops"><button type="button" class="btn btn-sm" onclick="event.stopPropagation();renameNode('${it.id}','${esc(it.name)}')">重命名</button></td>
            </tr>`;
          }).join('');
        }
        tab('files');
      } catch(e){ toast(e.message,false); }
    }
    function clearSearch() {
      searchMode = false;
      searchInput.value = '';
      searchBanner.style.display = 'none';
      searchBanner.classList.remove('show');
      refresh();
    }
    async function openSearchHit(id, name, isFolder) {
      if (isFolder) {
        // navigate into folder as new stack root under workspace
        currentId = id;
        stack = [{ id: rootId, name: currentWs.name || '根目录' }, { id, name }];
        clearSearch();
        await refresh();
      } else {
        openItem(id);
      }
    }

    async function renameNode(id, oldName) {
      if (!canWrite) return toast('当前空间为只读', false);
      const name = await showPrompt('新名称', oldName || '', '重命名');
      if (name == null) return;
      const n = String(name).trim();
      if (!n) return toast('名称不能为空', false);
      try {
        await api('/api/v1/nodes/'+id+'/rename', {method:'POST', body:JSON.stringify({name:n})});
        toast('已重命名');
        refresh();
      } catch(e){ toast(e.message,false); }
    }
    async function copyNode(id) {
      if (!canWrite) return toast('当前空间为只读', false);
      try {
        await api('/api/v1/nodes/'+id+'/copy', {method:'POST', body:JSON.stringify({parent_id: currentId})});
        toast('已创建副本');
        refresh(); refreshQuota();
      } catch(e){ toast(e.message,false); }
    }
    async function bulkCopy() {
      if (!canWrite) return toast('当前空间为只读', false);
      const ids = [...selectedIds];
      if (!ids.length) return;
      let ok=0, fail=0;
      for (const id of ids) {
        try { await api('/api/v1/nodes/'+id+'/copy', {method:'POST', body:JSON.stringify({parent_id: currentId})}); ok++; }
        catch { fail++; }
      }
      toast(fail ? ('复制完成：成功 '+ok+'，失败 '+fail) : ('已复制 '+ok+' 项'), !fail);
      clearSelection(); refresh(); refreshQuota();
    }

    async function loadTrash() {
      if (!currentWs) return;
      try {
        const d = await api('/api/v1/trash?workspace_id='+encodeURIComponent(currentWs.id));
        const items = d.items || [];
        trashSelected = new Set([...trashSelected].filter(id => items.some(i=>i.id===id)));
        trashBody.innerHTML = items.length ? items.map(it => `<tr data-id="${it.id}">
          <td class="col-check"><input type="checkbox" class="check" ${trashSelected.has(it.id)?'checked':''} onchange="toggleTrashSel('${it.id}',this.checked)" /></td>
          <td>${fileIcon(it)} <span style="margin-left:0.35rem">${esc(it.name)}</span></td>
          <td class="muted">${fmtMtime(it.trashed_at)}</td>
          <td class="muted">${it.type==='folder'?'—':fmtSize(it.size)}</td>
          <td style="white-space:nowrap">
            <button type="button" class="btn btn-sm" onclick="restoreTrashItem('${it.id}')">恢复</button>
            <button type="button" class="btn btn-sm" onclick="purgeTrashItem('${it.id}')">彻底删除</button>
          </td>
        </tr>`).join('') : '<tr><td colspan="5"><div class="empty">回收站为空</div></td></tr>';
      } catch(e){ toast(e.message,false); }
    }
    function toggleTrashSel(id, on) { if (on) trashSelected.add(id); else trashSelected.delete(id); }
    function toggleTrashCheckAll(el) {
      trashBody.querySelectorAll('tr[data-id]').forEach(tr => {
        const id = tr.dataset.id;
        const c = tr.querySelector('input.check');
        if (c) c.checked = el.checked;
        if (el.checked) trashSelected.add(id); else trashSelected.delete(id);
      });
    }
    async function restoreTrashItem(id) {
      try {
        await api('/api/v1/nodes/'+id+'/restore', {method:'POST', body:'{}'});
        toast('已恢复');
        loadTrash(); refreshQuota();
      } catch(e){ toast(e.message,false); }
    }
    async function purgeTrashItem(id) {
      if (!await showConfirm('彻底删除后不可恢复，确定继续？', '彻底删除', {danger:true, okText:'彻底删除'})) return;
      try {
        await api('/api/v1/nodes/'+id+'/purge', {method:'DELETE'});
        toast('已彻底删除');
        loadTrash(); refreshQuota();
      } catch(e){ toast(e.message,false); }
    }
    async function restoreSelectedTrash() {
      const ids = [...trashSelected];
      if (!ids.length) return toast('请先选择项目', false);
      try {
        const r = await api('/api/v1/nodes/batch/restore', {method:'POST', body:JSON.stringify({ids})});
        const n = (r.restored||[]).length;
        const fail = (r.failed||[]).length;
        toast(fail ? ('已恢复 '+n+' 项，失败 '+fail+' 项') : ('已恢复 '+n+' 项'), !fail);
        trashSelected.clear();
        loadTrash(); refreshQuota(); refreshNavBadges();
      } catch(e){ toast(e.message,false); }
    }
    async function purgeSelectedTrash() {
      const ids = [...trashSelected];
      if (!ids.length) return toast('请先选择项目', false);
      if (!await showConfirm('彻底删除选中的 '+ids.length+' 项？此操作不可恢复。', '彻底删除', {danger:true, okText:'彻底删除'})) return;
      try {
        const r = await api('/api/v1/nodes/batch/purge', {method:'POST', body:JSON.stringify({ids})});
        toast('已删除 '+(r.purged||[]).length+' 项');
        trashSelected.clear();
        loadTrash(); refreshQuota();
      } catch(e){ toast(e.message,false); }
    }

    const QUOTA_UNIT_BYTES = { B: 1, K: 1024, M: 1048576, G: 1073741824, T: 1099511627776 };
    function bytesToQuotaParts(bytes) {
      bytes = Math.round(Number(bytes) || 0);
      if (bytes <= 0) return { value: '', unit: 'G' };
      const order = ['T', 'G', 'M', 'K', 'B'];
      for (const u of order) {
        const base = QUOTA_UNIT_BYTES[u];
        if (bytes >= base && bytes % base === 0) {
          return { value: String(bytes / base), unit: u };
        }
      }
      for (const u of order) {
        const base = QUOTA_UNIT_BYTES[u];
        if (bytes >= base) {
          const rounded = Math.round((bytes / base) * 100) / 100;
          return { value: String(rounded), unit: u };
        }
      }
      return { value: String(bytes), unit: 'B' };
    }
    function quotaToBytes(inputEl, unitEl) {
      const n = Number(inputEl.value);
      if (!(n > 0) || !isFinite(n)) return 0;
      return Math.round(n * (QUOTA_UNIT_BYTES[unitEl.value || 'G'] || 1));
    }
    function syncAdminQuotaHint() {
      const el = document.getElementById('adminSpQuotaHint');
      if (!el || !adminWsCur) return;
      const b = quotaToBytes(adminSpQuota, adminSpQuotaUnit);
      const used = (adminWsCur.quota && adminWsCur.quota.used_bytes) || 0;
      const bar = document.getElementById('adminSpQuotaBar');
      if (!(b > 0)) {
        el.textContent = '请输入大于 0 的配额（已用 ' + fmtSize(used) + '）';
        bar.style.width = '0';
        return;
      }
      const pct = Math.min(100, Math.round(used * 100 / b));
      bar.style.width = pct + '%';
      bar.style.background = used / b > 0.9 ? 'var(--danger)' : 'var(--accent)';
      el.textContent = '已用 ' + fmtSize(used) + ' / ' + fmtSize(b) + '（' + pct + '%）' + (b < used ? ' · 低于已用量，新上传将被拒绝' : '');
    }
    document.getElementById('adminSpQuota')?.addEventListener('input', syncAdminQuotaHint);
    document.getElementById('adminSpQuotaUnit')?.addEventListener('change', syncAdminQuotaHint);

    async function loadMyBindings() {
      try {
        const d = await api('/api/v1/directory/bindings');
        const items = d.items || [];
        myBindingsList.innerHTML = items.length ? items.map(b => `<div class="member-row">
          <strong>${esc(b.type||'')}</strong>
          <span class="muted">${esc(b.host||'')} · ${esc(b.directory_username||'')}</span>
          <button type="button" class="btn btn-sm" onclick="unbindDirectory('${b.connector_id}')">解绑</button>
        </div>`).join('') : '<p class="muted" style="margin:0">尚未绑定目录账号</p>';
      } catch(e){ myBindingsList.innerHTML = '<p class="muted">'+esc(e.message)+'</p>'; }
    }
    async function bindDirectory() {
      const connector_id = bindConnId.value.trim();
      const username = bindUser.value.trim();
      const password = bindPass.value;
      if (!connector_id || !username || !password) return toast('请填写连接器、用户名与密码', false);
      try {
        await api('/api/v1/directory/bind', {method:'POST', body:JSON.stringify({connector_id, username, password})});
        toast('绑定成功');
        bindPass.value = '';
        loadMyBindings();
      } catch(e){ toast(e.message,false); }
    }
    async function unbindDirectory(connector_id) {
      if (!await showConfirm('确定解除此目录绑定？', '解绑', {danger:true, okText:'解绑'})) return;
      try {
        await api('/api/v1/directory/unbind', {method:'POST', body:JSON.stringify({connector_id})});
        toast('已解绑');
        loadMyBindings();
      } catch(e){ toast(e.message,false); }
    }


    function tab(name){
      if (isDirectoryUser && (name === 'account' || name === 'dir')) name = 'files';
      if (name === 'audit' && !isAdmin) name = 'files';
      currentTab = name;
      document.querySelectorAll('.app-nav > button[data-tab]').forEach(b=>b.classList.toggle('active', b.dataset.tab===name));
      ['files','gsearch','recents','favorites','shared','trash','shares','account','audit','dir','api','admin'].forEach(n=>{
        const el = document.getElementById(n+'Tab');
        if (el) el.classList.toggle('hidden', n!==name);
      });
      if (name !== 'gsearch') saveRouteHash(true);
      if(name==='files' && !restoringRoute) refresh();
      if(name==='shares') loadShares();
      if(name==='account') loadAccountTab();
      if(name==='recents') loadRecents();
      if(name==='favorites') loadFavorites();
      if(name==='shared') loadSharedWithMe();
      if(name==='trash') loadTrash();
      if(name==='audit') loadAudit();
      if(name==='dir') { loadConns(); loadMyBindings(); dirAccountsCard.classList.toggle('hidden', !isAdmin); if (isAdmin) loadDirAccounts(); }
      if(name==='admin') loadAdmin();
      if(name==='api') loadApiTokens();
      refreshNavBadges();
    }

    function loadAccountTab() {
      if (!meProfile) return;
      acctEmail.value = meProfile.email || '';
      acctDisplayName.value = meProfile.display_name || '';
      acctCurPass.value = '';
      acctNewPass.value = '';
      acctNewPass2.value = '';
      loadMySessions();
    }
    function uaLabel(ua) {
      ua = String(ua || '');
      if (!ua) return '未知设备';
      const os = /Windows/.test(ua) ? 'Windows' : /Android/.test(ua) ? 'Android' : /iPhone|iPad|iOS/.test(ua) ? 'iOS' : /Mac OS X|Macintosh/.test(ua) ? 'macOS' : /Linux/.test(ua) ? 'Linux' : '';
      const br = /Edg\//.test(ua) ? 'Edge' : /Chrome\//.test(ua) ? 'Chrome' : /Firefox\//.test(ua) ? 'Firefox' : /Safari\//.test(ua) ? 'Safari' : /fasteda/i.test(ua) ? 'Fasteda 客户端' : '';
      return [br, os].filter(Boolean).join(' · ') || ua.slice(0, 40);
    }
    async function loadMySessions() {
      const body = document.getElementById('mySessionsBody');
      if (!body) return;
      try {
        const d = await api('/api/v1/me/sessions');
        const rows = d.items || [];
        const fmt = (s) => { const t = new Date(s); return isNaN(t) ? '' : t.toLocaleString(); };
        body.innerHTML = rows.length ? rows.map(s => (
          '<tr><td title="' + esc(s.user_agent || '').replace(/"/g, '&quot;') + '">' + esc(uaLabel(s.user_agent)) +
          (s.current ? ' <span class="badge">当前设备</span>' : '') + '</td>' +
          '<td>' + esc(s.ip || '-') + '</td><td>' + esc(fmt(s.created_at)) + '</td><td>' + esc(fmt(s.expires_at)) + '</td>' +
          '<td style="text-align:right">' + (s.current ? '' : '<button type="button" class="btn btn-sm" data-sid="' + esc(s.id) + '" onclick="revokeMySession(this.dataset.sid)">注销</button>') + '</td></tr>'
        )).join('') : '<tr><td colspan="5" class="muted">暂无会话</td></tr>';
      } catch (e) { body.innerHTML = '<tr><td colspan="5" class="muted">' + esc(e.message) + '</td></tr>'; }
    }
    async function revokeMySession(id) {
      if (!await showConfirm('注销该设备的登录？对方需要重新登录。', '注销会话', {danger: true, okText: '注销'})) return;
      try { await api('/api/v1/me/sessions/' + encodeURIComponent(id), {method: 'DELETE'}); toast('已注销'); loadMySessions(); }
      catch (e) { toast(e.message, false); }
    }
    async function revokeOtherSessions() {
      if (!await showConfirm('退出除当前设备外的所有登录？', '退出其他设备', {danger: true, okText: '全部退出'})) return;
      try { const d = await api('/api/v1/me/sessions/revoke-others', {method: 'POST'}); toast('已退出 ' + (d.revoked || 0) + ' 个其他会话'); loadMySessions(); }
      catch (e) { toast(e.message, false); }
    }
    async function saveAccountProfile() {
      const name = (acctDisplayName.value || '').trim();
      if (!name) return toast('显示名称不能为空', false);
      try {
        const d = await api('/api/v1/me', {method:'PATCH', body:JSON.stringify({display_name: name})});
        meProfile = Object.assign(meProfile||{}, {display_name: d.display_name, email: d.email});
        who.textContent = d.display_name ? (d.display_name + ' · ' + d.email) : d.email;
        toast('资料已保存');
      } catch(e){ toast(e.message,false); }
    }
    async function changeAccountPassword() {
      const cur = acctCurPass.value;
      const n1 = acctNewPass.value;
      const n2 = acctNewPass2.value;
      if (!cur || !n1) return toast('请填写当前密码与新密码', false);
      if (n1 !== n2) return toast('两次新密码不一致', false);
      if (n1.length < 6) return toast('新密码至少 6 位', false);
      try {
        await api('/api/v1/me', {method:'PATCH', body:JSON.stringify({current_password: cur, new_password: n1})});
        acctCurPass.value = ''; acctNewPass.value = ''; acctNewPass2.value = '';
        toast('密码已更新');
      } catch(e){ toast(e.message,false); }
    }

    async function refreshNotifications() {
      try {
        const d = await api('/api/v1/notifications');
        const unread = Number(d.unread)||0;
        notifDot.textContent = unread > 99 ? '99+' : String(unread);
        notifDot.classList.toggle('show', unread > 0);
        const items = d.items || [];
        if (!items.length) {
          notifList.innerHTML = '<div class="empty" style="padding:1rem">暂无通知</div>';
          return;
        }
        notifList.innerHTML = items.map(n => `
          <div class="notif-item ${n.read?'':'unread'}" onclick="openNotification('${n.id}','${n.resource_type||''}','${n.resource_id||''}',${n.read?1:0})">
            <div class="ntitle">${esc(n.title||'')}</div>
            <div class="nbody">${esc(n.body||'')}</div>
            <div class="ntime">${fmtMtime(n.created_at)}</div>
          </div>`).join('');
      } catch(_){}
    }
    function toggleNotifPanel(e) {
      if (e) e.stopPropagation();
      const open = !notifPanel.classList.contains('open');
      notifPanel.classList.toggle('open', open);
      if (open) refreshNotifications();
    }
    document.addEventListener('click', (e) => {
      if (!notifPanel.contains(e.target) && !e.target.closest('.notif-btn')) {
        notifPanel.classList.remove('open');
      }
    });
    async function markAllNotifsRead() {
      try {
        await api('/api/v1/notifications/read', {method:'POST', body:JSON.stringify({all:true})});
        refreshNotifications();
      } catch(e){ toast(e.message,false); }
    }
    async function openNotification(id, resType, resId, alreadyRead) {
      if (!alreadyRead) {
        try { await api('/api/v1/notifications/read', {method:'POST', body:JSON.stringify({ids:[id]})}); } catch(_){}
      }
      notifPanel.classList.remove('open');
      if (resType === 'node' && resId) {
        try {
          const meta = await api('/api/v1/nodes/'+resId);
          if (meta.workspace_id && currentWs && meta.workspace_id !== currentWs.id) {
            const ws = workspaces.find(w => w.id === meta.workspace_id);
            if (ws) applyWorkspace(ws);
          }
          if (meta.type === 'folder') {
            currentId = resId;
            stack = [{id: currentWs.root_id, name: currentWs.name||'根'}, {id: resId, name: meta.name}];
            tab('files'); await refresh();
          } else {
            tab('shared');
            openItem(resId);
          }
        } catch(_) { tab('shared'); }
      } else if (resType === 'workspace') {
        const ws = workspaces.find(w => w.id === resId);
        if (ws) { applyWorkspace(ws); tab('files'); await refresh(); }
        else tab('shared');
      }
      refreshNotifications();
    }

    let detailOpen = false;
    let collabNodeId = null;
    let collabSelectedUser = null;
    function toggleNewMenu(e) {
      if (e) e.stopPropagation();
      newMenu.classList.toggle('open');
    }
    function closeNewMenu(){ newMenu.classList.remove('open'); }
    document.addEventListener('click', () => closeNewMenu());

    function toggleDetailDrawer(force) {
      if (typeof force === 'boolean') detailOpen = force;
      else detailOpen = !detailOpen;
      detailDrawer.classList.toggle('show', detailOpen);
    }
    function renderDetail(it) {
      if (!it) { detailBody.innerHTML = '<p class="muted">选中文件以查看详情</p>'; return; }
      const path = it.path || [];
      const pathHtml = path.length ? `<div class="path-chips">${path.map((p,i)=> (i?`<span class="sep">/</span>`:'') + `<button type="button" onclick="openPathNode('${p.id}','${esc(p.name)}','${p.type||''}')">${esc(p.name==='/'?(it.workspace_name||'根'):p.name)}</button>`).join('')}</div>` : '—';
      detailBody.innerHTML = `<dl class="detail-meta">
        <dt>名称</dt><dd><strong>${esc(it.name)}</strong></dd>
        <dt>路径</dt><dd>${pathHtml}</dd>
        <dt>空间</dt><dd>${esc(it.workspace_name||'')} · ${esc(kindLabel(it.workspace_kind||''))}</dd>
        <dt>类型</dt><dd>${esc(it.type)} · ${esc(it.kind||'')}</dd>
        <dt>权限</dt><dd>${esc(it.permission||'')}${it.allow_download===false?' · 禁下载':''}</dd>
        <dt>大小</dt><dd>${it.type==='folder'?'—':fmtSize(it.size)}</dd>
        <dt>修改时间</dt><dd>${fmtMtime(it.updated_at)}</dd>
        <dt>收藏</dt><dd>${it.favorited?'是':'否'}</dd>
      </dl>
      <div class="detail-actions">
        <button type="button" class="btn btn-sm" onclick="toggleFavorite('${it.id}', ${!it.favorited})">${it.favorited?'取消收藏':'收藏'}</button>
        <button type="button" class="btn btn-sm" onclick="openCollabModal('${it.id}')">共享</button>
        <button type="button" class="btn btn-sm" onclick="zipNodes(['${it.id}'])">打包</button>
        ${it.type!=='folder'?`<button type="button" class="btn btn-sm" onclick="download('${it.id}')">下载</button>
        <button type="button" class="btn btn-sm" onclick="openRevisions('${it.id}')">版本</button>`:''}
      </div>
      <h4 style="margin:1rem 0 0.4rem;font-size:0.9rem">最近动态</h4>
      <div id="detailActivity" class="muted" style="font-size:0.8rem">加载中…</div>`;
      if (detailOpen) detailDrawer.classList.add('show');
      loadNodeActivity(it.id);
    }
    async function showNodeDetail(id) {
      try {
        const it = await api('/api/v1/nodes/'+id);
        itemsById[id] = Object.assign({}, itemsById[id]||{}, it);
        renderDetail(itemsById[id]);
        toggleDetailDrawer(true);
      } catch(e){ toast(e.message,false); }
    }
    async function loadNodeActivity(id) {
      const el = document.getElementById('detailActivity');
      if (!el) return;
      try {
        const d = await api('/api/v1/nodes/'+id+'/activity');
        const items = d.items||[];
        el.innerHTML = items.length ? items.map(a => `<div style="padding:0.25rem 0;border-bottom:1px solid #eef2ef">${fmtMtime(a.created_at)} · ${esc(a.action)}${a.detail?' · '+esc(a.detail):''}</div>`).join('') : '暂无动态';
      } catch(e){ el.textContent = e.message; }
    }
    async function openPathNode(id, name, typ) {
      if (typ === 'folder' || name === '/') {
        // jump within current space if possible
        currentId = id;
        stack = [{ id: rootId, name: (currentWs&&currentWs.name)||'根目录' }, { id, name: name==='/'?'根目录':name }];
        tab('files');
        await refresh();
      } else {
        openItem(id);
      }
    }
    async function zipNodes(ids) {
      ids = (ids||[]).filter(Boolean);
      if (!ids.length) return;
      try {
        const d = await api('/api/v1/nodes/batch/zip', {method:'POST', body:JSON.stringify({ids})});
        const a = document.createElement('a'); a.href=d.url; a.download=d.filename||'download.zip';
        document.body.appendChild(a); a.click(); a.remove();
        toast('开始下载打包文件');
      } catch(e){ toast(e.message,false); }
    }
    async function emptyTrash() {
      if (!currentWs) return;
      if (!await showConfirm('确定清空当前空间回收站？此操作不可恢复。', '清空回收站', {danger:true, okText:'清空'})) return;
      try {
        const r = await api('/api/v1/trash/empty?workspace_id='+encodeURIComponent(currentWs.id), {method:'POST', body:'{}'});
        toast('已清空 '+(r.purged||[]).length+' 项');
        loadTrash(); refreshQuota(); refreshNavBadges();
      } catch(e){ toast(e.message,false); }
    }
    async function doGlobalSearch() {
      const q = (globalSearchInput.value||'').trim();
      if (!q) return toast('请输入搜索关键词', false);
      try {
        const d = await api('/api/v1/search?q='+encodeURIComponent(q));
        const items = d.items||[];
        items.forEach(it => { itemsById[it.id]=it; });
        gsearchHint.textContent = '关键词「'+q+'」· '+items.length+' 项';
        gsearchBody.innerHTML = items.length ? items.map(it => {
          const path = (it.path||[]).map(p=>p.name==='/'?'':p.name).filter(Boolean).join('/') || '/';
          return `<tr>
            <td style="cursor:pointer" onclick="openSearchResult('${it.id}','${it.workspace_id}')">${fileIcon(it)} <span style="margin-left:0.35rem">${esc(it.name)}</span></td>
            <td class="muted">${esc(it.workspace_name||'')} · ${esc(kindLabel(it.workspace_kind||''))}</td>
            <td class="muted" style="font-size:0.78rem">${esc(path)}</td>
            <td class="muted">${it.type==='folder'?'—':fmtSize(it.size)}</td>
            <td><button type="button" class="btn btn-sm" onclick="showNodeDetail('${it.id}')">详情</button></td>
          </tr>`;
        }).join('') : '<tr><td colspan="5"><div class="empty">未找到匹配文件</div></td></tr>';
        tab('gsearch');
      } catch(e){ toast(e.message,false); }
    }
    async function openSearchResult(id, wsId) {
      if (wsId && currentWs && currentWs.id !== wsId) {
        await switchWorkspace(wsId);
      }
      const it = itemsById[id];
      if (it && it.type === 'folder') {
        currentId = id;
        stack = [{ id: rootId, name: (currentWs&&currentWs.name)||'根' }, { id, name: it.name }];
        tab('files');
        await refresh();
      } else {
        tab('files');
        openItem(id);
      }
    }
    async function refreshNavBadges() {
      try {
        const q = currentWs ? ('?workspace_id='+encodeURIComponent(currentWs.id)) : '';
        const d = await api('/api/v1/nav-counts'+q);
        [['recents',d.recents],['favorites',d.favorites],['shared',d.shared],['trash',d.trash]].forEach(([k,v])=>{
          const el = document.getElementById('badge-'+k);
          if (!el) return;
          const n = Number(v)||0;
          el.textContent = n > 99 ? '99+' : String(n);
          el.classList.toggle('empty', n <= 0);
        });
      } catch(_){}
    }

    async function toggleFavorite(id, on) {
      try {
        if (on) await api('/api/v1/nodes/'+id+'/favorite', {method:'POST', body:'{}'});
        else await api('/api/v1/nodes/'+id+'/favorite', {method:'DELETE'});
        if (itemsById[id]) itemsById[id].favorited = !!on;
        toast(on ? '已收藏' : '已取消收藏');
        if (!document.getElementById('filesTab').classList.contains('hidden')) refresh();
        if (!document.getElementById('favoritesTab').classList.contains('hidden')) loadFavorites();
        if (itemsById[id]) renderDetail(itemsById[id]);
      } catch(e){ toast(e.message,false); }
    }

    async function createDoc(kind) {
      if (!canWrite) return toast('当前空间为只读', false);
      closeNewMenu();
      const labels = {docx:'未命名.docx', xlsx:'未命名.xlsx', pptx:'未命名.pptx', txt:'未命名.txt', md:'未命名.md', json:'未命名.json', csv:'未命名.csv', html:'未命名.html', other:'script.py'};
      const name = await showPrompt(kind==='other' ? '文件名称（含扩展名，如 app.py、config.yaml、Makefile）' : '文件名称', labels[kind]||'未命名', '新建');
      if (name == null) return;
      try {
        const d = await api('/api/v1/nodes/'+currentId+'/create-doc', {method:'POST', body:JSON.stringify({kind: kind==='other' ? 'txt' : kind, name:String(name).trim()})});
        toast('已创建 '+d.name);
        await refresh(); refreshQuota();
      } catch(e){ toast(e.message,false); }
    }

    async function bulkZip() {
      const ids = [...selectedIds];
      if (!ids.length) return toast('请先选择文件', false);
      await zipNodes(ids);
    }

    function virtualRows(items, timeField) {
      return items.length ? items.map(it => `<tr>
        <td style="cursor:pointer" onclick="openItem('${it.id}')">${fileIcon(it)} <span style="margin-left:0.35rem">${esc(it.name)}</span>
          <button type="button" class="star-btn${it.favorited?' on':''}" onclick="event.stopPropagation();toggleFavorite('${it.id}',${!it.favorited})">${it.favorited?'★':'☆'}</button></td>
        <td class="muted">${fmtMtime(it[timeField]||it.updated_at)}</td>
        <td class="muted">${it.type==='folder'?'—':fmtSize(it.size)}</td>
        <td><button type="button" class="btn btn-sm" onclick="openCollabModal('${it.id}')">共享</button></td>
      </tr>`).join('') : '<tr><td colspan="4"><div class="empty">暂无内容</div></td></tr>';
    }
    async function loadRecents() {
      try {
        const d = await api('/api/v1/recents');
        const items = d.items||[];
        items.forEach(it => itemsById[it.id]=it);
        recentsBody.innerHTML = virtualRows(items, 'accessed_at');
      } catch(e){ toast(e.message,false); }
    }
    async function loadFavorites() {
      try {
        const d = await api('/api/v1/favorites');
        const items = d.items||[];
        items.forEach(it => itemsById[it.id]=it);
        favoritesBody.innerHTML = virtualRows(items, 'favorited_at');
      } catch(e){ toast(e.message,false); }
    }
    async function loadSharedWithMe() {
      try {
        const d = await api('/api/v1/shared-with-me');
        const items = d.items||[];
        items.forEach(it => itemsById[it.id]=it);
        sharedBody.innerHTML = items.length ? items.map(it => `<tr>
          <td style="cursor:pointer" onclick="openItem('${it.id}')">${fileIcon(it)} <span style="margin-left:0.35rem">${esc(it.name)}</span></td>
          <td><span class="role-badge">${esc(it.shared_permission||'')}</span></td>
          <td class="muted">${it.type==='folder'?'—':fmtSize(it.size)}</td>
          <td><button type="button" class="btn btn-sm" onclick="openCollabModal('${it.id}')">权限</button></td>
        </tr>`).join('') : '<tr><td colspan="4"><div class="empty">暂无共享给你的内容</div></td></tr>';
      } catch(e){ toast(e.message,false); }
    }

    function openCollabModal(id) {
      collabNodeId = id;
      collabSelectedUser = null;
      setCollabTab('internal');
      collabUserQ.value = '';
      collabUserHits.innerHTML = '';
      loadCollabACL();
      collabModal.classList.add('show');
    }
    function closeCollabModal(){ collabModal.classList.remove('show'); collabNodeId=null; }
    function openExternalShareFromCollab(){
      const id = collabNodeId;
      closeCollabModal();
      if (!id) return toast('请选择文件进行分享', false);
      openShareModal(id);
    }
    function setCollabTab(which) {
      collabTabInternal.classList.toggle('active', which==='internal');
      collabTabLink.classList.toggle('active', which==='link');
      collabInternal.classList.toggle('hidden', which!=='internal');
      collabLink.classList.toggle('hidden', which!=='link');
    }
    let collabSearchT = null;
    function searchCollabUsers() {
      clearTimeout(collabSearchT);
      collabSearchT = setTimeout(async () => {
        const q = collabUserQ.value.trim();
        try {
          const d = await api('/api/v1/users/search?q='+encodeURIComponent(q));
          collabUserHits.innerHTML = (d.items||[]).map(u => `<div class="member-row" style="cursor:pointer" data-uid="${esc(u.id)}" data-email="${esc(u.email)}" data-name="${esc(u.display_name||'')}" onclick="pickCollabUserEl(this)">
            <strong>${esc(u.display_name||u.email)}</strong><span class="muted">${esc(u.email)}</span>
          </div>`).join('') || '<p class="muted">无匹配用户</p>';
        } catch(e){ collabUserHits.innerHTML = '<p class="muted">'+esc(e.message)+'</p>'; }
      }, 200);
    }
    function pickCollabUserEl(el) {
      collabSelectedUser = { id: el.dataset.uid, email: el.dataset.email, display_name: el.dataset.name };
      collabUserHits.innerHTML = `<div class="member-row"><strong>已选：${esc(collabSelectedUser.display_name||collabSelectedUser.email)}</strong><span class="muted">${esc(collabSelectedUser.email)}</span></div>`;
    }
    async function loadCollabACL() {
      if (!collabNodeId) return;
      try {
        const d = await api('/api/v1/nodes/'+collabNodeId+'/acl');
        collabACLList.innerHTML = (d.entries||[]).map(e => `<div class="member-row">
          <strong>${esc(e.display_name||e.email||e.principal_id)}</strong>
          <span class="muted">${esc(e.email||'')}</span>
          <span class="role-badge">${esc(e.permission)}</span>
          ${d.can_manage?`<button type="button" class="btn btn-sm" onclick="removeACLEntry('${e.id}')">移除</button>`:''}
        </div>`).join('') || '<p class="muted">暂无额外权限条目</p>';
      } catch(e){ collabACLList.innerHTML = '<p class="muted">'+esc(e.message)+'</p>'; }
    }
    async function addCollabShare() {
      if (!collabNodeId) return;
      if (!collabSelectedUser) return toast('请先选择用户', false);
      try {
        const cur = await api('/api/v1/nodes/'+collabNodeId+'/acl');
        const entries = (cur.entries||[]).filter(e => e.principal_id !== collabSelectedUser.id).map(e => ({
          principal_type: e.principal_type||'user', principal_id: e.principal_id, permission: e.permission
        }));
        entries.push({ principal_type:'user', principal_id: collabSelectedUser.id, permission: collabPerm.value });
        await api('/api/v1/nodes/'+collabNodeId+'/acl', {method:'PUT', body:JSON.stringify({
          inherit_acl: cur.inherit_acl, allow_download: cur.allow_download, entries
        })});
        toast('已共享给 '+collabSelectedUser.email);
        loadCollabACL();
      } catch(e){ toast(e.message,false); }
    }
    async function removeACLEntry(entryID) {
      if (!await showConfirm('确定移除该权限？','移除权限',{danger:true, okText:'移除'})) return;
      try {
        await api('/api/v1/nodes/'+collabNodeId+'/acl/'+entryID, {method:'DELETE'});
        toast('已移除'); loadCollabACL();
      } catch(e){ toast(e.message,false); }
    }

    const ADMIN_SUBS = ['users', 'orgs', 'spaces', 'policy', 'access', 'storage'];
    let adminSubCur = (() => {
      const fromHash = new URLSearchParams((location.hash || '').replace(/^#/, '')).get('sub');
      if (ADMIN_SUBS.includes(fromHash)) return fromHash;
      try { const v = sessionStorage.getItem('fasteda_admin_sub'); if (ADMIN_SUBS.includes(v)) return v; } catch (_) {}
      return 'users';
    })();
    function adminSub(name) {
      if (!ADMIN_SUBS.includes(name)) name = 'users';
      adminSubCur = name;
      try { sessionStorage.setItem('fasteda_admin_sub', name); } catch (_) {}
      if (currentTab === 'admin') saveRouteHash(false);
      document.querySelectorAll('.admin-subtabs button').forEach(b => b.classList.toggle('active', b.dataset.admin===name));
      document.querySelectorAll('[data-admin-panel]').forEach(el => el.classList.toggle('hidden', el.getAttribute('data-admin-panel')!==name));
    }
    async function exportAudit(e) {
      e.preventDefault();
      try {
        const res = await fetch('/api/v1/audit?format=csv', {credentials:'same-origin'});
        if (!res.ok) throw new Error('导出失败');
        const blob = await res.blob();
        const url = URL.createObjectURL(blob);
        const a = document.createElement('a'); a.href=url; a.download='audit.csv'; a.click();
        URL.revokeObjectURL(url);
        toast('审计已导出');
      } catch(err){ toast(err.message,false); }
    }
    async function adminCreateUser() {
      const email = adminUserEmail.value.trim();
      const password = adminUserPass.value;
      const display_name = adminUserName.value.trim() || email;
      if (!email || !password) return toast('请填写邮箱和密码', false);
      try {
        await api('/api/v1/admin/users', {method:'POST', body:JSON.stringify({email, password, display_name})});
        toast('用户已创建');
        adminUserEmail.value=''; adminUserPass.value=''; adminUserName.value='';
        loadAdminUsers();
      } catch(e){ toast(e.message,false); }
    }
    let adminUserPage = 1, adminUserPageSize = 20, adminUserTimer = null;
    function adminUsersFilterChange() { adminUserPage = 1; loadAdminUsers(); }
    function adminUsersDebounce() { clearTimeout(adminUserTimer); adminUserTimer = setTimeout(() => { adminUserPage = 1; loadAdminUsers(); }, 250); }
    function adminUsersReset() {
      adminUserQ.value = ''; adminUserStatus.value = ''; adminUserSource.value = '';
      adminUserPage = 1; loadAdminUsers();
    }
    async function loadAdminUsers() {
      try {
        const qs = new URLSearchParams();
        const q = adminUserQ.value.trim();
        if (q) qs.set('q', q);
        if (adminUserStatus.value) qs.set('status', adminUserStatus.value);
        if (adminUserSource.value) qs.set('source', adminUserSource.value);
        qs.set('page', String(adminUserPage));
        qs.set('page_size', String(adminUserPageSize));
        const d = await api('/api/v1/admin/users?' + qs);
        const items = d.items || [];
        if (items.length === 0 && adminUserPage > 1 && (d.total || 0) > 0) {
          adminUserPage = d.total_pages || 1;
          return loadAdminUsers();
        }
        const filtered = !!(q || adminUserStatus.value || adminUserSource.value);
        const totAll = d.total_all ?? d.total ?? items.length;
        const tot = d.total ?? items.length;
        adminUsersCount.textContent = `共 ${totAll} 人` + (filtered ? `，筛选出 ${tot} 人` : '');
        adminUsersBody.innerHTML = items.map(u => `<tr>
          <td>${esc(u.email)}</td><td>${esc(u.display_name||'')}</td>
          <td>${u.directory ? `<span class="role-badge">${esc(u.directory)}</span>` : '<span class="muted">本地</span>'}</td>
          <td>${u.disabled?'<span style="color:var(--danger)">停用</span>':'启用'}</td>
          <td style="white-space:nowrap">
            <button type="button" class="btn btn-sm" onclick="adminToggleUser('${u.id}', ${!u.disabled})">${u.disabled?'启用':'停用'}</button>
          </td>
        </tr>`).join('') || '<tr><td colspan="5"><div class="empty">无符合条件的用户</div></td></tr>';
        renderPager(adminUsersPager, {
          page: adminUserPage, pageSize: adminUserPageSize, total: tot, totalPages: d.total_pages || 0,
          onPage: p => { adminUserPage = p; loadAdminUsers(); },
          onSize: s => { adminUserPageSize = s; adminUserPage = 1; loadAdminUsers(); }
        });
      } catch(e){ toast(e.message,false); }
    }
    async function adminToggleUser(id, disabled) {
      const msg = disabled ? '确定停用该用户？' : '确定启用该用户？';
      if (!await showConfirm(msg, '用户状态', {danger:disabled, okText: disabled?'停用':'启用'})) return;
      try {
        await api('/api/v1/admin/users/'+id, {method:'PATCH', body:JSON.stringify({disabled})});
        toast('已更新'); loadAdminUsers();
      } catch(e){ toast(e.message,false); }
    }
    // ——— 同步客户端：下载 / 与当前账号联动 / 设备管理 ———
    function detectClientPlatform() {
      const ua = navigator.userAgent || '';
      if (/Android|iPhone|iPad/i.test(ua)) return '';
      if (/Windows/i.test(ua)) return 'windows-amd64';
      if (/Linux|X11/i.test(ua)) return /aarch64|arm/i.test(ua) ? 'linux-arm64' : 'linux-amd64';
      return '';
    }
    async function openClientModal() {
      clientModal.classList.add('show');
      clientPairBox.classList.add('hidden');
      await Promise.all([loadClientInfo(), loadClientDevices()]);
    }
    function closeClientModal() { clientModal.classList.remove('show'); }
    async function loadClientInfo() {
      try {
        const d = await api('/api/v1/client/info');
        clientVer.textContent = 'v' + d.version;
        const mine = detectClientPlatform();
        const order = [...d.platforms].sort((a, b) => (b.id === mine) - (a.id === mine));
        clientPlatforms.innerHTML = '<table style="table-layout:auto;width:100%"><tbody>' + order.map(p => `<tr>
          <td style="font-weight:600;white-space:nowrap">${esc(p.label)}${p.id === mine ? ' <span class="role-badge">适合你的电脑</span>' : ''}</td>
          <td class="muted" style="white-space:nowrap">${p.available ? fmtSize(p.size) : '—'}</td>
          <td style="text-align:right;white-space:nowrap">${p.available
            ? `<a class="btn btn-sm btn-primary" style="width:auto;display:inline-block;text-decoration:none" href="/api/v1/client/package?os=${p.id}&server=${encodeURIComponent(location.origin)}" download>下载并自动登录</a>
               <a class="btn btn-sm" style="width:auto;display:inline-block;text-decoration:none" href="${p.url}" download title="仅程序，不含账号绑定">仅程序</a>`
            : '<span class="muted">服务器尚未提供（管理员执行 make build-tray-all）</span>'}</td></tr>`).join('') + '</tbody></table>';
      } catch (e) { clientPlatforms.innerHTML = `<p class="muted">${esc(e.message)}</p>`; }
    }
    async function loadClientDevices() {
      try {
        const d = await api('/api/v1/client/devices');
        clientDevices.innerHTML = (d.items || []).map(x => `<div class="member-row">
          <strong style="flex:1;min-width:8rem">${esc(x.name)}</strong>
          <span class="muted" style="font-size:0.8rem">连接于 ${esc((x.created_at || '').slice(0, 16).replace('T', ' '))}${x.expires_at ? ' · 有效至 ' + esc(x.expires_at.slice(0, 10)) : ''}</span>
          <button type="button" class="btn btn-sm" style="width:auto" onclick="revokeClientDevice('${x.id}')">断开</button></div>`).join('')
          || '<p class="muted" style="margin:0">还没有已连接的客户端设备</p>';
      } catch (e) { clientDevices.innerHTML = `<p class="muted">${esc(e.message)}</p>`; }
    }
    async function revokeClientDevice(id) {
      if (!await showConfirm('断开后，该设备上的客户端会提示「登录已过期」并停止同步（本地文件保留），需要重新登录或配对。', '断开设备', {danger: true, okText: '断开'})) return;
      try { await api('/api/v1/api-tokens/' + id, {method: 'DELETE'}); toast('已断开该设备'); loadClientDevices(); } catch (e) { toast(e.message, false); }
    }
    async function newPairing() {
      const d = await api('/api/v1/client/pair', {method: 'POST', body: JSON.stringify({server: location.origin})});
      clientPairCode.textContent = d.code;
      clientPairExp.textContent = '30 分钟内有效';
      clientInstallCmd.textContent = d.install_cmd;
      clientPairBox.classList.remove('hidden');
      return d;
    }
    async function genPairCode(btn) {
      try { btn.disabled = true; await newPairing(); } catch (e) { toast(e.message, false); } finally { btn.disabled = false; }
    }
    async function connectClient(btn) {
      try {
        btn.disabled = true;
        const n0 = clientDevices.querySelectorAll('.member-row').length;
        const d = await newPairing();
        toast('正在唤起本机客户端…若没有反应，请先安装客户端，或使用下方配对码', 'info');
        location.href = d.deep_link;
        for (let i = 0; i < 20; i++) {   // 客户端配对成功后，设备列表会多出一项
          await new Promise(r => setTimeout(r, 1000));
          await loadClientDevices();
          if (clientDevices.querySelectorAll('.member-row').length > n0) { toast('本机客户端已连接并自动登录', 'ok'); clientPairBox.classList.add('hidden'); return; }
        }
      } catch (e) { toast(e.message, false); } finally { btn.disabled = false; }
    }

    // ——— 部门管理：部门列表、成员（批量加入 / 移出、邮箱补全） ———
    let adminOrgs = [], adminOrgCur = '', orgMembers = [], orgMemSel = new Set();
    function orgTree(items) {
      items = [...items].sort((x, y) => x.name.localeCompare(y.name, 'zh'));
      const kids = {}; items.forEach(o => (kids[o.parent_id || ''] = kids[o.parent_id || ''] || []).push(o));
      const byId = Object.fromEntries(items.map(o => [o.id, o]));
      const out = [], seen = new Set();
      const walk = (pid, depth) => (kids[pid] || []).forEach(o => { if (seen.has(o.id)) return; seen.add(o.id); out.push({...o, depth}); walk(o.id, depth + 1); });
      walk('', 0);
      items.forEach(o => { if (!seen.has(o.id)) { seen.add(o.id); out.push({...o, depth: 0}); walk(o.id, 1); } });   // 上级不存在的当作顶级
      return out;
    }
    const ORG_MAX = 5;
    const orgById = id => adminOrgs.find(o => o.id === id);
    function orgPathOf(id) { const names = []; for (let cur = orgById(id), n = 0; cur && n++ < 10; cur = orgById(cur.parent_id)) names.unshift(cur.name); return names; }
    function orgSubtreeIds(id) { const out = new Set([id]); let grew = true; while (grew) { grew = false; adminOrgs.forEach(o => { if (o.parent_id && out.has(o.parent_id) && !out.has(o.id)) { out.add(o.id); grew = true; } }); } return out; }
    async function loadAdminOrgs() {
      try {
        const d = await api('/api/v1/admin/org-units');
        adminOrgs = orgTree(d.items || []);
        if (adminOrgCur && !orgById(adminOrgCur)) adminOrgCur = '';
        const keepParent = adminOrgParent.value;
        adminOrgParent.innerHTML = '<option value="">（顶级部门）</option>' + adminOrgs.map(o =>
          `<option value="${o.id}"${o.level >= ORG_MAX ? ' disabled' : ''}>${'　'.repeat(o.depth)}${esc(o.name)}${o.level >= ORG_MAX ? '（已达 5 级）' : ''}</option>`).join('');
        adminOrgParent.value = adminOrgs.some(o => o.id === keepParent && o.level < ORG_MAX) ? keepParent : '';
        adminOrgList.innerHTML = adminOrgs.map(o => `<div class="org-item${o.id === adminOrgCur ? ' on' : ''}" style="padding-left:${0.7 + o.depth * 1.1}rem" onclick="selectOrg('${o.id}')" title="${esc(orgPathOf(o.id).join(' / '))}">
          <span style="flex:1;overflow:hidden;text-overflow:ellipsis">${o.depth ? '└ ' : ''}${esc(o.name)}</span><span class="muted">${o.member_count} 人${o.child_count ? `<span title="含所有子部门的去重人数"> · 共 ${o.total_count}</span>` : ''}</span></div>`).join('') || '<p class="muted" style="padding:0.5rem">暂无部门，先在上方创建</p>';
        if (adminOrgCur) await loadOrgMembers(); else { adminOrgEmpty.classList.remove('hidden'); adminOrgBody.classList.add('hidden'); }
      } catch (e) { toast(e.message, false); }
    }
    async function adminCreateOrg() {
      const name = adminOrgName.value.trim();
      if (!name) return toast('请填写部门名称', false);
      try {
        const o = await api('/api/v1/admin/org-units', {method: 'POST', body: JSON.stringify({name, parent_id: adminOrgParent.value})});
        adminOrgName.value = ''; adminOrgCur = o.id; orgMemSel.clear(); toast(adminOrgParent.value ? '子部门已创建' : '部门已创建'); await loadAdminOrgs();
      } catch (e) { toast(e.message, false); }
    }
    async function adminDeleteOrg() {
      const o = adminOrgs.find(x => x.id === adminOrgCur); if (!o) return;
      if (o.child_count) return toast('该部门下还有子部门，请先删除或移动子部门', false);
      if (!await showConfirm(`删除「${o.name}」后，该部门的成员关系和空间授权会一并移除，仅靠此部门获得的空间权限将立即失效。`, '删除部门', {danger: true, okText: '删除'})) return;
      try {
        await api('/api/v1/admin/org-units/' + o.id, {method: 'DELETE'});
        adminOrgCur = o.parent_id || ''; toast('已删除'); await loadAdminOrgs(); loadAdminSpaces();
      } catch (e) { toast(e.message, false); }
    }
    function orgNewChild() {
      const o = orgById(adminOrgCur); if (!o) return;
      if (o.level >= ORG_MAX) return toast('已是第 5 级，不能再建子部门', false);
      adminOrgParent.value = o.id; adminOrgName.focus(); adminOrgName.scrollIntoView({block: 'center', behavior: 'smooth'});
      toast(`请输入子部门名称，将创建在「${o.name}」下`, 'info');
    }
    function orgToggleEdit(on) {
      const o = orgById(adminOrgCur); if (!o) return;
      const show = on === undefined ? adminOrgEdit.classList.contains('hidden') : on;
      adminOrgEdit.classList.toggle('hidden', !show); if (!show) return;
      adminOrgEditName.value = o.name;
      const sub = orgSubtreeIds(o.id), h = o.height;
      const ok = p => !sub.has(p.id) && p.level + h <= ORG_MAX;   // 不能移到自己/子孙下；移动后不能超过 5 级
      adminOrgEditParent.innerHTML = '<option value="">（顶级部门）</option>' + adminOrgs.filter(p => !sub.has(p.id)).map(p =>
        `<option value="${p.id}"${ok(p) ? '' : ' disabled'}>${'　'.repeat(p.depth)}${esc(p.name)}${ok(p) ? '' : '（层级超限）'}</option>`).join('');
      adminOrgEditParent.value = o.parent_id || ''; adminOrgEditName.focus();
    }
    async function orgSaveEdit() {
      const o = orgById(adminOrgCur); if (!o) return;
      const name = adminOrgEditName.value.trim(); if (!name) return toast('请填写部门名称', false);
      try {
        await api('/api/v1/admin/org-units/' + o.id, {method: 'PATCH', body: JSON.stringify({name, parent_id: adminOrgEditParent.value})});
        toast('已保存'); orgToggleEdit(false); await loadAdminOrgs(); loadAdminSpaces(); reloadWorkspaces();
      } catch (e) { toast(e.message, false); }
    }
    function selectOrg(id) { adminOrgCur = id; adminOrgEdit.classList.add('hidden'); orgMemRec.checked = false; if (!orgById(id) || orgById(id).level < ORG_MAX) adminOrgParent.value = id; orgMemSel.clear(); orgMemFilter.value = ''; orgMemInput.value = ''; orgAc.picked = {}; loadAdminOrgs(); }
    async function loadOrgMembers() {
      const o = adminOrgs.find(x => x.id === adminOrgCur); if (!o) return;
      adminOrgEmpty.classList.add('hidden'); adminOrgBody.classList.remove('hidden');
      adminOrgTitle.textContent = o.name;
      const path = orgPathOf(o.id); adminOrgCrumb.textContent = path.length > 1 ? path.slice(0, -1).join(' / ') + ' /' : '顶级部门';
      adminOrgLevel.textContent = `第 ${o.level} 级`;
      adminOrgSubBtn.disabled = o.level >= ORG_MAX; adminOrgSubBtn.title = o.level >= ORG_MAX ? '已是第 5 级，不能再建子部门' : '';
      try {
        const d = await api('/api/v1/admin/org-units/' + o.id + '/members' + (orgMemRec.checked ? '?recursive=1' : ''));
        orgMembers = d.items || [];
        const alive = new Set(orgMembers.map(m => m.id));
        orgMemSel = new Set([...orgMemSel].filter(id => alive.has(id)));
        renderOrgMembers();
      } catch (e) { toast(e.message, false); }
    }
    function orgMemRows() {
      const q = orgMemFilter.value.trim().toLowerCase();
      return orgMembers.filter(m => !q || (m.email || '').toLowerCase().includes(q) || (m.display_name || '').toLowerCase().includes(q));
    }
    function renderOrgMembers() {
      const rows = orgMemRows(), q = orgMemFilter.value.trim();
      adminOrgCount.textContent = (orgMemRec.checked ? `含子部门共 ${orgMembers.length} 人` : `直属 ${orgMembers.length} 人`) + (q ? `，筛选出 ${rows.length} 人` : '');
      orgMemList.innerHTML = rows.map(m => `<div class="member-row">
        <input type="checkbox" ${m.direct ? '' : 'disabled'} ${orgMemSel.has(m.id) ? 'checked' : ''} onchange="orgMemToggle('${m.id}', this.checked)" style="width:auto" />
        <strong>${esc(m.display_name || m.email)}</strong>
        <span class="muted" style="flex:1;min-width:8rem;overflow-wrap:anywhere">${esc(m.email)}${!m.direct ? ` <span class="role-badge" title="属于下级部门，请进入该子部门管理">来自子部门：${esc(m.org_name)}</span>` : (m.other_departments ? ` <span class="role-badge" title="该用户同时属于的其他部门">也在：${esc(m.other_departments)}</span>` : '')}${m.disabled ? ' <span class="role-badge">已停用</span>' : ''}</span>
        ${m.direct ? `<button type="button" class="btn btn-sm" style="width:auto" onclick="orgMemRemove('${m.id}')">移出</button>` : ''}
      </div>`).join('') || '<p class="muted">' + (q ? '没有符合条件的成员' : '该部门还没有成员') + '</p>';
      updateOrgBar();
    }
    function updateOrgBar() {
      orgMemSelN.textContent = orgMemSel.size;
      const rows = orgMemRows().filter(m => m.direct);
      orgMemAll.checked = rows.length > 0 && rows.every(m => orgMemSel.has(m.id));
      orgMemAll.indeterminate = !orgMemAll.checked && rows.some(m => orgMemSel.has(m.id));
      document.querySelectorAll('.org-mem-batch').forEach(b => b.disabled = orgMemSel.size === 0);
    }
    function orgMemToggle(id, on) { on ? orgMemSel.add(id) : orgMemSel.delete(id); updateOrgBar(); }
    function orgMemSelectAll(on) { orgMemRows().filter(m => m.direct).forEach(m => on ? orgMemSel.add(m.id) : orgMemSel.delete(m.id)); renderOrgMembers(); }
    function orgBatchToast(r, verb) {
      const sk = (r.skipped || []);
      toast(`已${verb} ${r.done} 人` + (sk.length ? `；${sk.length} 个未处理：${sk[0].who ? sk[0].who + ' ' : ''}${sk[0].reason}` + (sk.length > 1 ? ' 等' : '') : ''), sk.length ? 'info' : true);
    }
    async function orgBatchCall(action, body) {
      const r = await api('/api/v1/admin/org-units/' + adminOrgCur + '/members/batch', {method: 'POST', body: JSON.stringify({action, ...body})});
      await loadAdminOrgs(); loadAdminSpaces(); reloadWorkspaces();
      return r;
    }
    async function orgMemRemove(single) {
      const ids = single ? [single] : [...orgMemSel];
      if (!ids.length) return toast('请先勾选成员', false);
      const o = adminOrgs.find(x => x.id === adminOrgCur);
      const who = single ? ((orgMembers.find(m => m.id === single) || {}).email || '该成员') : `选中的 ${ids.length} 位成员`;
      if (!await showConfirm(`确定将${who}移出「${o.name}」？通过该部门获得的空间权限会立即失效。`, '移出部门', {danger: true, okText: '移出'})) return;
      try { const r = await orgBatchCall('remove', {user_ids: ids}); orgMemSel.clear(); orgBatchToast(r, '移出'); } catch (e) { toast(e.message, false); }
    }
    async function orgMemAdd() {
      if (!adminOrgCur) return;
      const tokens = orgMemInput.value.split(/[,;\s]+/).map(s => s.trim()).filter(Boolean);
      if (!tokens.length) return toast('请填写邮箱，或输入姓名/邮箱前缀后从提示中选择', false);
      const ids = [], emails = [];
      tokens.forEach(t => { const id = orgAc.picked[t.toLowerCase()]; id ? ids.push(id) : emails.push(t); });
      try {
        const r = await orgBatchCall('add', {user_ids: ids, emails});
        const failed = new Set((r.skipped || []).filter(s => s.reason === '用户不存在').map(s => (s.who || '').toLowerCase()));
        orgMemInput.value = tokens.filter(t => failed.has(t.toLowerCase())).join(', ');   // 只保留失败项，便于修改后重试
        orgAc.close(); orgBatchToast(r, '加入');
      } catch (e) { toast(e.message, false); }
    }

    // 通用的「按前缀补全用户」输入框：取光标所在的那一段（逗号 / 分号 / 空白分隔），向服务端查询
    function makeUserAc({input, list, extra, onEnter}) {
      const st = {items: [], idx: -1, timer: null, picked: {}};
      const token = () => {
        const pos = input.selectionStart == null ? input.value.length : input.selectionStart;
        const before = input.value.slice(0, pos), start = Math.max(before.search(/[^,;\s]*$/), 0);
        const after = input.value.slice(pos).search(/[,;\s]/), end = after < 0 ? input.value.length : pos + after;
        return {start, end, text: input.value.slice(start, end)};
      };
      const hi = (text, q) => { const i = text.toLowerCase().indexOf(q.toLowerCase()); return i < 0 ? esc(text) : esc(text.slice(0, i)) + '<mark>' + esc(text.slice(i, i + q.length)) + '</mark>' + esc(text.slice(i + q.length)); };
      const render = q => {
        list.classList.remove('hidden');
        list.innerHTML = st.items.length ? st.items.map((u, i) => `<div class="ac-item${i === st.idx ? ' on' : ''}" data-i="${i}"><b>${hi(u.display_name || u.email, q)}</b><span class="muted">${hi(u.email, q)}</span></div>`).join('')
          : '<div class="ac-item muted">没有匹配的用户（或已在其中）</div>';
      };
      const close = () => { st.items = []; st.idx = -1; list.classList.add('hidden'); };
      const pick = i => {
        const u = st.items[i]; if (!u) return;
        const t = token();
        input.value = input.value.slice(0, t.start) + u.email + ', ' + input.value.slice(t.end).replace(/^[,;\s]+/, '');
        st.picked[u.email.toLowerCase()] = u.id; close(); input.focus();
      };
      input.addEventListener('input', () => {
        clearTimeout(st.timer);
        const t = token().text.trim(); if (!t) return close();
        st.timer = setTimeout(async () => {
          try {
            const d = await api('/api/v1/users/search?limit=8&q=' + encodeURIComponent(t) + extra());
            if (token().text.trim() !== t) return;
            st.items = d.items || []; st.idx = st.items.length ? 0 : -1; render(t);
          } catch (_) { close(); }
        }, 150);
      });
      input.addEventListener('keydown', e => {
        const open = !list.classList.contains('hidden') && st.items.length;
        if (open && (e.key === 'ArrowDown' || e.key === 'ArrowUp')) { e.preventDefault(); st.idx = (st.idx + (e.key === 'ArrowDown' ? 1 : st.items.length - 1)) % st.items.length; render(token().text.trim()); }
        else if (open && (e.key === 'Enter' || e.key === 'Tab') && st.idx >= 0) { e.preventDefault(); pick(st.idx); }
        else if (e.key === 'Escape') close();
        else if (e.key === 'Enter') { e.preventDefault(); onEnter && onEnter(); }
      });
      input.addEventListener('blur', () => setTimeout(close, 120));
      list.addEventListener('mousedown', e => { const el = e.target.closest('.ac-item[data-i]'); if (el) { e.preventDefault(); pick(+el.dataset.i); } });
      return Object.assign(st, {close});
    }
    const orgAc = makeUserAc({input: orgMemInput, list: orgMemAc, extra: () => '&exclude_org=' + encodeURIComponent(adminOrgCur), onEnter: () => orgMemAdd()});




    async function reloadWorkspaces() {
      const me = await api('/api/v1/me');
      workspaces = me.workspaces || [];
      watermarkPolicy = me.watermark || null;
      isAdmin = !!me.is_admin;
      isDirectoryUser = !!me.directory_user;
      applyAccountNavVisibility();
      const keep = currentWs && workspaces.find(w => w.id === currentWs.id);
      applyWorkspace(keep || workspaces.find(w => w.kind==='personal') || workspaces[0]);
    }

    async function loadAdmin() {
      if (!isAdmin) return toast('仅管理员可访问', false);
      try {
        adminSub(adminSubCur);
        await loadAdminUsers();
        await loadAdminOrgs();
        await reloadWorkspaces();
        await loadAdminSpaces();

        const pol = await api('/api/v1/policies');
        const wm = pol.watermark || {};
        polWmEnabled.checked = !!wm.enabled;
        polWmText.value = wm.text || '{display_name} {email}';
        polWmOpacity.value = wm.opacity != null ? wm.opacity : 0.12;
        polWmAngle.value = wm.angle != null ? wm.angle : -28;
        polWmGapX.value = wm.gap_x != null ? wm.gap_x : 60;
        polWmGapY.value = wm.gap_y != null ? wm.gap_y : 50;
        polWmFont.value = wm.font_size != null ? wm.font_size : 14;
        polWmRefresh();
        polWmPreview.checked = wm.on_preview !== false;
        polWmShare.checked = wm.on_share !== false;
        if (typeof polWmDownload !== 'undefined') polWmDownload.checked = !!wm.on_download;
        polShareLinks.checked = pol.share_links_enabled !== false;

        await loadStorage();
        await loadServerSettings();
      } catch(e){ toast(e.message,false); }
    }

    async function loadServerSettings() {
      const d = await api('/api/v1/admin/server-settings');
      const set = (id, v) => { const el = document.getElementById(id); if (el) el.value = v == null ? '' : v; };
      set('netPort', d.port || '');
      set('netHost', d.host || '');
      set('netDomain', d.domain || '');
      set('netEmail', d.acme_email || '');
      set('netPublic', d.public_url || '');
      const le = document.getElementById('netLE');
      if (le) le.checked = !!d.lets_encrypt;
    }
    async function saveServerSettings() {
      const port = Number(document.getElementById('netPort').value);
      const body = {
        host: document.getElementById('netHost').value.trim(),
        port,
        domain: document.getElementById('netDomain').value.trim(),
        lets_encrypt: document.getElementById('netLE').checked,
        acme_email: document.getElementById('netEmail').value.trim()
      };
      try {
        const d = await api('/api/v1/admin/server-settings', {method:'PUT', body: JSON.stringify(body)});
        const pub = document.getElementById('netPublic');
        if (pub) pub.value = d.public_url || '';
        if (d.host) document.getElementById('netHost').value = d.host;
        toast(d.message || '已保存');
        if (d.applied && d.public_url && location.origin !== d.public_url.replace(/\/$/, '')) {
          toast('请用新地址打开：' + d.public_url);
        }
      } catch (e) { toast(e.message, false); }
    }


    // ——— 管理端：空间总览 / 空间设置（含配额、成员、水印规则）———
    let adminWsList = [], adminWsCur = null, adminWmData = null, adminWsTimer = null;
    function adminWsDebounce() { clearTimeout(adminWsTimer); adminWsTimer = setTimeout(loadAdminSpaces, 250); }
    function toggleAdminWsCreate(force) {
      const el = document.getElementById('adminWsCreate');
      const show = force === undefined ? el.classList.contains('hidden') : force;
      el.classList.toggle('hidden', !show);
    }
    function adminWsTitle(w) { return w.kind === 'personal' ? ((w.owner_name || w.owner_email || '') + ' 的个人空间') : w.name; }
    function shortStorage(n) { return (n || '默认存储').split('（')[0]; }
    function wmModeLabel(m) { return m === 'on' ? '开启' : m === 'off' ? '关闭' : '沿用默认'; }
    async function loadAdminSpaces() {
      try {
        const qs = new URLSearchParams();
        if (adminWsKindFilter.value) qs.set('kind', adminWsKindFilter.value);
        if (adminWsSearch.value.trim()) qs.set('q', adminWsSearch.value.trim());
        const d = await api('/api/v1/admin/workspaces?' + qs);
        adminWsList = d.items || [];
        const st = d.stats || {}, bk = st.by_kind || {};
        adminWsSummary.textContent = `共 ${st.total||0} 个空间（企业库 ${bk.company||0} · 团队 ${bk.team||0} · 个人 ${bk.personal||0}），已用 ${fmtSize(st.used_bytes||0)} / 配额合计 ${fmtSize(st.limit_bytes||0)}`;
        adminWsBody.innerHTML = adminWsList.map(w => {
          const q = w.quota || {}, lim = q.limit_bytes || 0, used = q.used_bytes || 0;
          const pct = lim ? Math.min(100, Math.round(used * 100 / lim)) : 0;
          const hot = lim && used / lim > 0.9;
          const owner = w.kind === 'personal' ? `<div class="muted" style="font-size:0.76rem">${esc(w.owner_email||'')}</div>` : '';
          const wm = w.watermark || {};
          const wmTxt = wmModeLabel(wm.mode) + (wm.folder_rules ? ` · ${wm.folder_rules} 个目录规则` : '');
          const wmCls = wm.mode === 'on' || wm.folder_rules ? 'color:var(--accent);font-weight:600' : 'color:#6b7280';
          return `<tr${w.enabled ? '' : ' style="opacity:0.6"'}>
            <td><div style="font-weight:600">${esc(adminWsTitle(w))}${w.enabled ? '' : ' <span class="role-badge" style="background:#fee2e2;color:#b91c1c">已停用</span>'}</div>
              <div class="muted" style="font-size:0.76rem">${esc(kindLabel(w.kind))}</div>${owner}</td>
            <td class="muted" style="font-size:0.84rem">${esc(shortStorage(w.storage_name))}</td>
            <td class="muted">${w.member_count}</td>
            <td style="font-size:0.84rem">${fmtSize(used)} / ${fmtSize(lim)}
              <div style="height:4px;background:#e5e7eb;border-radius:3px;margin-top:3px;width:8rem"><div style="height:4px;width:${pct}%;background:${hot ? 'var(--danger)' : 'var(--accent)'};border-radius:3px"></div></div></td>
            <td style="font-size:0.84rem">${w.allow_share_links ? '允许' : '<span class="muted">禁止</span>'}</td>
            <td style="font-size:0.82rem;${wmCls}">${esc(wmTxt)}</td>
            <td style="white-space:nowrap"><button type="button" class="btn btn-sm btn-primary" onclick="openAdminSpace('${w.id}')">管理</button></td>
          </tr>`;
        }).join('') || '<tr><td colspan="7"><div class="empty">没有符合条件的空间</div></td></tr>';
        if (adminWsCur) {
          const fresh = adminWsList.find(x => x.id === adminWsCur.id);
          if (fresh) { adminWsCur = fresh; syncAdminQuotaHint(); }
        }
      } catch (e) { toast(e.message, false); }
    }

    function numOr(v, d) { const n = Number(v); return (v === '' || !isFinite(n)) ? d : n; }
    // 租户水印设置里的实时效果预览
    function polWmRefresh() {
      const box = document.getElementById('polWmPrev');
      if (!box) return;
      const tmpl = polWmText.value.trim() || '{display_name} {email}';
      const u = (typeof me !== 'undefined' && me) ? me : {};
      const rendered = tmpl.replace(/\{(display_name|user)\}/g, u.display_name || '张三')
        .replace(/\{email\}/g, u.email || 'zhangsan@example.com')
        .replace(/\{time\}/g, new Date().toISOString().slice(0, 16).replace('T', ' '));
      const op = Math.max(0.45, Math.min(1, numOr(polWmOpacity.value, 0.12))); // 预览加深，便于观察角度与间距
      box.innerHTML = '<div style="position:absolute;inset:0;opacity:' + op + '">' + wmSvg({
        rendered, angle: numOr(polWmAngle.value, -28), gap_x: numOr(polWmGapX.value, 60),
        gap_y: numOr(polWmGapY.value, 50), font_size: numOr(polWmFont.value, 14)
      }) + '</div>';
    }
    function wmFieldsHTML(p) {
      const tri = (id) => `<select id="${p}${id}"><option value="">沿用</option><option value="1">是</option><option value="0">否</option></select>`;
      return `<div class="wm-grid">
          <div class="field" style="margin:0"><label>规则</label><select id="${p}Mode" onchange="wmModeChanged('${p}')">
            <option value="inherit">沿用上一级</option><option value="on">强制开启</option><option value="off">强制关闭</option></select></div>
        </div>
        <div id="${p}Opts" class="hidden">
          <div class="field"><label>文案模板（留空沿用全局；可用 {display_name} {email} {time}）</label><input id="${p}Text" placeholder="例如：机密 {email} {time}" /></div>
          <div class="wm-grid">
            <div class="field" style="margin:0"><label>透明度 0.05–1（留空沿用）</label><input id="${p}Opacity" type="number" step="0.01" min="0.05" max="1" /></div>
            <div class="field" style="margin:0"><label>倾斜角度 °（留空沿用）</label><input id="${p}Angle" type="number" step="1" min="-180" max="180" /></div>
            <div class="field" style="margin:0"><label>横向间距 px（留空沿用）</label><input id="${p}GapX" type="number" step="5" min="0" max="600" /></div>
            <div class="field" style="margin:0"><label>纵向间距 px（留空沿用）</label><input id="${p}GapY" type="number" step="5" min="0" max="600" /></div>
            <div class="field" style="margin:0"><label>字号 px（留空沿用）</label><input id="${p}Font" type="number" step="1" min="8" max="96" /></div>
            <div class="field" style="margin:0"><label>预览叠加</label>${tri('Preview')}</div>
            <div class="field" style="margin:0"><label>外链叠加</label>${tri('Share')}</div>
            <div class="field" style="margin:0"><label>下载含水印</label>${tri('Download')}</div>
          </div>
        </div>`;
    }
    function wmModeChanged(p) {
      document.getElementById(p + 'Opts').classList.toggle('hidden', document.getElementById(p + 'Mode').value !== 'on');
    }
    function wmFill(p, rule) {
      const r = rule || { mode: 'inherit' };
      document.getElementById(p + 'Mode').value = r.mode || 'inherit';
      document.getElementById(p + 'Text').value = r.text || '';
      document.getElementById(p + 'Opacity').value = r.opacity != null ? r.opacity : '';
      for (const [k, id] of [['angle', 'Angle'], ['gap_x', 'GapX'], ['gap_y', 'GapY'], ['font_size', 'Font']]) {
        document.getElementById(p + id).value = r[k] != null ? r[k] : '';
      }
      const t = v => v == null ? '' : (v ? '1' : '0');
      document.getElementById(p + 'Preview').value = t(r.on_preview);
      document.getElementById(p + 'Share').value = t(r.on_share);
      document.getElementById(p + 'Download').value = t(r.on_download);
      wmModeChanged(p);
    }
    function wmRead(p) {
      const mode = document.getElementById(p + 'Mode').value;
      const body = { mode };
      if (mode !== 'on') return body;
      const text = document.getElementById(p + 'Text').value.trim();
      if (text) body.text = text;
      const op = document.getElementById(p + 'Opacity').value;
      if (op !== '') body.opacity = Number(op);
      for (const [k, id] of [['angle', 'Angle'], ['gap_x', 'GapX'], ['gap_y', 'GapY'], ['font_size', 'Font']]) {
        const v = document.getElementById(p + id).value;
        if (v !== '') body[k] = Number(v);
      }
      for (const [k, id] of [['on_preview', 'Preview'], ['on_share', 'Share'], ['on_download', 'Download']]) {
        const v = document.getElementById(p + id).value;
        if (v !== '') body[k] = v === '1';
      }
      return body;
    }
    function wmRuleSummary(r) {
      if (r.mode === 'off') return '<span style="color:#6b7280;font-weight:600">关闭水印</span>';
      const bits = [];
      if (r.text) bits.push('文案「' + esc(r.text) + '」');
      if (r.opacity != null) bits.push('透明度 ' + r.opacity);
      if (r.angle != null) bits.push('角度 ' + r.angle + '°');
      if (r.gap_x != null || r.gap_y != null) bits.push('间距 ' + (r.gap_x != null ? r.gap_x : '默认') + '×' + (r.gap_y != null ? r.gap_y : '默认'));
      if (r.font_size != null) bits.push('字号 ' + r.font_size);
      for (const [k, n] of [['on_preview', '预览'], ['on_share', '外链'], ['on_download', '下载']]) if (r[k] != null) bits.push(n + (r[k] ? '✓' : '✗'));
      return '<span style="color:var(--accent);font-weight:600">开启水印</span>' + (bits.length ? ' <span class="muted" style="font-size:0.78rem">' + bits.join(' · ') + '</span>' : '');
    }

    function openAdminSpace(id) {
      const w = adminWsList.find(x => x.id === id);
      if (!w) return;
      adminWsCur = w;
      adminWsDetail.classList.remove('hidden');
      adminSpTitle.textContent = adminWsTitle(w);
      adminSpMeta.textContent = `${kindLabel(w.kind)} · 存储位置：${shortStorage(w.storage_name)}（创建后不可更改） · 所有者：${w.owner_name || w.owner_email || '—'} · 创建于 ${(w.created_at || '').slice(0, 10)}`;
      adminSpName.value = w.name;
      adminSpShare.checked = w.allow_share_links;
      adminSpEnabled.checked = w.enabled;
      adminSpEnabled.disabled = w.kind === 'personal';
      adminSpDefRole.value = w.default_member_role || 'editor';
      adminSpRoleField.classList.toggle('hidden', w.kind === 'personal');
      const parts = bytesToQuotaParts((w.quota || {}).limit_bytes);
      adminSpQuotaUnit.value = parts.unit;
      adminSpQuota.value = parts.value;
      syncAdminQuotaHint();
      adminSpOpenBtn.classList.toggle('hidden', !workspaces.some(x => x.id === id));
      const isPersonal = w.kind === 'personal';
      adminMemberPanel.classList.toggle('hidden', isPersonal);
      adminOrgGrantPanel.classList.toggle('hidden', isPersonal);
      if (!isPersonal) { openMembers(id, w.name); loadOrgGrants(); }
      loadAdminWatermark();
      adminWsDetail.scrollIntoView({ behavior: 'smooth', block: 'start' });
    }
    function closeAdminSpace() { adminWsCur = null; adminWsDetail.classList.add('hidden'); }
    async function adminSpOpenFiles() {
      if (!adminWsCur) return;
      await switchWorkspace(adminWsCur.id);
      tab('files');
    }
    async function saveAdminSpace() {
      if (!adminWsCur) return;
      const name = adminSpName.value.trim();
      if (!name) return toast('名称不能为空', false);
      const ql = quotaToBytes(adminSpQuota, adminSpQuotaUnit);
      if (!(ql > 0)) return toast('请填写有效的配额上限', false);
      const body = { name, allow_share_links: adminSpShare.checked, quota_limit_bytes: ql };
      if (adminWsCur.kind !== 'personal') { body.enabled = adminSpEnabled.checked; body.default_member_role = adminSpDefRole.value; }
      try {
        await api('/api/v1/workspaces/' + adminWsCur.id, { method: 'PATCH', body: JSON.stringify(body) });
        toast('空间设置已保存');
        await loadAdminSpaces();
        if (adminWsCur) adminSpTitle.textContent = adminWsTitle(adminWsCur);
        await reloadWorkspaces();
        refreshQuota();
      } catch (e) { toast(e.message, false); }
    }

    async function loadAdminWatermark() {
      if (!adminWsCur) return;
      if (!document.getElementById('wsWmMode')) {
        wsWmEditor.innerHTML = wmFieldsHTML('wsWm');
        fdWmEditor.innerHTML = wmFieldsHTML('fdWm');
      }
      try {
        const d = await api('/api/v1/admin/workspaces/' + adminWsCur.id + '/watermark');
        adminWmData = d;
        const g = d.tenant_default || {};
        adminWmGlobal.textContent = ' 当前全局默认：' + (g.enabled ? '开启' : '关闭') + '。';
        wmFill('wsWm', d.workspace_rule);
        fdWmFolders.innerHTML = (d.folders || []).map(f => `<option value="${esc(f.path)}"></option>`).join('');
        fdWmBody.innerHTML = (d.folder_rules || []).map(r => `<tr>
          <td style="font-size:0.86rem;overflow-wrap:anywhere">${esc(r.path)}</td>
          <td>${wmRuleSummary(r)}</td>
          <td style="white-space:nowrap"><button type="button" class="btn btn-sm" onclick="editFolderWm('${r.node_id}')">编辑</button>
            <button type="button" class="btn btn-sm" onclick="removeFolderWm('${r.node_id}')">恢复沿用</button></td></tr>`).join('')
          || '<tr><td colspan="3"><div class="empty">暂无目录规则：所有目录沿用空间 / 全局设置</div></td></tr>';
      } catch (e) { toast(e.message, false); }
    }
    function editFolderWm(nodeId) {
      const r = (adminWmData.folder_rules || []).find(x => x.node_id === nodeId);
      if (!r) return;
      fdWmPath.value = r.path;
      wmFill('fdWm', r);
      fdWmPath.scrollIntoView({ behavior: 'smooth', block: 'center' });
    }
    async function removeFolderWm(nodeId) {
      try {
        await api('/api/v1/admin/workspaces/' + adminWsCur.id + '/watermark', { method: 'PUT', body: JSON.stringify({ node_id: nodeId, mode: 'inherit' }) });
        toast('已恢复沿用');
        await loadAdminWatermark(); loadAdminSpaces();
      } catch (e) { toast(e.message, false); }
    }
    async function saveWmRule(which) {
      if (!adminWsCur) return;
      const body = wmRead(which === 'ws' ? 'wsWm' : 'fdWm');
      if (which === 'fd') {
        const path = fdWmPath.value.trim();
        const f = (adminWmData.folders || []).find(x => x.path === path);
        if (!f) return toast('请从列表中选择一个存在的目录（如 /财务/合同）', false);
        body.node_id = f.id;
      }
      try {
        await api('/api/v1/admin/workspaces/' + adminWsCur.id + '/watermark', { method: 'PUT', body: JSON.stringify(body) });
        toast(which === 'ws' ? '空间水印已保存' : '目录水印已保存');
        if (which === 'fd') { fdWmPath.value = ''; wmFill('fdWm', null); }
        await loadAdminWatermark(); loadAdminSpaces();
      } catch (e) { toast(e.message, false); }
    }

    let storageItems = [];
    async function loadStorage() {
      try {
        const d = await api('/api/v1/admin/storage');
        storageItems = d.items || [];
        if (stRootsHint) stRootsHint.textContent = '允许的根目录：' + (d.allowed_roots||[]).join('、') + '（服务器环境变量 FASTEDA_STORAGE_ROOTS 配置，多个用逗号分隔）';
        const bar = (used, total) => total ? `<div style="height:4px;background:#e5e7eb;border-radius:3px;margin-top:3px;width:7rem"><div style="height:4px;width:${Math.min(100,Math.round(used*100/total))}%;background:${used/total>0.9?'var(--danger)':'var(--accent)'};border-radius:3px"></div></div>` : '';
        storageBody.innerHTML = storageItems.map(x => {
          const st = !x.online ? '<span style="color:var(--danger);font-weight:600">离线</span>' : (x.enabled ? '<span style="color:var(--accent);font-weight:600">在线</span>' : '<span class="muted">已停用</span>');
          const tags = (x.builtin ? ' <span class="role-badge">内置</span>' : '') + (x.is_default ? ' <span class="role-badge">默认</span>' : '');
          const cap = x.total_bytes ? `${fmtSize(x.total_bytes - x.free_bytes)} / ${fmtSize(x.total_bytes)}<div class="muted" style="font-size:0.75rem">可用 ${fmtSize(x.free_bytes)}</div>${bar(x.total_bytes - x.free_bytes, x.total_bytes)}` : '—';
          const ops = [
            `<button type="button" class="btn btn-sm" onclick="checkStorage('${x.id}')">检测</button>`,
            (!x.is_default && x.enabled) ? `<button type="button" class="btn btn-sm" onclick="storageAction('${x.id}','default')">设为默认</button>` : '',
            !x.builtin ? `<button type="button" class="btn btn-sm" onclick="storageAction('${x.id}','${x.enabled?'disable':'enable'}')">${x.enabled?'停用':'启用'}</button>` : '',
            !x.builtin ? `<button type="button" class="btn btn-sm" onclick="storageAction('${x.id}','rename')">改名</button>` : '',
            !x.builtin ? `<button type="button" class="btn btn-sm" onclick="storageAction('${x.id}','delete')">删除</button>` : '',
          ].join(' ');
          return `<tr>
            <td><div style="font-weight:600">${esc(x.name)}${tags}</div>${x.note?`<div class="muted" style="font-size:0.78rem">${esc(x.note)}</div>`:''}</td>
            <td class="muted" style="font-size:0.8rem;max-width:18rem;overflow-wrap:anywhere">${esc(x.path||'')}</td>
            <td style="font-size:0.82rem">${st}</td>
            <td style="font-size:0.82rem">${cap}</td>
            <td style="font-size:0.82rem">${x.space_count} 个<div class="muted" style="font-size:0.75rem">已用 ${fmtSize(x.used_bytes)}</div></td>
            <td style="white-space:nowrap;text-align:right">${ops}</td></tr>`;
        }).join('') || '<tr><td colspan="6"><div class="empty">无</div></td></tr>';
        fillWsStorageSelect(d.default_id);
      } catch(e){ toast(e.message,false); }
    }
    function fillWsStorageSelect(defId) {
      if (!window.adminWsStorage) return;
      const cur = adminWsStorage.value;
      adminWsStorage.innerHTML = storageItems.filter(x => x.enabled && x.online).map(x =>
        `<option value="${esc(x.id)}">${esc(x.name)}${x.is_default?'（默认）':''}${x.total_bytes?' · 可用 '+fmtSize(x.free_bytes):''}</option>`).join('');
      adminWsStorage.value = [...adminWsStorage.options].some(o => o.value === cur) ? cur : (defId || '');
    }
    async function createStorage() {
      const name = stName.value.trim(), path = stPath.value.trim();
      if (!name || !path) return toast('请填写名称和目录', false);
      try {
        await api('/api/v1/admin/storage', {method:'POST', body: JSON.stringify({name, path, note: stNote.value.trim(), set_default: stDefault.checked})});
        stName.value = stPath.value = stNote.value = ''; stDefault.checked = false;
        toast('存储位置已添加');
        loadStorage();
      } catch(e){ toast(e.message,false); }
    }
    async function checkStorage(id) {
      try {
        const r = await api('/api/v1/admin/storage/'+id+'/check', {method:'POST', body:'{}'});
        toast(r.ok ? '检测通过：可写、可读' + (r.free_bytes != null ? '，可用 ' + fmtSize(r.free_bytes) : '') : '检测失败：' + (r.error||'未知错误'), !!r.ok);
        loadStorage();
      } catch(e){ toast(e.message,false); }
    }
    async function storageAction(id, action) {
      const x = storageItems.find(i => i.id === id); if (!x) return;
      try {
        if (action === 'delete') {
          if (!await showConfirm('确定删除存储位置「'+x.name+'」？仅移除登记，目录内文件不会被删除。仍有空间使用时无法删除。', '删除存储位置', {danger:true, okText:'删除'})) return;
          await api('/api/v1/admin/storage/'+id, {method:'DELETE'});
        } else if (action === 'rename') {
          const n = await showPrompt('新的名称', x.name, '重命名存储位置');
          if (!n) return;
          await api('/api/v1/admin/storage/'+id, {method:'PUT', body: JSON.stringify({name: n})});
        } else if (action === 'default') {
          await api('/api/v1/admin/storage/'+id, {method:'PUT', body: JSON.stringify({set_default: true})});
        } else {
          if (action === 'disable' && !await showConfirm('停用后不能再选择该位置创建新空间；已有空间不受影响。', '停用存储位置', {danger:true, okText:'停用'})) return;
          await api('/api/v1/admin/storage/'+id, {method:'PUT', body: JSON.stringify({enabled: action === 'enable'})});
        }
        toast('已更新');
        loadStorage();
      } catch(e){ toast(e.message,false); }
    }

    async function createAdminWorkspace() {
      if (!isAdmin) return;
      const name = adminWsName.value.trim();
      if (!name) return toast('请填写空间名称', false);
      const body = {
        name, kind: adminWsKind.value,
        default_member_role: adminWsDefRole.value,
        allow_share_links: adminWsShare.checked,
        enroll_all_users: adminWsKind.value === 'company',
        storage_id: adminWsStorage.value
      };
      const ql = quotaToBytes(adminWsNewQuota, adminWsNewQuotaUnit);
      try {
        const r = await api('/api/v1/workspaces', {method:'POST', body: JSON.stringify(body)});
        if (ql > 0 && r && r.id) await api('/api/v1/workspaces/' + r.id, {method:'PATCH', body: JSON.stringify({quota_limit_bytes: ql})});
        adminWsName.value = ''; adminWsNewQuota.value = '';
        toast('空间已创建');
        toggleAdminWsCreate(false);
        await reloadWorkspaces();
        await loadAdminSpaces();
        if (r && r.id) openAdminSpace(r.id);
      } catch(e){ toast(e.message,false); }
    }

    // ——— 部门授权 ———
    let orgGrantOrgs = [];
    const EVERYONE_GRANT_ID = '__everyone__';
    function orgPath(o, byId) { const names = []; let cur = o, n = 0; while (cur && n++ < 20) { names.unshift(cur.name); cur = byId[cur.parent_id]; } return names.join(' / '); }
    async function loadOrgGrants() {
      if (!adminWsCur || adminWsCur.kind === 'personal') return;
      try {
        const [orgs, gr] = await Promise.all([api('/api/v1/admin/org-units'), api('/api/v1/admin/workspaces/' + adminWsCur.id + '/org-grants')]);
        orgGrantOrgs = orgTree(orgs.items || []);
        const byId = Object.fromEntries(orgGrantOrgs.map(o => [o.id, o]));
        const granted = new Set((gr.items || []).map(g => g.org_id));
        const everyoneOpt = granted.has(EVERYONE_GRANT_ID) ? '' : `<option value="${EVERYONE_GRANT_ID}">全体成员（所有未停用的账号）</option>`;
        orgGrantOrg.innerHTML = everyoneOpt + orgGrantOrgs.filter(o => !granted.has(o.id)).map(o => `<option value="${o.id}">${esc(orgPath(o, byId))}</option>`).join('')
          || (everyoneOpt ? '' : '<option value="">（没有可授权的部门，请先在「部门」页创建）</option>');
        orgGrantBody.innerHTML = (gr.items || []).map(g => {
          const isEveryone = g.org_id === EVERYONE_GRANT_ID;
          const name = isEveryone ? '全体成员（所有未停用的账号）' : (byId[g.org_id] ? orgPath(byId[g.org_id], byId) : (g.org_name || '（已删除）'));
          return `<tr>
          <td style="font-weight:600">${esc(name)}</td>
          <td><select class="toolbar-select" onchange="updateOrgGrant('${g.org_id}', this.value, ${g.include_children})">${MEMBER_ROLES.map(([v, l]) => `<option value="${v}"${v === g.role ? ' selected' : ''}>${l}</option>`).join('')}</select></td>
          <td>${isEveryone ? '<span class="muted">—</span>' : `<input type="checkbox" style="width:auto" ${g.include_children ? 'checked' : ''} onchange="updateOrgGrant('${g.org_id}', '${g.role}', this.checked)" />`}</td>
          <td class="muted">${g.user_count} 人</td>
          <td><button type="button" class="btn btn-sm" style="width:auto" onclick="removeOrgGrant('${g.org_id}')">取消授权</button></td></tr>`;
        }).join('')
          || '<tr><td colspan="5"><div class="empty">还没有部门授权</div></td></tr>';
      } catch (e) { toast(e.message, false); }
    }
    async function putOrgGrant(orgId, role, children, okMsg) {
      try {
        await api('/api/v1/admin/workspaces/' + adminWsCur.id + '/org-grants', {method: 'PUT', body: JSON.stringify({org_id: orgId, role, include_children: children})});
        toast(okMsg);
      } catch (e) { toast(e.message, false); }
      await loadOrgGrants();
      await openMembers(adminWsCur.id, adminWsCur.name);
      loadAdminSpaces(); reloadWorkspaces();
    }
    function addOrgGrant() {
      if (!orgGrantOrg.value) return toast('请选择部门', false);
      return putOrgGrant(orgGrantOrg.value, orgGrantRole.value, orgGrantChildren.checked, '已授权该部门，部门成员已自动获得权限');
    }
    function updateOrgGrant(orgId, role, children) { return putOrgGrant(orgId, role, children, '部门授权已更新'); }
    async function removeOrgGrant(orgId) {
      const g = orgGrantOrgs.find(o => o.id === orgId);
      if (!await showConfirm('取消后，仅靠该部门获得权限的成员将立即失去此空间的访问权（手动添加的成员不受影响）。', '取消部门授权', {danger: true, okText: '取消授权'})) return;
      try {
        await api('/api/v1/admin/workspaces/' + adminWsCur.id + '/org-grants/' + orgId, {method: 'DELETE'});
        toast('已取消部门授权');
      } catch (e) { toast(e.message, false); }
      await loadOrgGrants();
      await openMembers(adminWsCur.id, adminWsCur.name);
      loadAdminSpaces(); reloadWorkspaces();
    }

    // ——— 空间成员：单个/批量改角色、批量移除、邮箱补全 ———
    let adminMembers = [], adminMemberSelSet = new Set(), acTimer = null, acItems = [], acIdx = -1, acPicked = {};
    let adminMemberPage = 1, adminMemberPageSize = 20, adminMemberTotal = 0, adminMemberTotalAll = 0, adminMemberTotalPages = 0, adminMemberTimer = null;
    const MEMBER_ROLES = [['viewer', 'viewer（只读）'], ['editor', 'editor（可编辑）'], ['admin', 'admin（可管理）']];
    async function openMembers(wsId, name) {
      if (adminMemberWsId !== wsId) {
        adminMemberFilter.value = '';
        adminMemberRoleFilter.value = '';
        adminMemberPage = 1;
        adminMemberSelSet.clear();
        adminMemberEmail.value = '';
        acPicked = {};
      }
      adminMemberWsId = wsId;
      adminMemberWsName.textContent = name;
      adminMemberPanel.classList.remove('hidden');
      await loadMembers();
    }
    function memberFilterChange() { adminMemberPage = 1; loadMembers(); }
    function memberFilterDebounce() { clearTimeout(adminMemberTimer); adminMemberTimer = setTimeout(() => { adminMemberPage = 1; loadMembers(); }, 250); }
    async function loadMembers() {
      if (!adminMemberWsId) return;
      try {
        const qs = new URLSearchParams();
        const q = adminMemberFilter.value.trim();
        if (q) qs.set('q', q);
        if (adminMemberRoleFilter.value) qs.set('role', adminMemberRoleFilter.value);
        qs.set('page', String(adminMemberPage));
        qs.set('page_size', String(adminMemberPageSize));
        const d = await api('/api/v1/workspaces/' + adminMemberWsId + '/members?' + qs);
        const items = d.items || [];
        if (items.length === 0 && adminMemberPage > 1 && (d.total || 0) > 0) {
          adminMemberPage = d.total_pages || 1;
          return loadMembers();
        }
        adminMembers = items;
        adminMemberTotal = d.total ?? items.length;
        adminMemberTotalAll = d.total_all ?? adminMemberTotal;
        adminMemberTotalPages = d.total_pages ?? 1;
        renderMembers();
      } catch (e) { toast(e.message, false); }
    }
    function renderMembers() {
      const filtered = !!(adminMemberFilter.value.trim() || adminMemberRoleFilter.value);
      adminMemberCount.textContent = `共 ${adminMemberTotalAll} 人` + (filtered ? `，筛选出 ${adminMemberTotal} 人` : '');
      adminMemberList.innerHTML = adminMembers.map(m => {
        const own = m.role === 'owner';
        const manual = !own && !!m.manual; // 手动设置覆盖了授权 / 默认角色
        const byDefault = !own && !manual && !m.org_role && !!m.default_role;
        const roleSel = own ? '<span class="role-badge">owner</span>'
          : `<select class="toolbar-select" onchange="memberSetRole('${m.user_id}', this)">${MEMBER_ROLES.map(([v, l]) => `<option value="${v}"${v === m.role ? ' selected' : ''}>${l}</option>`).join('')}</select>`;
        return `<div class="member-row">
          <input type="checkbox" ${own ? 'disabled' : ''} ${adminMemberSelSet.has(m.user_id) ? 'checked' : ''} onchange="memberToggle('${m.user_id}', this.checked)" style="width:auto" />
          <strong>${esc(m.display_name || m.email)}</strong>
          <span class="muted" style="flex:1;min-width:8rem;overflow-wrap:anywhere">${esc(m.email)}${(m.departments || []).map(d => ` <span class="role-badge" title="通过授权获得权限">${d === '全体成员' ? '全体成员' : '部门：' + esc(d)}</span>`).join('')}${manual ? ` <span class="role-badge" title="手动设置优先于部门 / 全体成员授权和默认角色；点右侧「恢复授权角色」可取消">手动设置，恢复后为 ${esc(m.restore_role || '—')}</span>` : ''}${byDefault ? ` <span class="role-badge" title="只靠新成员默认角色进入，优先级最低">默认角色</span>` : ''}</span>
          ${roleSel}
          ${own ? '' : (m.direct ? `<button type="button" class="btn btn-sm" style="width:auto" onclick="removeWorkspaceMember('${m.user_id}')">${manual ? '恢复授权角色' : '移除'}</button>` : '<span class="muted" style="font-size:0.78rem">来自授权</span>')}
        </div>`;
      }).join('') || '<p class="muted">没有符合条件的成员</p>';
      renderPager(adminMemberPager, {
        page: adminMemberPage, pageSize: adminMemberPageSize, total: adminMemberTotal, totalPages: adminMemberTotalPages,
        onPage: p => { adminMemberPage = p; loadMembers(); },
        onSize: s => { adminMemberPageSize = s; adminMemberPage = 1; loadMembers(); }
      });
      updateMemberBar();
    }
    function updateMemberBar() {
      adminMemberSel.textContent = adminMemberSelSet.size;
      const sel = adminMembers.filter(m => m.role !== 'owner');
      adminMemberAll.checked = sel.length > 0 && sel.every(m => adminMemberSelSet.has(m.user_id));
      adminMemberAll.indeterminate = !adminMemberAll.checked && sel.some(m => adminMemberSelSet.has(m.user_id));
      document.querySelectorAll('.mem-batch').forEach(b => b.disabled = adminMemberSelSet.size === 0);
    }
    function memberToggle(uid, on) { on ? adminMemberSelSet.add(uid) : adminMemberSelSet.delete(uid); updateMemberBar(); }
    function memberSelectAll(on) {
      adminMembers.filter(m => m.role !== 'owner').forEach(m => on ? adminMemberSelSet.add(m.user_id) : adminMemberSelSet.delete(m.user_id));
      renderMembers();
    }
    async function memberBatchCall(action, ids, role) {
      const r = await api('/api/v1/workspaces/' + adminMemberWsId + '/members/batch', {method: 'POST', body: JSON.stringify({action, user_ids: ids, role})});
      await loadMembers();
      loadAdminSpaces();
      reloadWorkspaces();
      return r;
    }
    async function memberSetRole(uid, sel) {
      const m = adminMembers.find(x => x.user_id === uid);
      try {
        await memberBatchCall('set_role', [uid], sel.value);
        toast(`已将 ${m ? (m.display_name || m.email) : '成员'} 设为 ${sel.value}`);
      } catch (e) { toast(e.message, false); renderMembers(); }
    }
    async function memberBatch(action) {
      const ids = [...adminMemberSelSet];
      if (!ids.length) return toast('请先勾选成员', false);
      const role = adminMemberBatchRole.value;
      if (action === 'remove') {
        if (!await showConfirm(`确定移除选中的 ${ids.length} 位成员？只有手动设置的成员和只靠默认角色进入的成员会被移出；仍有部门 / 全体成员授权的成员只会取消手动设置，恢复为授权角色。`, '批量移除成员', {danger: true, okText: '移除'})) return;
      }
      try {
        const r = await memberBatchCall(action, ids, role);
        adminMemberSelSet.clear(); renderMembers();
        const sk = (r.skipped || []).length;
        const rv = r.reverted || 0;
        const doneMsg = action === 'remove'
          ? (rv ? `已处理 ${r.done} 位成员（其中 ${rv} 位已取消手动设置，恢复为授权或默认角色）` : `已移除 ${r.done} 位成员`)
          : `已将 ${r.done} 位成员设为 ${role}（手动设置优先于授权和默认角色）`;
        toast(doneMsg + (sk ? `；${sk} 位未变更：${r.skipped[0].reason}` + (sk > 1 ? ' 等' : '') : ''), sk ? 'info' : true);
      } catch (e) { toast(e.message, false); }
    }
    async function removeWorkspaceMember(uid) {
      if (!adminMemberWsId) return;
      const m = adminMembers.find(x => x.user_id === uid);
      const name = m ? (m.display_name || m.email) : '';
      const restore = !!(m && m.manual);
      const ok = restore
        ? await showConfirm(`取消「${name}」的手动设置？他将恢复为${m.org_role ? '部门 / 全体成员授权' : '默认'}的角色 ${m.restore_role || ''}。`, '恢复授权角色', {okText: '恢复'})
        : await showConfirm(`确定移除成员「${name}」？`, '移除成员', {danger: true, okText: '移除'});
      if (!ok) return;
      try {
        const r = await memberBatchCall('remove', [uid]);
        adminMemberSelSet.delete(uid);
        const sk = (r.skipped || []).length;
        toast(sk ? r.skipped[0].reason : (r.reverted ? `已恢复为 ${m && m.restore_role ? m.restore_role : '授权角色'}` : '已移除'), sk ? 'info' : true);
      } catch (e) { toast(e.message, false); }
    }

    // 邮箱补全：取光标所在的那一段（逗号/分号/空白分隔），按「以输入开头优先」从服务端查询
    function acToken() {
      const el = adminMemberEmail, pos = el.selectionStart == null ? el.value.length : el.selectionStart;
      const before = el.value.slice(0, pos), start = Math.max(before.search(/[^,;\s]*$/), 0);
      const after = el.value.slice(pos).search(/[,;\s]/);
      return {start, end: after < 0 ? el.value.length : pos + after, text: el.value.slice(start, after < 0 ? el.value.length : pos + after)};
    }
    function acInput() {
      clearTimeout(acTimer);
      const t = acToken().text.trim();
      if (!t) return acClose();
      acTimer = setTimeout(async () => {
        try {
          const d = await api('/api/v1/users/search?limit=8&q=' + encodeURIComponent(t) + '&exclude_workspace=' + encodeURIComponent(adminMemberWsId));
          if (acToken().text.trim() !== t) return;   // 输入已变化
          acItems = d.items || []; acIdx = acItems.length ? 0 : -1; acRender(t);
        } catch (_) { acClose(); }
      }, 150);
    }
    function acHi(text, q) {
      const i = text.toLowerCase().indexOf(q.toLowerCase());
      return i < 0 ? esc(text) : esc(text.slice(0, i)) + '<mark>' + esc(text.slice(i, i + q.length)) + '</mark>' + esc(text.slice(i + q.length));
    }
    function acRender(q) {
      adminMemberAc.classList.remove('hidden');
      adminMemberAc.innerHTML = acItems.length ? acItems.map((u, i) =>
        `<div class="ac-item${i === acIdx ? ' on' : ''}" onmousedown="event.preventDefault();acPick(${i})"><b>${acHi(u.display_name || u.email, q)}</b><span class="muted">${acHi(u.email, q)}</span></div>`).join('')
        : '<div class="ac-item muted">没有匹配的用户（或已是成员）</div>';
    }
    function acClose() { acItems = []; acIdx = -1; adminMemberAc.classList.add('hidden'); }
    function acPick(i) {
      const u = acItems[i]; if (!u) return;
      const t = acToken(), el = adminMemberEmail;
      el.value = el.value.slice(0, t.start) + u.email + ', ' + el.value.slice(t.end).replace(/^[,;\s]+/, '');
      acPicked[u.email.toLowerCase()] = u.id;
      acClose(); el.focus();
    }
    function acKey(e) {
      const open = !adminMemberAc.classList.contains('hidden') && acItems.length;
      if (open && (e.key === 'ArrowDown' || e.key === 'ArrowUp')) {
        e.preventDefault(); acIdx = (acIdx + (e.key === 'ArrowDown' ? 1 : acItems.length - 1)) % acItems.length; acRender(acToken().text.trim());
      } else if (open && (e.key === 'Enter' || e.key === 'Tab') && acIdx >= 0) {
        e.preventDefault(); acPick(acIdx);
      } else if (e.key === 'Escape') { acClose(); }
      else if (e.key === 'Enter') { e.preventDefault(); addWorkspaceMember(); }
    }
    async function addWorkspaceMember() {
      if (!adminMemberWsId) return;
      const tokens = adminMemberEmail.value.split(/[,;\s]+/).map(s => s.trim()).filter(Boolean);
      if (!tokens.length) return toast('请填写邮箱，或输入姓名/邮箱前缀后从提示中选择', false);
      let ok = 0; const fail = [];
      for (const tk of tokens) {
        const id = acPicked[tk.toLowerCase()];
        try {
          await api('/api/v1/workspaces/' + adminMemberWsId + '/members', {method: 'POST', body: JSON.stringify(id ? {user_id: id, role: adminMemberRole.value} : {email: tk, role: adminMemberRole.value})});
          ok++;
        } catch (e) { fail.push(tk + '（' + e.message + '）'); }
      }
      adminMemberEmail.value = fail.length ? tokens.filter(t => fail.some(f => f.startsWith(t + '（'))).join(', ') : '';
      acClose();
      if (ok) toast(`已添加 ${ok} 位成员` + (fail.length ? `，${fail.length} 位失败` : ''));
      if (fail.length) toast('添加失败：' + fail.join('；'), false);
      await openMembers(adminMemberWsId, adminMemberWsName.textContent);
      loadAdminSpaces();
      reloadWorkspaces();
    }

    async function savePolicies() {
      if (!isAdmin) return;
      try {
        await api('/api/v1/policies', {method:'PUT', body: JSON.stringify({
          watermark_enabled: polWmEnabled.checked,
          watermark_text: polWmText.value.trim() || '{display_name} {email}',
          watermark_opacity: Number(polWmOpacity.value) || 0.12,
          watermark_angle: numOr(polWmAngle.value, -28),
          watermark_gap_x: Math.round(numOr(polWmGapX.value, 60)),
          watermark_gap_y: Math.round(numOr(polWmGapY.value, 50)),
          watermark_font_size: Math.round(numOr(polWmFont.value, 14)),
          watermark_on_preview: polWmPreview.checked,
          watermark_on_share: polWmShare.checked,
          watermark_on_download: (typeof polWmDownload!=='undefined') ? polWmDownload.checked : false,
          share_links_enabled: polShareLinks.checked
        })});
        toast('策略已保存');
        await reloadWorkspaces();
      } catch(e){ toast(e.message,false); }
    }

    document.addEventListener('keydown', (e) => {
      if (loginView.classList.contains('hidden')) return;
      if (e.key !== 'Enter' || busy) return;
      if (authMode === 'setup') doSetupInit();
      else if (authMode === 'account') doLogin();
      else dirLogin();
    });

    boot().catch(() => { checkSetupStatus(); });
  