<p align="center">
  <img src="web/public/ngp.svg" width="100" height="100" alt="Super NGP 双向路由标志">
</p>

<h1 align="center">Super NGP</h1>

<p align="center">
  <strong>Nginx 与 OpenResty 多节点管理面板</strong><br>
  集中管理路由和证书，节点独立处理流量。
</p>

<p align="center">
  <a href="#功能一览">功能</a> ·
  <a href="#快速开始">快速开始</a> ·
  <a href="#发布与回退">发布与回退</a> ·
  <a href="#运维指南">运维</a> ·
  <a href="#开发与测试">开发</a>
</p>

[![Super NGP 流量拓扑，展示三台机器、七个服务和对应的上游](.github/assets/topology.png)](.github/assets/topology.png)

<p align="center"><sub>流量拓扑示例 · 点击图片查看大图</sub></p>

## 功能一览

| 功能 | 在控制台可以做什么 |
| --- | --- |
| 路由 | 按域名和路径分流，托管静态目录，代理 WebSocket 和 SSE，为不同机器指定上游后端。 |
| 转发 | 将 TCP 或 UDP 端口转发到后端地址或上游组，配置权重与备用后端。 |
| 证书 | 导入证书，通过 Let's Encrypt 申请和续签域名、泛域名或公网 IP 证书。 |
| 观测 | 沿机器、服务和上游查看链路，按时间、状态码或关键字查询日志，实时跟随。 |
| 防护 | 设置 IP、地区、路径、请求头和 User-Agent 规则，识别扫描并临时封禁。 |
| 监控 | 检查响应、关键字和证书有效期，通过 Bark 或 Webhook 接收通知。 |
| 机器 | 预览配置差异、回退历史版本、迁移服务，分别升级 Worker 和代理程序。 |

**业务请求直接到达入口机器。** Master 内嵌 React 控制台，用 SQLite 保存配置和状态。每台入口机器上的 Worker 负责接收配置、管理本机代理进程并回报结果。Master 暂时离线时，已发布的站点仍按最后生效的配置提供服务。

## 快速开始

> [!IMPORTANT]
> 新安装没有默认密码。首次登录需要接入兼容的微信认证服务，仓库不包含该服务。没有这项服务也能构建并检查 Master，但无法完成首次登录。登录后可添加 Passkey 或开启帐号密码登录。

### 1. 从源码构建

在仓库根目录运行。以下示例使用 Linux、Go 1.26+、Node.js 22.18+、npm 和 GNU Make。

```sh
make build
./bin/master --version
./bin/worker version
```

