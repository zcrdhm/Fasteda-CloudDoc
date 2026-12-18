#!/usr/bin/env python3
"""生成 Fasteda Drive《架构与部署使用说明》Word 文档。"""
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from build_manuals import Manual  # noqa: E402


def architecture_guide(path):
    m = Manual("架构与部署使用说明", "架构 · 部署 · 使用", "FD-ARCH-001")
    m.cover("架构师、实施与运维、开发人员", version="1.1.0", date="2026-12-16")

    # —— 1 ——
    m.h1("1. 产品概述")
    m.p(
        "Fasteda Drive 是私有化部署的企业云盘与在线文档协作平台。"
        "单进程交付：Go 服务端 + SQLite 元数据 + 本地/挂载对象存储 + 静态网页，"
        "默认内置 OnlyOffice WASM 编辑器，可在浏览器中直接编辑 Word / Excel / PPT，"
        "无需 Docker 或独立 Document Server。"
    )
    m.bullets(
        [
            "网页文件管理：空间、ACL、回收站、版本、外链、搜索、收藏。",
            "在线编辑：内置 Office（docx/xlsx/pptx）、通用文本编辑器（100+ 类型）、PDF 分页预览。",
            "企业目录：AD / FreeIPA（LDAP/LDAPS）同步与登录。",
            "桌面同步：托盘客户端 fasteda-tray（Linux / Windows；macOS 需本机构建）。",
            "安全能力：水印、禁下载、会话管理、审计、分享签名校验。",
        ]
    )

    # —— 2 ——
    m.h1("2. 总体架构")
    m.h2("2.1 分层结构")
    m.p("系统按「浏览器 / 桌面客户端 → 单一服务进程 → 本地数据」三层组织：")
    m.table(
        ["层级", "组成", "职责"],
        [
            [
                "接入层",
                "浏览器 SPA、外链页、托盘客户端",
                "登录与会话、文件浏览、在线编辑、同步与本地打开",
            ],
            [
                "服务层",
                "fasteda-drive（Go + chi）",
                "REST API、静态资源托管、Office/WOPI、LDAP、TLS/ACME",
            ],
            [
                "数据层",
                "SQLite + blobs + 可选挂载点",
                "元数据、内容寻址文件、PDF 预览缓存、证书与配置",
            ],
        ],
    )

    m.h2("2.2 逻辑组件")
    m.table(
        ["组件", "路径 / 产物", "说明"],
        [
            ["服务端", "services/platform-core → dist/fasteda-drive", "API、鉴权、存储、Office 会话、目录同步"],
            ["网页前端", "apps/web → data/web（单文件 index.html）", "无 Node 运行时依赖；构建用纯 Go webbuild 内联"],
            [
                "Office 运行时",
                "apps/office-runtime（~200MB，AGPL）",
                "OnlyOffice WASM + x2t；托管于 /office-runtime/",
            ],
            ["托盘客户端", "cmd/fasteda-tray → bin/fasteda-tray", "同步、配对、本地打开（WPS/Office/LibreOffice）"],
            ["打包安装", "packaging/*.sh、systemd unit", "自解压 .run、systemd 安装、卸载"],
        ],
    )

    m.h2("2.3 请求与数据流（简图）")
    m.code(
        """
浏览器 / 托盘
    │  HTTPS 或 HTTP（Cookie / Bearer JWT）
    ▼
fasteda-drive serve
    ├─ /api/v1/*          REST（文件、空间、外链、Office、文本、目录……）
    ├─ /office-builtin/*  内置编辑器页
    ├─ /office-runtime/*  WASM / sdkjs / web-apps 静态资源
    ├─ /share/{token}     外链页
    └─ /                 SPA（data/web）
         │
         ├─ SQLite（fasteda.db）     账号、空间、节点、版本、会话……
         ├─ blobs/ 或登记存储位置   SHA-256 分目录内容寻址
         └─ cache/pdf-preview/      pdftoppm 页图缓存
"""
    )

    m.h2("2.4 Office 编辑路径")
    m.bullets(
        [
            "默认引擎 builtin：浏览器下载文件 → x2t(WASM) 转换 → 编辑 → PUT /api/v1/nodes/{id}/office/content 写新版本。",
            "document.url 固定为离线占位 _offline_，避免误连 Document Server。",
            "若配置并检测到 onlyoffice / collabora Document Server，则优先多人协同；回调强制签名与来源校验。",
            "旧格式 doc/xls/ppt 保存时另存为 OOXML；内置 x2t 对旧 .doc 支持有限。",
        ]
    )

    m.h2("2.5 关键设计决策摘要")
    m.table(
        ["主题", "决定"],
        [
            ["元数据库", "仅 SQLite（纯 Go modernc.org/sqlite）；postgres 当前未支持"],
            ["对象存储", "默认 DataDir + 可登记本地/NAS/NFS/SMB；按 SHA-256 写入"],
            ["配置", "环境变量启动；管理员在「访问地址」保存后写入 server.json 并优先生效"],
            ["Office", "默认 builtin（内置 WASM）；可选 onlyoffice / collabora"],
            ["PDF", "pdftoppm 渲页图 + 服务端烧水印；禁下载时 /download 返回 403"],
            ["部署", "systemd 硬化服务或便携 .run；默认可回环监听 + 反向代理 TLS"],
        ],
    )
    m.p("完整决策见仓库 docs/DECISIONS.md。")

    # —— 3 ——
    m.h1("3. 源码与目录结构")
    m.table(
        ["目录", "职责"],
        [
            ["apps/web", "网页源码（index.html / styles.css / app.js）与构建脚本"],
            ["apps/office-runtime", "内置 OnlyOffice WASM 资源（make office-runtime 拉取）"],
            ["services/platform-core", "Go 模块 github.com/fasteda/drive：服务端与托盘"],
            ["packaging/", "安装、打包、systemd、配置示例、Office 辅助脚本"],
            ["data/", "本地开发/运行数据（库、blobs、web、clients、cache）"],
            ["dist/、bin/", "构建产物：服务端、.run 包、托盘客户端"],
            ["docs/", "决策记录与 Word 手册"],
            ["assets/", "品牌资源"],
        ],
    )

    m.h2("3.1 服务端内部包（internal/）")
    m.table(
        ["包", "职责"],
        [
            ["config", "读取 FASTEDA_* 环境变量并校验（如 JWT 密钥长度）"],
            ["store", "SQLite 打开/迁移、blob 根、磁盘统计"],
            ["server", "HTTP 路由与处理器、中间件、Office/WOPI、LDAP、TLS"],
            ["authutil", "口令哈希与令牌辅助"],
            ["officeoo", "外部 OnlyOffice Document Server JWT/配置"],
            ["syncclient", "托盘同步引擎（监视、忽略、冲突、本地打开）"],
            ["filetype / brand / version / clientver", "类型识别、品牌、版本与构建号、客户端版本"],
        ],
    )

    m.h2("3.2 入口命令")
    m.table(
        ["命令", "用途"],
        [
            ["fasteda-drive serve | run", "启动 HTTP 服务"],
            ["fasteda-drive doctor", "检查数据目录、数据库、PDF 工具、Office 运行时等"],
            ["fasteda-drive version", "打印版本与构建号"],
            ["fasteda-tray", "桌面同步托盘（本机控制面板默认 :18099）"],
        ],
    )

    # —— 4 ——
    m.h1("4. 技术栈")
    m.table(
        ["类别", "选型"],
        [
            ["语言 / 运行时", "Go 1.23；前端无框架，单页静态 HTML/CSS/JS"],
            ["HTTP", "github.com/go-chi/chi/v5"],
            ["数据库", "modernc.org/sqlite（WAL）"],
            ["鉴权", "JWT（golang-jwt/jwt/v5）+ Cookie fasteda_session / Bearer"],
            ["Office", "onlyoffice-web-local（WASM）；可选外部 DS / Collabora + WOPI"],
            ["PDF", "系统 poppler-utils（pdftoppm）"],
            ["构建代理", "Makefile 默认 GOPROXY=https://goproxy.cn,direct"],
        ],
    )

    # —— 5 ——
    m.h1("5. 安装与部署")
    m.h2("5.1 环境要求")
    m.table(
        ["项目", "要求"],
        [
            ["操作系统", "Linux x86_64 或 arm64；系统服务需 systemd"],
            ["权限", "便携运行只需数据目录可写；--install 需 root"],
            ["磁盘", "完整包约 130MB+；数据目录随文件增长预留业务容量"],
            ["网络", "浏览器可达监听端口；公网建议反向代理或内置 ACME"],
            ["可选依赖", "poppler-utils（PDF 预览）；企业目录需可达 LDAP(S)"],
        ],
    )

    m.h2("5.2 方式一：自解压安装包（推荐交付）")
    m.p("完整包：fasteda-drive-linux-amd64.run（含 Office 与同步客户端）。轻量包文件名带 -lite，不含 Office/客户端。")
    m.code(
        """
# 校验与赋权
sha256sum -c fasteda-drive-linux-amd64.run.sha256
chmod +x fasteda-drive-linux-amd64.run

# 前台运行（默认 0.0.0.0:8080，数据目录 ./fasteda-drive-data）
./fasteda-drive-linux-amd64.run

# 后台
./fasteda-drive-linux-amd64.run --daemon --port 8080
./fasteda-drive-linux-amd64.run --status
./fasteda-drive-linux-amd64.run --stop

# 安装为 systemd 服务
sudo ./fasteda-drive-linux-amd64.run --install
"""
    )
    m.p("常用参数：--listen、--url、--data、--admin-email、--admin-password、--doctor、--extract-only。")

    m.h2("5.3 方式二：源码构建 + install.sh")
    m.code(
        """
cd /path/to/Fasteda-CloudDoc
export GOPROXY=https://goproxy.cn,direct   # 可选，Makefile 已默认
make build                                 # 网页 + Office 运行时 + 服务端
sudo ./packaging/install.sh                # 或 FASTEDA_LISTEN=0.0.0.0:8080
sudo systemctl status fasteda-drive
"""
    )
    m.table(
        ["路径", "内容"],
        [
            ["/opt/fasteda-drive/bin/fasteda-drive", "服务程序"],
            ["/var/lib/fasteda-drive", "数据、网页、Office、blobs、SQLite"],
            ["/etc/fasteda-drive/env", "环境变量配置（权限 600）"],
            ["/etc/systemd/system/fasteda-drive.service", "硬化 systemd 单元"],
            ["/var/log/fasteda-drive", "日志目录"],
        ],
    )
    m.p("卸载服务但保留数据与配置：sudo ./packaging/uninstall.sh（或按安装手册手工停服务并删除 /opt）。")

    m.h2("5.4 方式三：开发调试")
    m.code(
        """
export FASTEDA_JWT_SECRET="$(openssl rand -hex 24)"   # ≥16 字符；也可用 data/.local.env
make run          # 默认 http://127.0.0.1:18088
# 或 PORT=19000 make run
make doctor
make test
"""
    )

    m.h2("5.5 打包发布")
    m.code(
        """
make package          # dist/fasteda-drive-linux-amd64.run
make package-lite     # 不含 office-runtime / clients
make build-tray-all   # 多架构托盘放入 data/clients
"""
    )

    m.h2("5.6 首次初始化")
    m.bullets(
        [
            "未设置 FASTEDA_ADMIN_PASSWORD 时：浏览器打开后进入「初始化向导」，设置组织与管理员密码（≥8 位）。",
            "已设置管理员密码环境变量或 --admin-password：首次启动直接创建账号，跳过向导。",
            "默认管理员邮箱 admin@fasteda.local（可用 --admin-email / FASTEDA_ADMIN_EMAIL 覆盖）。",
            "初始化完成后不可再次走 setup；后续账号在「管理 → 用户」或目录同步中创建。",
        ]
    )

    # —— 6 ——
    m.h1("6. 配置说明")
    m.p(
        "运行时只读环境变量（不会加载 YAML）。示例见 packaging/conf/fasteda-drive.yaml.example。"
        "systemd 写入 /etc/fasteda-drive/env；便携模式写入 <DataDir>/fasteda.env。"
        "管理员在网页「访问地址」保存后生成 <DataDir>/server.json，此后端口、域名、证书以该文件为准。"
    )
    m.table(
        ["变量", "说明"],
        [
            ["FASTEDA_JWT_SECRET", "必填，≥16 字符随机串；更换会导致会话与外链签名失效"],
            ["FASTEDA_LISTEN", "默认 127.0.0.1:8080（安装脚本）；.run 便携常为 0.0.0.0:8080"],
            ["FASTEDA_PUBLIC_URL", "对外访问根 URL，影响外链生成"],
            ["FASTEDA_DATA_DIR", "数据根目录"],
            ["FASTEDA_DATABASE_URL", "sqlite:///path/to/fasteda.db"],
            ["FASTEDA_ADMIN_EMAIL / PASSWORD", "可选引导管理员"],
            ["FASTEDA_OFFICE_PROVIDER", "builtin | onlyoffice | collabora"],
            ["FASTEDA_OFFICE_DS_URL / JWT_SECRET", "外部 Document Server"],
            ["FASTEDA_OFFICE_RUNTIME_DIR", "覆盖内置运行时路径"],
            ["FASTEDA_QUOTA_BYTES", "默认空间配额（默认 10 GiB）"],
            ["FASTEDA_ALLOW_REGISTER", "是否开放自助注册（生产建议 false）"],
            ["FASTEDA_MOCK_DIRECTORY", "演示目录，生产必须 false"],
            ["FASTEDA_STORAGE_ROOTS", "允许登记的挂载根（逗号等分隔）"],
            ["FASTEDA_PDFTOPPM", "pdftoppm 可执行文件路径"],
            ["FASTEDA_CLIENT_DIR", "网页「同步客户端」下载目录"],
        ],
    )

    m.h2("6.1 HTTPS 与访问地址")
    m.bullets(
        [
            "推荐：回环监听 + Nginx/Caddy 终止 TLS。",
            "或在「管理 → 访问地址」填写域名并启用 Let's Encrypt（HTTP-01 需本机 80；业务端口非 80）。",
            "证书缓存 <DataDir>/acme-cache，自动续期。",
        ]
    )

    # —— 7 ——
    m.h1("7. 使用说明")
    m.h2("7.1 用户日常")
    m.numbered(
        [
            "浏览器打开 Public URL，使用本地账号或「企业目录」登录（可勾选保持登录 30 天）。",
            "在「我的文件」或团队空间中浏览、上传、新建文件夹；同名冲突时可覆盖 / 自动重命名 / 跳过。",
            "打开 Word/Excel/PPT：进入内置编辑器在线编辑并保存为新版本。",
            "打开文本/代码/Markdown/CSV 等：使用内置文本编辑器（编码与换行自动识别）。",
            "打开 PDF：按页预览（需 pdftoppm）；禁下载时仅可看、不可下载。",
            "分享：创建只读或可编辑外链；对方经 /share/{token} 打开，无需登录 Cookie。",
            "桌面同步：网页下载托盘客户端 → 配对 → 选择同步目录；禁下载文件仅同步占位桩。",
        ]
    )

    m.h2("7.2 管理员")
    m.bullets(
        [
            "管理 → 用户：创建/停用账号、配额；目录用户不在网页改密。",
            "空间：成员、部门授权、「全体成员」、新成员默认角色；权限优先级为手动 > 部门/全体 > 默认角色。",
            "存储位置：在允许根路径下登记 NAS/NFS/SMB 等；空间创建时选择写入位置。",
            "水印与禁下载：租户 / 空间 / 目录规则逐级覆盖。",
            "AD / FreeIPA：配置连接器（先校验再保存）、同步用户；删除连接器可清理目录导入账号。",
            "访问地址：端口、监听、域名、证书。",
            "审计、会话：查看登录设备、撤销会话；审计仅管理员可见。",
        ]
    )

    m.h2("7.3 托盘客户端")
    m.code(
        """
make install-tray
# 安装到 ~/.local/bin/fasteda-tray
# 本机面板：http://127.0.0.1:18099
"""
    )
    m.p(
        "本地打开优先 WPS，其次 Microsoft Office，再次 LibreOffice。"
        "allow_download=false 的文件不会落地；.fasteda-cloud 可「在网页端打开」。"
    )

    m.h2("7.4 API 使用要点（集成）")
    m.bullets(
        [
            "健康检查：GET /healthz（含 version / build）。",
            "登录：POST /api/v1/auth/login；后续 Cookie 或 Authorization: Bearer。",
            "上传：init → PUT /api/v1/uploads/{id}/blob → complete。",
            "Office：POST /api/v1/nodes/{id}/office/session 后打开编辑器页；保存 PUT …/office/content。",
            "文本：GET/PUT /api/v1/nodes/{id}/text（乐观并发 base=revision）。",
            "外链：分享 JWT 建议放在 URL hash #share_token=，避免进访问日志。",
        ]
    )

    # —— 8 ——
    m.h1("8. 运维")
    m.h2("8.1 健康检查")
    m.code(
        """
curl -fsS http://127.0.0.1:8080/healthz
./fasteda-drive-linux-amd64.run --doctor --data /path/to/data
# 源码安装后
journalctl -u fasteda-drive -n 100 --no-pager
systemctl restart fasteda-drive
"""
    )

    m.h2("8.2 备份与恢复")
    m.bullets(
        [
            "至少备份 fasteda.db（含 -wal/-shm 时一并停服复制）与全部文件存储位置。",
            "恢复时停服务，还原库与 blobs/挂载数据，再启动；JWT 密钥须与备份时一致。",
            "升级：停服 → 备份 → 用新 .run 同 --data 启动或重新 --install（已有 env 不覆盖）。",
        ]
    )

    m.h2("8.3 安全建议")
    m.bullets(
        [
            "生产关闭 FASTEDA_MOCK_DIRECTORY 与开放注册。",
            "env 文件权限 600；勿将 JWT 密钥提交仓库。",
            "公网务必 TLS；限制管理端口暴露面。",
            "定期撤销无用外链；保留至少一名备用管理员。",
        ]
    )

    # —— 9 ——
    m.h1("9. 常用命令速查")
    m.code(
        """
# 开发
make build && make run
make test && make doctor

# 发布
make package
./dist/fasteda-drive-linux-amd64.run --daemon --port 8080
sudo ./dist/fasteda-drive-linux-amd64.run --install

# 源码安装
make build && sudo ./packaging/install.sh

# 托盘
make install-tray
"""
    )

    m.h1("10. 相关文档")
    m.bullets(
        [
            "docs/DECISIONS.md — 产品与架构决策记录",
            "docs/Fasteda-Drive-安装手册.docx — 安装包部署细节",
            "docs/Fasteda-Drive-用户手册.docx — 终端用户操作",
            "docs/Fasteda-Drive-管理员手册.docx — 空间、目录、水印等管理",
            "packaging/conf/fasteda-drive.yaml.example — 环境变量说明",
        ]
    )
    m.p(
        "一句话架构：Go chi 单进程托管 API、网页与 Office WASM；"
        "SQLite + 内容寻址 blobs；可选 LDAP 与外部 Office；"
        "以 Linux 自解压 .run 或 systemd 全栈部署。"
    )

    m.save(path)


if __name__ == "__main__":
    base = os.path.dirname(os.path.abspath(__file__))
    out = os.path.join(base, "Fasteda-Drive-架构与部署使用说明.docx")
    architecture_guide(out)
    print("wrote", out)
