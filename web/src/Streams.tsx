import { useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { IconPlus } from '@arco-design/web-react/icon'
import { ident, request, useResource } from './api'
import type { NodeRow, Upstream } from './models'
import { bindingNodes, NodeStatus } from './node-ui'
import { algorithms, backendsFor, nodeName, usable } from './upstream-editor'
import { Chip, ErrorBox, Field, FormDialog, Grid, Heading, LinkButton, Panel, Refresh } from './ui'

type Stream = {
  id: string
  name: string
  nodeId: string
  protocol: 'tcp' | 'udp'
  listenIp: string
  port: number
  target?: string
  upstreamId?: string
  enabled: boolean
}

function available(node: NodeRow | undefined, protocol: Stream['protocol']) {
  return !(protocol === 'udp' && node?.os === 'windows') && node?.capabilities?.includes('stream-' + protocol)
}

function listener(item: Stream) {
  return (item.listenIp.includes(':') ? '[' + item.listenIp + ']' : item.listenIp) + ':' + item.port
}

export default function Streams() {
  const [draft, edit] = useState<Stream>()
  const [deleting, remove] = useState<Stream>()
  const { data, loading, error, reload, updatedAt } = useResource(async (signal) => {
    const [streams, nodes, groups] = await Promise.all([
      request<Stream[]>('/streams', 'GET', undefined, signal),
      request<NodeRow[]>('/nodes?view=summary', 'GET', undefined, signal),
      request<Upstream[]>('/upstreams', 'GET', undefined, signal),
    ])
    return { streams, nodes, groups }
  }, [])
  const nodes = bindingNodes(data?.nodes || [], draft ? [draft.nodeId] : [])
  const groups = data?.groups || []
  const node = nodes.find(n => n.id === draft?.nodeId)
  const group = groups.find(g => g.id === draft?.upstreamId)
  const unsupported = draft && node && !available(node, draft.protocol)
  const create = () => edit({
    id: '', name: '', nodeId: nodes.find(n => available(n, 'tcp'))?.id || nodes[0]?.id || '',
    protocol: 'tcp', listenIp: '127.0.0.1', port: 0, target: '', enabled: true,
  })
  return <>
    <Heading title="四层转发" description="按机器配置 TCP 或 UDP 入口。新增、修改和删除均在发布机器配置后生效。">
      <Refresh click={reload} loading={loading} />
      <a href="#nodes?tab=publish" className="link-button">配置发布</a>
      <Button type="primary" icon={<IconPlus />} disabled={!nodes.length} onClick={create}>新建转发</Button>
    </Heading>
    <ErrorBox error={error} updatedAt={updatedAt} retry={reload} />
    <Panel title="转发草稿" flush>
      <Grid rows={data?.streams} rowKey={s => s.id} loading={loading} className="stream-inventory"
        empty={nodes.length ? '暂无四层入口' : '请先接入机器'} columns={[
          { title: '入口名称', cell: s => <LinkButton onClick={() => edit(s)}>{s.name}</LinkButton> },
          { title: '机器', cell: s => nodeName(nodes, s.nodeId) },
          { title: '监听', cell: s => <><Chip tone="blue">{s.protocol.toUpperCase()}</Chip> <code>{listener(s)}</code></> },
          { title: '转发目标', cell: s => s.target || groups.find(g => g.id === s.upstreamId)?.name || '上游不可用' },
          { title: '草稿状态', cell: s => s.enabled ? <Chip tone="good">启用</Chip> : <Chip>停用</Chip> },
          { title: '操作', cell: s => <div className="actions">
            <LinkButton onClick={() => edit(s)}>编辑</LinkButton>
            <LinkButton danger onClick={() => remove(s)}>删除</LinkButton>
          </div> },
        ]} />
    </Panel>
    <Panel title="机器转发能力" flush>
      <Grid rows={nodes} rowKey={n => n.id} loading={loading} empty="暂无已接入机器" className="stream-inventory" columns={[
        { title: '机器', cell: n => <a href={'#nodes/detail?id=' + ident(n.id)}>{n.name}</a> },
        { title: '状态', cell: n => <NodeStatus node={n} /> },
        { title: 'Nginx', cell: n => n.nginxVersion || '—' },
        { title: 'TCP', cell: n => available(n, 'tcp') ? <Chip tone="good">可用</Chip> : '未报告' },
        { title: 'UDP', cell: n => available(n, 'udp') ? <Chip tone="good">可用</Chip> : n.os === 'windows' ? 'Windows 不支持' : '未报告' },
      ]} />
    </Panel>
    <p className="hint">若机器未报告能力，请检查 Worker 版本及 Nginx 的 stream 模块。动态模块可在机器上通过环境变量 <code>NGP_NGINX_STREAM_MODULE</code> 指定兼容模块的绝对路径，重启 Worker 后刷新。</p>
    {draft && <FormDialog title={draft.id ? '编辑四层转发' : '新建四层转发'} close={() => edit(undefined)}
      ok="保存草稿" disabled={!node || !!unsupported && draft.enabled} submit={async () => {
        await request('/streams' + (draft.id ? '/' + ident(draft.id) : ''), draft.id ? 'PUT' : 'POST', draft)
        edit(undefined); reload()
        Message.success('草稿已保存，请发布对应机器配置')
      }}>
      <Field label="入口名称"><input required maxLength={128} value={draft.name} onChange={e => edit({ ...draft, name: e.target.value })} /></Field>
      <div className="form-grid">
        <Field label="接入机器"><select required value={draft.nodeId} onChange={e => edit({ ...draft, nodeId: e.target.value, upstreamId: '' })}>
          {nodes.map(n => <option key={n.id} value={n.id}>{n.name}</option>)}
        </select></Field>
        <Field label="转发协议"><select value={draft.protocol} onChange={e => edit({ ...draft, protocol: e.target.value as Stream['protocol'] })}>
          <option value="tcp">TCP</option><option value="udp">UDP</option>
        </select></Field>
      </div>
      {unsupported && <small className="danger-text">{node.os === 'windows' && draft.protocol === 'udp' ? 'Windows 版 Nginx 不支持 UDP。' : '机器未报告该协议的转发能力。'}可先取消启用，保存草稿。</small>}
      <div className="form-grid">
        <Field label="监听 IP" hint="127.0.0.1 仅本机可用。0.0.0.0 或 :: 将监听对应地址族的全部网卡。">
          <input required value={draft.listenIp} onChange={e => edit({ ...draft, listenIp: e.target.value })} />
        </Field>
        <Field label="监听端口"><input required type="number" min={1} max={65535} placeholder="1–65535" value={draft.port || ''} onChange={e => edit({ ...draft, port: Number(e.target.value) })} /></Field>
      </div>
      <Field label="转发目标" hint="上游组仅复用机器对应的后端、权重和负载均衡算法。四层转发不处理 HTTP 规则或 TLS 回源设置。">
        <select value={draft.upstreamId || ''} onChange={e => edit({ ...draft, upstreamId: e.target.value, target: '' })}>
          <option value="">直接填写后端</option>
          {groups.map(g => <option key={g.id} value={g.id} disabled={!usable(g, [draft.nodeId]) || g.algorithm === 'ip_hash'}>
            {g.name} · {algorithms[g.algorithm || 'round_robin']}{!usable(g, [draft.nodeId]) ? '（机器不可用）' : g.algorithm === 'ip_hash' ? '（不支持）' : ''}
          </option>)}
        </select>
      </Field>
      {group ? <small className="hint">{backendsFor(group, draft.nodeId).map(row => row.address).join('、')}</small> :
        <Field label="后端地址" hint="填写主机和端口，例如 127.0.0.1:9000 或 [::1]:9000。">
          <input required value={draft.target || ''} onChange={e => edit({ ...draft, target: e.target.value })} />
        </Field>}
      <label className="check"><input type="checkbox" checked={draft.enabled} onChange={e => edit({ ...draft, enabled: e.target.checked })} />启用转发</label>
    </FormDialog>}
    {deleting && <FormDialog title="删除四层转发" ok="删除草稿" danger close={() => remove(undefined)} submit={async () => {
      await request('/streams/' + ident(deleting.id), 'DELETE')
      remove(undefined); reload()
      Message.success('草稿已删除，请发布对应机器配置')
    }}>
      <p>删除「{deleting.name}」后，发布 {nodeName(nodes, deleting.nodeId)} 的配置将移除 {deleting.protocol.toUpperCase()} 入口 {listener(deleting)}。</p>
    </FormDialog>}
  </>
}
