import { useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { IconUpload } from '@arco-design/web-react/icon'
import { ident, message, request, time, useResource } from './api'
import { bytes } from './models'
import type { NodeRow, Release } from './models'
import {
  Chip,
  Details,
  ErrorBox,
  Field,
  FormDialog,
  Grid,
  Heading,
  LinkButton,
  Panel,
  Refresh,
  Segments,
  Sheet,
} from './ui'
import { hasUpgradePlatform, matchesWorker, scheduleUpgrade, upgradeActive, UpgradeImpact, UpgradeStatus, WorkerUpgradeDialog } from './worker-upgrade'

function Upload({ close, saved }: { close: () => void; saved: () => void }) {
  const [version, setVersion] = useState(''),
    [os, setOS] = useState('linux'),
    [arch, setArch] = useState('amd64'),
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
        payload.append('os', os)
        payload.append('arch', arch)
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
          placeholder="例如 1.2.0"
        />
      </Field>
      <div className="form-grid">
        <Field label="操作系统">
          <select value={os} onChange={(e) => setOS(e.target.value)}>
            <option value="linux">Linux</option>
            <option value="windows">Windows</option>
          </select>
        </Field>
        <Field label="CPU 架构">
          <select value={arch} onChange={(e) => setArch(e.target.value)}>
            <option>amd64</option>
            <option>arm64</option>
          </select>
        </Field>
      </div>
      <Field label="接入程序" hint="Master 校验构建目标、计算 SHA-256 并签名。">
        <input type="file" required onChange={(e) => setFile(e.target.files?.[0])} />
      </Field>
    </FormDialog>
  )
}
function Rollout({
  rel,
  nodes,
  close,
  saved,
}: {
  rel: Release
  nodes: NodeRow[]
  close: () => void
  saved: () => void
}) {
  const [ids, setIds] = useState<string[]>([])
  const [completed, setCompleted] = useState<string[]>([])
  const supported = nodes.filter((node) => matchesWorker(rel, node) && hasUpgradePlatform(node))
  const pending = supported.filter((node) => ids.includes(node.id) && !completed.includes(node.id) &&
    !upgradeActive(node) && node.version !== rel.version)
  return (
    <FormDialog
      title={'分发版本 ' + rel.version}
      ok={pending.length ? '确认下发给 ' + pending.length + ' 台' : '确认下发'}
      close={close}
      disabled={!pending.length}
      submit={async () => {
        const failures: string[] = []
        const success: string[] = []
        for (const node of pending) {
          try {
            await scheduleUpgrade(node, rel)
            success.push(node.id)
          } catch (e) {
            failures.push(node.name + ' · ' + message(e))
          }
        }
        setCompleted([...completed, ...success])
        saved()
        if (failures.length) throw Error(failures.join('；'))
        Message.success('已下发给 ' + success.length + ' 台 机器')
        close()
      }}
    >
      <Details items={[['目标版本', rel.version], ['目标平台', rel.os + ' / ' + rel.arch]]} />
      <fieldset className="upgrade-targets">
        <legend>选择 机器</legend>
        {supported.map((node) => {
          const submitted = completed.includes(node.id)
          const current = node.version === rel.version
          const queued = upgradeActive(node)
          return (
            <label key={node.id} className="check">
              <input type="checkbox" checked={ids.includes(node.id)} disabled={submitted || current || queued}
                onChange={(event) => setIds(event.target.checked ? [...ids, node.id] : ids.filter((id) => id !== node.id))}
              />
              <span>
                <b>{node.name}</b>
                <small className="subline">{node.version || '版本未知'} · {
                  submitted ? '已下发' : current ? '已运行此版本' : queued ? '已有进行中的任务' : node.status === 'online' ? '在线' : '离线，重连后升级'
                }</small>
              </span>
            </label>
          )
        })}
        {!supported.length && <p className="hint">没有平台匹配且已接入的 机器。</p>}
      </fieldset>
      <UpgradeImpact />
    </FormDialog>
  )
}

