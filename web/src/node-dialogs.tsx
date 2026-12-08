import { useState } from 'react'
import { Message } from '@arco-design/web-react'
import { ident, message, request, useResource } from './api'
import { NodeChecks } from './node-ui'
import { ErrorBox, Field, FormDialog, KVCode, Refresh } from './ui'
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
export type ExitMode = 'detach' | 'remove'

export function RetirementDialog({
  node,
  mode,
  close,
  saved,
}: {
  node: NodeRow
  mode: ExitMode
  close: () => void
  saved: () => void
}) {
  const path = '/nodes/' + ident(node.id)
  const detach = mode === 'detach'
  const supported = node.capabilities?.includes('detach')
  const [cleaned, setCleaned] = useState(false)
  const { data, error, loading, reload } = useResource(
    (s) => detach ? Promise.resolve(undefined) :
      request<{ canRetire: boolean; retired: boolean; blockers: string[] }>(
        path + '/retirement',
        'GET',
        undefined,
        s,
      ),
    [node.id, mode],
    detach ? 0 : 5000,
  )
  const windows = node.os === 'windows'
  const command = windows
    ? `& .\\super-ngp\\worker.exe uninstall --data-dir .\\super-ngp\\data --expect-node ${node.id}`
    : `./super-ngp/worker uninstall --data-dir ./super-ngp/data --expect-node ${node.id}`
  return (
    <FormDialog
      title={(detach ? '解除管理' : '彻底移除') + ' · ' + node.name}
      ok={detach ? '确认解除管理' : '确认从 Master 移除'}
      danger
      disabled={detach ? !supported || node.detachPending || nodeRecovering(node)
        : !data?.canRetire || !!error || data.retired || !!node.os && !cleaned}
      close={close}
      submit={async () => {
        await request(path + (detach ? '/detach' : '/retire'), 'POST', detach ? {} : { localUninstalled: cleaned })
        saved()
        Message.success(detach ? '已请求解除管理，等待机器确认' : '已从 Master 移除，可在退出记录中查看')
      }}
    >
      {detach ? <>
        <p>机器确认后会清除接入凭据，停止心跳、配置同步和升级。Nginx 继续使用最后生效的配置，机器重启后也会加载该配置。</p>
        <p className="hint">可在「退出记录」生成一次性命令，从原安装目录重新接入。解除期间证书和配置需要在本机维护。</p>
        {!supported && <div className="note" role="status">请先把机器升级到支持解除管理的接入程序版本。</div>}
        {node.status === 'offline' && supported && <div className="note">机器恢复连接后将执行请求。</div>}
        {nodeRecovering(node) && <div className="note">请先完成配置恢复对账。</div>}
      </> : <>
        <p>先迁移或下线这台机器的服务，然后在本机停止托管 Nginx、卸载接入服务并清理接入程序及数据。最后从 Master 移除机器并撤销凭据。</p>
        <ErrorBox error={error} />
      {data?.blockers?.length ? (
        <div className="note">
          <strong>移除前还需处理</strong>
          <ul>
            {data.blockers.map((b) => (
              <li key={b}>{b}</li>
            ))}
          </ul>
        </div>
      ) : data?.canRetire && node.os ? <>
        <p className="hint">{windows ? '用管理员 PowerShell 执行。Windows 正在执行的文件将在下次开机时清理。' : '用安装接入服务时的账户执行。'} 在原安装位置运行以下命令，自定义安装请按实际路径调整。</p>
        <KVCode label="本机卸载命令" value={command} />
        <p className="hint">单独运行维护程序时，从数据目录外执行，用 <code>--launcher</code> 指定原启动文件。前台安装先退出接入进程，再加 <code>--foreground</code>。</p>
        <label className="check"><input type="checkbox" checked={cleaned} onChange={(e) => setCleaned(e.target.checked)} /> 本机已完成卸载</label>
      </> : data?.canRetire ? <p>这台机器尚未接入，可直接移除登记记录。</p> : null}
        {(!data?.canRetire || !!error) && <div className="actions"><Refresh click={reload} loading={loading} /></div>}
      </>}
    </FormDialog>
  )
}
