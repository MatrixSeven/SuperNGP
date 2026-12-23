import { useEffect, useId, useMemo, useState } from 'react'
import type { KeyboardEvent } from 'react'
import { Button, Modal, Steps } from '@arco-design/web-react'
import hljs from 'highlight.js/lib/core'
import bash from 'highlight.js/lib/languages/bash'
import powershell from 'highlight.js/lib/languages/powershell'
import { ident, message, request } from './api'
import type { Join, NodeRow } from './models'
import { ErrorBox, KVCode, Segments } from './ui'
import { dockerJoin, type DockerMode } from './docker-worker'
import { dockerWorker } from './release-version'

hljs.registerLanguage('bash', bash)
hljs.registerLanguage('powershell', powershell)

const platforms = [
  { id: 'linux', label: 'Linux · Bash', language: 'bash' },
  { id: 'windows', label: 'Windows · PowerShell', language: 'powershell' },
] as const
const nginxPackages = {
  linux: [
    { file: 'debian-13-amd64.deb', label: 'Debian 13 · amd64 (.deb)' },
    { file: 'debian-13-arm64.deb', label: 'Debian 13 · arm64 (.deb)' },
  ],
  windows: [{ file: 'windows.zip', label: 'Windows (.zip)' }],
}
type Platform = (typeof platforms)[number]['id']
type Mode = 'background' | 'foreground' | 'rejoin' | 'docker'

function instructions(os: Platform, mode: Mode) {
  if (mode === 'rejoin')
    return '先停止原 接入进程，保留 Nginx 运行。在原安装位置执行命令后，重新启动原 接入服务。若使用自定义数据目录，请核对命令中的路径。'
  if (mode === 'foreground')
    return '在目标机器的终端运行，下载进度和机器日志会在终端显示。调试期间保持终端打开。'
  return os === 'windows'
    ? '用管理员身份打开 PowerShell。下载进度会在终端显示，接入后将安装并启动 Windows 服务，随系统开机运行。'
    : '在目标机器的 Bash 中运行并查看下载进度。root 安装 systemd 系统服务。普通用户安装用户服务，脚本会尝试启用 lingering，以便开机后无需登录即可运行。'
}

