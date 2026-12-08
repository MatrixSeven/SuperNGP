bash <<'SUPER_NGP_BOOTSTRAP'
set -eu
umask 077
master=@MASTER@
node=@NODE@
name=@NAME@
token=@TOKEN@
mode=@MODE@
worker=./super-ngp/worker
data=./super-ngp/data

say() { printf '%s\n' "$*"; }
die() { printf '%s\n' "$*" >&2; exit 1; }

say "[1/4] 接入机器：$name（$node），检查本机和运行权限"
case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *) die '本机架构暂不支持，请使用 amd64 或 arm64。' ;;
esac
if [ "$mode" = service ]; then
  command -v systemctl >/dev/null || die '后台守护需要 systemd。可使用前台调试命令。'
  if [ "$(id -u)" = 0 ]; then
    timeout 10s systemctl show --property=Version >/dev/null 2>&1 ||
      die '系统 systemd 当前不可用。可使用前台调试命令。'
  else
    timeout 10s systemctl --user show-environment >/dev/null 2>&1 ||
      die '当前用户的 systemd 尚未运行。请在登录会话内执行，或在 root Shell 中重新运行。'
    if [ "$(timeout 10s loginctl show-user "$(id -u)" --property=Linger 2>/dev/null || true)" != Linger=yes ]; then
      timeout 10s loginctl --no-ask-password enable-linger "$(id -u)" >/dev/null 2>&1 ||
        die '当前账户无法开启退出后持续运行。请先用 sudo loginctl enable-linger 为该用户启用，或在 root Shell 中重新运行。'
    fi
  fi
fi

if [ -f "$data/identity.json" ]; then
  [ "$mode" = service ] || die '此目录已注册。可运行 ./super-ngp/worker run --data-dir ./super-ngp/data 进行前台调试。'
  [ -x "$worker" ] || die '此目录已注册，但 Worker 可执行文件缺失。请恢复同平台 Worker 后重试。'
  say '[2/4] 已有 Worker，跳过下载'
  say '[3/4] 已有身份，启动前将核对是否为同一节点'
else
  command -v curl >/dev/null || die '未找到 curl，请安装后重新执行此命令。'
  mkdir -p ./super-ngp
  tmp=$(mktemp ./super-ngp/worker.XXXXXX)
  trap 'rm -f "$tmp"' EXIT
  proto=${master%%:*}
  set --
  if [ "$proto" = http ]; then
    set -- --allow-http
  elif [ "$proto" != https ]; then
    die 'Master 地址必须为 HTTP 或 HTTPS。'
  fi
  say "[2/4] 下载 Linux $arch Worker（以下为实际下载进度）"
  curl --fail --show-error --progress-bar --proto "=$proto" --connect-timeout 12 \
    --speed-limit 1024 --speed-time 30 --max-time 600 --retry 1 --retry-max-time 600 \
    --header "Authorization: Bearer $token" "$master/api/bootstrap/linux/$arch" --output "$tmp" ||
    die '下载失败。请检查到 Master 的网络，或在面板重新生成接入命令。'
  chmod 700 "$tmp"
  mv -f "$tmp" "$worker"
  say "[2/4] 下载完成 ($(wc -c < "$worker") 字节)"
  say '[3/4] 准备 Nginx 并向 Master 注册'
  "$worker" join --data-dir "$data" --master "$master" --token "$token" "$@" --register-only ||
    die '准备 Nginx 或注册失败，请根据上方错误排查。'
fi

if [ "$mode" = foreground ]; then
  say '[4/4] 进入前台调试，按 Ctrl+C 停止 Go Worker'
  exec "$worker" run --data-dir "$data"
fi
say '[4/4] 安装并启动 systemd 服务，等待 Master 首次心跳'
"$worker" install-service --data-dir "$data" --expect-node "$node" --expect-master "$master" --wait-online=45s ||
  die '服务安装或心跳确认失败。请根据上方提示处理后在同一目录重跑。若原有 Worker 不识别 --wait-online，请先升级到 v1.4.1 或更新版本。'
say '完成：Master 已收到 Worker 心跳。退出终端后服务仍由 systemd 守护。'
SUPER_NGP_BOOTSTRAP