export default function Releases({ embedded = false }: { embedded?: boolean }) {
  const [upload, setUpload] = useState(false),
    [rollout, setRollout] = useState<Release>(),
    [focus, setFocus] = useState<Release>(),
    [remove, setRemove] = useState<Release>()
  const packages = useResource((signal) => request<Release[]>('/releases', 'GET', undefined, signal), [])
  const workerState = useResource(
    (signal) => request<NodeRow[]>('/nodes?view=summary', 'GET', undefined, signal),
    [],
    8000,
  )
  const reload = () => {
    packages.reload()
    workerState.reload()
  }
  const [view, setView] = useState<'workers' | 'packages'>(() =>
    new URLSearchParams(location.hash.split('?')[1]).get('view') === 'packages' ? 'packages' : 'workers',
  )
  const [selected, setSelected] = useState<{ id: string; track: boolean }>()
  const nodes = (workerState.data || []).filter((node) => node.status !== 'retired')
  const usingRelease = (release: Release) => nodes.filter((node) =>
    (node.releaseId === release.id && node.upgradeStatus !== 'failed') ||
    (matchesWorker(release, node) && node.version === release.version),
  )
  const worker = nodes.find((node) => node.id === selected?.id)
  const nodeFilter = new URLSearchParams(location.hash.split('?')[1]).get('node')
  const displayed = nodeFilter ? nodes.filter((node) => node.id === nodeFilter) : nodes
  const tools = (
    <>
      <Refresh click={reload} loading={packages.loading || workerState.loading} />
      {view === 'packages' && (
        <Button type="primary" size="small" icon={<IconUpload />} onClick={() => setUpload(true)}>
          上传版本包
        </Button>
      )}
    </>
  )
  return (
    <>
      {!embedded && <Heading title="版本与升级">{tools}</Heading>}
      <ErrorBox error={packages.error || workerState.error} />
      <Panel
        title={view === 'workers' ? '节点与升级任务' : '已上传版本包'}
        tools={
          <>
            <Segments value={view} onChange={setView} items={[
              ['workers', '机器 升级'],
              ['packages', '版本包管理'],
            ]} />
            {embedded && tools}
          </>
        }
        flush
      >
        {view === 'workers' ? (
          <>
            <div className="panel-toolbar">
              <span className="hint">选择 机器 和目标版本，确认下发后查看升级回报。</span>
              {nodeFilter && <a className="link-button" href="#nodes?tab=releases">显示全部 机器</a>}
            </div>
            <Grid
              rows={displayed}
              rowKey={(node) => node.id}
              empty="尚无 机器"
              columns={[
                { title: '机器', cell: (node) => <><b>{node.name}</b><small className="subline">
                  {[node.os, node.arch].filter(Boolean).join(' / ') || '平台未知'} · {node.status === 'online' ? '在线' : node.status === 'offline' ? '离线' : '待接入'}
                </small></> },
                { title: '运行版本', cell: (node) => node.version || '—' },
                { title: '目标版本', cell: (node) => node.expectedVersion || '—' },
                { title: '升级状态', cell: (node) => <UpgradeStatus node={node} /> },
                { title: '最近心跳', cell: (node) => time(node.lastSeen) },
                {
                  title: '操作',
                  cell: (node) => !hasUpgradePlatform(node) ? <span className="hint">等待接入</span> : (
                    <div className="actions">
                      {upgradeActive(node) ? (
                        <Button size="mini" onClick={() => setSelected({ id: node.id, track: true })}>跟踪升级</Button>
                      ) : (
                        <>
                          <Button size="mini" type="primary" onClick={() => setSelected({ id: node.id, track: false })}>
                            {node.upgradeStatus === 'failed' ? '重试升级' : '升级 机器'}
                          </Button>
                          {node.expectedVersion && <LinkButton onClick={() => setSelected({ id: node.id, track: true })}>查看回报</LinkButton>}
                        </>
                      )}
                    </div>
                  ),
                },
              ]}
            />
          </>
        ) : (
          <>
            <div className="panel-toolbar"><span className="hint">按发布顺序保留最近两个 机器 版本，包含对应平台的版本包。</span></div>
            <Grid
              rows={packages.data}
              empty="尚未上传 接入程序版本包"
              rowKey={(release) => release.id}
              columns={[
                { title: '版本号', cell: (release) => <LinkButton onClick={() => setFocus(release)}>{release.version}</LinkButton> },
                { title: '目标平台', cell: (release) => release.os + ' / ' + release.arch },
                { title: '文件大小', cell: (release) => bytes(release.size) },
                {
                  title: '使用状态',
                  cell: (release) => {
                    const assigned = usingRelease(release)
                    return assigned.length ? assigned.map((node) => node.name).join('、') : '未使用'
                  },
                },
                {
                  title: '操作',
                  cell: (release) => (
                    <div className="actions">
                      <LinkButton onClick={() => setRollout(release)}>选择机器分发</LinkButton>
                      <Button size="mini" status="danger" disabled={!!usingRelease(release).length}
                        onClick={() => setRemove(release)}>
                        删除
                      </Button>
                    </div>
                  ),
                },
              ]}
            />
          </>
        )}
      </Panel>
      {worker && selected && (
        <WorkerUpgradeDialog key={worker.id} node={worker} track={selected.track} close={() => setSelected(undefined)}
          saved={reload} manage={() => {
            setSelected(undefined)
            setView('packages')
          }}
        />
      )}
      {upload && <Upload close={() => setUpload(false)} saved={reload} />}
      {rollout && (
        <Rollout
          rel={rollout}
          nodes={nodes}
          close={() => setRollout(undefined)}
          saved={() => { reload(); setView('workers') }}
        />
      )}
      {focus && (
        <Sheet title="版本包详情" close={() => setFocus(undefined)}>
          <Panel>
            <Details
              items={[
                ['版本号', focus.version],
                ['发布 ID', focus.id],
                ['平台', focus.os + ' / ' + focus.arch],
                ['文件大小', bytes(focus.size)],
                ['SHA-256', focus.sha256],
              ]}
            />
            <div className="actions">
              <Button status="danger" disabled={!!usingRelease(focus).length} onClick={() => setRemove(focus)}>
                删除版本包
              </Button>
            </div>
          </Panel>
        </Sheet>
      )}
      {remove && (
        <FormDialog
          title={'删除版本包 ' + remove.version}
          ok="删除版本包"
          close={() => setRemove(undefined)}
          submit={async () => {
            await request('/releases/' + ident(remove.id), 'DELETE')
            setRemove(undefined)
            setFocus(undefined)
            reload()
          }}
        >
          <p>删除后此版本将从分发列表移除。仍被节点使用的版本包需要先解除分配。</p>
        </FormDialog>
      )}
    </>
  )
}