export function JoinCommands({
  info,
  close,
  node,
  regenerate,
}: {
  info: Join
  close: () => void
  node?: NodeRow
  regenerate?: () => Promise<void>
}) {
  const [os, setOS] = useState<Platform>(node?.os === 'windows' ? 'windows' : 'linux')
  const rejoin = os === 'linux' ? info.linux_rejoin_command : info.windows_rejoin_command
  const foreground = os === 'linux' ? info.linux_foreground_command : info.windows_foreground_command
  const install = os === 'linux' ? info.linux_command : info.windows_command
  const packages = nginxPackages[os].filter((pkg) => info.nginx_packages?.includes(pkg.file))
  if (os === 'linux') {
    for (const file of info.nginx_packages || []) {
      const match = /^nginx-linux-(amd64|arm64)-(\d+\.\d+\.\d+)$/.exec(file)
      if (match) packages.push({ file, label: `Linux · ${match[1]} · Nginx ${match[2]}（内置 Stream）` })
    }
  }
  const [selected, setSelected] = useState<Mode>()
  const [dockerMode, setDockerMode] = useState<DockerMode>('run')
  const [format, setFormat] = useState<'quick' | 'script'>('quick')
  const [liveNode, setLiveNode] = useState<NodeRow>()
  const [elapsed, setElapsed] = useState(0)
  const [expiresAt, setExpiresAt] = useState(0)
  const [now, setNow] = useState(Date.now())
  const [pollError, setPollError] = useState('')
  const [generation, setGeneration] = useState(0)
  const [regenerating, setRegenerating] = useState(false)
  const expiresIn = expiresAt ? Math.max(0, Math.ceil((expiresAt - now) / 1000)) : undefined
  useEffect(() => {
    const started = Date.now()
    const controller = new AbortController()
    let timer: number | undefined
    setLiveNode(undefined)
    setElapsed(0)
    setExpiresAt(0)
    const clock = window.setInterval(() => {
      const stamp = Date.now()
      setNow(stamp)
      setElapsed(Math.floor((stamp - started) / 1000))
    }, 1000)
    async function poll() {
      try {
        const result = await request<{ node: NodeRow; online: boolean; expires: number }>('/nodes/' + ident(info.id) + '/join-status', 'GET', undefined, controller.signal)
        if (controller.signal.aborted) return
        setPollError('')
        setExpiresAt(result.expires * 1000)
        if (result.online) {
          setLiveNode(result.node)
          window.clearInterval(clock)
          return
        }
      } catch (error) {
        if (!controller.signal.aborted) setPollError('查询接入状态失败 · ' + message(error))
      }
      if (!controller.signal.aborted) timer = window.setTimeout(poll, 3000)
    }
    void poll()
    return () => {
      controller.abort()
      window.clearInterval(clock)
      window.clearTimeout(timer)
    }
  }, [info, generation])
  async function reissue() {
    if (!regenerate) return
    setRegenerating(true)
    try { await regenerate() } catch (error) { setPollError(message(error)) }
    finally { setRegenerating(false) }
  }
  const commands: { mode: Mode; label: string; raw: string }[] = []
  const dockerRejoin = os === 'linux' && dockerWorker(node)
  if (rejoin) commands.push(dockerRejoin
    ? { mode: 'rejoin', label: '原容器重新接入', raw: dockerJoin(info, 'rejoin') }
    : { mode: 'rejoin', label: '原目录重新接入', raw: rejoin })
  if (!info.rejoinOnly) {
    if (foreground) commands.push({ mode: 'background', label: '后台守护', raw: install })
    commands.push({ mode: 'foreground', label: '前台调试', raw: foreground || install })
    if (os === 'linux' && info.master && info.token) commands.push({ mode: 'docker', label: 'Docker', raw: dockerJoin(info, dockerMode) })
  }
  const { mode, raw } = commands.find((item) => item.mode === selected) || commands[0]
  const docker = mode === 'docker' || (mode === 'rejoin' && dockerRejoin)
  const quick = os === 'linux' && mode !== 'rejoin' && mode !== 'docker'
    ? mode === 'foreground' ? info.linux_foreground_quick_command : info.linux_quick_command
    : undefined
  const command = quick && format === 'quick' ? quick : raw
  const platform = os === 'linux' ? platforms[0] : platforms[1]
  const highlighted = useMemo(
    () => hljs.highlight(command, { language: platform.language, ignoreIllegals: true }).value,
    [command, platform.language],
  )
  const group = useId(),
    panel = group + '-command'
  function downloadScript() {
    const url = URL.createObjectURL(new Blob([raw], { type: 'application/x-shellscript' }))
    const link = document.createElement('a')
    link.href = url
    link.download = 'super-ngp-' + mode + '.sh'
    link.click()
    window.setTimeout(() => URL.revokeObjectURL(url), 1000)
  }
  function switchTab(e: KeyboardEvent<HTMLButtonElement>) {
    const other = os === 'linux' ? 'windows' : 'linux'
    const keys: Record<string, Platform> = {
      Home: 'linux',
      End: 'windows',
      ArrowLeft: other,
      ArrowRight: other,
    }
    const next = keys[e.key]
    if (next) {
      e.preventDefault()
      setOS(next)
      document.getElementById(group + '-' + next)?.focus()
    }
  }
  return (
    <Modal
      title={(info.rejoinOnly ? '重新接入 ' : '接入 ') + info.name}
      visible
      maskClosable={false}
      onCancel={close}
      footer={
        <Button type="primary" onClick={close}>
          完成
        </Button>
      }
      style={{ width: 780, maxWidth: 'calc(100vw - 24px)' }}
    >
      <div className="join-command">
        <Steps size="small" current={liveNode ? 3 : 2}>
          <Steps.Step title="命名" />
          <Steps.Step title="复制命令" />
          <Steps.Step title={liveNode ? '已上线' : '等待上线'} status={liveNode ? 'finish' : 'wait'} />
        </Steps>
        <div role="tablist" aria-label="目标操作系统" className="join-platforms">
          {platforms.map((p) => (
            <button
              key={p.id}
              role="tab"
              type="button"
              id={group + '-' + p.id}
              aria-selected={p.id === os}
              aria-controls={panel}
              tabIndex={p.id === os ? 0 : -1}
              onClick={() => setOS(p.id)}
              onKeyDown={switchTab}
            >
              {p.label}
            </button>
          ))}
        </div>
        <div role="tabpanel" id={panel} aria-labelledby={group + '-' + os} className="stack">
          {commands.length > 1 && <div className="join-mode">
            <span>{rejoin ? '接入方式' : '运行方式'}</span>
            <Segments
              value={mode}
              onChange={setSelected}
              items={commands.map((c) => [c.mode, c.label])}
            />
          </div>}
          {rejoin && !info.rejoinOnly && mode !== 'rejoin' && (
            <p className="hint">在新机器或全新目录安装并接管此节点身份。</p>
          )}
          {mode === 'docker' && <>
            <Segments value={dockerMode} onChange={setDockerMode} items={[['run', 'Docker Run'], ['compose', 'Docker Compose']]} />
            <p className="hint">在 Linux 的独立空目录中执行。容器使用宿主机网络，数据保存在 ./worker-data。{dockerMode === 'compose' && '将生成 compose.worker.yaml。'}注册成功后自动删除令牌文件。</p>
          </>}
          {mode === 'rejoin' && docker && <p className="hint">在原部署目录执行。写入新令牌后重启容器，Nginx 会短暂中断。</p>}
          {!docker && <p className="hint">
            {instructions(os, mode)}
            {os === 'linux' && mode !== 'rejoin' && ' Rocky、CentOS 等系统缺少 Nginx 时，会按本机架构安装。请使用 root 或具备免交互 sudo 的账户。'}
            {mode === 'background' && ' 收到首次心跳后，终端会提示安装完成。'}
          </p>}
          {info.rejoinOnly && <p className="hint">机器重新上线后，可发布当前草稿，更新解除期间变更的配置和证书。</p>}
          {os === 'linux' && mode === 'rejoin' && !dockerRejoin && (
            <p className="hint">
              数据目录被占用时，先查 <code>systemctl show super-ngp-worker.service -p KillMode</code>。
              用户级安装在 <code>systemctl</code> 后加 <code>--user</code>。确认 <code>KillMode=process</code> 后，
              对同一个服务执行 <code>stop</code>，运行下方命令，再执行 <code>start</code>。
            </p>
          )}
          {quick && <Segments value={format} onChange={setFormat} items={[['quick', '一键执行'], ['script', '完整脚本']]} />}
          {command ? <KVCode label={platform.label + ' 命令'} value={command}>
            <code className="join-highlight" dangerouslySetInnerHTML={{ __html: highlighted }} />
          </KVCode> : <ErrorBox error="远程 Docker 接入请先为 Master 配置可访问的 HTTPS 地址，再生成接入命令。" />}
          {os === 'linux' && command && <div className="actions">
            <Button size="small" onClick={downloadScript}>下载 Bash 脚本</Button>
            <small className="hint">可直接用 Bash 执行下载的文件。文件包含一次性接入令牌。</small>
          </div>}
          {!info.rejoinOnly && !docker && packages.length > 0 && (
            <section className="form-block">
              <h3>Nginx 安装包</h3>
              <p className="hint">
                {os === 'linux'
                  ? '新接入的 Linux 机器优先从 HTTPS Master 下载对应架构的最新标准包。没有标准包时会查找本机 Nginx。'
                  : '优先使用本机已有的 Nginx，缺少时从 HTTPS Master 下载匹配的安装包。'}
              </p>
              <div className="actions gap-top">
                {packages.map(({ file, label }) => (
                  <a
                    key={file}
                    className="link-button"
                    href={'/api/bootstrap/nginx/' + file}
                    download={file}
                  >
                    {label}
                  </a>
                ))}
              </div>
            </section>
          )}
          <p className="hint">
            接入令牌仅可使用一次，有效期 {info.expiresInHours} 小时。
            {expiresIn !== undefined && !liveNode && (expiresIn > 0 ? ` 剩余 ${Math.ceil(expiresIn / 60)} 分钟。` : ' 令牌已过期。')}
          </p>
          <ErrorBox error={pollError} />
          <div className="actions">
            {pollError && <Button size="mini" onClick={() => setGeneration((n) => n + 1)}>重新检查</Button>}
            {expiresIn === 0 && regenerate && <Button type="primary" size="mini" loading={regenerating} onClick={() => void reissue()}>重新生成</Button>}
          </div>
          <div className={'join-live' + (liveNode?.status === 'online' ? ' online' : '')}>
            <span>
              {liveNode?.status === 'online'
                ? `✓ ${liveNode.name} 已上线（${[liveNode.os, liveNode.arch].filter(Boolean).join('/') || '未知平台'}${liveNode.nginxVersion ? ' · Nginx ' + liveNode.nginxVersion : ''}）`
                : `正在等待目标机器执行命令并回报首次心跳 · 已等待 ${elapsed} 秒`}
            </span>
            {liveNode?.status === 'online' && (
              <Button
                size="mini"
                type="primary"
                onClick={() => {
                  close()
                  location.hash = '#services'
                }}
              >
                去配置服务 →
              </Button>
            )}
          </div>
        </div>
      </div>
    </Modal>
  )
}
