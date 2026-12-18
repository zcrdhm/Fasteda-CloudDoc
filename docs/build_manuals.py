#!/usr/bin/env python3
"""生成 Fasteda Drive 安装手册、用户手册、管理员手册（Word）。"""
from docx import Document
from docx.enum.text import WD_ALIGN_PARAGRAPH, WD_LINE_SPACING
from docx.oxml import OxmlElement
from docx.oxml.ns import qn
from docx.shared import Cm, Pt, RGBColor

GREEN = RGBColor(0x1F, 0x6B, 0x4A)
INK = RGBColor(0x1A, 0x24, 0x1F)
MUTED = RGBColor(0x5C, 0x6B, 0x64)
WHITE = RGBColor(0xFF, 0xFF, 0xFF)
HEADER_BG = "1F6B4A"
ZEBRA = "F4F8F6"
CODE_BG = "F3F6F4"


def shade(cell, hex_color):
    tc = cell._tc
    tcPr = tc.get_or_add_tcPr()
    shd = OxmlElement("w:shd")
    shd.set(qn("w:fill"), hex_color)
    shd.set(qn("w:val"), "clear")
    tcPr.append(shd)


def set_run_font(run, name="微软雅黑", size=11, bold=False, color=INK, mono=False):
    run.bold = bold
    run.font.size = Pt(size)
    run.font.color.rgb = color
    run.font.name = "Consolas" if mono else name
    r = run._element
    rPr = r.get_or_add_rPr()
    rFonts = rPr.find(qn("w:rFonts"))
    if rFonts is None:
        rFonts = OxmlElement("w:rFonts")
        rPr.append(rFonts)
    face = "Consolas" if mono else name
    rFonts.set(qn("w:ascii"), face)
    rFonts.set(qn("w:hAnsi"), face)
    rFonts.set(qn("w:eastAsia"), "微软雅黑" if not mono else "Consolas")


def para_shade(paragraph, hex_color):
    pPr = paragraph._p.get_or_add_pPr()
    shd = OxmlElement("w:shd")
    shd.set(qn("w:fill"), hex_color)
    shd.set(qn("w:val"), "clear")
    pPr.append(shd)


class Manual:
    def __init__(self, title, subtitle, doc_code):
        self.title = title
        self.doc = Document()
        sec = self.doc.sections[0]
        sec.page_width = Cm(21.0)
        sec.page_height = Cm(29.7)
        sec.left_margin = Cm(2.2)
        sec.right_margin = Cm(2.2)
        sec.top_margin = Cm(2.4)
        sec.bottom_margin = Cm(2.2)
        sec.header_distance = Cm(0.8)
        sec.footer_distance = Cm(0.8)
        self._header(subtitle)
        self._footer(doc_code)
        normal = self.doc.styles["Normal"]
        normal.font.name = "微软雅黑"
        normal.font.size = Pt(11)
        normal.font.color.rgb = INK
        pf = normal.paragraph_format
        pf.space_after = Pt(6)
        pf.line_spacing = 1.15
        rPr = normal.element.get_or_add_rPr()
        rFonts = rPr.find(qn("w:rFonts"))
        if rFonts is None:
            rFonts = OxmlElement("w:rFonts")
            rPr.append(rFonts)
        rFonts.set(qn("w:ascii"), "微软雅黑")
        rFonts.set(qn("w:hAnsi"), "微软雅黑")
        rFonts.set(qn("w:eastAsia"), "微软雅黑")

    def _header(self, subtitle):
        hp = self.doc.sections[0].header.paragraphs[0]
        hp.alignment = WD_ALIGN_PARAGRAPH.RIGHT
        r = hp.add_run("Fasteda Drive  ·  " + subtitle)
        set_run_font(r, size=9, color=MUTED)

    def _footer(self, doc_code):
        fp = self.doc.sections[0].footer.paragraphs[0]
        fp.alignment = WD_ALIGN_PARAGRAPH.CENTER
        r = fp.add_run(doc_code + "    第 ")
        set_run_font(r, size=9, color=MUTED)
        self._add_field(fp, "PAGE")
        r2 = fp.add_run(" 页")
        set_run_font(r2, size=9, color=MUTED)

    def _add_field(self, paragraph, name):
        run = paragraph.add_run()
        set_run_font(run, size=9, color=MUTED)
        fldChar1 = OxmlElement("w:fldChar")
        fldChar1.set(qn("w:fldCharType"), "begin")
        instr = OxmlElement("w:instrText")
        instr.set(qn("xml:space"), "preserve")
        instr.text = f" {name} "
        fldChar2 = OxmlElement("w:fldChar")
        fldChar2.set(qn("w:fldCharType"), "end")
        run._r.append(fldChar1)
        run2 = paragraph.add_run()
        set_run_font(run2, size=9, color=MUTED)
        run2._r.append(instr)
        run3 = paragraph.add_run()
        set_run_font(run3, size=9, color=MUTED)
        run3._r.append(fldChar2)

    def cover(self, audience, version="1.1.0", date="2026-11-28"):
        p = self.doc.add_paragraph()
        p.alignment = WD_ALIGN_PARAGRAPH.LEFT
        p.paragraph_format.space_before = Pt(36)
        r = p.add_run("FASTEDA DRIVE")
        set_run_font(r, size=12, bold=True, color=GREEN)
        h = self.doc.add_paragraph()
        h.paragraph_format.space_before = Pt(8)
        h.paragraph_format.space_after = Pt(8)
        r = h.add_run(self.title)
        set_run_font(r, size=26, bold=True, color=GREEN)
        sub = self.doc.add_paragraph()
        r = sub.add_run(audience)
        set_run_font(r, size=14, color=INK)
        meta = self.doc.add_paragraph()
        meta.paragraph_format.space_before = Pt(18)
        r = meta.add_run(f"版本 {version}　　日期 {date}\n适用对象：{audience}")
        set_run_font(r, size=11, color=MUTED)
        note = self.doc.add_paragraph()
        note.paragraph_format.space_before = Pt(12)
        r = note.add_run("本文档描述单文件安装包的安装、日常使用与管理操作。界面以中文网页为准。")
        set_run_font(r, size=11, color=INK)
        self.doc.add_page_break()

    def h1(self, text):
        p = self.doc.add_paragraph()
        p.paragraph_format.space_before = Pt(16)
        p.paragraph_format.space_after = Pt(6)
        r = p.add_run(text)
        set_run_font(r, size=16, bold=True, color=GREEN)
        return p

    def h2(self, text):
        p = self.doc.add_paragraph()
        p.paragraph_format.space_before = Pt(12)
        p.paragraph_format.space_after = Pt(4)
        r = p.add_run(text)
        set_run_font(r, size=13, bold=True, color=INK)
        return p

    def p(self, text):
        para = self.doc.add_paragraph()
        para.paragraph_format.space_after = Pt(6)
        para.paragraph_format.line_spacing = 1.15
        r = para.add_run(text)
        set_run_font(r, size=11)
        return para

    def bullets(self, items):
        for item in items:
            para = self.doc.add_paragraph()
            para.paragraph_format.left_indent = Cm(0.75)
            para.paragraph_format.space_after = Pt(2)
            r = para.add_run("•  " + item)
            set_run_font(r, size=11)

    def numbered(self, items):
        for i, item in enumerate(items, 1):
            para = self.doc.add_paragraph()
            para.paragraph_format.left_indent = Cm(0.75)
            para.paragraph_format.space_after = Pt(2)
            r = para.add_run(f"{i}.  {item}")
            set_run_font(r, size=11)

    def code(self, text):
        for line in text.strip("\n").split("\n"):
            para = self.doc.add_paragraph()
            para.paragraph_format.space_before = Pt(0)
            para.paragraph_format.space_after = Pt(0)
            para.paragraph_format.line_spacing = 1.0
            para_shade(para, CODE_BG)
            r = para.add_run(line if line else " ")
            set_run_font(r, size=9, mono=True, color=INK)
        self.doc.add_paragraph().paragraph_format.space_after = Pt(2)

    def table(self, headers, rows):
        t = self.doc.add_table(rows=1 + len(rows), cols=len(headers))
        t.style = "Table Grid"
        t.autofit = True
        for i, h in enumerate(headers):
            cell = t.rows[0].cells[i]
            cell.text = ""
            p = cell.paragraphs[0]
            r = p.add_run(h)
            set_run_font(r, size=10, bold=True, color=WHITE)
            shade(cell, HEADER_BG)
        for ri, row in enumerate(rows):
            for ci, val in enumerate(row):
                cell = t.rows[ri + 1].cells[ci]
                cell.text = ""
                p = cell.paragraphs[0]
                r = p.add_run(str(val))
                set_run_font(r, size=10)
                if ri % 2 == 1:
                    shade(cell, ZEBRA)
        self.doc.add_paragraph().paragraph_format.space_after = Pt(4)

    def save(self, path):
        self.doc.save(path)


