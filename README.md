<p align="center">
  <picture>
    <source media="(max-width: 640px)" srcset=".github/assets/domain-map-compact.svg">
    <img src=".github/assets/domain-map.svg" width="100%" alt="Super NGP · 一个根域名下的七个子域名分布在三台服务器上，共用一张泛域名证书">
  </picture>
</p>

<p align="center">
  <strong>Super NGP 是面向个人和小团队的自托管 Nginx&nbsp;/&nbsp;OpenResty 管理面板。</strong><br>
  一条命令接入新机器，在一个面板里管理域名、发布站点、自动续签和分发证书。
</p>

<p align="center">
  <a href="#快速开始">快速开始</a> ·
  <a href="#一键接入远程机器">接入远程机器</a> ·
  <a href="#界面预览">截图</a> ·
  <a href="#多机管理">多机管理</a> ·
  <a href="#部署与维护">部署</a>
</p>

图中的七个子域名分布在三台服务器上，共用一张泛域名证书。

- **查站点**　搜索 `git.example.com`，就能看到它在哪台机器上、转发到哪个后端。
- **管证书**　申请一次 `*.example.com`，续签后自动分发到三台机器。
- **换机器**　按机器筛出 `www` 和 `git`，一起迁移配置和证书，验证通过再切 DNS。

## 快速开始

在本机安装 Git、Go 1.26+、Node.js 22.18+、npm 和 GNU Make 后运行以下命令。

```sh
git clone https://github.com/MatrixSeven/SuperNGP.git
cd SuperNGP
make build
./bin/master --data-dir ./data/master
```

