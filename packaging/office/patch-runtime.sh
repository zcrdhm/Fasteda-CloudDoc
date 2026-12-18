#!/usr/bin/env bash
# 修补内置 OnlyOffice WASM 运行时，使离线打开（document.url=_offline_）能进入可编辑模式。
# 根因：_onLicense 依赖 Document Server 的 Pk.AWa 接线；离线时接线缺失，许可证未写入，
# onEditorPermissions 把 rights=undefined 当成无编辑权，工具栏只剩「文件/视图」。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
DEST="${1:-$ROOT/apps/office-runtime}"

if [[ ! -f "$DEST/web-apps/apps/api/documents/api.js" ]]; then
  echo "patch-runtime: 未找到 $DEST" >&2
  exit 1
fi

python3 - "$DEST" <<'PY'
import gzip, io, os, pathlib, sys

dest = pathlib.Path(sys.argv[1])

def write_with_gz(path: pathlib.Path, text: str):
    data = text.encode("utf-8")
    path.write_bytes(data)
    gz = path.with_name(path.name + ".gz")
    if gz.exists() or True:
        buf = io.BytesIO()
        with gzip.GzipFile(fileobj=buf, mode="wb", mtime=0) as z:
            z.write(data)
        gz.write_bytes(buf.getvalue())

def patch_file(path: pathlib.Path, replacements):
    if not path.exists():
        print(f"  skip missing {path}")
        return False
    text = path.read_text(encoding="utf-8", errors="ignore")
    orig = text
    for old, new in replacements:
        if old not in text:
            # already patched or unexpected content
            if new in text:
                continue
            print(f"  WARN: pattern not found in {path.relative_to(dest)}: {old[:60]}...")
            continue
        text = text.replace(old, new)
    if text == orig:
        print(f"  unchanged {path.relative_to(dest)}")
        return False
    write_with_gz(path, text)
    print(f"  patched {path.relative_to(dest)}")
    return True

# 1) 许可证注入：_onLicense 失败时直接写入 I4（word）或走 try/catch 保底，
#    并在 onEditorPermissions 中：rights 缺失时尊重 document.permissions.edit。
license_old = 'this.api._onLicense({type:"license",license:{type:3,light:!0,rights:1,branding:!0,customization:!0}}),this.api._onAuth({type:"auth",result:1})'
license_new = (
    '(function(){var L={type:3,light:!0,rights:1,branding:!0,customization:!0};'
    'try{this.api._onLicense({type:"license",license:L})}catch(e){}'
    'try{if(!this.api.I4){this.api.I4=L;this.api.iEc=!0;'
    'try{this.api.JLa=!0;if(window.AscCommon&&AscCommon.iE)AscCommon.iE.JLa=!0}catch(e){}'
    'if("function"==typeof this.api.Bje)this.api.Bje()}}catch(e){}'
    'try{this.api._onAuth({type:"auth",result:1})}catch(e){}}).call(this)'
)

# documenteditor：rights 会清掉 edit+review
rights_doc_old = 't.asc_getRights()!==Asc.c_oRights.Edit&&(this.permissions.edit=this.permissions.review=!1)'
rights_doc_new = (
    '(function(r){if(r===Asc.c_oRights.Edit)return;'
    'if((r===Asc.c_oRights.None||void 0===r||null===r)&&this.document&&this.document.permissions&&!1!==this.document.permissions.edit)return;'
    'this.permissions.edit=this.permissions.review=!1}).call(this,t.asc_getRights())'
)

# spreadsheet / presentation：只清 edit
rights_other_old = 't.asc_getRights()!==Asc.c_oRights.Edit&&(this.permissions.edit=!1)'
rights_other_new = (
    '(function(r){if(r===Asc.c_oRights.Edit)return;'
    'if((r===Asc.c_oRights.None||void 0===r||null===r)&&this.document&&this.document.permissions&&!1!==this.document.permissions.edit)return;'
    'this.permissions.edit=!1}).call(this,t.asc_getRights())'
)

# openDocument 过早 Bje：无许可证时不要触发权限回调
bje_old = 'if(!a.iEc&&"function"==typeof a.Bje){a.iEc=!0;a.Bje()}'
bje_new = 'if(!a.iEc&&a.I4&&"function"==typeof a.Bje){a.iEc=!0;a.Bje()}'

editors = {
    "web-apps/apps/documenteditor/main/app.js": [
        (license_old, license_new),
        (rights_doc_old, rights_doc_new),
        (bje_old, bje_new),
    ],
    "web-apps/apps/spreadsheeteditor/main/app.js": [
        (license_old, license_new),
        (rights_other_old, rights_other_new),
        (bje_old, bje_new),
    ],
    "web-apps/apps/presentationeditor/main/app.js": [
        (license_old, license_new),
        (rights_other_old, rights_other_new),
        (bje_old, bje_new),
    ],
}

changed = False
for rel, reps in editors.items():
    if patch_file(dest / rel, reps):
        changed = True

# 2) word SDK：_offline_ URL 也要打上离线标记，否则 asc_isOffline() 恒为 false
sdk = dest / "sdkjs/word/sdk-all-min.js"
offline_old = (
    "} else if (AscCommon.nNg === this.X4a) {\n"
    "      this.Xl.ZSe();\n"
    "    }"
)
offline_new = (
    "} else if (AscCommon.nNg === this.X4a) {\n"
    "      this.JLa = true;\n"
    "      AscCommon.iE.JLa = true;\n"
    "      this.Xl.ZSe();\n"
    "    }"
)
if patch_file(sdk, [(offline_old, offline_new)]):
    changed = True

# 3) bump cache-buster，避免浏览器继续用旧的 app.js / sdk
import re as _re
bust = "v=20261216a"
for rel in [
    "web-apps/apps/documenteditor/main/index.html",
    "web-apps/apps/spreadsheeteditor/main/index.html",
    "web-apps/apps/presentationeditor/main/index.html",
]:
    p = dest / rel
    if not p.exists():
        continue
    text = p.read_text(encoding="utf-8", errors="ignore")
    new = _re.sub(r"v=20\d{6}[a-z0-9]*", bust, text)
    if new != text:
        p.write_text(new, encoding="utf-8")
        print(f"  cache-bust {rel} -> {bust}")
        changed = True

# marker so doctor / humans can see patches applied
(dest / "FASTEDA_PATCHES").write_text(
    "offline-license-edit-2026-12-16\n"
    "fixes: _onLicense fallback, rights-missing keeps document.permissions.edit, "
    "Bje waits for I4, word sdk _offline_ sets JLa, cache-bust\n",
    encoding="utf-8",
)
print("patch-runtime: done" + (" (changes applied)" if changed else " (already up to date)"))
PY
