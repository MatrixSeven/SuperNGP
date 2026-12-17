import { useEffect, useState } from 'react'
import { Button } from '@arco-design/web-react'
import { ident, message, request, time, useResource } from './api'
import { bytes, type NodeRow, type Release } from './models'
import { matchesWorker, nodeRecovering } from './release-version'
import { Chip, Details, ErrorBox, Panel, Refresh, Sheet } from './ui'
import { nginxUpgradeActive, upgradeActive } from './worker-upgrade'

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

export function NginxUpgradeDialog({ node, machines, close }: {
  node: NodeRow
  machines: ReturnType<typeof useResource<NodeRow[]>>
  close: () => void
}) {
  const [chosen, choose] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const task = node.nginxUpgrade
  const active = nginxUpgradeActive(node)
  const blocked = node.os !== 'linux' ? '当前仅支持 Linux 机器切换 Nginx。'
    : node.status !== 'online' ? '机器在线后才能切换 Nginx。'
    : !node.capabilities?.includes('nginx-upgrade') ? '请先升级这台机器的接入程序，再切换 Nginx。'
    : nodeRecovering(node) || node.detachPending ? '请等待机器恢复或解除管理任务完成。'
    : node.appliedRevision !== node.desiredRevision ? '请等待机器配置同步完成。'
    : upgradeActive(node) ? '请等待接入程序升级完成。' : ''
  const ready = !active && !blocked
  const catalog = useResource((signal) => ready ? request<Release[]>('/nginx/releases', 'GET', undefined, signal)
    : Promise.resolve([]), [ready])
  const releases = (catalog.data || []).filter((r) => matchesWorker(r, node))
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
      const updated = await request<NodeRow>('/nodes/' + ident(node.id) + '/nginx-update', 'POST',
        rollback ? { rollback: true } : { releaseId: release!.id })
      machines.setData((rows) => rows?.map((row) => row.id === updated.id ? { ...updated, metrics: row.metrics } : row))
      choose('')
      reload()
    } catch (e) { setError(message(e)) }
    finally { setBusy(false) }
  }

  return <Sheet title={'Nginx 升级 · ' + node.name} close={close}>
    <Panel title="运行信息" tools={<Refresh click={() => { reload(); catalog.reload() }} loading={machines.refreshing || catalog.refreshing} />}>
      <Details items={[
        ['当前 Nginx', <strong>{node.nginxVersion || '尚未上报'}</strong>],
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
        <p className="hint">暂无匹配的版本包。请用 scripts/package-nginx.sh 准备对应平台的包，放入 Master 安装包目录下的 nginx 子目录。</p>}
      <div className="upgrade-choice-list">
        {releases.map((item) => {
          const current = item.id === node.nginxReleaseId
          return <label key={item.id} className={'upgrade-choice' + (release === item ? ' selected' : '')}>
            <input type="radio" name="nginx-target" disabled={busy || current} checked={release === item} onChange={() => choose(item.id)} />
            <b>Nginx {item.version}<small className="subline mono" title={item.sha256}>SHA-256 {item.sha256.slice(0, 12)}</small></b>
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
        <p className="note upgrade-impact">
          先用目标程序检查现有配置，通过后再切换 Nginx 主进程。切换期间新连接可能短暂受影响，建议在低峰期操作。
          {!rollback && '标准包在 root 启动且未指定运行用户时使用 nobody，请确认它有权访问站点文件和上游套接字。'}
        </p>
        <ErrorBox error={error} />
        <Button type="primary" status={rollback ? 'warning' : undefined} disabled={!release && !rollback} loading={busy} onClick={submit}>
          {rollback ? '确认切回上一版' : '确认切换 Nginx'}
        </Button>
      </>}
    </Panel>}
  </Sheet>
}
