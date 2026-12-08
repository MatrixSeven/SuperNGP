import { useState } from 'react'
import { Message } from '@arco-design/web-react'
import { ident, message, request, useResource } from './api'
import { NodeChecks } from './node-ui'
import { ErrorBox, Field, FormDialog, Refresh } from './ui'
import type { Join, NodeRow } from './models'
import { nodeRecovering } from './release-version'

export async function rejoinNode(node: NodeRow) {
  try {
    return await request<Join>('/nodes/' + ident(node.id) + '/rejoin', 'POST', {})
  } catch (error) {
    Message.error(message(error))
  }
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
      title={node ? '编辑节点' : '接入机器'}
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
      <Field label="机器名称">
        <input
          required
          maxLength={128}
          value={name}
          onChange={(e) => setName(e.target.value)}
          placeholder="例如 北京入口节点"
        />
      </Field>
      <Field label="机器地址" hint="填写 Master 可访问的 IP 或主机名，供 TLS 探测与迁移验证使用。">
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
  const eligible = nodes.filter((node) => node.status !== 'retired' && !nodeRecovering(node))
  const [ids, setIds] = useState(() => preselected.filter((id) => eligible.some((node) => node.id === id)))
  const selected = ids.filter((id) => eligible.some((node) => node.id === id))
  return (
    <FormDialog
      title="发布配置"
      close={close}
      ok="创建发布版本"
      disabled={!selected.length}
      submit={async () => {
        if (!selected.length) throw Error('请选择至少一个机器')
        await request('/publish', 'POST', { nodeIds: selected })
        saved()
        close()
        Message.success('已创建目标版本，请查看节点生效回报')
      }}
    >
      <p className="hint">
        发布将包含选中节点的所有配置草稿。机器收到新版本后先校验配置，再启动或重载 Nginx。
      </p>
      <h3>目标机器</h3>
      <NodeChecks nodes={eligible} value={ids} change={setIds} />
    </FormDialog>
  )
}
export function RetirementDialog({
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
      title={'退役检查 · ' + node.name}
      ok="确认退役"
      disabled={!data?.canRetire || !!error || data.retired}
      close={close}
      submit={async () => {
        await request(path + '/retire', 'POST', {})
        saved()
        Message.success('机器已退役，可在退役记录中查看')
      }}
    >
      <p>退役会撤销机器的 Master 接入凭据，从在用清单移入退役记录，并保留版本历史。此后 Master 将拒绝该身份的心跳、配置同步和升级请求。</p>
      <p>接入程序、Nginx 和本地文件由机器本身管理。退役前请先迁移或下线服务、确认原入口已排空，再按需在本机停止进程。</p>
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
