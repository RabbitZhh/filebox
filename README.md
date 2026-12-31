# Filebox

![Build](https://github.com/RabbitZhh/filebox/actions/workflows/build.yml/badge.svg)
![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)

简洁的私有文件管理系统。Go 单二进制 + 内嵌网页界面，无数据库、无第三方运行时依赖。

## 特性

- **强制登录**：打开即是登录页，未登录无法查看任何文件；所有账号由配置文件定义，**没有内置管理员账户**，人人平等
- **用户目录隔离**：每个账号绑定独立目录，路径穿越（`../`）、符号链接逃逸、回收站目录访问全部拦截
- **表格视图**：名称 / 大小 / 修改时间多列显示，可排序，分页加载（每页 200 条），几万文件的目录也不卡
- **上传**：按钮选择文件/文件夹 + 整页拖拽（文件和文件夹可混选），**保留子目录结构**，带进度条，同名文件自动加序号不覆盖
- **下载**：支持 Range 断点续传
- **文本编辑器**：点击 .txt/.md/.log/.json 等文本文件直接在网页里查看和编辑（2MB 上限），支持新建文本文件，Ctrl+S 保存
- **搜索**：默认实时并发扫描（限深限量防卡死）；可选内存索引（默认关闭），开启后毫秒级检索
- **回收站**：删除即移入 `.trash`，可还原、可彻底删除、可清空；保留天数可配置，超期自动清理
- **WebDAV 场景友好**：文件原地管理不复制，目录结构即 Web 结构

## 快速开始

### 方式一：一键部署脚本（推荐，换环境通用）

```bash
# 在服务器上:
git clone https://github.com/RabbitZhh/filebox.git /opt/filebox
cd /opt/filebox
bash deploy.sh
```

> 服务器没有 git 时，也可以下载源码 zip 或 scp 整个目录过去，再执行 `bash deploy.sh`。

脚本自动完成：检查 Docker → 生成配置（无 config.yaml 时用随机密码创建 admin 账号）→ 构建镜像 → 启动 → 健康检查 → 打印访问地址。重复执行安全（已有配置和数据不会被覆盖）。

### 方式二：Docker Compose

```bash
cd filebox
cp config.yaml.example config.yaml   # 修改端口、账号、目录
# 把 config.yaml 中 users 的 root 改成 /data/xxx（容器内路径）
mkdir -p data/alice data/bob
sudo chown -R 1000:1000 data         # 容器内以 uid 1000 运行
docker compose up -d
```

打开 `http://服务器IP:8080`，用配置的账号登录。

> 示例配置（容器内）：
> ```yaml
> users:
>   - username: alice
>     password: "强密码"
>     root: /data/alice
> ```

### 方式三：直接运行二进制

```bash
go build -o filebox .        # 各平台预编译二进制见下方「下载预编译二进制」
./filebox -config config.yaml
```

## 下载预编译二进制

每次 push 到 main 都会由 GitHub Actions 自动构建三个平台的二进制。打开 [Actions 页面](https://github.com/RabbitZhh/filebox/actions)，点最近的运行记录，页面底部 **Artifacts** 区域下载：

| 产物 | 平台 |
|---|---|
| `filebox-windows-amd64.exe` | Windows 64 位 |
| `filebox-linux-amd64` | Linux 64 位（主流服务器） |
| `filebox-linux-arm64` | Linux ARM64（树莓派等） |

下载后 `./filebox -config config.yaml` 即可运行。Artifacts 默认保留 90 天，需要长期固定的下载链接建议从源码构建或配置 Release 发布。

## 配置说明

见 `config.yaml.example`，要点：

| 配置项 | 默认值 | 说明 |
|---|---|---|
| `server.port` | 8080 | 监听端口 |
| `server.session_hours` | 72 | 登录有效期（小时） |
| `server.secure_cookie` | false | HTTPS 站点设为 true，会话 Cookie 加 `Secure` 标志 |
| `server.trust_proxy` | false | 反向代理后设为 true，登录限流按 `X-Forwarded-For` 真实 IP（见下方反代说明） |
| `trash.retention_days` | 30 | 回收站保留天数，`0` = 永久保留 |
| `index.enabled` | **false** | 文件索引开关 |
| `index.rebuild_hours` | 6 | 索引重建周期 |
| `search.max_scan` | 200000 | 无索引搜索最多扫描条目数 |
| `search.max_results` | 1000 | 搜索最多返回条数 |
| `search.timeout_seconds` | 10 | 搜索超时 |
| `upload.max_size_mb` | 0（不限） | 单次上传请求上限 |
| `users[]` | — | 账号列表：`username` / `password` / `root` |

- 相对路径以配置文件所在目录为基准；修改配置后需重启
- 用户目录不存在会自动创建；`.trash` 回收站目录在每个用户目录内
- 密码为明文存储，请 `chmod 600 config.yaml` 并妥善保管

## 搜索与索引

- **默认（无索引）**：搜索 = 多 worker 并发遍历目录树，只匹配文件名，命中后才读详情；受扫描上限、结果上限、超时三重保护，最坏情况也可控。几万文件通常 1~3 秒出结果。
- **开启索引**（`index.enabled: true`）：首次搜索时懒加载构建内存索引，之后按周期重建；搜索为纯内存匹配，毫秒级。适合文件数很大或目录位于慢速网络盘的场景。注意索引是周期重建的，新建文件最长延迟一个重建周期才能被搜到。

## 回收站

- 删除的文件/目录移入 `<用户目录>/.trash/store/`，元数据记录在 `.trash/index.json`（重启不丢）
- 界面「回收站」页可还原（回到原位置或指定目录）、彻底删除、清空
- 超过 `retention_days` 的条目由后台每小时自动清理；设为 `0` 则只保留手动清理

## API 一览

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/api/login` | 登录（JSON：username/password） |
| POST | `/api/logout` | 退出 |
| GET | `/api/me` | 当前用户 |
| GET | `/api/list` | 列表（path/page/pageSize/sort/order） |
| POST | `/api/mkdir` | 新建目录 |
| POST | `/api/rename` | 改名/移动（from/to） |
| POST | `/api/delete` | 删除（paths[]，移入回收站） |
| POST | `/api/upload` | 上传（multipart：path + files + 可选 relpaths 保留子目录） |
| GET | `/api/download` | 下载（path，`download=1` 强制附件） |
| GET | `/api/text` | 读取文本文件内容（path，2MB 上限，扩展名白名单） |
| POST | `/api/text` | 保存文本文件（path + content，覆盖或新建） |
| GET | `/api/search` | 搜索（q） |
| GET | `/api/trash` | 回收站列表 |
| POST | `/api/trash/restore` | 还原（id，path 可选） |
| POST | `/api/trash/delete` | 彻底删除（id） |
| POST | `/api/trash/empty` | 清空回收站 |

除 login/logout/me 外均需登录（Cookie 会话）。

## 安全注意

- 默认 HTTP 明文传输，**不要直接暴露公网**；如需公网访问，请用 Nginx/Caddy 反代并启用 HTTPS
- 登录有防爆破限制（同 IP 5 分钟内失败 10 次锁定）
- 容器方式运行天然隔离，建议保持非 root 用户（compose 已设置 uid 1000）

## 反向代理 / HTTPS 部署

用 Nginx 反代时注意四点（示例配置见仓库 `nginx-filebox.conf.example`）：

1. **必须传 `Host` 头**（`proxy_set_header Host $host;`）：应用的 CSRF Origin 校验和重定向都依赖它
2. **放开上传体积与超时**：`client_max_body_size 0;`（否则默认 1MB 就 413）、`proxy_request_buffering off;`、较大的 `proxy_*_timeout`
3. **隔离后端端口**：反代上线后把 compose 端口改为 `127.0.0.1:8080:8080`（或防火墙封 8080），否则可绕过反代并伪造 `X-Forwarded-For`
4. **上线后改配置**：`server.secure_cookie: true`（Cookie 加 Secure）；确认第 3 条已做后再 `server.trust_proxy: true`（登录限流按真实客户端 IP，否则所有请求都算在代理头上）

```bash
# 在 config.yaml 的 server: 段加入后重启
docker compose restart filebox
```

## 技术栈

- 后端：Go 标准库（net/http、embed、os），唯一第三方依赖 `gopkg.in/yaml.v3`（已 vendor，构建免联网）
- 前端：原生 HTML/CSS/JS 单页应用，内嵌于二进制
- 无数据库：文件元数据实时读取，回收站元数据为 JSON 文件

## 参与贡献

欢迎 Issue 和 Pull Request。提交 PR 前请确认：

- `go vet ./...` 与 `go build` 通过（CI 也会自动校验）
- 提交信息清楚说明改动内容与原因
- 新增配置项时，同步更新 `config.yaml.example` 与本 README 的配置表

## 安全披露

发现安全漏洞时，**请不要提交公开 Issue**，请通过 GitHub 直接联系仓库所有者 [@RabbitZhh](https://github.com/RabbitZhh)。

## 许可证

[MIT](LICENSE) © 2026 RabbitZhh

唯一第三方依赖 `gopkg.in/yaml.v3` 同为 MIT 许可（见 `vendor/gopkg.in/yaml.v3/LICENSE`），与本项目许可证兼容。
