import { useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { IconArrowRight } from '@arco-design/web-react/icon'
import { ident, request, time, useResource } from './api'
import { bytes } from './models'
import type { NodeRow, Release } from './models'
import { Chip, Details, ErrorBox, FormDialog, Panel, Refresh, Sheet } from './ui'

export const matchesWorker = (release: Release, node: NodeRow) =>
  release.os === node.os && release.arch === node.arch

export const upgradeActive = (node: NodeRow) =>
  node.upgradeStatus === 'pending' || node.upgradeStatus === 'downloading' || node.upgradeStatus === 'staged'

export const hasUpgradePlatform = (node: NodeRow) =>
  node.status !== 'retired' && !!node.os && !!node.arch

export const scheduleUpgrade = (node: NodeRow, release: Release) =>
  request<NodeRow>('/nodes/' + ident(node.id) + '/update', 'POST', { release_id: release.id })

export function UpgradeStatus({ node }: { node: NodeRow }) {
  switch (node.upgradeStatus) {
    case 'applied': return <Chip tone="good">已升级</Chip>
    case 'current': return <Chip tone="good">已是目标版本</Chip>
    case 'failed': return <Chip tone="bad">升级失败</Chip>
    case 'staged': return <Chip tone="blue">等待新版启动回报</Chip>
    case 'downloading': return <Chip tone="blue">{node.status === 'online' ? '正在下载与校验' : '连接中断 · 等待恢复'}</Chip>
    case 'pending': return <Chip tone="warn">{node.status === 'online' ? '已下发 · 等待回报' : '等待 Worker 上线'}</Chip>
    default: return <Chip>暂无任务</Chip>
  }
}

export function UpgradeImpact() {
  return <p className="note upgrade-impact">升级会切换 Worker 进程。健康的 Nginx 会继续用当前配置处理流量。日志、指标和配置操作要等 Worker 恢复连接。</p>
}

export function WorkerUpgradeDialog({ node, track, close, saved, manage }: {
  node: NodeRow
  track: boolean
  close: () => void
  saved: () => void
  manage: () => void
}) {
  const [tracking, setTracking] = useState(track || upgradeActive(node))
  const [chosen, setChosen] = useState(node.upgradeStatus === 'failed' ? node.releaseId || '' : '')
  const [pending, setPending] = useState<{ before?: string; result: NodeRow }>()
  const releases = useResource((signal) => tracking
    ? Promise.resolve([])
    : request<Release[]>('/releases', 'GET', undefined, signal), [tracking])
  const current = pending && node.upgradeAttempt === pending.before ? pending.result : node
  const options = (releases.data || []).filter((release) => matchesWorker(release, current) && release.version !== current.version)
    .sort((a, b) => b.version.localeCompare(a.version, undefined, { numeric: true }))
  const release = options.find((option) => option.id === chosen)

  if (tracking) {
    const transfer = current.upgradeTransfer
    return (
      <Sheet title={'升级回报 · ' + node.name} close={close}>
        <Panel title="任务状态" tools={<><UpgradeStatus node={current} /><Refresh click={saved} /></>}>
          <Details items={[
            ['最近运行版本', current.version || '尚未上报'],
            ['任务目标版本', current.expectedVersion || '—'],
            ...(transfer ? [[
              '升级包',
              transfer.mode === 'delta'
                ? '差分包 ' + bytes(transfer.deltaBytes) + ' · 还原为 ' + bytes(transfer.fullBytes)
                : transfer.fallback ? '差分回退到完整包' : '完整包',
            ] as [string, string]] : []),
            ['Nginx', current.nginxVersion || '尚未上报'],
            ['最近心跳', time(current.lastSeen)],
          ]} />
          <ErrorBox error={current.upgradeError} />
          {upgradeActive(current) && (
            <p className="hint">{current.status === 'offline'
              ? '任务已保存，Worker 重连后会继续。不必重复下发。'
              : '下载期间 Worker 继续发心跳。完成校验和正在执行的 HTTP-01 签发后切换，收到新版回报后标记为已升级。'}</p>
          )}
          {!upgradeActive(current) && hasUpgradePlatform(current) && (
            <Button onClick={() => {
              setChosen(current.upgradeStatus === 'failed' ? current.releaseId || '' : '')
              setTracking(false)
            }}>
              {current.upgradeStatus === 'failed' ? '重试或改选版本' : '选择其他版本'}
            </Button>
          )}
        </Panel>
        <UpgradeImpact />
      </Sheet>
    )
  }

  return (
    <FormDialog
      title={'升级 Worker · ' + node.name}
      close={close}
      ok={node.status === 'online' ? '确认下发' : '确认排队'}
      disabled={!release || upgradeActive(node) || !hasUpgradePlatform(node)}
      submit={async () => {
        if (!release) return
        const result = await scheduleUpgrade(node, release)
        setPending({ before: node.upgradeAttempt, result })
        saved()
        setTracking(true)
        Message.success('升级任务已保存，等待 Worker 回报')
      }}
    >
      <div className="upgrade-version-pair">
        <div>
          <small>当前版本</small>
          <strong>{node.version || '尚未上报'}</strong>
        </div>
        <IconArrowRight aria-hidden="true" />
        <div>
          <small>目标版本</small>
          <strong>{release?.version || '待选择'}</strong>
        </div>
      </div>
      <ErrorBox error={releases.error} />
      {!!options.length && (
        <fieldset className="upgrade-choices">
          <legend>可选版本 <span>{node.os} / {node.arch}</span></legend>
          <div className="upgrade-choice-list">
            {options.map((option) => (
              <label key={option.id} className={'upgrade-choice' + (chosen === option.id ? ' selected' : '')}>
                <input type="radio" name="worker-target-release" checked={chosen === option.id}
                  onChange={() => setChosen(option.id)} />
                <b>{option.version}</b>
                <small>{bytes(option.size)}</small>
              </label>
            ))}
          </div>
        </fieldset>
      )}
      <p className="hint">匹配到基线时优先下载差分包，其他情况使用完整包。</p>
      {!options.length && releases.loading && <p className="hint">正在读取版本包…</p>}
      {node.status !== 'online' && <p className="hint">Worker 当前离线，重连后开始处理此任务。</p>}
      {!options.length && !releases.loading && (
        <div className="actions">
          <span className="hint">没有可切换的兼容版本。</span>
          <Button size="small" onClick={manage}>管理版本包</Button>
        </div>
      )}
      <UpgradeImpact />
    </FormDialog>
  )
}
