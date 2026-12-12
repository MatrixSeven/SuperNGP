# Super NGP

使用 Go 和 React 的 Nginx 反代、证书与多节点管理面板。Master 保存控制配置，Worker 在目标机器独立运行受管 Nginx。支持站点和路径反代、上游负载均衡、Let's Encrypt、阿里云云解析、腾讯云 DNSPod、日志、指标、Bark/Webhook、节点迁移和 Worker 升级。

## 构建与启动

在开发机安装 Go 1.26 或更新版本、Node.js 与 npm。`make build` 生成宿主平台二进制，`make release` 交叉构建 Linux、Windows 的 amd64 与 arm64 并输出 `SHA256SUMS`。管理页面内嵌在发行版 Master 中。

```sh
make release VERSION=v1.4.2
./bin/v1.4.2/master-linux-amd64 \
  --listen 127.0.0.1:8080 \
  --data-dir ./data/master \
  --artifacts-dir ./bin/v1.4.2
```

数据目录应由 Master 的专用系统身份读写。首次使用前配置可访问的 HTTPS 入口和微信登录参数，使用已配置的微信身份登录。

跨机器部署时，将 `--listen` 指向受信任的网络接口，配置 Worker 可访问的 `--public-url`。Master 支持 `--tls-cert` 和 `--tls-key`，也可以放在已有 HTTPS 入口后，配置入口实际使用的 HTTPS URL。用于引导安装的 Worker 文件放在 `--artifacts-dir`，按发行包文件名保留。

### Passkey 登录

使用配置在 `--public-url` 的控制台 HTTPS 域名访问。登录后在「告警与设置 → 系统设置 → 访问安全」添加通行密钥并完成设备验证。之后从登录页点「使用 Passkey 登录」，设备验证通过即可进入控制台。每个成员可登记和管理自己的多台设备。

SQLite 备份包含 Passkey 公钥记录。通行密钥与访问域名绑定，更换域名后可用微信登录，再从新域名重新添加。

帐号密码登录默认关闭。登录后可以在同一个「访问安全」页面设置自己的登录帐号和密码，并开启全局「允许帐号密码登录」开关。

### 微信登录

Master 通过专用的应用接入微信扫码与微信内授权。为 Master 的运行环境提供以下参数，应用密钥由部署环境保管。初始成员通过配置名单登录，其他成员通过邀请绑定微信。

| 环境变量 | 用途 |
| --- | --- |
| `NGP_WECHAT_APP_ID` | Super NGP 对应的应用 ID |
| `NGP_WECHAT_APP_SECRET` | 由同一个应用提供的签名密钥 |
| `NGP_WECHAT_ADMIN_IDS` | 初始成员的数字用户 ID，以逗号分隔 |
| `NGP_WECHAT_ENV` | 默认为 `prod`，可选 `test` 或 `dev` |
| `NGP_WECHAT_PUBLIC_ORIGIN` | 微信回跳的 Master 入口，默认使用 `--public-url` |
| `NGP_WECHAT_PROVIDER_URL`、`NGP_WECHAT_GATEWAY_URL`、`NGP_WECHAT_CHANNEL` | 启用时须提供服务地址、登录网关地址及渠道，不预设服务商 |

扫码可以在配置好的面板登录。手机微信内授权使用当前配置的入口回跳 `/auth/wechat/callback`，入口需能从手机访问。专用应用参数齐全后启用微信登录。

登录后在「访问安全 → 成员与邀请」生成链接。链接有效期为 24 小时，一次微信验证成功后即用完。电脑可扫码，手机可在微信内打开链接完成绑定。每个成员都可以访问同一套管理功能。

## 登记 Worker

1. 在「机器管理」手动添加节点。接入弹窗按 Bash 和 PowerShell 提供命令。默认命令显示下载进度，注册后安装后台服务，并等到 Master 确认心跳再返回。可选择「前台调试」观察进程输出。接入口令成功登记后即失效。
2. Worker 优先使用已有 Nginx，也可传 `--nginx /absolute/path/to/nginx`。缺少 Nginx 时，适配的系统优先从 HTTPS Master 获取已上架的包，校验后只解压所需文件。接入窗口同时提供包的下载入口。其他 Debian/Ubuntu 可使用 APT。Rocky、CentOS Stream 等 RPM 系使用本机 dnf/yum 签名源安装对应的 Nginx 包。Windows 可以下载官方 ZIP。端口权限需要与本机服务账号匹配。
3. Linux 在 root Shell 安装系统级 systemd 服务，普通账户需要可用的用户 systemd 及 lingering。Windows 请用管理员 PowerShell。手动加入时也可先 `join --register-only`，再执行 `worker install-service --data-dir <dir> --wait-online=45s`。若已注册而服务启动失败，可在原目录重试。Linux 多实例可用 `--bind-ip <IPv4>` 指定各自的监听地址，并准备独立的数据目录和服务配置。
4. 进入「服务与域名」添加站点、绑定 Worker，再发布。以节点页的已生效版本和站点请求结果确认。已发布站点在 Master 离线时可以继续服务，Worker 冷启动从本地已有配置恢复。

例如在安装命令之外单独接入已准备好的 Worker 二进制时，可使用下面的参数。接入口令由面板生成。

```sh
./worker join --master https://ngp.example.com --token "$NGP_JOIN_TOKEN" \
  --data-dir ./data/worker --register-only
./worker install-service --data-dir ./data/worker
```

## 日常操作

