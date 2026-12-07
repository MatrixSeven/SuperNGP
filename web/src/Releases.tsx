import { useState } from 'react'
import { Button } from '@arco-design/web-react'
import { IconUpload } from '@arco-design/web-react/icon'
import { ident, message, request, useResource } from './api'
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
  Sheet,
} from './ui'
import { NodeChecks } from './node-ui'

function Upload({ close, saved }: { close: () => void; saved: () => void }) {
  const [version, setVersion] = useState(''),
    [os, setOS] = useState('linux'),
    [arch, setArch] = useState('amd64'),
    [file, setFile] = useState<File>()
  return (
    <FormDialog
      title="上传 Worker 版本包"
      ok="上传版本包"
      close={close}
      submit={async () => {
        if (!file || file.size > 128 * 1024 * 1024)
          throw Error('请选择不超过 128 MiB 的 Worker 二进制文件')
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
      <Field label="Worker 可执行文件" hint="Master 校验构建目标、计算 SHA-256 并签名。">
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
  const [ids, setIds] = useState<string[]>(() =>
      nodes
        .filter(
          (n) =>
            n.id === new URLSearchParams(location.hash.split('?')[1]).get('node') &&
            n.arch === rel.arch &&
            n.os === rel.os,
        )
        .map((n) => n.id),
    ),
    [completed, setCompleted] = useState<string[]>([])
  const supported = nodes.filter((n) => n.arch === rel.arch && n.os === rel.os)
  return (
    <FormDialog
      title={'分发 Worker ' + rel.version}
      ok="下发升级目标"
      close={close}
      submit={async () => {
        const pending = ids.filter((id) => !completed.includes(id))
        if (!pending.length) throw Error('请选择尚未分发的目标节点')
        const failures: string[] = [],
          success: string[] = []
        for (const nodeId of pending) {
          try {
            await request('/nodes/' + ident(nodeId) + '/update', 'POST', { release_id: rel.id })
            success.push(nodeId)
          } catch (e) {
            failures.push((nodes.find((n) => n.id === nodeId)?.name || nodeId) + ' · ' + message(e))
          }
        }
        setCompleted([...completed, ...success])
        saved()
        if (failures.length) throw Error(failures.join('；'))
        close()
      }}
    >
      <Details
        items={[
          ['版本', rel.version],
          ['目标平台', rel.os + ' / ' + rel.arch],
        ]}
      />
      <h3>选择兼容的 Worker</h3>
      {supported.length ? (
        <NodeChecks nodes={supported} value={ids} change={setIds} />
      ) : (
        <p className="hint">暂无相同操作系统和架构的 Worker。</p>
      )}
      {!!completed.length && (
        <p className="note">
          已下发 {completed.map((id) => nodes.find((n) => n.id === id)?.name || id).join('、')}
        </p>
      )}
    </FormDialog>
  )
}
export default function Releases({ embedded = false }: { embedded?: boolean }) {
  const [upload, setUpload] = useState(false),
    [rollout, setRollout] = useState<Release>(),
    [focus, setFocus] = useState<Release>(),
    [remove, setRemove] = useState<Release>()
  const { data, error, loading, reload } = useResource(
    async (s) => {
      const [releases, nodes] = await Promise.all([
        request<Release[]>('/releases', 'GET', undefined, s),
        request<NodeRow[]>('/nodes', 'GET', undefined, s),
      ])
      return { releases, nodes }
    },
    [],
    8000,
  )
  const [target, setTarget] = useState(
    () => new URLSearchParams(location.hash.split('?')[1]).get('node') || '',
  )
  const targetNode = data?.nodes.find((n) => n.id === target)
  return (
    <>
      {!embedded && (
        <Heading
          title="版本与升级"
          description="上传按平台构建的 Worker 程序，选择目标节点并跟踪升级回报。"
        >
          <Refresh click={reload} loading={loading} />
          <Button type="primary" icon={<IconUpload />} onClick={() => setUpload(true)}>
            上传版本包
          </Button>
        </Heading>
      )}
      <ErrorBox error={error} />
      <Panel
        title="版本包"
        tools={
          <>
            <select aria-label="筛选兼容节点" value={target} onChange={(e) => setTarget(e.target.value)}>
              <option value="">全部平台版本</option>
              {data?.nodes
                .filter((n) => n.status !== 'retired')
                .map((n) => (
                  <option key={n.id} value={n.id}>
                    {n.name} · {n.os || '平台未知'}
                  </option>
                ))}
            </select>
            {embedded && <Refresh click={reload} loading={loading} />}
            {embedded && (
              <Button type="primary" size="small" icon={<IconUpload />} onClick={() => setUpload(true)}>
                上传版本包
              </Button>
            )}
          </>
        }
        flush
      >
        <Grid
          rows={data?.releases.filter(
            (r) => !targetNode || (r.os === targetNode.os && r.arch === targetNode.arch),
          )}
          empty="尚未上传 Worker 版本包"
          rowKey={(r) => r.id}
          columns={[
            {
              title: '版本号',
              cell: (r) => <LinkButton onClick={() => setFocus(r)}>{r.version}</LinkButton>,
            },
            { title: '目标平台', cell: (r) => r.os + ' / ' + r.arch },
            { title: '文件大小', cell: (r) => bytes(r.size) },
            {
              title: 'SHA-256',
              cell: (r) => (
                <span title={r.sha256} className="mono">
                  {r.sha256.slice(0, 16)}…
                </span>
              ),
            },
            {
              title: '操作',
              cell: (r) => <LinkButton onClick={() => setRollout(r)}>分发升级</LinkButton>,
            },
          ]}
        />
      </Panel>
      <Panel title="节点升级状态" flush>
        <Grid
          rows={data?.nodes}
          rowKey={(n) => n.id}
          columns={[
            { title: 'Worker', cell: (n) => n.name },
            { title: '当前版本', cell: (n) => n.version || '—' },
            { title: '目标版本', cell: (n) => n.expectedVersion || '—' },
            {
              title: '状态',
              cell: (n) => (
                <Chip
                  tone={
                    n.upgradeStatus === 'failed'
                      ? 'bad'
                      : n.upgradeStatus === 'applied' || n.upgradeStatus === 'current'
                        ? 'good'
                        : 'neutral'
                  }
                >
                  {(
                    {
                      pending: '等待升级',
                      current: '已是目标版本',
                      staged: '等待新版本启动',
                      applied: '已生效',
                      failed: '失败',
                      restarting: '重启中',
                      downloaded: '已下载',
                    } as Record<string, string>
                  )[n.upgradeStatus || ''] ||
                    n.upgradeStatus ||
                    '无升级任务'}
                </Chip>
              ),
            },
            { title: '失败原因', cell: (n) => n.upgradeError || '—' },
          ]}
        />
      </Panel>
      {upload && <Upload close={() => setUpload(false)} saved={reload} />}
      {rollout && (
        <Rollout
          rel={rollout}
          nodes={data?.nodes.filter((n) => n.status !== 'retired') || []}
          close={() => setRollout(undefined)}
          saved={reload}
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
              <Button status="danger" onClick={() => setRemove(focus)}>删除版本包</Button>
            </div>
          </Panel>
        </Sheet>
      )}
      {remove && (
        <FormDialog
          title={'删除 Worker ' + remove.version}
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