def install_manual(path):
    m = Manual("安装手册", "安装手册", "FD-INST-001")
    m.cover("系统管理员、实施与运维人员")

    m.h1("1. 文档说明")
    m.p("本手册说明如何用单个可执行文件部署 Fasteda Drive，完成首次管理员初始化，以及日常启停、升级和卸载。不需要预先安装 Go、数据库或 Docker。")
    m.p("Fasteda Drive 是私有化部署的云端文件空间，包含网页端、内置 Office 在线编辑、文本编辑、外链分享、部门与空间授权，以及桌面同步客户端。元数据保存在本机 SQLite，文件按内容哈希写入数据目录或管理员登记的存储位置。")

    m.h1("2. 交付物")
    m.p("完整离线包文件名为 fasteda-drive-linux-amd64.run（arm64 机器对应 linux-arm64）。旁边的 .sha256 文件用于校验。包内已经包含：")
    m.bullets([
        "服务端程序（静态链接，不依赖系统 glibc 版本）。",
        "网页界面。",
        "内置 Office 运行时（浏览器内编辑 Word、Excel、PPT，约占用安装包的主要体积）。",
        "桌面同步客户端：Linux amd64、Linux arm64、Windows amd64。macOS 客户端需在 Mac 上单独构建，不包含在此包内。",
    ])
    m.p("轻量包文件名带 -lite，不含 Office 运行时和同步客户端，Word / Excel / PPT 在线编辑和网页里的客户端下载不可用。日常交付请使用完整包。")

    m.h1("3. 运行环境")
    m.table(
        ["项目", "要求"],
        [
            ["操作系统", "Linux x86_64 或 arm64。安装为系统服务时需要 systemd。"],
            ["权限", "直接运行只需对数据目录可写。--install 需要 root。"],
            ["网络", "浏览器能访问监听端口。默认 0.0.0.0:8080。"],
            ["磁盘", "安装包约 130 MB。数据目录随文件量增长，请预留业务容量。"],
            ["PDF 预览", "可选。安装 poppler-utils（提供 pdftoppm）后，PDF 在网页内按页预览。未安装时 PDF 预览不可用，其余功能不受影响。"],
            ["在线 Office", "使用完整包即可，不需要 Document Server 或 Docker。"],
        ],
    )
    m.p("建议在部署 PDF 预览的机器上执行：")
    m.code("yum install -y poppler-utils\n# 或\napt-get install -y poppler-utils")

    m.h1("4. 校验安装包")
    m.p("把 .run 和 .sha256 放在同一目录后执行：")
    m.code("sha256sum -c fasteda-drive-linux-amd64.run.sha256\nchmod +x fasteda-drive-linux-amd64.run\n./fasteda-drive-linux-amd64.run --version")
    m.p("版本行会显示产品版本、架构、full 或 lite，以及构建指纹。")

    m.h1("5. 直接运行")
    m.h2("5.1 前台启动")
    m.p("在安装包所在目录执行：")
    m.code("./fasteda-drive-linux-amd64.run")
    m.p("第一次运行会把程序解压到数据目录下的 .runtime，并生成配置文件。终端打印本机地址和局域网地址。用浏览器打开该地址。按 Ctrl+C 停止。")
    m.h2("5.2 后台启动与停止")
    m.code("./fasteda-drive-linux-amd64.run --daemon --port 8080\n./fasteda-drive-linux-amd64.run --status\n./fasteda-drive-linux-amd64.run --stop")
    m.p("后台日志写在数据目录的 fasteda.log。")
    m.h2("5.3 常用参数")
    m.table(
        ["参数", "作用"],
        [
            ["--port 9000", "监听 0.0.0.0:9000。"],
            ["--listen 127.0.0.1:8080", "只监听本机，适合前面再加反向代理。"],
            ["--url http://files.example.com:8080", "对外访问地址，外链按此生成。"],
            ["--data /data/fasteda", "指定数据目录。默认是当前目录下的 fasteda-drive-data。"],
            ["--admin-email", "初始管理员邮箱，默认 admin@fasteda.local。"],
            ["--admin-password", "预设初始管理员密码。不填则在网页里设置。"],
            ["--daemon / --stop / --status", "后台运行、停止、查看状态。"],
            ["--doctor", "检查数据目录、数据库和 PDF 工具是否可用。"],
            ["--install", "安装为 systemd 服务，需要 root。"],
            ["--extract-only 目录", "只解压，不启动。"],
        ],
    )
    m.p("同一数据目录上，命令行里的端口、地址、邮箱和密码会覆盖配置文件中的对应项。停止服务时如果数据目录不是默认路径，停止命令也要带上相同的 --data。")

    m.h1("6. 首次管理员初始化")
    m.p("数据目录里还没有数据库时，服务处于待初始化状态。浏览器打开地址后，登录页变为「初始化 Fasteda Drive」。填写：")
    m.bullets([
        "组织名称，可保持 Default。",
        "管理员邮箱。",
        "显示名称。",
        "管理员密码，至少 8 位，并再输入一次确认。",
    ])
    m.p("提交后自动登录。初始化接口随即关闭，不能再次创建另一个初始管理员。之后新增人员请在「管理 → 用户」中创建，或通过企业目录同步。")
    m.p("若启动时已经传入 --admin-password（或环境变量 FASTEDA_ADMIN_PASSWORD），服务会按该密码直接创建管理员，网页不再出现初始化向导。邮箱用 --admin-email，未指定时为 admin@fasteda.local。密码只在第一次创建账号时使用，之后改密请在网页「账号」里完成，不要指望改配置文件来改已有密码。")

    m.h1("7. 安装为系统服务")
    m.p("适合长期运行。需要 root：")
    m.code("sudo ./fasteda-drive-linux-amd64.run --install")
    m.p("默认安装结果：")
    m.table(
        ["位置", "内容"],
        [
            ["/opt/fasteda-drive/bin/fasteda-drive", "服务程序。"],
            ["/var/lib/fasteda-drive", "数据库、文件、网页、Office 运行时、客户端。"],
            ["/etc/fasteda-drive/env", "配置，权限 600。首次安装时生成，升级不会覆盖。"],
            ["fasteda-drive.service", "systemd 服务，失败自动重启。"],
        ],
    )
    m.p("可通过环境变量改变路径后再安装：FASTEDA_PREFIX、FASTEDA_DATA、FASTEDA_ETC、FASTEDA_LISTEN、FASTEDA_PUBLIC_URL。也可以在安装命令上加 --port、--listen、--url、--data、--admin-email、--admin-password。")
    m.p("常用运维命令：")
    m.code("systemctl status fasteda-drive\nsystemctl restart fasteda-drive\njournalctl -u fasteda-drive -n 100 --no-pager")
    m.p("卸载服务但保留数据和配置：")
    m.code("systemctl disable --now fasteda-drive\nrm -f /etc/systemd/system/fasteda-drive.service\nsystemctl daemon-reload\nrm -rf /opt/fasteda-drive")
    m.p("/var/lib/fasteda-drive 与 /etc/fasteda-drive 需确认不再使用后再手工删除。")

    m.h1("8. 数据目录与配置")
    m.p("直接运行时，默认数据目录为当前目录下的 fasteda-drive-data。重要内容：")
    m.table(
        ["路径", "说明"],
        [
            ["fasteda.db", "账号、空间、权限、版本等元数据。请纳入备份。"],
            ["blobs/ 或登记的存储位置", "文件内容。"],
            ["fasteda.env", "监听地址、对外 URL、JWT 密钥、管理员邮箱。权限 600。"],
            ["server.json", "在网页「访问地址」保存后生成，此后端口、域名和证书以它为准。"],
            ["web/、office-runtime/、clients/", "随安装包更新，升级时会被替换。"],
            [".runtime/", "本次解压出的程序。同版本再次启动不会重复解压。"],
            ["fasteda.log、fasteda.pid", "后台模式的日志和进程号。"],
            ["acme-cache/", "启用 Let's Encrypt 后的证书缓存。"],
        ],
    )
    m.p("fasteda.env 中的 FASTEDA_JWT_SECRET 在首次生成后不要更换，否则已登录会话全部失效。不要把该文件提交到公共位置。")

    m.h1("9. 访问地址、防火墙与 HTTPS")
    m.p("默认监听所有网卡的 8080 端口。请在防火墙上只对需要访问的网段放行。只允许本机访问时使用 --listen 127.0.0.1:8080，再由 Nginx 等反向代理提供 HTTPS。")
    m.p("也可以登录管理员账号，在「管理 → 访问地址」修改端口、监听地址和域名。填写域名或开启证书后，服务会监听 0.0.0.0。开启自动证书表示使用 Let's Encrypt：80 端口用于校验，业务端口提供 HTTPS，且业务端口不能是 80。证书保存在数据目录的 acme-cache，并自动续期。保存时会先尝试绑定新端口，失败则保持原来的监听。")
    m.p("对外地址会用于生成外链。地址变更后，请把新地址通知用户。")

    m.h1("10. 升级")
    m.numbered([
        "通知用户暂停上传，或选择低峰时段。",
        "停止服务：./fasteda-drive-linux-amd64.run --stop，或 systemctl stop fasteda-drive。",
        "备份数据目录中的 fasteda.db（含 -wal / -shm 时一并复制）以及文件存储目录。",
        "用新的 .run 按原 --data 启动，或对系统服务安装重新执行 --install。配置文件已存在时不会被覆盖。",
        "同数据目录再次启动时，构建指纹变化会自动替换程序和网页，数据库与用户文件保留。",
        "打开网页确认能登录，抽查一个文件的预览或下载。",
    ])

    m.h1("11. 备份与恢复")
    m.p("至少备份数据库和全部文件存储位置。直接复制 SQLite 前建议先停止服务，避免复制到写到一半的库。恢复时停服务，用备份替换 fasteda.db 和对应存储目录，再启动。JWT 密钥必须与备份时的 fasteda.env 一致，否则用户需要重新登录，已发出的外链签名也会失效。")

    m.h1("12. 健康检查")
    m.code("./fasteda-drive-linux-amd64.run --doctor --data /path/to/fasteda-drive-data\ncurl -fsS http://127.0.0.1:8080/healthz")
    m.p("healthz 同时返回 version（版本号）和 build（构建号），排查问题或确认升级是否生效时请以它为准；也可运行 ./fasteda-drive version 查看。doctor 会在使用内置 Office 却缺少运行时、或开启演示目录时给出 WARN（提示，不会阻断启动）。")
    m.p("healthz 返回 status 为 ok 表示进程正常。ds_ready 与外部 Office 文档服务器有关；使用内置编辑器时，即使该项为 false，网页内编辑仍然可用。")

    m.h1("13. 常见问题")
    m.h2("13.1 浏览器打不开")
    m.p("确认进程在运行，端口与打印的地址一致，防火墙已放行。若只监听 127.0.0.1，其他机器无法访问。")
    m.h2("13.2 初始化页面没有出现")
    m.p("数据库里已经有用户。使用已有管理员登录。若启动参数里带了管理员密码，首次启动会直接建号，不再显示向导。")
    m.h2("13.3 忘记管理员密码")
    m.p("配置文件里的密码不能改掉已经写入数据库的口令。请使用其他管理员在「用户」中处理，或从初始化之前的备份恢复。不要手工改数据库哈希。")
    m.h2("13.4 Word 打不开或一直停在启动")
    m.p("确认使用的是完整包，数据目录中存在 office-runtime。浏览器需允许运行 WebAssembly。旧版 doc/xls/ppt 可以打开，保存时会另存为 docx/xlsx/pptx。")
    m.h2("13.5 PDF 只能下载不能页内预览")
    m.p("安装 poppler-utils 后重启服务，再用 --doctor 确认 pdftoppm 可用。")
    m.h2("13.6 升级后页面仍是旧界面")
    m.p("浏览器强刷一次。确认启动的是新 .run，数据目录 .runtime/BUILD_ID 已变化。")

    m.save(path)


