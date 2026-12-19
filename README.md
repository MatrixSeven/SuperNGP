<h1 align="center">
  <img src="web/public/ngp.svg" width="48" height="48" align="absmiddle" alt="">
  Super NGP
</h1>

<p align="center">
  <strong>Nginx 与 OpenResty 多节点管理面板</strong>
</p>

<p align="center">
  <a href="#多节点管理">多节点管理</a> ·
  <a href="#快速开始">快速开始</a> ·
  <a href="#使用指南">使用指南</a> ·
  <a href="#开发与测试">开发与测试</a>
</p>

- **按节点回源** — 同一域名共用路由和证书，每台机器可指定不同后端。
- **按机器发布** — 预览差异，目标机通过 `nginx -t` 后热加载，支持按版本回退。
- **从拓扑排查故障** — 点选服务查看请求量、错误和延迟，直接跳转到访问日志。
- **自动封禁扫描 IP** — 后台分析访问日志，支持动态封禁的 OpenResty 节点无需重载。

[![流量拓扑示例，上海入口的 api.test 经过开放接口服务，转发到 API Gateway 的两个后端](.github/assets/topology.png)](.github/assets/topology.png)

<p align="center"><sub>流量拓扑示例 · 点击放大</sub></p>

## 多节点管理

假设两台机器都为 `api.example.com/v1/` 提供服务，但本地应用监听的端口不同。只需创建一个 `api` 上游组，给第二台机器指定专用后端。

| 入口机器 | 后端选择 | 实际后端 |
| --- | --- | --- |
| 上海 01 | 默认 | `127.0.0.1:3000` |
| 香港 02 | 专用 | `127.0.0.1:8080` |

**Master 负责管理，Worker 在本机执行。** Master 内嵌控制台，用 SQLite 保存配置。请求由各入口的 Nginx 或 OpenResty 直接转发。Master 离线时，已发布的站点继续按最后生效的配置运行。

- **改配置** — 保存草稿后，可从指定机器测试后端的 DNS、TCP、TLS 和 HTTP 连通性。发布以整台机器为单位，确认差异时也能看到同机其他站点的待发布变更。
- **换机器** — 先在新机器上部署配置和证书，通过健康检查后再迁移绑定。确认 DNS 或负载均衡已切换，再撤下旧机配置。
- **续证书** — 多个服务可引用同一张证书。自动续签后，Master 向绑定的机器同步证书，可在控制台核对各节点的证书指纹和到期时间。

## 快速开始

### 1. 构建并登录 Master

在 Linux 上准备 Go 1.26+、Node.js 22.18+、npm 和 GNU Make。

```sh
git clone https://github.com/MatrixSeven/SuperNGP.git
cd SuperNGP
make build
./bin/master --data-dir ./data/master
```