`make build` 构建当前平台的 Master 和 Worker。控制台已嵌入 Master，运行时无需 Node.js。接入其他平台的机器时，先[构建对应的 Worker 包](#开发与测试)。

### 2. 启动 Master

以下示例假设同机已有 HTTPS 反向代理，将控制台域名转发到 `127.0.0.1:8080`。将示例域名换成浏览器和 Worker 都能访问的实际地址。需要登录时，先在 Master 的运行环境中配置下方认证参数。

```sh
./bin/master \
  --listen 127.0.0.1:8080 \
  --public-url https://ngp.example.com \
  --require-https \
  --data-dir ./data/master \
  --artifacts-dir ./bin
```

在另一个终端运行 `curl -fsS http://127.0.0.1:8080/healthz`，确认返回 `status` 为 `ok`。如果由 Master 直接提供 HTTPS，请指定 `--tls-cert`、`--tls-key` 和可访问的监听地址。数据目录应仅允许运行 Master 的系统帐号读写。

<details>
<summary><strong>首次登录所需的微信认证参数</strong></summary>

认证服务须实现 [Master 使用的登录协议](internal/master/wechat.go)。请通过部署环境注入密钥。

| 环境变量 | 用途 |
| --- | --- |
| `NGP_WECHAT_APP_ID` | 认证服务分配的数字应用 ID |
| `NGP_WECHAT_APP_SECRET` | 应用签名密钥 |
| `NGP_WECHAT_ADMIN_IDS` | 允许登录的数字用户 ID，多个 ID 用逗号分隔，共用管理员帐号 |
| `NGP_WECHAT_PROVIDER_URL` | 认证服务的 HTTPS 源地址，不带路径 |
| `NGP_WECHAT_GATEWAY_URL` | 登录网关的 HTTPS 地址，路径为 `/weapp/comm/wx/login` |
| `NGP_WECHAT_CHANNEL` | 登录渠道 |
| `NGP_WECHAT_ENV` | 默认 `prod`，可选 `test` 或 `dev` |
| `NGP_WECHAT_PUBLIC_ORIGIN` | 可选，微信回跳入口，默认取 `--public-url` |

微信内授权使用 `/auth/wechat/callback`，手机需要能访问该入口。首次登录后，进入「告警与设置 → 系统设置 → 访问安全」添加通行密钥，或设置帐号密码并开启密码登录。Passkey 与域名绑定，换域名后需重新登记。

</details>

### 3. 接入一台机器

在「机器管理」添加机器，在目标机器上执行面板生成的 Bash 或 PowerShell 命令。等待状态变为「在线」。接入口令只可成功使用一次，请勿分享命令。

<details>
<summary><strong>已有 Nginx、手动接入与平台要求</strong></summary>

Worker 可使用已有的 Nginx 二进制，也可通过 `--nginx /absolute/path/to/nginx` 指定。接入前先检查端口占用，已有站点需要单独迁移配置和证书。缺少 Nginx 时，可使用 Master 提供的匹配包、系统软件源或 Windows 官方 ZIP。

已准备好 Worker 二进制时，可使用面板生成的口令手动接入。

```sh
./bin/worker join --master https://ngp.example.com --token "$NGP_JOIN_TOKEN" \
  --data-dir ./data/worker --register-only
./bin/worker install-service --data-dir ./data/worker --wait-online=45s
```

- Linux 系统级服务需要 root 权限。普通帐号需要用户级 systemd 和 lingering。多实例可通过 `--bind-ip` 指定不同的 IPv4 地址，并使用独立的数据目录和服务配置。
- Windows 请使用管理员 PowerShell。[Windows 版 Nginx](https://nginx.org/en/docs/windows.html) 仅有一个工作进程实际处理请求。ARM64 的 Worker 可以原生运行，官方 x86 版 Nginx 依赖系统模拟支持。

</details>

### 4. 发布第一个站点

假设应用在入口机器的 `127.0.0.1:3000` 上运行，准备将 `app.example.com` 转发给它。

1. 在「上游服务」创建 `app`，添加后端 `127.0.0.1:3000`，选择目标机器测试连接。
2. 在「服务与域名」新建服务，绑定实际域名和目标机器，把路径 `/` 指向上游 `app`。配置 HTTP 监听并保存草稿。
3. 进入「机器管理 → 配置发布」，核对该机器的全部变更并发布。确认配置版本显示「已生效」。
4. 将域名解析到入口机器，访问站点，并在「日志中心」核对请求。需要 HTTPS 时，按下方指南申请或绑定证书。

## 发布与回退

**配置按机器发布。** 同一台机器上的多个服务共享代理进程。即使只改了一个域名，发布前也应核对这台机器上其他待发布的变更。

| 阶段 | 实际发生的操作 |
| --- | --- |
| 保存草稿 | Master 保存编辑内容。可以先测试上游、检查配置差异，线上流量仍使用原配置。 |
| 发布 | Master 生成目标机器的配置版本。Worker 获取该版本及所需证书，在目标机器上执行 `nginx -t`。 |
| 生效 | 校验通过后，运行中的实例执行热加载。Worker 回报结果，控制台展示目标版本和生效版本。 |
| 回退 | 在机器详情的「历史」中选择之前的版本。只想重新应用当前已发布版本时，使用「强制重应用已发布配置」。 |

## 运维指南

<details>
<summary><strong>HTTPS 证书与续期</strong></summary>

| 验证方式 | 适用场景 | 要求 |
| --- | --- | --- |
| HTTP-01 | 普通域名、公网 IP | 公网 TCP 80 能访问验证入口。选择所有可能收到验证请求的 Worker。 |
| DNS-01 | 普通域名、泛域名 | Master 通过阿里云云解析或腾讯云 DNSPod 写入验证记录。 |

HTTP-01 由入口 Worker 发起，签发后回传 Master。验证入口和最终提供 HTTPS 的节点可以不同。已有证书可直接导入，由多个服务引用。

签发或续期后，在「证书与域名」核对自动发布状态、证书指纹和有效期。配置回退后，如需保留旧站点规则并使用新证书，可单独重新同步证书。

</details>

<details>
<summary><strong>反向代理、静态目录与四层转发</strong></summary>

- **上游组**支持加权轮询、最少连接和 IP 哈希。可在多台机器间共享，也可逐台覆盖后端。保存草稿后，选择目标机器测试 DNS、TCP、TLS 和可选的 HTTP HEAD 请求。测试不跟随跳转。
- **HTTPS 回源**可以校验证书。填写证书覆盖的域名作为 SNI，使用机器的系统信任库或自定义 CA 公共证书。
- **客户端协议**支持 WebSocket、SSE 和 HTTP/2。SSE 默认读取超时为 3600 秒。HTTP/2 需要支持 `http2 on` 的 Nginx 和相应模块。
- **静态目录**由各机器自行维护。映射非根目录时请使用带尾斜杠的前缀，例如 `/assets/`。
- **TCP 和 UDP**直接转发到后端地址或上游组，只支持加权轮询和最少连接。HTTP 访问规则不适用于四层转发。默认监听 `127.0.0.1`，跨机器访问请指定合适的本机地址。
- **模块检测**由 Worker 启动时执行。可使用内置 [stream 模块](https://nginx.org/en/docs/stream/ngx_stream_core_module.html)，或通过 `NGP_NGINX_STREAM_MODULE` 指定兼容的动态模块绝对路径。UDP 需要 `reuseport`，Windows 仅支持 TCP 转发。

</details>

<details>
<summary><strong>访问控制与自动封禁</strong></summary>

如果前方有 CDN 或其他代理，先配置可信代理和真实来源 IP，避免误封代理节点。

- 在「安全与拦截 → 地区访问控制」选择允许或禁止访问的国家和地区。匹配优先级为服务、机器、全局。使用前需要准备 IP 地理数据库。
- 在「IP 黑名单」编辑完整名单并按机器下发。需要引用外部 IP 数据时，可在系统设置中添加 HTTPS 纯文本订阅，每行一个 IP 或 CIDR。
- 在「自动封禁」选择敏感文件探测、批量 404 扫描或自定义规则。建议先用「仅观察」核对命中记录，再开启封禁。全局和机器规则只封禁触发机器上的受管 HTTP 服务，域名规则覆盖承载该域名的机器。
- Worker 根据访问日志异步计数。日志积压可能漏计，机器离线会延迟下发和解封。每分钟最多新增 32 条，同时保留最多 512 条自动封禁。支持动态封禁的 OpenResty 节点可直接更新，原生 Nginx 按批热加载。
- 服务防护还支持按路径和来源 IP 限流，超限返回 `429`。维护页返回 `503`，可以设置例外路径。

</details>

<details>
<summary><strong>日志、统计与通知</strong></summary>

历史日志从文件末尾向前查找，自动续查至 100 条或到达所选范围的起点，可随时停止。下一页从上次位置继续。日志大小和保留份数在设置后需发布到 Worker。

流量拓扑支持树形、竖向、径向、桑基、旭日、矩形树图和气泡布局。可按机器筛选，或切换域名视图。指标默认保留 7 天，可设置为 1–90 天。

在「服务监控」配置探测，在「告警与设置」配置并测试 Bark 或 Webhook。临时投递失败会重试，Webhook 接收方可使用 `Idempotency-Key` 去重。

</details>

<details>
<summary><strong>版本升级、机器迁移与退役</strong></summary>

- **升级 Worker** 时，在「机器管理 → 版本与升级」上传对应平台的二进制，版本需与 `worker version` 输出一致。Worker 下载并校验后启动新进程，等待机器回报实际版本。
- **切换代理程序** 是独立操作。Master 每日检查 Linux amd64、arm64 的 OpenResty 官方包，每种架构保留最近两版。下载完成后仍需手动选择机器切换。
- **迁移站点** 时，先发布到目标机器，确认生效并通过探测，再提交绑定迁移、切换 DNS 或负载均衡，最后撤下源配置。四层转发需单独迁移。
- **解除管理** 会清除接入凭据，保留本机代理和最后生效的配置。重新接入可使用原数据目录。彻底移除前请先清理服务引用，再按面板说明卸载并归档。

</details>

<details>
<summary><strong>备份与恢复</strong></summary>

Master 运行时可备份到一个新目录。备份包含证书等敏感数据，请限制访问权限。

```sh
./bin/master backup --data-dir ./data/master --output ./backup/master-01
```

从旧备份恢复时，为 Master 指定新的 `--restore-id`，逐台核对机器回报的版本。

</details>

## 开发与测试

| 目录 | 内容 |
| --- | --- |
| [cmd](cmd) | Master 和 Worker 命令行入口 |
| [internal/master](internal/master) | 管理 API、存储、配置发布和任务调度 |
| [internal/worker](internal/worker) | 代理进程管理、配置校验、日志和指标采集 |
| [web](web) | React、TypeScript 控制台 |
| [scripts](scripts) | 打包、浏览器回归与集成测试 |

```sh
# 本地测试，需要 Python 3 和 Playwright
npm --prefix web ci
python3 -m pip install playwright
python3 -m playwright install chromium
make test

# 为 Linux 和 Windows 的 amd64、arm64 构建发行包
make release VERSION=v0.0.0-dev
```

发行包及 `SHA256SUMS` 位于 `bin/v0.0.0-dev/`。将 Master 的 `--artifacts-dir` 指向该目录，保留各平台 Worker 文件的原名。

<details>
<summary><strong>使用真实 Nginx 和本地 ACME 服务进行集成测试</strong></summary>

以下双节点测试需要 Linux amd64 发行包和不同版本号的升级用 Worker。将示例路径替换为本机的可执行文件路径。

```sh
export NGP_TEST_NGINX=/absolute/path/to/nginx
go test ./internal/worker
NGP_TEST_PEBBLE=/absolute/path/to/pebble go test -run TestACMEHTTPPebble ./internal/certificates

CGO_ENABLED=0 go build -ldflags '-X main.version=v0.0.1-smoke' -o bin/worker-upgrade ./cmd/worker
python3 scripts/smoke.py --release-dir bin/v0.0.0-dev --upgrade-worker bin/worker-upgrade \
  --lifecycle-v13 --migration-health --nginx "$NGP_TEST_NGINX"
python3 scripts/smoke_recovery.py --release-dir bin/v0.0.0-dev --nginx "$NGP_TEST_NGINX"
```

</details>