打开 [http://127.0.0.1:8080](http://127.0.0.1:8080)，用 `admin` 和终端输出的随机密码登录。**初始密码只显示一次**，登录后请到「告警与设置 → 系统设置 → 访问安全」修改。

<details>
<summary><strong>发布第一个网站，无需修改 DNS</strong></summary>

在 Linux amd64 或 arm64 测试机上准备 Bash、curl 和 Nginx，确认 `nginx -v` 可用、端口 `18080` 空闲。测试站点可能被其他机器访问，目录中只放公开文件。

**1. 创建页面**。另开终端，在 Nginx 可读取的位置执行以下命令，记下目录的绝对路径。

```sh
mkdir demo
echo 'Hello from Super NGP' > demo/index.html
realpath demo
```

**2. 接入机器**。打开「机器管理 → 接入机器」，填写名称 `local`、地址 `127.0.0.1`。点击「生成接入命令」，选择「Linux → 前台调试」。在刚才的终端执行生成的命令，保持运行，等待面板显示「在线」。

**3. 发布站点**。打开「服务与域名 → 按服务聚合 → 新建服务」，填写下表后点击「保存并立即发布」，核对差异并确认。

| 设置 | 示例值 |
| --- | --- |
| 服务名称 / 绑定域名 | `demo` / `demo.test` |
| 目标机器 | `local` |
| 路由方式 / 路径前缀 | 机器本地静态目录 / `/` |
| 静态目录 | `realpath demo` 输出的绝对路径 |
| HTTP / HTTPS 端口 | `18080` / `0` |

**4. 验证**。显示「已生效」后，在同一台机器上另开终端。`--resolve` 只为这次请求指定地址。

```sh
curl --noproxy '*' --resolve demo.test:18080:127.0.0.1 \
  http://demo.test:18080/
# Hello from Super NGP
```

在「日志中心」选择 `local`，点击「查询」即可看到这次请求。测试结束后，停用 `demo` 并发布以撤下站点。

</details>

<details>
<summary><strong>设置管理员帐号或重置密码</strong></summary>

首次启动可用 `--admin-user` 指定帐号。初始密码不会随重启重新生成。需要重置时，在 Master 主机上使用原系统帐号和数据目录执行以下命令。

```sh
./bin/master reset-password --data-dir ./data/master
```

新密码只显示一次。重置会开启密码登录，注销管理员的所有会话，保留原帐号和已绑定的 Passkey。服务日志可能包含密码，请妥善保管。

</details>

## 一键接入远程机器

首次部署时，[为控制台配置 HTTPS](#部署与维护)。之后每加一台能访问控制台的 Linux 服务器，只需执行一条命令。

1. 在「机器管理 → 接入机器」填写名称和地址，点击「生成接入命令」。
2. 选择「Linux → 后台守护 → 一键执行」，复制命令，在新机器的 Bash 里粘贴运行。
3. 等面板显示「在线」，就可以关闭终端，回到面板发布站点。

脚本自动识别架构、下载 Worker、准备 Nginx、注册机器并启动 systemd 服务。也可以点「下载 Bash 脚本」后在目标机器执行。Windows 请选择「Windows → 后台守护」，在管理员 PowerShell 中运行生成的脚本。

> 每台机器的命令和脚本都包含一次性令牌，请勿分享。接入不会自动导入已有站点，迁移前请保留原配置和证书，先在空闲端口验证。

## 界面预览

| 拓扑 | 域名 | 监控 |
| :---: | :---: | :---: |
| [![流量拓扑](.github/assets/topology.png)](.github/assets/topology.png) | [![域名清单](.github/assets/services.png)](.github/assets/services.png) | [![服务监控](.github/assets/monitoring.png)](.github/assets/monitoring.png) |

## 多机管理

- **按域名查去向**。在「流量拓扑」选中 `api.example.com`，就能看到请求从上海进入，经「开放接口」转发到 API Gateway，还能直接查看访问日志。
- **同一域名部署到多台机器**。给「开放接口」再勾选新加坡节点，两地共用路由和证书。即使上海的应用监听 `3000`，新加坡监听 `8080`，也可以在同一上游组里分别指定。流量由 DNS 或负载均衡分配。
- **一次续签，逐台核对**。在「证书与域名 → 托管证书」打开证书，查看「机器生效回报」。续签只更新已发布的站点，其他草稿不会跟着上线。

**业务流量不经过控制台。** [Master](internal/master) 用 SQLite 保存配置。每台机器上的 [Worker](internal/worker) 主动拉取配置和证书，在本机执行 `nginx -t`，通过后才热加载。Master 暂时离线时，各台机器上的 Nginx 或 OpenResty 继续处理请求。

<details>
<summary><strong>迁移示例 · 把两个网站迁到新机</strong></summary>

「机器迁移」一次迁移源机器上的全部受管网站配置和证书。应用、数据和静态文件需要自行准备，TCP / UDP 转发保留在旧机。

1. 接入新机，核对上游地址和静态目录。在「机器管理 → 机器迁移」选择源机器和目标机器，确认服务清单并下发。
2. 点击「验证新节点」，检查配置、监听端口和服务响应。通过后点击「确认切换」更新服务分配。此时旧机继续服务，DNS 记录保持不变。
3. 将 `www.example.com` 和 `git.example.com` 指向新 IP。已接入阿里云云解析或腾讯云 DNSPod 的域名可在「证书与域名 → DNS 托管」修改。
4. 通过监控和访问日志确认新机正常接收请求。等 DNS 缓存过期、旧连接排空，点击「从旧节点移除已迁服务」。

</details>

<details>
<summary><strong>证书申请、续签与分发</strong></summary>

- **泛域名**使用 DNS-01，Master 通过阿里云云解析或腾讯云 DNSPod 写入验证记录。`*.example.com` 只覆盖下一级子域名，根域名 `example.com` 需要一并列入申请。
- **普通域名和公网 IP** 可使用 HTTP-01。确保公网可访问 TCP 80 端口，并选择所有可能收到验证请求的机器。
- **ACME 证书**每小时检查一次，域名证书提前 30 天、公网 IP 证书提前 48 小时开始尝试续签。导入的证书需手动替换。

续签成功后，系统将新证书同步到引用它的已发布站点。点击「机器生效回报」中的机器名可核对证书指纹。回退配置后也可以单独同步证书。

</details>

<details>
<summary><strong>代理、四层转发、自动封禁与监控</strong></summary>

- **HTTP 代理**支持按域名和路径分流、HTTPS 跳转、HTTP/2、WebSocket、SSE、静态目录和 SPA 回退。
- **上游服务**支持加权轮询、最少连接和 IP 哈希。可从指定机器测试 DNS、TCP、TLS 和 HTTP 连通性。
- **四层转发**使用 Nginx `stream` 将 TCP / UDP 端口转发到地址或上游组。UDP 需要 `reuseport`，Windows 仅支持 TCP。
- **访问控制**支持 IP、路径、User-Agent、请求头和地区规则，以及限流和维护页。地区黑白名单支持全局、机器和服务三个范围，需配置 IP 地理数据库。
- **自动封禁**在后台分析访问日志，识别敏感文件探测和批量 404 扫描。先核对来源 IP，再到「安全与拦截 → 自动封禁」选择「仅观察」。支持动态封禁的 OpenResty 节点可免重载封禁和解封。
- **日志与告警**支持实时跟随、按域名和状态码检索，以及 HTTP、关键字、TCP 和 DNS 探测。可通过 Bark 或 Webhook 发送通知。

开启访问日志后，以下预设按机器和来源 IP 独立计数。入口前有 CDN 时，请先确认日志里能看到真实来源 IP。

| 预设 | 默认触发条件 | 默认封禁 |
| --- | --- | --- |
| 敏感文件探测 | 5 分钟内探测 3 个不同的敏感路径 | 8 小时 |
| 批量 404 扫描 | 60 秒内命中 20 个不同的 404 路径，忽略常见静态资源 | 8 小时 |

</details>

## 部署与维护

<details>
<summary><strong>首次部署 · 为控制台配置 HTTPS</strong></summary>

让远程机器能通过 HTTPS 访问 Master。将控制台域名反向代理到同机的 `127.0.0.1:8080`，将下方域名换成实际域名。停止原 Master 后，使用原数据目录启动。

```sh
./bin/master --data-dir ./data/master \
  --public-url https://ngp.example.com --require-https
```

也可通过 `--listen`、`--tls-cert` 和 `--tls-key` 让 Master 直接提供 HTTPS。使用固定域名登录后，可在「访问安全」添加 Passkey，验证成功后再关闭密码登录。

Linux 部署可参考 [systemd 示例](deploy/systemd)。配置完成后，按[一键接入远程机器](#一键接入远程机器)添加服务器。

</details>

<details>
<summary><strong>高级用法 · 跨平台构建与手动接入 Worker</strong></summary>

`make build` 只构建当前平台。以下命令构建 Linux 和 Windows 的 amd64、arm64 版本。

```sh
make release VERSION=v0.0.0-dev
```

将 Master 的 `--artifacts-dir` 指向 `./bin/v0.0.0-dev`，保留各平台 Worker 文件名。发行目录包含 `SHA256SUMS`。

已有 Worker 二进制时，可在 Linux 上用一次性令牌 `NGP_JOIN_TOKEN` 手动接入。

```sh
./bin/worker join --master https://ngp.example.com \
  --token "$NGP_JOIN_TOKEN" --data-dir ./data/worker --register-only
./bin/worker install-service --data-dir ./data/worker --wait-online=45s
```

用 `--nginx` 指定 Nginx 可执行文件，用 `--bind-ip` 指定监听地址。Linux 用户级服务需要启用 lingering，Windows 请使用管理员 PowerShell。

</details>

<details>
<summary><strong>配置发布、版本升级与数据备份</strong></summary>

发布以整台机器为单位，请核对同机其他站点的待发布改动。在机器详情的「历史」中可以回退配置。

Worker 和代理程序可以分别升级。Master 每天检查 Linux amd64、arm64 的 OpenResty 官方包，由你决定何时切换。

```sh
./bin/master backup --data-dir ./data/master --output ./backup/master-01
```

备份目录须位于数据目录外且事先不存在。备份含证书等敏感数据，请限制读取权限。从旧备份恢复时，用新的 `--restore-id` 启动 Master，逐台核对机器回报的版本。

</details>

<details>
<summary><strong>开发与测试</strong></summary>

[Master 命令行](cmd/master) · [Worker 命令行](cmd/worker) · [React 控制台](web/src) · [浏览器测试](scripts/console_test.py)

```sh
npm --prefix web ci
python3 -m pip install playwright
python3 -m playwright install chromium
make test
```

`make test` 运行 Go 测试、前端测试、生产构建和 Chromium 控制台测试。另见[双节点集成测试](scripts/smoke.py)和[备份恢复测试](scripts/smoke_recovery.py)。

</details>

## 开源协议

Super NGP 采用 [GNU Affero General Public License v3.0](LICENSE)（`AGPL-3.0-only`），仅适用第 3 版。
