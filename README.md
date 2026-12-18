# Fasteda Drive

私有化部署的企业云盘与在线文档协作平台。单进程交付：Go 服务端 + SQLite + 本地/挂载存储 + 静态网页，**默认内置 OnlyOffice WASM 编辑器**，浏览器内直接编辑 Word / Excel / PPT，无需 Docker 或独立 Document Server，部署后可在**完全离线（不访问互联网）**环境下使用。

## 功能概览

- 网页文件管理：空间、ACL、回收站、版本、外链、搜索、收藏
- 在线编辑：内置 Office（docx / xlsx / pptx）、通用文本编辑器、PDF 分页预览
- 企业目录：AD / FreeIPA（LDAP/LDAPS）同步与登录
- 桌面同步：托盘客户端 `fasteda-tray`（Linux / Windows）
- 安全能力：水印、禁下载、会话管理、审计、分享签名校验

## 快速开始（一键安装包）

完整安装包已内置 `office-runtime` 与离线可编辑补丁，解压安装后即可使用在线 Office，**无需再联网下载运行时或许可证**。

```bash
# 前台启动（默认 0.0.0.0:8080）
./fasteda-drive-linux-amd64.run

# 或安装为 systemd 服务
sudo ./fasteda-drive-linux-amd64.run --install
```

常用参数：`--listen`、`--url`、`--data`、`--admin-email`、`--admin-password`、`--doctor`、`--extract-only`。

本地打包：

```bash
make package          # dist/fasteda-drive-linux-amd64.run（含 office-runtime）
make package-lite     # 轻量包（不含 Office 运行时 / 客户端）
```

## 源码构建

依赖：Go 1.23+、可选 npm（仅首次获取 Office 运行时）。

```bash
export GOPROXY=https://goproxy.cn,direct   # 可选；Makefile 已默认

make office-runtime   # 拉取 OnlyOffice WASM 运行时并打离线补丁（约 200MB，仅需一次）
make build            # 网页 + office-runtime + 服务端
make run              # 默认 http://127.0.0.1:18088
make doctor           # 健康自检
make package          # 打完整 .run 安装包
```

系统安装（源码树）：

```bash
sudo ./packaging/install.sh
sudo systemctl status fasteda-drive
```

## 内置 Office 与离线说明

| 项目 | 说明 |
|------|------|
| 引擎 | OnlyOffice Web Apps + sdkjs + x2t（WebAssembly），AGPL-3.0，见 `apps/office-runtime/LICENSE` |
| 托管路径 | 服务端 `/office-runtime/`，安装后落在数据目录的 `office-runtime/` |
| 打开方式 | `document.url` 固定为 `_offline_`，文件经 `asc_openDocument` 本地灌入 |
| 转换 / 保存 | 浏览器内 x2t 转换；保存回本服务 `PUT …/office/content` |
| 许可证 | **不需要从互联网下发**。离线启动时由本机脚本注入编辑器内部握手结果（Success + 可编辑），不是商业授权 Key |
| 联网需求 | 仅打包机首次 `make office-runtime` / 下载完整包时可能需要网络；**运行期不访问外网** |

若打开后工具栏只剩「文件 / 视图」（只读），多为旧运行时缺少离线补丁。完整包会在打包时自动执行 `packaging/office/patch-runtime.sh`；源码侧可手动：

```bash
./packaging/office/patch-runtime.sh apps/office-runtime
```

可选：配置外部 OnlyOffice / Collabora Document Server 后优先用于多人协同（`FASTEDA_OFFICE_PROVIDER` 等，见下文）。

## 目录结构

```
apps/web                 前端源码（构建为单文件 index.html）
apps/office-runtime      内置 Office 运行时（完整包 / make office-runtime）
services/platform-core   Go 服务端与托盘客户端
packaging/               一键打包、安装、Office 脚本
docs/                    手册与架构说明（含 Word）
```

## 主要配置

运行时只读环境变量（不加载 YAML）。安装后常见位置：`/etc/fasteda-drive/env` 或 `<DataDir>/fasteda.env`。

| 变量 | 说明 |
|------|------|
| `FASTEDA_JWT_SECRET` | 必填，≥16 字符；更换会使会话与外链签名失效 |
| `FASTEDA_LISTEN` | 监听地址，如 `0.0.0.0:8080` |
| `FASTEDA_PUBLIC_URL` | 对外访问根 URL |
| `FASTEDA_DATA_DIR` | 数据根目录 |
| `FASTEDA_OFFICE_PROVIDER` | `builtin`（默认）/ `onlyoffice` / `collabora` |
| `FASTEDA_OFFICE_RUNTIME_DIR` | 覆盖内置运行时路径 |
| `FASTEDA_ALLOW_REGISTER` | 是否开放自助注册（生产建议 `false`） |

更多变量见 `packaging/conf/fasteda-drive.yaml.example` 与 `docs/` 下手册。

## 文档

- [架构与部署使用说明](docs/Fasteda-Drive-架构与部署使用说明.docx)
- [安装手册](docs/Fasteda-Drive-安装手册.docx)
- [管理员手册](docs/Fasteda-Drive-管理员手册.docx)
- [用户手册](docs/Fasteda-Drive-用户手册.docx)
- 设计决策：`docs/DECISIONS.md`

重新生成架构 Word 文档：

```bash
python3 docs/build_architecture_doc.py
```

## 许可证

- 本仓库业务代码：按项目约定使用（见仓库内声明文件，若有）。
- 内置 Office 运行时（OnlyOffice）：[AGPL-3.0](apps/office-runtime/LICENSE)。基于该内核提供网络服务时，请遵守 AGPL 义务。
