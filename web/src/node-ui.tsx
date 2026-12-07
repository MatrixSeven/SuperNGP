import { useState } from 'react'
import { Button, Message, Modal } from '@arco-design/web-react'
import { fmt, ident, request, time, useResource } from './api'
import {
  Chip,
  Details,
  ErrorBox,
  Field,
  FormDialog,
  Grid,
  KVCode,
  LinkButton,
  Panel,
  Refresh,
  Sheet,
} from './ui'
import type { Join, NodeRow, Site } from './models'
import { RecoveryPanel, type RecoveryNode } from './node-recovery'

export const rev = (n?: number) => (n ? '#' + n : '—')
export const stateNames: Record<string, string> = {
  online: '在线',
  offline: '离线',
  pending: '待接入',
  retired: '已退役',
}
export function NodeStatus({ node }: { node: NodeRow }) {
  return (
    <Chip tone={node.status === 'online' ? 'good' : node.status === 'pending' ? 'warn' : 'neutral'}>
      {stateNames[node.status] || node.status}
    </Chip>
  )
}
export function Revisions({ node }: { node: RecoveryNode }) {
  return (
    <>
      <span className="mono">
        {rev(node.desiredRevision)} / {rev(node.appliedRevision)}
      </span>
      {node.recovery && node.recovery.state !== 'complete' && (
        <small className="subline">恢复对账中</small>
      )}
      {node.applyError ? (
        <small className="subline danger-text">{node.applyError}</small>
      ) : node.desiredRevision !== node.appliedRevision ? (
        <small className="subline">等待生效回报</small>
      ) : null}
    </>
  )
}
export function NodeChecks({
  nodes,
  value,
  change,
}: {
  nodes: NodeRow[]
  value: string[]
  change: (v: string[]) => void
}) {
  return (
    <div className="checks">
      {nodes.length ? (
        nodes.map((n) => (
          <label className="check" key={n.id}>
            <input
              type="checkbox"
              checked={value.includes(n.id)}
              onChange={(e) =>
                change(e.target.checked ? [...value, n.id] : value.filter((id) => id !== n.id))
              }
            />
            {n.name}
            <NodeStatus node={n} />
          </label>
        ))
      ) : (
        <small className="hint">尚未登记 Worker</small>
      )}
    </div>
  )
}
export function JoinCommands({
  info,
  close,
}: {
  info: Join & { linux_rejoin_command?: string; windows_rejoin_command?: string }
  close: () => void
}) {
  return (
    <Modal
      title={'接入 ' + info.name}
      visible
      onCancel={close}
      footer={
        <Button type="primary" onClick={close}>
          完成
        </Button>
      }
      style={{ width: 700, maxWidth: '96vw' }}
    >
      <div className="stack">
        <p className="hint">
          在目标机器运行对应命令。接入令牌仅可使用一次，有效期 {info.expiresInHours} 小时。
        </p>
        {info.linux_rejoin_command && info.windows_rejoin_command ? (
          <>
            <p className="hint">
              使用原数据目录。先停 Go Worker，保留 Nginx 运行，在原安装位置执行对应命令后启动原
              Worker 服务。自定义安装路径请替换命令中的路径。
            </p>
            <KVCode label="Linux · 原目录重新接入" value={info.linux_rejoin_command} />
            <KVCode label="Windows · 原目录重新接入" value={info.windows_rejoin_command} />
            <details>
              <summary>在新机器上安装 Worker</summary>
              <KVCode label="Linux · Bash" value={info.linux_command} />
              <KVCode label="Windows · PowerShell" value={info.windows_command} />
            </details>
          </>
        ) : (
          <>
            <KVCode label="Linux · Bash" value={info.linux_command} />
            <KVCode label="Windows · PowerShell" value={info.windows_command} />
          </>
        )}
      </div>
    </Modal>
  )
}
export function NodeForm({
  node,
  close,
  saved,
  joined,
}: {
  node?: NodeRow
  close: () => void
  saved: () => void
  joined: (r: Join) => void
}) {
  const [name, setName] = useState(node?.name || ''),
    [address, setAddress] = useState(node?.address || '')
  return (
    <FormDialog
      title={node ? '编辑节点' : '登记 Worker'}
      close={close}
      ok={node ? '保存' : '生成接入命令'}
      submit={async () => {
        const path = '/nodes' + (node ? '/' + ident(node.id) : '')
        const res = await request<Join>(path, node ? 'PUT' : 'POST', { name, address })
        saved()
        close()
        if (!node) joined(res)
      }}
    >
      <Field label="节点名称">
        <input
          required
          maxLength={128}
          value={name}
          onChange={(e) => setName(e.target.value)}
          placeholder="例如 北京入口节点"
        />
      </Field>
      <Field label="节点地址" hint="填写 Master 可访问的 IP 或主机名，供 TLS 探测与迁移验证使用。">
        <input
          value={address}
          onChange={(e) => setAddress(e.target.value)}
          placeholder="IP 或主机名"
        />
      </Field>
    </FormDialog>
  )
}
export function PublishDialog({
  nodes,
  preselected,
  close,
  saved,
}: {
  nodes: NodeRow[]
  preselected: string[]
  close: () => void
  saved: () => void
}) {
  const [ids, setIds] = useState(preselected)
  return (
    <FormDialog
      title="发布配置"
      close={close}
      ok="创建发布版本"
      submit={async () => {
        if (!ids.length) throw Error('请选择至少一个 Worker')
        await request('/publish', 'POST', { nodeIds: ids })
        saved()
        close()
        Message.success('已创建目标版本，请查看节点生效回报')
      }}
    >
      <p className="hint">
        发布将包含选中节点的所有配置草稿。Worker 收到新版本后先校验配置，再启动或重载 Nginx。
      </p>
      <h3>目标 Worker</h3>
      <NodeChecks nodes={nodes} value={ids} change={setIds} />
    </FormDialog>
  )
}
function RetirementDialog({
  node,
  close,
  saved,
}: {
  node: NodeRow
  close: () => void
  saved: () => void
}) {
  const path = '/nodes/' + ident(node.id)
  const { data, error, loading, reload } = useResource(
    (s) =>
      request<{ canRetire: boolean; retired: boolean; blockers: string[] }>(
        path + '/retirement',
        'GET',
        undefined,
        s,
      ),
    [node.id],
    5000,
  )
  return (
    <FormDialog
      title={'退役 ' + node.name}
      ok="确认退役"
      disabled={!data?.canRetire || !!error || data.retired}
      close={close}
      submit={async () => {
        await request(path + '/retire', 'POST', {})
        saved()
        Message.success('Worker 已退役，可在退役记录中查看')
      }}
    >
      <p>退役后将撤销此 Worker 的接入身份，并保留节点和版本历史。请先在机器上停止 Worker 进程。</p>
      <ErrorBox error={error} />
      {data?.blockers?.length ? (
        <div className="note">
          <strong>退役前还需处理</strong>
          <ul>
            {data.blockers.map((b) => (
              <li key={b}>{b}</li>
            ))}
          </ul>
        </div>
      ) : data?.canRetire ? (
        <p>已通过配置和运行状态检查，可以退役。</p>
      ) : null}
      <div className="actions">
        <Refresh click={reload} loading={loading} />
      </div>
    </FormDialog>
  )
}
export function NodeSheet({
  node,
  sites,
  close,
  saved,
}: {
  node: RecoveryNode
  sites: Site[]
  close: () => void
  saved: () => void
}) {
  const [preview, setPreview] = useState(false),
    [rollback, setRollback] = useState<number>(),
    [publish, setPublish] = useState(false)
  const [retire, setRetire] = useState(false),
    [reapply, setReapply] = useState(false)
  const recovering = !!node.recovery && node.recovery.state !== 'complete'
  const retired = node.status === 'retired'
  const [rejoin, setRejoin] = useState(false),
    [join, setJoin] = useState<Join>()
  const history = useResource(
    (signal) =>
      request<{ revision: number; createdAt: string; status: string }[]>(
        '/nodes/' + ident(node.id) + '/revisions',
        'GET',
        undefined,
        signal,
      ),
    [node.id, node.desiredRevision],
    10000,
  )
  const config = useResource(
    (signal) =>
      preview
        ? request<{ config: string }>(
            '/nodes/' + ident(node.id) + '/preview',
            'GET',
            undefined,
            signal,
          )
        : Promise.resolve(null),
    [node.id, preview],
  )
  const reload = () => {
    saved()
    history.reload()
  }
  return (
    <Sheet title={node.name} close={close}>
      <Panel title="Worker 详情" tools={<NodeStatus node={node} />}>
        <Details
          items={[
            ['节点 ID', node.id],
            ['机器 / 地址', [node.hostname, node.address].filter(Boolean).join(' · ') || '—'],
            ['平台', [node.os, node.arch].filter(Boolean).join(' / ') || '—'],
            ['最近心跳', time(node.lastSeen)],
            ...(retired ? [['退役时间', time(node.retiredAt)] as [string, string]] : []),
            [
              'Worker / Nginx',
              [node.version, node.nginxVersion].filter(Boolean).join(' / ') || '—',
            ],
            [
              'Worker 能力',
              node.capabilities?.length
                ? node.capabilities
                    .map(
                      (c) =>
                        ({
                          static: '静态目录',
                          sse: 'SSE',
                          http2: 'HTTP/2',
                          'acme-http01': 'HTTP-01 签发',
                          'revision-high-water': '持久化修订水位',
                          ipv6: 'IPv4/IPv6 双栈',
                          'site-body-size': '站点请求体上限',
                          'runtime-limits': 'Nginx 并发配置',
                          'route-tuning': '路由匹配与上游 Host',
                        })[c] || c,
                    )
                    .join('、')
                : '尚未上报，使用新功能前请升级 Worker',
            ],
            ['目标版本 / 已生效版本', <Revisions node={node} />],
            ['最后尝试', rev(node.attemptedRevision)],
            [
              '绑定服务',
              sites
                .filter((s) => s.nodeIds?.includes(node.id))
                .map((s) => s.name)
                .join('、') || '—',
            ],
          ]}
        />
      </Panel>
      <RecoveryPanel node={node} saved={reload} />
      <Panel title="最近指标">
        <Details
          items={[
            ['采样时间', time(node.metrics?.time)],
            [
              'CPU / 内存',
              node.metrics
                ? fmt(node.metrics.cpuPercent, 1) +
                  '% / ' +
                  fmt(node.metrics.memoryPercent, 1) +
                  '%'
                : '—',
            ],
            ['活跃连接', fmt(node.metrics?.connections)],
            ['请求 / 秒', node.status === 'online' ? fmt(node.requestsPerSecond, 2) : '—'],
          ]}
        />
        {!retired && (
          <div className="actions gap-top">
            <a className="link-button" href={'#logs?node=' + ident(node.id)}>
              查看节点日志
            </a>
            <a className="link-button" href={'#releases?node=' + ident(node.id)}>
              升级此 Worker
            </a>
            <a className="link-button" href={'#migrations?source=' + ident(node.id)}>
              从此节点迁移
            </a>
          </div>
        )}
      </Panel>
      {!retired && (
        <Panel
          title="配置发布"
          tools={
            <Button type="primary" disabled={recovering} onClick={() => setPublish(true)}>
              发布到此节点
            </Button>
          }
        >
          <div className="actions">
            <Button onClick={() => setPreview((v) => !v)}>
              {preview ? '收起配置预览' : '查看待发布配置'}
            </Button>
            <Button disabled={recovering || !node.desiredRevision} onClick={() => setReapply(true)}>
              强制重应用已发布配置
            </Button>
            <Button onClick={() => setRejoin(true)}>重新生成接入命令</Button>
          </div>
          {preview && (
            <>
              <ErrorBox error={config.error} />
              <pre>{config.data ? config.data.config : config.loading ? '正在生成预览…' : ''}</pre>
            </>
          )}
        </Panel>
      )}
      <Panel
        title="配置版本历史"
        tools={<Refresh click={history.reload} loading={history.loading} />}
        flush
      >
        <ErrorBox error={history.error} />
        <Grid
          rows={history.data}
          rowKey={(r) => String(r.revision)}
          columns={[
            { title: '版本', cell: (r) => rev(r.revision) },
            { title: '创建时间', cell: (r) => time(r.createdAt) },
            {
              title: '状态',
              cell: (r) =>
                ({ applied: '已生效', historical: '历史版本', failed: '失败', pending: '待生效' })[
                  r.status
                ] || r.status,
            },
            {
              title: '操作',
              cell: (r) =>
                retired || recovering ? (
                  '—'
                ) : (
                  <LinkButton onClick={() => setRollback(r.revision)}>回退至此版</LinkButton>
                ),
            },
          ]}
        />
      </Panel>
      {!retired && (
        <Panel title="节点退役">
          <Button status="danger" onClick={() => setRetire(true)}>
            检查退役条件
          </Button>
        </Panel>
      )}
      {reapply && (
        <FormDialog
          title="强制重应用已发布配置"
          ok="下发重应用版本"
          close={() => setReapply(false)}
          submit={async () => {
            const v = await request<{ revision: number }>(
              '/nodes/' + ident(node.id) + '/reapply',
              'POST',
              { expectedRevision: node.desiredRevision },
            )
            setReapply(false)
            reload()
            Message.success('已下发重应用版本 ' + rev(v.revision))
          }}
        >
          <p>
            将已发布版本 {rev(node.desiredRevision)} 的内容重新下发到 {node.name}。Worker
            会生成配置，运行 nginx -t 并重载。以生效回执确认结果。
          </p>
        </FormDialog>
      )}
      {retire && (
        <RetirementDialog
          node={node}
          close={() => setRetire(false)}
          saved={() => {
            saved()
            close()
          }}
        />
      )}
      {rollback !== undefined && (
        <FormDialog
          title={'回退至 ' + rev(rollback)}
          ok="创建回退版本"
          close={() => setRollback(undefined)}
          submit={async () => {
            await request('/nodes/' + ident(node.id) + '/rollback', 'POST', { revision: rollback })
            setRollback(undefined)
            reload()
            Message.success('已创建回退版本')
          }}
        >
          <p>使用此版快照内容重新发布到 {node.name}。</p>
        </FormDialog>
      )}
      {publish && (
        <PublishDialog
          nodes={[node]}
          preselected={[node.id]}
          close={() => setPublish(false)}
          saved={reload}
        />
      )}
      {rejoin && (
        <FormDialog
          title="重新生成接入命令"
          close={() => setRejoin(false)}
          ok="生成命令"
          submit={async () => {
            setJoin(await request('/nodes/' + ident(node.id) + '/rejoin', 'POST', {}))
            setRejoin(false)
          }}
        >
          <p>之前尚未使用的接入令牌将失效。新 Worker 使用命令接入后将接管此节点身份。</p>
        </FormDialog>
      )}
      {join && <JoinCommands info={join} close={() => setJoin(undefined)} />}
    </Sheet>
  )
}
