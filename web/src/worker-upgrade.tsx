import { useEffect, useState } from 'react'
import { Button, Message, Popconfirm } from '@arco-design/web-react'
import { IconArrowRight } from '@arco-design/web-react/icon'
import { ident, message, request, time, useResource } from './api'
import { bytes } from './models'
import type { NodeRow, Release } from './models'
import { Chip, Details, ErrorBox, Panel, Refresh, Sheet } from './ui'

import { availableUpgrade, compareVersion, displayVersion, matchesWorker, nodeRecovering, normalizeVersion } from './release-version'
export { matchesWorker } from './release-version'

function upgradeState(node: NodeRow) {
  const target = normalizeVersion(node.expectedVersion || '')
  const status = node.upgradeStatus
  if (target && target === normalizeVersion(node.version) &&
    (status === 'pending' || status === 'downloading' || status === 'staged')) return 'current'
  return status
}

export const upgradeActive = (node: NodeRow) => {
  const status = upgradeState(node)
  return status === 'pending' || status === 'downloading' || status === 'staged'
}

export const hasUpgradePlatform = (node: NodeRow) =>
  node.status !== 'retired' && !nodeRecovering(node) && !!node.os && !!node.arch

export const scheduleUpgrade = (node: NodeRow, release: Release) =>
  request<NodeRow>('/nodes/' + ident(node.id) + '/update', 'POST', { release_id: release.id })

export function UpgradeStatus({ node }: { node: NodeRow }) {
  switch (upgradeState(node)) {
    case 'applied': return <Chip tone="good">已升级</Chip>
    case 'current': return <Chip tone="good">已是目标版本</Chip>
    case 'failed': return <Chip tone="bad">升级失败</Chip>
    case 'staged': return <Chip tone="blue">等待新版启动回报</Chip>
    case 'downloading': return <Chip tone="blue">{node.status === 'online' ? '正在下载与校验' : '连接中断 · 等待恢复'}</Chip>
    case 'pending': return <Chip tone="warn">{node.status === 'online' ? '已下发 · 等待回报' : '等待机器上线'}</Chip>
    default: return <Chip>暂无任务</Chip>
  }
}

export function UpgradeImpact() {
  return <p className="note upgrade-impact">升级会切换接入进程。健康的 Nginx 会继续用当前配置处理流量。日志、指标和配置操作要等机器恢复连接。</p>
}

