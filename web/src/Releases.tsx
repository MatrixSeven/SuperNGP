import { useEffect, useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { IconUpload } from '@arco-design/web-react/icon'
import { ident, message, request, time, useResource } from './api'
import { bytes } from './models'
import type { NodeRow, Release } from './models'
import { Chip, Details, ErrorBox, Field, FormDialog, Grid, Heading, LinkButton, Panel, Refresh, RowMenu, Sheet } from './ui'
import { hasUpgradePlatform, nginxUpgradeActive, scheduleUpgrade, upgradeActive, UpgradeImpact, UpgradeStatus, WorkerUpgradeDialog } from './worker-upgrade'
import { NginxImpact, NginxVersion, scheduleNginx, useNginxUpgrades } from './nginx-upgrade'
import { availableUpgrade, compareVersion, displayVersion, dockerWorker, latestCompatible, matchesWorker, normalizeVersion } from './release-version'
import { useHashRoute } from './router'

function Upload({ close, saved }: { close: () => void; saved: () => void }) {
  const [version, setVersion] = useState(''),
    [file, setFile] = useState<File>()
  return (
    <FormDialog
      title="上传 接入程序版本包"
      ok="上传版本包"
      close={close}
      submit={async () => {
        if (!file || file.size > 128 * 1024 * 1024)
          throw Error('请选择不超过 128 MiB 的 接入程序')
        const payload = new FormData()
        payload.append('file', file)
        payload.append('version', version)
        await request('/releases', 'POST', payload)
        saved()
        close()
      }}
    >
      <Field label="版本号">
        <input
          required
          value={version}
          onChange={(e) => setVersion(e.target.value)}
          placeholder="例如 v1.5.13"
        />
      </Field>
      <Field label="接入程序" hint="版本号与二进制 version 输出一致。Master 自动识别系统和架构并签名。">
        <input type="file" required onChange={(e) => setFile(e.target.files?.[0])} />
      </Field>
    </FormDialog>
  )
}
type UpgradeTarget = { node: NodeRow; release: Release }

export function newerUpgradeTargets(releases: Release[], nodes: NodeRow[]): UpgradeTarget[] {
  return nodes.flatMap((node) => {
    const release = availableUpgrade(releases, node)
    return release && hasUpgradePlatform(node) && !upgradeActive(node) ? [{ node, release }] : []
  })
}

export function NginxQuickUpgrade({ nodes, upgrades, machines }: {
  nodes: NodeRow[]; upgrades: ReturnType<typeof useNginxUpgrades>; machines: ReturnType<typeof useResource<NodeRow[]>>
}) {
  const [open, setOpen] = useState(false)
  const targets = nodes.flatMap((node) => {
    const release = upgrades.next(node)
    return release ? [{ node, release }] : []
  })
  const hint = targets.length ? '升级当前范围内有同渠道新包的在线机器' : '当前范围内暂无可升级的机器。请检查在线状态和同渠道安装包。'
  return <>
    <span title={hint}><Button disabled={!targets.length} loading={upgrades.catalog.loading} onClick={() => setOpen(true)}>
      一键升级 Nginx ({targets.length})
    </Button></span>
    {open && <BatchRollout targets={targets} preselect nginx={machines} close={() => setOpen(false)} saved={machines.reload} />}
  </>
}

export function BatchRollout({ targets, preselect, close, saved, nginx }: {
  nginx?: ReturnType<typeof useResource<NodeRow[]>>
  targets: UpgradeTarget[]; preselect: boolean; close: () => void; saved: () => void
}) {
  const [ids, setIds] = useState(() => preselect ? targets.map(({ node }) => node.id) : [])
  const [sending, setSending] = useState(false)
  const [completed, setCompleted] = useState<string[]>([])
  const pending = targets.filter(({ node }) => ids.includes(node.id) && !completed.includes(node.id))
  const rollback = !nginx && pending.some(({ node, release }) => compareVersion(release.version, node.version) === -1)
  const [allowRollback, setAllowRollback] = useState(false)
  return <FormDialog title={nginx ? '一键升级 Nginx' : preselect ? '批量升级接入程序' : '分发版本包'} close={close} changed={nginx ? false : undefined}
    ok={nginx ? '确认升级 Nginx' : '确认下发给 ' + pending.length + ' 台机器'} disabled={!pending.length || rollback && !allowRollback}
    submit={async () => {
      setSending(true)
      const failures: string[] = [], success: string[] = []
      for (const { node, release } of pending) {
        try {
          if (nginx) await scheduleNginx(nginx, node, { releaseId: release.id })
          else await scheduleUpgrade(node, release)
          success.push(node.id)
        } catch (e) { failures.push(node.name + ' · ' + message(e)) }
      }
      setSending(false)
      setCompleted([...completed, ...success])
      saved()
      if (failures.length) throw Error(failures.join('；'))
      Message.success('已向 ' + success.length + (nginx ? ' 台机器下发 Nginx 升级任务，等待机器回报' : ' 台机器下发版本任务'))
      close()
    }}>
    {nginx && <p className="hint">只匹配同架构、同渠道的新包。多台机器可能同时切换。</p>}
    <fieldset className="upgrade-targets" disabled={sending}>
      <legend>目标机器</legend>
      {targets.map(({ node, release }) => <label key={node.id} className="check">
        <input type="checkbox" checked={ids.includes(node.id)} disabled={completed.includes(node.id)}
          onChange={(e) => setIds(e.target.checked ? [...ids, node.id] : ids.filter((id) => id !== node.id))} />
        <span><b>{node.name}</b><small className="subline">
          {nginx ? node.nginxVersion : displayVersion(node.version) || '版本未知'} → {nginx ? release.version : displayVersion(release.version)} · {' '}
          {completed.includes(node.id) ? '已下发' : node.status === 'offline' ? '离线，重连后自动执行' : '在线'}
        </small></span>
      </label>)}
      {!targets.length && <p className="hint">没有可以切换到此版本的机器</p>}
    </fieldset>
    {rollback && <label className="check">
      <input type="checkbox" disabled={sending} checked={allowRollback} onChange={(e) => setAllowRollback(e.target.checked)} />
      我确认将选中的机器回退到旧版
    </label>}
    {nginx ? <NginxImpact /> : <UpgradeImpact />}
  </FormDialog>
}

export default function Releases({ embedded = false }: { embedded?: boolean }) {
  const { params } = useHashRoute()
  const [upload, setUpload] = useState(false)
  const [rollout, setRollout] = useState<{ release?: Release }>()
  const [focus, setFocus] = useState<Release>()
  const [remove, setRemove] = useState<Release>()
  const [selected, setSelected] = useState<{ id: string; track: boolean }>()
  const packages = useResource((signal) => request<Release[]>('/releases', 'GET', undefined, signal), [])
  const workerState = useResource((signal) => request<NodeRow[]>('/nodes?view=summary', 'GET', undefined, signal), [], 8000)
  const nginx = useNginxUpgrades(workerState)
  const reload = () => { packages.reload(); workerState.reload(); nginx.catalog.reload() }
  const releases = packages.data || []
  const nodes = (workerState.data || []).filter((node) => node.status !== 'retired')
  const upgradeTargets = newerUpgradeTargets(releases, nodes)
  const latest = (node: NodeRow) => latestCompatible(releases, node)
  const binaries = nodes.filter((node) => !dockerWorker(node))
  const upToDate = binaries.filter((node) => latest(node) && normalizeVersion(node.version) === normalizeVersion(latest(node)!.version))
  const platforms = [...new Map(releases.map((r) => [r.os + '/' + r.arch, latestCompatible(releases, r)!])).entries()]
  const worker = nodes.find((node) => node.id === selected?.id)
  const nodeFilter = params.get('node')
  const visibleNodes = nodeFilter ? nodes.filter((node) => node.id === nodeFilter) : nodes
  const using = (release: Release) => binaries.filter((node) => (node.releaseId === release.id && node.upgradeStatus !== 'failed')
    || (matchesWorker(release, node) && normalizeVersion(node.version) === normalizeVersion(release.version)))
  const rolloutRelease = rollout?.release
  const targets = rolloutRelease ? nodes.filter((n) => hasUpgradePlatform(n) && !upgradeActive(n) && matchesWorker(rolloutRelease, n)
    && normalizeVersion(n.version) !== normalizeVersion(rolloutRelease.version)).map((node) => ({ node, release: rolloutRelease })) : upgradeTargets
  useEffect(() => {
    if (params.get('view') === 'packages') document.getElementById('release-packages')?.scrollIntoView({ block: 'start' })
  }, [params.get('view')])
  return <>
    {!embedded && <Heading title="版本与升级" />}
    <ErrorBox error={packages.error || workerState.error || nginx.catalog.error} />
    <Panel flush>
      <div className="panel-toolbar release-summary">
        <div>
          <b>接入程序最新包</b>{' '}
          {platforms.length ? platforms.map(([name, r]) => <Chip key={name}>{name} {displayVersion(r.version)}</Chip>) : '—'}
          <small className="subline">{upToDate.length} 台已是最新 · {upgradeTargets.length} 台可升级{nodes.length > binaries.length && ` · ${nodes.length - binaries.length} 台 Docker 单独更新镜像`}</small>
        </div>
        <div className="actions push-right">
          <Refresh click={reload} loading={packages.loading || workerState.loading} />
          <Button icon={<IconUpload />} onClick={() => setUpload(true)}>上传新版本包</Button>
          <NginxQuickUpgrade nodes={visibleNodes} machines={workerState} upgrades={nginx} />
          <Button type="primary" disabled={!upgradeTargets.length} onClick={() => setRollout({})}>
            一键升级接入程序 ({upgradeTargets.length})
          </Button>
        </div>
      </div>
    </Panel>
    <OpenRestyUpdates catalog={nginx.catalog} />
    <Panel title="机器与升级任务" flush>
      {nodeFilter && <div className="panel-toolbar"><a className="link-button" href="#nodes?tab=releases">显示全部机器</a></div>}
      <Grid loading={workerState.loading || packages.loading} rows={visibleNodes} rowKey={(node) => node.id} columns={[
        { title: '机器', cell: (node) => <><b>{node.name}</b><small className="subline">{[node.os, node.arch].filter(Boolean).join(' / ') || '平台未知'}</small></> },
        { title: '接入程序', cell: (node) => displayVersion(node.version) || '—' },
        { title: '接入程序目标', cell: (node) => dockerWorker(node) ? '—' : displayVersion(node.expectedVersion || '') || '—' },
        { title: '接入程序状态', cell: (node) => {
          if (dockerWorker(node)) return <Chip tone="blue">Docker 镜像</Chip>
          const next = upgradeTargets.find((item) => item.node.id === node.id)?.release
          return upgradeActive(node) || node.upgradeStatus === 'failed' ? <UpgradeStatus node={node} />
            : next ? <Chip tone="blue">可升级至 {displayVersion(next.version)}</Chip>
            : upToDate.includes(node) ? <Chip tone="good">已是最新</Chip> : <UpgradeStatus node={node} />
        } },
        { title: 'Nginx 版本', cell: (node) => <NginxVersion node={node} upgrades={nginx} /> },
        { title: '最近心跳', cell: (node) => time(node.lastSeen) },
        { title: '接入程序操作', width: 148, cell: (node) => {
          if (nginxUpgradeActive(node)) return <span className="hint">等待 Nginx 切换</span>
          const open = (track: boolean) => setSelected({ id: node.id, track })
          if (dockerWorker(node)) return <LinkButton onClick={() => open(false)}>镜像升级命令</LinkButton>
          if (!hasUpgradePlatform(node)) return <span className="hint">等待接入或恢复</span>
          const next = upgradeTargets.find((item) => item.node.id === node.id)?.release
          const canSwitch = releases.some((r) => matchesWorker(r, node) && normalizeVersion(r.version) !== normalizeVersion(node.version))
          return <div className="row-actions">
            {upgradeActive(node) ? <LinkButton onClick={() => open(true)}>跟踪升级</LinkButton>
              : next && <Button type="primary" size="mini" onClick={() => open(false)}>升级到 {displayVersion(next.version)}</Button>}
            <RowMenu items={[
              ...(!upgradeActive(node) && canSwitch ? [{ label: '切换接入程序版本', run: () => open(false) }] : []),
              ...(!upgradeActive(node) && node.expectedVersion ? [{ label: '查看回报', run: () => open(true) }] : []),
            ]} />
          </div>
        } },
      ]} />
    </Panel>
    <div id="release-packages">
      <Panel title="已上传接入程序包" flush>
        <Grid loading={packages.loading} rows={releases} rowKey={(r) => r.id} empty="尚未上传接入程序版本包" columns={[
          { title: '版本号', cell: (r) => <LinkButton onClick={() => setFocus(r)}>{displayVersion(r.version)}</LinkButton> },
          { title: '目标平台', cell: (r) => r.os + ' / ' + r.arch },
          { title: '文件大小', cell: (r) => bytes(r.size) },
          { title: '使用状态', cell: (r) => using(r).map((n) => n.name).join('、') || '未使用' },
          { title: '操作', width: 148, cell: (r) => <div className="row-actions">
            <LinkButton onClick={() => setRollout({ release: r })}>分发</LinkButton>
            <RowMenu items={[{ label: '删除版本包', danger: true, disabled: !!using(r).length, run: () => setRemove(r) }]} />
          </div> },
        ]} />
      </Panel>
    </div>
    {worker && selected && <WorkerUpgradeDialog key={worker.id} node={worker} track={selected.track}
      close={() => setSelected(undefined)} machines={workerState} releases={packages} manage={() => { setSelected(undefined); setUpload(true) }} />}
    {nginx.dialog}
    {upload && <Upload close={() => setUpload(false)} saved={reload} />}
    {rollout && <BatchRollout targets={targets} preselect={!rolloutRelease} close={() => setRollout(undefined)} saved={reload} />}
    {focus && <Sheet title="版本包详情" close={() => setFocus(undefined)}>
      <Panel><Details items={[
        ['版本号', displayVersion(focus.version)], ['发布 ID', focus.id], ['平台', focus.os + ' / ' + focus.arch],
        ['文件大小', bytes(focus.size)], ['SHA-256', focus.sha256],
      ]} /></Panel>
    </Sheet>}
    {remove && <FormDialog title={'删除版本包 ' + displayVersion(remove.version)} ok="删除版本包" close={() => setRemove(undefined)}
      submit={async () => { await request('/releases/' + ident(remove.id), 'DELETE'); setRemove(undefined); reload() }}>
      <p>删除后此版本将从分发列表移除。</p>
    </FormDialog>}
  </>
}

type OpenRestyCheck = {
  running: boolean
  checkedAt: string
  platforms?: Record<string, { latest?: string; error?: string }>
}

function OpenRestyUpdates({ catalog }: { catalog: ReturnType<typeof useNginxUpgrades>['catalog'] }) {
  const [starting, setStarting] = useState(false)
  const status = useResource((signal) => request<OpenRestyCheck>('/nginx/openresty', 'GET', undefined, signal), [])
  const { data, reload } = status
  const running = data?.running
  const checkedAt = time(data?.checkedAt)
  const refreshPackages = catalog.reload
  useEffect(() => {
    if (!running) return
    const timer = window.setInterval(() => { if (!document.hidden) reload() }, 2500)
    return () => { window.clearInterval(timer); refreshPackages() }
  }, [running, reload, refreshPackages])

  async function check() {
    setStarting(true)
    try {
      status.setData(await request<OpenRestyCheck>('/nginx/openresty/check', 'POST', {}))
    } catch (e) { Message.error(message(e)) }
    finally { setStarting(false) }
  }

  return <Panel flush>
    <div className="panel-toolbar openresty-updates">
      <div>
        <b>OpenResty 官方包</b>
        <small className="subline">每天检查一次 · 每种架构保留最近两版 · 不自动升级机器</small>
      </div>
      {['amd64', 'arm64'].map((arch) => {
        const info = data?.platforms?.[arch]
        const pkg = catalog.data?.find((r) => r.arch === arch && r.version.startsWith('openresty-'))
        const version = pkg?.version.slice('openresty-'.length)
        return <div key={arch}>
          <b>Linux / {arch}</b>{' '}
          {version ? <Chip tone="good">{version}</Chip> : <span className="hint">暂无包</span>}
          <small className="subline">{pkg && version && 'Nginx ' + version.split('.').slice(0, 3).join('.') + ' · ' + bytes(pkg.size)}
            {info?.latest && info.latest !== version && ' 官方最新 ' + info.latest}</small>
        </div>
      })}
      <div className="actions push-right">
        <span className="hint">{running ? '正在检查并准备安装包…' : checkedAt === '—' ? '尚未检查' : '上次检查 ' + checkedAt}</span>
        <Button onClick={check} disabled={status.loading} loading={starting || running}>检查并下载</Button>
      </div>
    </div>
    <ErrorBox error={status.error} />
    {!running && Object.entries(data?.platforms || {}).map(([arch, p]) =>
      p.error && <ErrorBox key={arch} error={arch + ' · ' + p.error} />)}
  </Panel>
}
