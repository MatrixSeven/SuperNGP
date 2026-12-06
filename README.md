# Super NGP

使用 Go 和 React 的 Nginx 反代、证书与多节点管理面板。Master 保存控制配置，Worker 在目标机器独立运行受管 Nginx。支持站点和路径反代、上游负载均衡、Let's Encrypt、阿里云云解析、腾讯云 DNSPod、日志、指标、Bark/Webhook、节点迁移和 Worker 升级。

## 构建与启动

在开发机安装 Go 1.26 或更新版本、Node.js 与 npm。`make build` 生成宿主平台二进制，`make release` 交叉构建 Linux、Windows 的 amd64 与 arm64 并输出 `SHA256SUMS`。管理页面内嵌在发行版 Master 中。

```sh
make release VERSION=v1.0.0
./bin/v1.0.0/master-linux-amd64 \
  --listen 127.0.0.1:8080 \
  --data-dir ./data/master \
  --artifacts-dir ./bin/v1.0.0
```

打开 `http://127.0.0.1:8080`。首次启动默认账号 `admin`，随机密码保存在 Master 数据目录的 `initial-admin-password`。也可首次启动前由主管服务使用 `SUPER_NGP_ADMIN_PASSWORD` 提供密码。数据目录应由 Master 的专用系统身份读写。

跨机器部署时，将 `--listen` 指向受信任的网络接口，配置 Worker 可访问的 `--public-url`。Master 支持 `--tls-cert` 和 `--tls-key`，也可以放在已有 HTTPS 入口后，配置入口实际使用的 HTTPS URL。用于引导安装的 Worker 文件放在 `--artifacts-dir`，按发行包文件名保留。

## 登记 Worker

1. 在「机器与 Worker」手动添加一个节点，填写 Master 能用于探测 Nginx 的节点地址。复制对应系统的加入命令，在目标机器执行。命令下载安装对应 Worker 并在前台启动，接入口令成功登记后即失效。
2. 如需指定已安装的 Nginx，给 `worker join` 传 `--nginx /absolute/path/to/nginx`。Debian/Ubuntu 可使用 apt 索引下载并提取受管实例需要的执行文件。Windows 使用带固定摘要的官方发行包。Nginx 的文件和日志保存在 Worker 数据目录。端口权限需要与本机服务账号匹配。
3. 要开机运行，可给首次加入增加 `--register-only`，完成登记后执行 `worker install-service --data-dir <dir>`。Linux 使用 systemd，Windows 使用服务管理器。在同一 Linux 主机运行多个独立 Worker 可在手动加入时用 `--bind-ip <IPv4>` 指定各自的监听地址，并为每个实例准备独立的数据目录和服务配置。
4. 进入「服务与路由」添加站点、绑定 Worker，再发布。以节点页的已生效版本和站点请求结果确认。已发布站点在 Master 离线时可以继续服务，Worker 冷启动从本地已有配置恢复。

例如在安装命令之外单独接入已准备好的 Worker 二进制时，可使用下面的参数。接入口令由面板生成。

```sh
./worker join --master https://ngp.example.com --token "$NGP_JOIN_TOKEN" \
  --data-dir ./data/worker --register-only
./worker install-service --data-dir ./data/worker
```

## 日常操作

- **证书**。HTTP-01 先创建域名与 Worker 绑定，确保公网 80 端口能到达用于验证的 Worker。DNS-01 在「证书与域名」按 DNS 厂商配置账号与解析区，选择相应域名。可先选择 Let's Encrypt staging 验证签发路径。续期后在各节点看证书生效版本与 TLS 探测结果。
- **迁移**。选择源 Worker 和新 Worker，生成目标修订，等待生效并通过探测后，提交绑定迁移。随后在解析页或入口负载均衡切换流量，确认后退役源配置。旧机损坏时依然可以用 Master 存储的配置派发给新节点。
- **Worker 升级**。在「版本与升级」上传目标平台的 Worker 二进制，版本号与该二进制 `version` 输出一致，然后选择目标节点。Worker 下载并验证签名和摘要，启动候选进程，成功后回报版本。Nginx 仍由现有实例服务。确认一个节点升级成功后可继续发布给其他节点。
- **日志和统计**。日志可按 Worker、服务、类型、关键字、状态码查阅。为每个日志文件设置大小和保留份数，设置后通过配置发布到 Worker。指标保留默认 7 天，可配置为 1–90 天。统计按 Worker、机器或服务聚合，可导出 CSV。
- **备份**。借助 SQLite 在线备份命令备份 `master.db`，或停掉 Master 后复制整个数据目录。ACME 账号目录与发行文件也在目录内。备份包含凭据、私钥和升级签名密钥，应按 Master 数据目录同等级存放。Worker 数据目录包含它的身份和本地已生效版本，换机器通过面板迁移配置并生成新身份。

Linux 推荐在已支持的发行版和架构使用原生 Nginx。Windows 官方版是控制台程序，由 Worker 服务包装，官方限制为一个 Nginx 工作进程处理请求。Windows ARM64 的 Go 二进制是原生的，官方 Windows Nginx 为 x86，运行依赖目标 Windows 的模拟支持。 [Nginx Windows 说明](https://nginx.org/en/docs/windows.html)

## 验收命令

```sh
make test
NGP_TEST_NGINX=/absolute/path/to/nginx go test ./internal/worker
NGP_TEST_PEBBLE=/absolute/path/to/pebble go test -run TestACMEHTTPPebble ./internal/certificates
CGO_ENABLED=0 go build -ldflags '-X main.version=v1.0.1' -o bin/worker-upgrade ./cmd/worker
python scripts/smoke.py --release-dir bin/v1.0.0 --upgrade-worker bin/worker-upgrade \
  --nginx /absolute/path/to/nginx
```

双节点烟测使用独立的 `127.0.0.2` 和 `127.0.0.3`、临时数据目录和一个本地上游。会检查真实反代、证书切换、Master 离线恢复、Worker 升级、报表和迁移。Pebble 测试接入本地 ACME 服务实际验证挑战，云 DNS 与 Let's Encrypt 生产签发可用用户自己的测试域名做验收。