export function WorkerUpgradeDialog({ node, track, close, saved, manage }: {
  node: NodeRow
  track: boolean
  close: () => void
  saved: () => void
  manage: () => void
}) {
  const [tracking, setTracking] = useState(track || upgradeActive(node))
  const [chosen, setChosen] = useState<string>()
  const [result, setResult] = useState<NodeRow>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [settled, setSettled] = useState(false)
  const live = useResource((signal) => tracking ? request<NodeRow>('/nodes/' + ident(node.id), 'GET', undefined, signal)
    : Promise.resolve(undefined), [node.id, tracking, result?.upgradeAttempt], tracking && !settled ? 2000 : 0)
  const releases = useResource((signal) => tracking
    ? Promise.resolve(undefined)
    : request<Release[]>('/releases', 'GET', undefined, signal), [tracking])
  const current = (tracking && live.data) || result || node
  const transfer = current.upgradeTransfer
  useEffect(() => {
    if (tracking && live.data) setSettled(!upgradeActive(live.data))
  }, [tracking, live.data])
  const options = (releases.data || []).filter((release) => matchesWorker(release, current) &&
    normalizeVersion(release.version) !== normalizeVersion(current.version))
    .sort((a, b) => compareVersion(b.version, a.version) ?? 0)
  const recommended = availableUpgrade(options, current)
  const release = chosen !== undefined ? options.find((option) => option.id === chosen) : recommended
  const direction = release ? compareVersion(release.version, current.version) : undefined
  const disabled = !release || busy || upgradeActive(current) || !hasUpgradePlatform(current)
  async function chooseAgain() {
    if (busy) return
    setBusy(true)
    setError('')
    try {
      const latest = await request<NodeRow>('/nodes/' + ident(node.id))
      setResult(latest)
      if (upgradeActive(latest) || !hasUpgradePlatform(latest)) {
        live.reload()
        return
      }
      setChosen(latest.upgradeStatus === 'failed' ? latest.releaseId : undefined)
      setTracking(false)
    } catch (err) { setError(message(err)) }
    finally { setBusy(false) }
  }
  async function submit() {
    if (disabled || !release) return
    setBusy(true)
    setError('')
    try {
      setResult(await scheduleUpgrade(current, release))
      setSettled(false)
      saved()
      setTracking(true)
      Message.success('任务已下发，等待机器回报')
    } catch (err) { setError(message(err)) }
    finally { setBusy(false) }
  }
  return <Sheet title={'接入程序版本 · ' + node.name} close={close}>
  {tracking ? (
      <>
        <Panel title="任务状态" tools={<><UpgradeStatus node={current} /><Refresh click={() => { live.reload(); saved() }} /></>}>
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
          {result && current.upgradeAttempt !== result.upgradeAttempt &&
            <p className="note">机器任务已变更，当前显示最新任务。</p>}
          <ErrorBox error={error || live.error || current.upgradeError} />
          {upgradeActive(current) && (
            <p className="hint">{current.status === 'offline'
              ? '任务已保存，机器重连后会继续。不必重复下发。'
              : '下载期间机器继续发心跳。完成校验和正在执行的 HTTP-01 签发后切换，收到新版回报后标记为已升级。'}</p>
          )}
          {!upgradeActive(current) && hasUpgradePlatform(current) && (
            <Button loading={busy} onClick={chooseAgain}>
              {current.upgradeStatus === 'failed' ? '重试或改选版本' : '选择其他版本'}
            </Button>
          )}
        </Panel>
        <UpgradeImpact />
      </>
  ) : (
    <Panel>
      <ErrorBox error={error} />
      <div className="upgrade-version-pair">
        <div>
          <small>当前版本</small>
          <strong>{current.version || '尚未上报'}</strong>
        </div>
        <IconArrowRight aria-hidden="true" />
        <div>
          <small>目标版本</small>
          <strong>{release ? displayVersion(release.version) : '待选择'}</strong>
        </div>
      </div>
      <ErrorBox error={releases.error} />
      {!!options.length && (
        <fieldset className="upgrade-choices">
          <legend>可选版本 <span>{current.os} / {current.arch}</span></legend>
          <div className="upgrade-choice-list">
            {options.map((option) => (
              <label key={option.id} className={'upgrade-choice' + (release?.id === option.id ? ' selected' : '')}>
                <input type="radio" name="worker-target-release" checked={release?.id === option.id}
                  onChange={() => setChosen(option.id)} />
                <b>{displayVersion(option.version)}</b>
                <Chip tone={(compareVersion(option.version, current.version) ?? 0) < 0 ? 'warn' : 'blue'}>
                  {compareVersion(option.version, current.version) === 1 ? '升级 ↑' : compareVersion(option.version, current.version) === -1 ? '回退 ↓' : '切换版本'}
                </Chip>
                <small>{bytes(option.size)}</small>
              </label>
            ))}
          </div>
        </fieldset>
      )}
      <p className="hint">匹配到基线时优先下载差分包，其他情况使用完整包。</p>
      {!options.length && releases.loading && <p className="hint">正在读取版本包…</p>}
      {current.status !== 'online' && <p className="hint">机器当前离线，重连后开始处理此任务。</p>}
      {!options.length && !releases.loading && (
        <div className="actions">
          <span className="hint">没有可切换的兼容版本。</span>
          <Button size="small" onClick={manage}>管理版本包</Button>
        </div>
      )}
      <UpgradeImpact />
      <div className="actions">
        {direction === -1
          ? <Popconfirm title={'确认回退到 ' + displayVersion(release!.version) + '？'} onOk={submit}>
              <Button status="warning" disabled={disabled} loading={busy}>确认回退</Button>
            </Popconfirm>
          : <Button type="primary" disabled={disabled} loading={busy} onClick={submit}>
              {current.status === 'online' ? '确认下发' : '确认排队'}
            </Button>}
      </div>
    </Panel>
  )}
  </Sheet>
}