def user_manual(path):
    m = Manual("用户手册", "用户手册", "FD-USER-001")
    m.cover("全体使用者")

    m.h1("1. 文档说明")
    m.p("本手册说明登录之后如何管理自己的文件、与同事协作，以及使用桌面同步。组织、用户、空间授权和目录同步由管理员负责，见《管理员手册》。")

    m.h1("2. 登录")
    m.h2("2.1 账号登录")
    m.p("打开管理员提供的地址。在「账号登录」中输入邮箱和密码。勾选「保持登录」后，30 天内同一浏览器不用重复输入密码；取消勾选则关闭浏览器后需要重新登录。")
    m.p("若系统提示该邮箱属于多个组织，在下拉框中选择组织后再点登录。同一邮箱通常只对应一个账号；只有管理员确认你在不同组织各有一个账号时才会出现这一步。")
    m.h2("2.2 企业目录登录")
    m.p("若单位接入了 Windows AD 或 FreeIPA，打开「企业目录」，选择目录（默认第一项），输入目录用户名和目录密码。首次登录会自动开通网盘，无需事先注册。目录账号的密码在企业目录中修改，网页左侧不提供「账号」和「AD / IPA 同步」。")
    m.h2("2.3 首次部署时的初始化")
    m.p("全新安装第一次打开时，页面是「初始化 Fasteda Drive」，只给实施人员填写管理员邮箱和密码。普通用户不会看到这一页。初始化完成后使用管理员发给你的账号登录。")
    m.h2("2.4 退出")
    m.p("右上角退出登录。在公用电脑上请取消「保持登录」，用完即退出。")

    m.h1("3. 界面")
    m.p("左侧为功能入口，右侧为当前内容。顶部可以选择空间，并显示当前账号。")
    m.table(
        ["入口", "用途"],
        [
            ["文件", "浏览、上传、新建和整理当前空间。"],
            ["最近", "你最近打开过的文件。"],
            ["收藏", "你标为收藏的文件。"],
            ["与我共享", "同事共享给你的文件和文件夹。"],
            ["回收站", "已删除内容，可恢复或彻底删除。"],
            ["外链", "你创建的外部分享链接。"],
            ["账号", "显示名和登录密码。目录账号不显示。"],
            ["开放 API", "为自己生成调用令牌。"],
            ["同步客户端", "顶部按钮，下载桌面同步程序。"],
        ],
    )
    m.p("管理员还会看到「审计」「AD / IPA 同步」和「管理」。普通成员看不到这些入口。")

    m.h1("4. 空间")
    m.p("进入系统后默认打开「我的文件」，这是你的个人空间。顶部还可以切换到你有权限的团队空间或企业资料库。你能看到的空间、以及能读还是能改，由管理员授权决定。没有权限的空间不会出现在列表中。")
    m.p("在空间内通过顶部路径进入子文件夹。可以按名称、时间或大小排序，并按文件夹或文件筛选。")

    m.h1("5. 上传与新建")
    m.h2("5.1 上传")
    m.bullets([
        "点「导入」选择一个或多个文件。",
        "把文件拖进文件列表。拖到某个文件夹上，会进入该文件夹。",
        "空目录也可以点击后上传。",
    ])
    m.p("上传进度在「传输」中查看。空间设有配额，超出后上传会失败，请联系管理员。")
    m.h2("5.2 新建")
    m.p("「新建」可以创建文件夹，以及 Word、Excel、PPT、Markdown、TXT、JSON、CSV、HTML 或其他文本文件。创建后即可在线编辑。")
    m.h2("5.3 同名文件")
    m.p("当前目录已有同名文件时，系统不会直接覆盖。请在弹窗中选择：")
    m.bullets([
        "覆盖：在原文件上增加一个新版本，旧版本仍可在版本历史中找回。需要对原文件有编辑权限。",
        "自动重命名：保存为「名称_1」「名称_2」。",
        "跳过：不上传这个文件。",
    ])
    m.p("可以勾选「应用到其余同名文件」。同名的是文件夹时不能覆盖。")

    m.h1("6. 打开、预览与编辑")
    m.h2("6.1 常规操作")
    m.p("点文件名打开。图片在网页中预览。PDF 在网页中按页查看（服务器需安装预览组件）。Office 文档和文本文件进入在线编辑；若你只有查看权限，或管理员禁止下载，则以只读方式打开。")
    m.p("勾选多个文件后可以移动、复制、打包下载或删除。单文件的更多操作在行内按钮中，包括下载、分享、收藏、重命名、版本和删除。")
    m.h2("6.2 Office")
    m.p("docx、xlsx、pptx 在浏览器中编辑，保存后写回网盘并产生新版本。旧格式 doc、xls、ppt 打开后，保存会变成对应的新格式。多人同时编辑时，页面会显示谁正在查看或修改。若单位另外部署了文档服务器，管理员可将其用于协同；默认不需要你做任何配置。")
    m.h2("6.3 文本")
    m.p("txt、Markdown、JSON、CSV、HTML、常见代码和配置文件使用内置编辑器。支持查找替换、Markdown 预览、JSON 格式化、CSV 表格视图和自动保存。文件编码和换行会按原文件保持。超过约 5 MB 的文本，或识别为二进制的文件，不能用该编辑器打开。若别人已先保存，你再保存时会提示冲突，请刷新后再改，避免盖掉对方的内容。")
    m.h2("6.4 不能下载时")
    m.p("管理员或分享设置可以禁止下载。此时可以按权限在线查看，但不能下载原文件。只读且禁止下载时，复制、右键和打印也会受到限制。")

    m.h1("7. 整理文件")
    m.bullets([
        "重命名：修改文件或文件夹名称。",
        "移动：勾选后点「移动」，选择目标文件夹。也可以拖到文件夹上。",
        "复制：在目标位置生成副本。",
        "收藏：方便从「收藏」再次进入。",
        "搜索：在文件页搜索当前空间。结果列出名称、空间和路径。",
    ])

    m.h1("8. 版本")
    m.p("文件每次成功保存或覆盖上传都会保留版本。在文件操作中打开版本历史，可查看时间并下载或恢复某一版。恢复不会抹掉当前内容，而是再产生一个版本。")

    m.h1("9. 分享")
    m.h2("9.1 分享给同事")
    m.p("对文件或文件夹使用分享，把同事加入并指定权限。对方在「与我共享」中看到。你只能授予自己拥有的权限范围内的访问。")
    m.h2("9.2 外链")
    m.p("若该空间允许外链，可创建链接发给组织外的人。创建时选择：")
    m.bullets([
        "只读或可编辑。只读链接也可以在线打开 Office，但不能保存。",
        "是否允许下载。",
        "有效期。不设到期时间则为长期有效。",
        "访问口令（如果页面提供）。",
    ])
    m.p("链接、到期时间和访问情况在左侧「外链」中查看，可修改或撤销。撤销后对方立即无法打开。不要把可编辑、允许下载的长期链接发到公开场合。")

    m.h1("10. 删除与回收站")
    m.p("删除后文件进入回收站，约 30 天内可以恢复到原来的目录。可恢复所选、彻底删除所选或清空回收站。彻底删除后不能从网页找回。")

    m.h1("11. 账号与安全")
    m.p("本地账号在「账号」中修改显示名称和密码。修改密码需要输入当前密码。目录账号请在单位的 AD 或 FreeIPA 中改密，改完后用新密码从「企业目录」登录。")
    m.p("「账号」页下方的「登录设备与会话」列出当前账号所有未过期的登录（浏览器、IP、登录与到期时间）。看到陌生设备可以单独「注销」，也可以点「退出其他所有设备」，当前设备不受影响。修改密码后建议顺手退出其他设备。")
    m.p("不要把密码告诉他人，也不要在公用电脑保持登录。发现异常共享或外链，先撤销链接再通知管理员。")

    m.h1("12. 桌面同步客户端")
    m.p("点顶部「同步客户端」。下载与你的电脑匹配的安装包。压缩包内有程序和一次性配对文件，配对文件约 30 分钟内有效。")
    m.bullets([
        "Linux：解压后运行 ./install.sh。",
        "Windows：解压后双击 fasteda-tray.exe。",
        "也可以只生成配对码，在客户端控制面板的「配对码免密登录」中粘贴。配对码只用一次。",
    ])
    m.p("客户端在本机与网盘之间同步变更。同一文件两边都改过时，会保留云端版本，并把本地版本另存为带序号的文件名，例如 报告_1.docx，不会静默覆盖。")
    m.p("禁止下载的文件不会把内容同步到电脑，只保留一个占位，请在网页中打开。允许下载的 Office 文件可用本机的 WPS、Microsoft Office 或 LibreOffice 打开。在网页中断开某台设备后，那台电脑上的客户端会停止同步，本地已有文件仍留在磁盘上。")

    m.h1("13. 开放 API")
    m.p("左侧「开放 API」可为当前账号创建访问令牌，供脚本读取或上传你有权限的文件。令牌与你的账号权限相同。页面只在创建时显示一次明文，请立即保存。不再使用时撤销令牌。不要把令牌写进公开的脚本仓库。")

    m.h1("14. 通知")
    m.p("被加入空间或收到共享时，右上角会出现通知。打开通知可标记已读。")

    m.h1("15. 常见问题")
    m.h2("15.1 邮箱或密码不正确")
    m.p("确认没有多余空格，并确认使用的是账号登录还是企业目录。目录账号不能在「账号登录」里用网盘密码进入。")
    m.h2("15.2 看不到某个空间或不能编辑")
    m.p("你可能未被授权，或只有查看权限。联系空间管理员。部门调整后，权限会按管理员设置的规则更新，不以个人印象为准。")
    m.h2("15.3 上传失败")
    m.p("查看是否超出配额、是否没有编辑权限，或网络中断。可在「传输」中重试。同名冲突请按第 5.3 节选择。")
    m.h2("15.4 外链对方打不开")
    m.p("检查是否过期、被撤销，或对方网络能否访问系统地址。系统若只监听内网，外网用户无法打开。")

    m.save(path)


