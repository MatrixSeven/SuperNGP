import { useEffect, useState } from 'react'
import { Button } from '@arco-design/web-react'
import { ident, message, request, time, useResource } from './api'
import { bytes, type NodeRow, type Release } from './models'
import { availableNginxUpgrade, compareVersion, matchesWorker, nginxChannel, nodeRecovering } from './release-version'
import { Chip, Details, ErrorBox, Panel, Refresh, Sheet } from './ui'
import { nginxUpgradeActive } from './worker-upgrade'

const statusText = {
  pending: '已下发 · 等待机器回报', downloading: '正在下载与校验', switching: '正在检测与切换',
  applied: '已切换', failed: '切换失败',
}

export function NginxStatus({ node }: { node: NodeRow }) {
  const status = node.nginxUpgrade?.status
  return status && <Chip tone={status === 'failed' ? 'bad' : status === 'applied' ? 'good' : 'blue'}>
    {statusText[status]}
  </Chip>
}

type Machines = ReturnType<typeof useResource<NodeRow[]>>

function nginxBlocked(node: NodeRow) {
  return node.os !== 'linux' ? '当前仅支持 Linux 机器切换 Nginx。'
    : node.status !== 'online' ? '机器在线后才能切换 Nginx。'
    : !node.capabilities?.includes('nginx-upgrade') ? '请先升级这台机器的接入程序，再切换 Nginx。'
    : nodeRecovering(node) || node.detachPending ? '请等待机器恢复或解除管理任务完成。'
    : node.appliedRevision !== node.desiredRevision ? '请等待机器配置同步完成。'
    : ['pending', 'downloading', 'staged'].includes(node.upgradeStatus || '') ? '请等待接入程序升级完成。' : ''
}

export function useNginxUpgrades(machines: Machines, enabled = true) {
  const [selected, setSelected] = useState<{ id: string; target?: string }>()
  const catalog = useResource((signal) => enabled ? request<Release[]>('/nginx/releases', 'GET', undefined, signal)
    : Promise.resolve([]), [enabled])
  const node = machines.data?.find((n) => n.id === selected?.id)
  const next = (n: NodeRow) => {
    if (machines.error || catalog.error || nginxUpgradeActive(n) || nginxBlocked(n)) return
    return availableNginxUpgrade(catalog.data || [], n)
  }
  return {
    catalog, next,
    open: (id: string, target?: string) => setSelected({ id, target }),
    dialog: node && <NginxUpgradeDialog key={node.id} node={node} machines={machines} catalog={catalog}
      initial={selected?.target} close={() => setSelected(undefined)} />,
  }
}