- **证书**。站点支持自动申请并部署，证书页也支持单独申请或导入。HTTP-01 由入口 Worker 发起 ACME 请求，签发后将证书回传 Master。选择域名解析或负载均衡实际命中的所有公网 80 端口入口，这组 Worker 可与最终 HTTPS 部署节点不同。省略入口时按站点推断。DNS-01 由 Master 使用阿里云云解析或腾讯云 DNSPod，适合有 DNS API 或使用泛域名时。签发和续签后 Master 自动向绑定服务的 Worker 发布并重载，节点页显示实际生效版本和 TLS 探测结果。HTTP-01 需要至少一台入口 Worker 已升级至 v1.2.0。
- **独立 SSL 监控和通知**。填写具体域名或 IP、端口和到期阈值。启用后定期探测，可立即检查。面板显示实际证书的过期日期、颁发者、信任结果和探测状态。在「告警与设置」保存 Bark 或 Webhook 地址后，可分别发送测试并查看投递状态。
- **核对证书生效**。证书详情展示 Master 最新指纹、Worker 目标和 Worker 已加载指纹，可对照过期日期和最近的真实 TLS 探测。配置回退后想保留当前站点规则并恢复新版证书时，可从这里重新同步该证书。
- **告警重试**。网络中断、429、5xx 等临时失败会退避重试。队列可在 Master 重启后恢复；手动处理好接收端后，可重试带入口的终态告警。Webhook 使用稳定的 `Idempotency-Key`，接收端可据此去重。
- **上游与静态目录**。共享组通过站点绑定到任意 Worker，专属组需要配置适用节点，可逐节点覆盖后端。本地静态目录按 Worker 映射到站点 URL，访问 `/assets/` 等非根目录时使用带末尾斜杠的前缀。目录文件由目标机管理。Linux 静态文件开启 Nginx 符号链接限制，Windows 检查目录内已存在的重解析点，运行期间应由管理员管理文件树。
- **协议**。代理路由可选择普通 HTTP、WebSocket 或 SSE。SSE 默认读超时 3600 秒，可覆盖。HTTP/2 作用于客户端到 Worker 的 HTTPS 连接，需 Worker 广告能力。Nginx 要支持 `http2 on`，版本至少为 1.25.1 且编译了 HTTP/2 模块。[Nginx HTTP/2](https://nginx.org/en/docs/http/ngx_http_v2_module.html#http2)
- **迁移**。选择源 Worker 和新 Worker，生成目标修订，等待生效并通过探测后，提交绑定迁移。随后在解析页或入口负载均衡切换流量，确认后退役源配置。旧机损坏时依然可以用 Master 存储的配置派发给新节点。
- **服务下线与退出机器管理**。可先撤下服务并等待生效回执。解除管理会清除接入凭据、保留本机 Nginx 和最后生效的配置，可从原目录重新接入。彻底移除需先清理服务引用，再在机器执行卸载命令，最后从 Master 撤销权限并归档记录。
- **Worker 升级**。在「版本与升级」上传目标平台的 Worker 二进制，版本号与该二进制 `version` 输出一致，然后选择目标节点。Worker 下载并验证签名和摘要，启动候选进程，成功后回报版本。Nginx 仍由现有实例服务。确认一个节点升级成功后可继续发布给其他节点。
- **日志和统计**。日志可按 Worker、服务、类型、关键字、状态码查阅。为每个日志文件设置大小和保留份数，设置后通过配置发布到 Worker。Worker 持久化尚未确认的样本，重连后回补。指标保留默认 7 天，可配置为 1–90 天。报表按服务或机器聚合，域名按实际 Host 归集。采样不完整时会标注缺口。
- **强制重应用**。在「机器管理」重新同步已发布目标配置，Worker 生成新的本地配置并执行 `nginx -t`。热重载与版本校验通过后回报生效。当前草稿用常规发布，回退在历史修订内选择。
- **备份**。用 `master backup --data-dir <现有目录> --output <新备份目录>` 对正在运行的 Master 备份。恢复旧备份时在 Master 启动参数加入新的 `--restore-id`，逐节点完成恢复对账。

Linux 推荐在已支持的发行版和架构使用原生 Nginx。Windows 官方版是控制台程序，由 Worker 服务包装，官方限制为一个 Nginx 工作进程处理请求。Windows ARM64 的 Go 二进制是原生的，官方 Windows Nginx 为 x86，运行依赖目标 Windows 的模拟支持。 [Nginx Windows 说明](https://nginx.org/en/docs/windows.html)

## 验收命令

```sh
# 控制台回归需要 Node 22.18+ 与 Python Playwright
npm --prefix web ci
python3 -m pip install playwright
python3 -m playwright install chromium
make test
NGP_TEST_NGINX=/absolute/path/to/nginx go test ./internal/worker
NGP_TEST_PEBBLE=/absolute/path/to/pebble go test -run TestACMEHTTPPebble ./internal/certificates
CGO_ENABLED=0 go build -ldflags '-X main.version=v1.4.3-smoke' -o bin/worker-upgrade ./cmd/worker
python scripts/smoke.py --release-dir bin/v1.4.2 --upgrade-worker bin/worker-upgrade --lifecycle-v13 --migration-health \
  --nginx /absolute/path/to/nginx
python scripts/smoke_recovery.py --release-dir bin/v1.4.2 \
  --nginx /absolute/path/to/nginx
```

双节点烟测使用独立的 `127.0.0.2` 和 `127.0.0.3`、临时数据目录和一个本地上游。会检查真实反代、证书切换、Master 离线恢复、Worker 升级、报表和迁移。Pebble 测试接入本地 ACME 服务实际验证挑战，云 DNS 与 Let's Encrypt 生产签发可用用户自己的测试域名做验收。