**首次初始化时，终端会显示管理员帐号和随机密码。** 使用这组凭据登录[本机控制台](http://127.0.0.1:8080)。默认帐号为 `admin`，可在首次启动时用 `--admin-user` 指定。

> [!IMPORTANT]
> 初始密码仅输出一次，重启不会重置。服务日志可能保留这次输出，请登录后立即前往「告警与设置 → 系统设置 → 访问安全 → 修改帐号密码」。关闭密码登录前，请先确认能用 Passkey 登录。

<details>
<summary><strong>忘记密码？重置管理员密码</strong></summary>

在 Master 主机上，用运行 Master 的系统帐号执行以下命令。`--data-dir` 必须与启动时使用的数据目录一致。

```sh
./bin/master reset-password --data-dir ./data/master
```

命令保留原登录帐号，未设置帐号时使用 `admin`。新密码仅在终端输出一次，立即生效，无需重启 Master。重置会开启密码登录并注销管理员的所有会话，已绑定的 Passkey 仍然可用。

</details>

<details>
<summary><strong>接入远程机器前，配置 HTTPS 地址</strong></summary>

将控制台域名通过同机 HTTPS 反向代理转发到 `127.0.0.1:8080`。将下方域名换成浏览器和 Worker 都能访问的地址，停止上面的进程，再用同一数据目录启动。

```sh
./bin/master \
  --listen 127.0.0.1:8080 \
  --public-url https://ngp.example.com \
  --require-https \
  --data-dir ./data/master \
  --artifacts-dir ./bin
```

通过 HTTPS 域名登录后，可在「访问安全」添加 Passkey。Passkey 与域名绑定，换域名后需重新登记。

</details>

### 2. 接入机器并发布第一个站点

1. **接入机器** — 在「机器管理」添加机器，在目标机执行生成的 Bash 或 PowerShell 命令，等待状态变为「在线」。接入口令仅可使用一次。
2. **测试后端** — 在「上游服务」创建 `api`，添加 `127.0.0.1:3000` 或应用的实际地址，选择目标机测试连接。
3. **绑定域名** — 在「服务与域名」新建服务，选择机器，填写域名，将路径 `/` 指向 `api`，开启 HTTP 监听并保存草稿。
4. **发布验证** — 在「机器管理 → 配置发布」核对差异并发布。确认「已生效」后，将域名解析到入口机器，访问站点并在「日志中心」核对请求。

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

## 使用指南

<details>
<summary><strong>配置发布、回退与备份</strong></summary>

Worker 收到目标配置和证书后，在本机执行 `nginx -t`。校验通过才会对运行中的实例执行热加载，再将结果回报给 Master。机器详情的「历史」可回退至旧版本，也可强制重应用当前已发布的版本。

Master 可直接提供 HTTPS。指定 `--tls-cert`、`--tls-key` 和可访问的监听地址即可。数据目录仅需允许运行 Master 的系统帐号读写。备份包含证书等敏感数据，请妥善保管。

```sh
./bin/master backup --data-dir ./data/master --output ./backup/master-01
```

从旧备份恢复时，为 Master 指定新的 `--restore-id`，逐台核对机器回报的版本。

</details>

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

在「安全与拦截」配置地区黑白名单，优先级为服务、机器、全局。地区规则需要 IP 地理数据库。还可按路径、User-Agent 和请求头拦截，按来源 IP 限流，或开启带例外路径的维护页。

自动封禁依赖访问日志。若入口前有 CDN，请先核对真实来源 IP。建议从「仅观察」开始，查看命中记录后再开启封禁。

| 扫描预设 | 默认触发条件（每台机器按来源 IP 计数） | 封禁时长 |
| --- | --- | --- |
| 敏感文件探测 | 5 分钟内探测 3 个不同的敏感路径，如 `.env`、`.git/config` | 8 小时 |
| 批量 404 扫描 | 60 秒内命中 20 个不同的 404 路径，忽略常见静态资源 | 8 小时 |

全局和机器规则只封禁触发机器上的受管 HTTP 服务，域名规则覆盖承载该域名的机器。原生 Nginx 按批热加载。OpenResty 的免重载能力适用于自动临时封禁。手动 IP 黑名单在编辑完成后按机器整份下发。

</details>

<details>
<summary><strong>流量拓扑、日志与可用性监控</strong></summary>

在拓扑中按域名或机器定位服务。树形图用于追踪请求去向，桑基图可按请求量或响应字节数比较流量。统计基于已采集的访问记录。

日志中心支持实时跟随和历史查询。按关键字、状态码或时间范围筛选时，Worker 从文件末尾向前查找，直到收集 100 条匹配记录或到达范围起点。下一页从上次位置继续。

在「服务监控」检查响应、关键字与证书有效期，通过 Bark 或 Webhook 接收通知。Webhook 接收方可用 `Idempotency-Key` 去重。

</details>

<details>
<summary><strong>升级 Worker、切换 OpenResty 与解除管理</strong></summary>

在「机器管理 → 版本与升级」可分别升级 Worker 和代理程序。Master 每日检查 Linux amd64、arm64 的 OpenResty 官方包，各保留最近两版。下载完成后仍需手动选择机器切换。

解除管理会清除接入凭据，保留本机代理和最后生效的配置。可使用原数据目录重新接入。彻底移除前请先清理服务引用，再按面板说明卸载并归档。四层转发需要单独迁移。

</details>

## 开发与测试

[Master](internal/master) 和 [Worker](internal/worker) 使用 Go 编写，[控制台](web) 使用 React 和 TypeScript。`make build` 构建当前平台的二进制，运行时无需 Node.js。

<details>
<summary><strong>跨平台打包与本地回归</strong></summary>

```sh
# Linux 和 Windows，amd64 和 arm64
make release VERSION=v0.0.0-dev
```

发行包及 `SHA256SUMS` 位于 `bin/v0.0.0-dev/`。跨平台接入时，将 Master 的 `--artifacts-dir` 指向该目录并保留各平台 Worker 文件的原名。

```sh
# 本地测试，需要 Python 3 和 Playwright
npm --prefix web ci
python3 -m pip install playwright
python3 -m playwright install chromium
make test
```

</details>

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