def admin_manual(path):
    m = Manual("管理员手册", "管理员手册", "FD-ADMIN-001")
    m.cover("租户管理员、空间管理员")

    m.h1("1. 文档说明")
    m.p("本手册面向已经登录的管理员，说明用户、部门、空间、权限、水印、存储、访问地址和企业目录。安装、端口和备份见《安装手册》。普通文件操作见《用户手册》。")
    m.p("租户管理员登录后，左侧出现「管理」「审计」和「AD / IPA 同步」。空间的所有者或空间管理员可以管理该空间的成员；全组织的用户、部门和目录只有租户管理员可以改。")

    m.h1("2. 登录后的管理入口")
    m.table(
        ["位置", "内容"],
        [
            ["管理 → 用户", "创建本地用户、按状态和来源筛选、停用或启用。"],
            ["管理 → 部门", "部门树、成员、批量加入或移出。"],
            ["管理 → 空间", "新建空间、配额、成员、部门授权、水印。"],
            ["管理 → 全局策略", "全组织默认水印和外链开关。"],
            ["管理 → 访问地址", "端口、域名、HTTPS。"],
            ["管理 → 存储", "登记文件保存位置。"],
            ["AD / IPA 同步", "目录连接器、同步、目录账号。"],
            ["审计", "关键操作记录。"],
        ],
    )

    m.h1("3. 用户")
    m.h2("3.1 创建本地用户")
    m.p("在「用户」中填写邮箱、显示名和初始密码后创建。系统为该用户建立个人空间。同一邮箱不能重复注册，也不会因为重复注册而生成第二个组织。请把初始密码通过安全渠道交给用户，并要求其在「账号」中修改。")
    m.h2("3.2 查找与翻页")
    m.p("用户较多时使用筛选，而不是一次拉出全部人员。可按邮箱或名称搜索，按启用 / 停用筛选，并按来源筛选：本地账号、目录账号、Windows AD、FreeIPA。列表每页可选 20、50 或 100 条，支持跳转到指定页。标题旁显示总人数；有筛选条件时同时显示筛出的人数。")
    m.h2("3.3 停用")
    m.p("停用后该用户立即不能登录，也不能继续访问文件。启用后恢复。不要停用自己正在使用的管理员账号。目录中已离职的账号也可在「AD / IPA 同步」里按同步结果停用，见第 9 节。")

    m.h1("4. 部门")
    m.p("部门用于批量授权，本身不直接等于网盘里的一个文件夹。")
    m.bullets([
        "创建部门时可选择上级部门，最多 5 级。",
        "目录同步或批量导入时，部门可写成路径，例如「研发部/前端组」。",
        "选中部门后可重命名、移动、删除。删除前请确认没有仍依赖它的授权。",
        "成员可单个或批量加入、移出。勾选「含子部门成员」时列出下级部门的人，该视图只读。",
        "可用姓名或邮箱筛选部门成员。",
    ])

    m.h1("5. 空间")
    m.h2("5.1 空间类型")
    m.table(
        ["类型", "说明"],
        [
            ["个人空间", "创建用户时自动生成，每人一个，用于个人文件。"],
            ["团队空间", "按需添加成员或按部门授权。"],
            ["企业公共库", "创建后自动加入全部在职员工，适合制度、模板等公共资料。"],
        ],
    )
    m.h2("5.2 新建")
    m.p("在「空间」中点新建，填写名称、类型、默认成员角色、存储位置、配额，以及是否允许外链。存储位置在创建时选定，之后不能更改。配额可留空以使用系统默认值。")
    m.p("空间列表可按类型过滤，并按空间名或所有者搜索。点「管理」进入单个空间。")
    m.h2("5.3 基本设置")
    m.bullets([
        "显示名称。",
        "新成员默认角色：viewer（只读）、editor（可编辑）、admin（可管理）。",
        "是否允许外链。关闭后，该空间不能新建外链。",
        "启用或停用。停用后成员无法进入该空间。",
        "配额。用量超过上限后，上传和同步写入会失败。",
    ])

    m.h1("6. 成员权限")
    m.p("一个人在同一空间里的有效角色按下面三层决定，上一层压过下一层。")
    m.table(
        ["优先级", "来源", "行为"],
        [
            ["1", "手动设置", "在成员列表中直接改某个人的角色。可以比部门授权更高，也可以更低。之后部门授权变化不影响他。"],
            ["2", "部门授权或全体成员", "多个部门或多个授权同时命中时，取最高角色。"],
            ["3", "新成员默认角色", "只作用于既没有手动设置、也没有任何部门或全体成员授权的人。它是兜底，不是最低保证。"],
        ],
    )
    m.p("修改默认角色后，只有「只靠默认角色进入」的成员会跟着变成新角色。手动设置过的人和由部门授权得到权限的人保持不变。")
    m.p("成员列表中的标记：")
    m.bullets([
        "手动设置：按钮为「恢复授权角色」。恢复后回到部门授权角色；若没有部门授权，则回到默认角色。",
        "默认角色：可以直接移除，或改成手动角色。",
        "来自授权：不能在成员列表里直接移除。要取消他的访问，请到「部门授权」调整或移除对应部门、全体成员授权。",
        "所有者：不参与上述覆盖，不能被移除。",
    ])
    m.p("列表支持按角色筛选、按姓名或邮箱搜索，并分页。勾选可以跨页保留，便于批量设角色或批量移除。批量移除时，带手动设置的人会取消手动设置并恢复授权或默认角色，不是一律赶出空间。")
    m.h2("6.1 部门授权与全体成员")
    m.p("在空间的「部门授权」中选择部门、角色，以及是否包含子部门。同一人属于多个已授权部门时取最高角色。")
    m.p("授权对象中可以选择「全体成员」。范围是所有未停用账号，包括目录同步来的账号。角色由管理员指定为只读、可编辑或可管理。适合全员可访问的公共库，避免逐个加人。新账号、员工登录、目录同步以及停用或启用账号时，会自动套用或收回该授权。取消「全体成员」后，仅靠它获得权限的人立即失去访问；手动添加的成员不受影响。个人空间不能做部门授权或全体成员授权。")
    m.h2("6.2 文件夹上的权限")
    m.p("空间角色决定一个人能否进入空间。文件夹可以在此之上再单独授权，权限只增不减，没有「拒绝」条目。关闭文件夹的继承后，不再沿用上级和空间角色，只看该文件夹自己的授权。请谨慎关闭继承，避免把包括你自己在内的人锁在文件夹外。")

    m.h1("7. 水印与全局策略")
    m.p("全局策略是全组织的默认值，包括水印是否启用、水印文字、透明度、角度、间距、字号，以及是否作用在预览、外链和下载上，还有是否允许外链。")
    m.p("查找顺序是：目录规则，然后空间规则，然后全局策略。离文件最近的一条生效；某一项留空则沿用上一级。角度为 0 表示水平，是有效设置。")
    m.p("预览和图片、PDF 下载会按同一套样式加上水印。下载链接里的水印参数带有签名，改链接参数不会去掉水印。禁止下载的文件即使能预览，也不能取到无水印原件。")

    m.h1("8. 存储")
    m.p("默认文件写在数据目录中。若文件要放到 NAS、NFS 或已经挂载好的 SMB 目录，在「存储」中添加位置，填写本机可见的目录。服务进程必须对该目录可读写。")
    m.p("管理员只能在允许的根目录之下添加位置。未额外配置时，只允许数据目录下的 storages。实施人员可在环境变量 FASTEDA_STORAGE_ROOTS 中列出允许的根（逗号分隔）。添加后可做连通性检查。")
    m.p("空间创建时绑定一个存储位置，之后不变。文件按内容哈希存放。请把这些目录和数据库一起纳入备份。不要在服务运行时手工删除哈希文件。")

    m.h1("9. 企业目录（AD / FreeIPA）")
    m.h2("9.1 连接器")
    m.p("在「AD / IPA 同步」添加连接器，选择 Windows AD 或 FreeIPA，填写主机、端口、是否 TLS、Bind DN、Bind 密码、Base DN 和用户过滤器。保存前会用服务账号登录；填写了 Base DN 时还会确认能够读取。登录失败则不保存。TLS 默认端口 636，明文默认 389。")
    m.p("同步与目录登录使用同一连接。同步只拉取用户，排除安全组和计算机，并自动分页，不受 AD 单次约 1000 条的限制。账号邮箱为「用户名@域名」，域名来自 Base DN 的 DC 组件，例如 DC=do2,DC=cn 得到 do2.cn，不会用服务器 IP 当邮箱域名。")
    m.h2("9.2 同步与导入")
    m.bullets([
        "立即同步：按目录更新账号、部门，并标记目录中已经不存在的人。",
        "可配置定时同步。",
        "批量导入：每行「用户名,显示名,邮箱,部门」，后三项可空。适合目录暂时连不上时的初始化。",
        "用户首次用目录密码登录时，若账号尚不存在，会自动开户并建立个人空间。",
    ])
    m.h2("9.3 目录账号")
    m.p("「目录账号管理」列出同步、导入或首次登录产生的账号。可按连接器、状态（正常、已停用、目录中已不存在）和关键字筛选，并分页。顶部统计是全部匹配账号的数量，不随翻页变化。")
    m.p("可批量启用、停用、设置个人空间配额或解除关联。解除关联后账号和文件仍在，但不能再用目录密码登录；再次同步会重新关联。目录中已找不到的人会标为「目录中已不存在」，若连接器策略为停用，同步时会自动停用。")
    m.p("删除连接器时，会删除由该连接器同步、导入或首次登录产生的账号及其个人空间。租户管理员，以及手工关联的本地账号会保留。")
    m.p("演示用的 mock-ad.local 不会连接外部目录，生产环境不要开启 FASTEDA_MOCK_DIRECTORY。开启时演示账号（ad.user、ipa.user）的口令来自 FASTEDA_MOCK_DIRECTORY_PASSWORD，未设置则每次启动随机生成并打印在启动日志里，不再有固定口令。")
    m.p("前端界面的内容安全策略（CSP）默认禁止 eval，仅 Office 在线编辑页面例外；自建反向代理时请不要再覆盖或追加 Content-Security-Policy 头。")

    m.h1("10. 访问地址")
    m.p("在「访问地址」查看当前对外地址，并修改端口、监听地址和域名。填写域名或开启证书后监听所有网卡。自动证书使用 Let's Encrypt 的 HTTP-01：本机 80 端口要能从公网访问，业务 HTTPS 端口不能是 80。证书自动续期。")
    m.p("保存时先绑定新端口，失败则继续用原来的地址。修改的是当前正在使用的端口时，页面返回成功后再切换，避免请求被中断。分享链接随对外地址更新。")
    m.p("只在内网使用时，不必开启证书，但应限制防火墙来源。把服务直接暴露在公网时，请使用 HTTPS。")

    m.h1("11. 审计")
    m.p("「审计」记录登录、成员变更、分享和管理操作，包含时间、动作、资源和详情。用于追查「谁在何时做了什么」。它不是全量文件内容日志。列表供管理员查看，普通用户看不到该入口。")

    m.h1("12. 配额与个人空间")
    m.p("每个空间有上限、已用和预留。在空间设置中调整共享空间配额。目录账号的个人空间配额可在目录账号列表中批量设置。用户上传失败并提示空间不足时，先看用量再决定扩容或让用户清理回收站。")

    m.h1("13. 推荐的上线顺序")
    m.numbered([
        "完成安装并用管理员账号登录，修改自己的显示名，确认密码已交付。",
        "在「访问地址」确定对内或对外 URL，放行防火墙。",
        "需要时添加存储位置，并做连通性检查。",
        "设置全局水印和外链策略。公共资料建议开启水印，并按密级决定能否下载。",
        "建立部门。已有 AD 或 FreeIPA 时优先配置连接器并完成一次同步，核对人数和部门。",
        "创建企业公共库和团队空间，先用「全体成员」或部门授权，再对个别人员手动调整。",
        "抽查：只读用户不能上传；手动降权的人不会被部门授权重新抬高；停用用户不能登录。",
        "通知用户地址、登录方式和同步客户端下载方式。",
    ])

    m.h1("14. 日常维护")
    m.bullets([
        "定期查看审计中的登录失败、外链创建和成员批量变更。",
        "目录同步后查看「目录中已不存在」的账号，确认离职人员已停用。",
        "空间用量接近配额时提前扩容。",
        "撤销不再需要的外链，尤其是可编辑链接。",
        "升级前按《安装手册》备份数据库和存储目录。",
        "至少保留一名备用管理员，避免唯一管理员离职后无法登录。",
    ])

    m.h1("15. 常见问题")
    m.h2("15.1 改了默认角色，很多人没有变化")
    m.p("那些人身上有部门授权或手动设置。默认角色只影响没有任何授权、也没有手动设置的成员。")
    m.h2("15.2 无法把某人从空间移除")
    m.p("他的权限来自部门或全体成员。请到部门授权里调整。若他同时有手动设置，成员列表中的移除会先取消手动设置并恢复授权角色。")
    m.h2("15.3 全体成员授权后，停用的人仍在列表里")
    m.p("停用账号不在全体成员范围内。保存停用后会重新计算；若刚从目录同步完仍能访问，请刷新成员列表并确认该用户状态已是停用。")
    m.h2("15.4 部门授权包含子部门，但新人没有权限")
    m.p("确认新人已加入该部门或下级部门，并且账号未停用。加入部门后重新打开空间成员，或让该用户重新登录。")
    m.h2("15.5 连接器保存失败")
    m.p("检查主机、端口、TLS、Bind DN 和密码，以及运行服务的机器能否访问目录端口。Base DN 无读取权限时也会拒绝保存。")

    m.save(path)


if __name__ == "__main__":
    import os
    base = os.path.dirname(os.path.abspath(__file__))
    install_manual(os.path.join(base, "Fasteda-Drive-安装手册.docx"))
    user_manual(os.path.join(base, "Fasteda-Drive-用户手册.docx"))
    admin_manual(os.path.join(base, "Fasteda-Drive-管理员手册.docx"))
    print("ok")