export function NginxVersion({ node, upgrades, compact = false }: {
  node: NodeRow; upgrades: ReturnType<typeof useNginxUpgrades>; compact?: boolean
}) {
  const task = node.nginxUpgrade
  const next = upgrades.next(node)
  const status = task && task.status !== 'applied' ? task.status : undefined
  const channel = nginxChannel(node.nginxVersion)
  const openResty = node.nginxVersion?.startsWith('openresty/')
  const version = node.nginxVersion?.replace(/^(nginx|openresty)\//, '') || '—'
  const canOpen = node.os === 'linux' && node.status !== 'retired' && !node.detachPending
  const label = status ? { pending: '已下发', downloading: '下载中', switching: '切换中', failed: '切换失败' }[status]
    : !compact ? next ? (openResty ? '升级 OpenResty' : '升级 Nginx') : '管理版本'
    : next ? '升至 ' + next.version.replace(/^openresty-/, '') : openResty ? 'OpenResty' : channel
  const hint = openResty && !status ? node.nginxVersion! + (next ? ' → ' + next.version : '') : status ? (task?.error || statusText[status]) + ' · 目标 ' + task?.version
    : next ? channel + ' · 可升级至 ' + next.version : '查看 Nginx 版本和可用安装包'
  return <>
    <div className="nginx-version mono" title={node.nginxVersion}>{version}
      {!compact && <small className="hint"> {openResty ? 'OpenResty' : channel}</small>}
    </div>
    {canOpen && label ? <button type="button" className={'nginx-action ' + (status || (next || !compact ? 'available' : ''))}
      title={hint} onClick={() => upgrades.open(node.id, compact && !status ? next?.id : undefined)}>{label}</button>
      : channel && <small className="subline">{channel}</small>}
  </>
}

export async function scheduleNginx(machines: Machines, node: NodeRow, target: { releaseId: string } | { rollback: true }) {
  const updated = await request<NodeRow>('/nodes/' + ident(node.id) + '/nginx-update', 'POST', target)
  machines.setData((rows) => rows?.map((row) => row.id === updated.id ? { ...updated, metrics: row.metrics } : row))
}

export function NginxImpact({ rollback = false }: { rollback?: boolean }) {
  return <p className="note upgrade-impact">
    先用目标程序检查现有配置，通过后再切换 Nginx 主进程。切换期间新连接可能短暂受影响，建议在低峰期操作。
    {!rollback && '标准包在 root 启动且未指定运行用户时使用 nobody，请确认它有权访问站点文件和上游套接字。'}
  </p>
}

function NginxUpgradeDialog({ node, machines, catalog, initial, close }: {
  node: NodeRow
  machines: Machines
  catalog: ReturnType<typeof useResource<Release[]>>
  initial?: string
  close: () => void
}) {
  const [chosen, choose] = useState(initial || '')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const task = node.nginxUpgrade
  const active = nginxUpgradeActive(node)
  const blocked = nginxBlocked(node)
  const ready = !active && !blocked
  const releases = (catalog.error ? [] : catalog.data || []).filter((r) => matchesWorker(r, node))
  const channel = nginxChannel(node.nginxVersion)
  const release = releases.find((r) => r.id === chosen && r.id !== node.nginxReleaseId)
  const rollback = chosen === 'previous' && !!node.nginxPreviousVersion
  const { reload, refreshing } = machines
  useEffect(() => {
    if (!active || refreshing) return
    const timer = window.setTimeout(() => { if (!document.hidden) reload() }, 2500)
    return () => window.clearTimeout(timer)
  }, [active, refreshing, reload])

  async function submit() {
    if (busy || !ready || (!rollback && !release)) return
    setBusy(true)
    setError('')
    try {
      await scheduleNginx(machines, node, rollback ? { rollback: true } : { releaseId: release!.id })
      choose('')
      reload()
    } catch (e) { setError(message(e)) }
    finally { setBusy(false) }
  }

  return <Sheet title={'Nginx 升级 · ' + node.name} close={close}>
    <Panel title="运行信息" tools={<Refresh click={() => { reload(); catalog.reload() }} loading={machines.refreshing || catalog.refreshing} />}>
      <Details items={[
        ['当前 Nginx', <strong>{node.nginxVersion || '尚未上报'} {channel}</strong>],
        ['平台', node.os + ' / ' + node.arch],
        ['最近心跳', time(node.lastSeen)],
        ['四层转发', ['tcp', 'udp'].filter((p) => node.capabilities?.includes('stream-' + p)).join(' / ').toUpperCase() || '未检测到'],
      ]} />
      {task && <div className="actions" role="status">
        <NginxStatus node={node} />
        <span>{task.rollback ? '切回 ' : '目标 '}{task.version}</span>
      </div>}
      <ErrorBox error={task?.error} />
      <ErrorBox error={machines.error} />
      {active && <p className="hint">{node.status === 'online' ? '等待机器确认实际运行版本，可关闭此窗口。' : '机器暂时离线，等待重连后回报。'}</p>}
      {!active && blocked && <p className="note">{blocked}</p>}
    </Panel>
    {ready && <Panel title="选择 Nginx 版本">
      <ErrorBox error={catalog.error} />
      {catalog.loading && <p className="hint">正在读取版本包…</p>}
      {!catalog.error && !catalog.loading && !releases.length &&
        <p className="hint">暂无匹配的版本包。可在「机器管理 → 版本与升级」检查并下载 OpenResty，或在 Master 上准备原生 Nginx 包。</p>}
      {!!releases.length && channel && !availableNginxUpgrade(releases, node) &&
        <p className="hint">Master 暂无适用于这台机器的更新{channel}安装包。</p>}
      <div className="upgrade-choice-list">
        {releases.map((item) => {
          const current = item.id === node.nginxReleaseId
          const family = item.version.replace(/^openresty-/, '')
          const core = family !== item.version ? family.split('.').slice(0, 3).join('.') : ''
          const unsupported = !!core && !node.capabilities?.includes('openresty-upgrade')
          const lower = node.nginxVersion?.startsWith('nginx/') && compareVersion(item.version, node.nginxVersion.slice(6)) === -1
          return <label key={item.id} className={'upgrade-choice' + (release === item ? ' selected' : '')}>
            <input type="radio" name="nginx-target" disabled={busy || current || unsupported} checked={release === item} onChange={() => choose(item.id)} />
            <b>{core ? 'OpenResty ' + family + ' · Nginx 内核 ' + core : 'Nginx ' + item.version + ' · ' + nginxChannel(item.version)}
              {core && <small className="subline">{unsupported ? '请先升级接入程序' : '官方 EL9 包 · 自动临时封禁和解封无需热加载'}</small>} {lower && <Chip tone="warn">降级</Chip>}<small className="subline mono" title={item.sha256}>SHA-256 {item.sha256.slice(0, 12)}</small></b>
            {current ? <Chip tone="good">当前运行</Chip> : <small>{bytes(item.size)}</small>}
          </label>
        })}
        {node.nginxPreviousVersion && <label className={'upgrade-choice' + (rollback ? ' selected' : '')}>
          <input type="radio" name="nginx-target" disabled={busy} checked={rollback} onChange={() => choose('previous')} />
          <b>切回上一版 · {node.nginxPreviousVersion}</b>
          <Chip tone="warn">本机保留</Chip>
        </label>}
      </div>
      {(node.nginxPreviousVersion || releases.some((r) => r.id !== node.nginxReleaseId)) && <>
        {release?.version.startsWith('openresty-') && <p className="note">OpenResty 独立发布，内核安全更新可能晚于原生 Nginx。请核对所选版本和系统依赖。</p>}
        <NginxImpact rollback={rollback} />
        <ErrorBox error={error} />
        <Button type="primary" status={rollback ? 'warning' : undefined} disabled={!release && !rollback} loading={busy} onClick={submit}>
          {rollback ? '确认切回上一版' : '确认切换 Nginx'}
        </Button>
      </>}
    </Panel>}
  </Sheet>
}
