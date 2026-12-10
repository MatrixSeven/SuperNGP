import { useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { ident, request } from './api'
import type { AccessPolicy, Site } from './models'
import { Chip, Field, FormDialog, Grid, LinkButton, Panel } from './ui'

export const referencesPolicy = (site: Site, id: string) =>
  site.accessPolicyId === id || site.routes.some((route) => route.accessPolicyId === id)

export function PolicySelect({ value, policies, onChange, route }: {
  value?: string
  policies: AccessPolicy[]
  onChange: (id: string) => void
  route?: boolean
}) {
  return <Field label={route ? '路径访问控制' : '站点访问控制'}>
    <select value={value || ''} onChange={(e) => onChange(e.target.value)}>
      <option value="">{route ? '继承站点规则' : '未绑定策略组'}</option>
      {policies.map((policy) => <option value={policy.id} key={policy.id}>
        {policy.name} · {policy.mode === 'allow_only' ? '白名单' : '黑名单'}
      </option>)}
    </select>
  </Field>
}

function PolicyEditor({ initial, close, reload }: {
  initial: AccessPolicy
  close: () => void
  reload: () => void
}) {
  const [policy, setPolicy] = useState(initial)
  const [bulk, setBulk] = useState('')
  const changed = !!bulk.trim() || JSON.stringify(policy) !== JSON.stringify(initial)
  const command = policy.mode === 'allow_only' ? 'allow' : 'deny'
  const preview = [...policy.entries.filter((entry) => entry.cidr.trim()).map((entry) =>
    command + ' ' + entry.cidr.trim() + ';'), (command === 'allow' ? 'deny' : 'allow') + ' all;'].join('\n')
  async function save(publish: boolean) {
    await request('/access-policies' + (policy.id ? '/' + ident(policy.id) : ''), policy.id ? 'PUT' : 'POST', policy)
    Message.success('已保存，发布关联机器后生效')
    reload()
    close()
    if (publish) location.hash = '#nodes?tab=publish&publishCenter=1'
  }
  return <FormDialog embedded title={initial.id ? '编辑访问策略' : '新建访问策略'} close={close}
    changed={changed} reset={() => { setPolicy(initial); setBulk('') }}
    ok={initial.id ? '保存并立即发布' : '保存草稿'} submit={() => save(!!initial.id)}
    secondaryOK="保存草稿" secondarySubmit={initial.id ? () => save(false) : undefined}>
    <div className="form-grid">
      <Field label="策略名称">
        <input required value={policy.name} onChange={(e) => setPolicy({ ...policy, name: e.target.value })} />
      </Field>
      <Field label="模式">
        <select value={policy.mode} onChange={(e) => setPolicy({ ...policy, mode: e.target.value as AccessPolicy['mode'] })}>
          <option value="allow_only">白名单 · 仅允许列表内 IP</option>
          <option value="deny_only">黑名单 · 拒绝列表内 IP</option>
        </select>
      </Field>
    </div>
    <p className="hint">规则使用 Nginx 看到的客户端地址。经过 CDN 或外部代理时，请核对机器实际收到的来源 IP。</p>
    {policy.entries.map((entry, i) => <div className="acl-entry" key={i}>
      <Field label={'IP / CIDR ' + (i + 1)}>
        <input required value={entry.cidr} placeholder="203.0.113.10/32" onChange={(e) => {
          const entries = policy.entries.map((row, j) => j === i ? { ...row, cidr: e.target.value } : row)
          setPolicy({ ...policy, entries })
        }} />
      </Field>
      <Field label={'备注 ' + (i + 1)}>
        <input value={entry.note || ''} onChange={(e) => {
          const entries = policy.entries.map((row, j) => j === i ? { ...row, note: e.target.value } : row)
          setPolicy({ ...policy, entries })
        }} />
      </Field>
      <LinkButton danger onClick={() => setPolicy({ ...policy, entries: policy.entries.filter((_, j) => i !== j) })}>删除</LinkButton>
    </div>)}
    <div className="actions"><Button onClick={() => setPolicy({ ...policy, entries: [...policy.entries, { cidr: '' }] })}>添加一条</Button></div>
    <Field label="批量粘贴 IP / CIDR" hint="每行一个地址，# 后面可以填写备注">
      <textarea rows={3} value={bulk} onChange={(e) => setBulk(e.target.value)} />
    </Field>
    <div className="actions"><Button disabled={!bulk.trim()} onClick={() => {
      const entries = bulk.split(/\r?\n/).flatMap((line) => {
        const [cidr, ...rest] = line.split('#')
        return cidr.trim() ? [{ cidr: cidr.trim(), note: rest.join('#').trim() }] : []
      })
      setPolicy((p) => ({ ...p, entries: [...p.entries.filter((entry) => entry.cidr.trim()), ...entries] }))
      setBulk('')
    }}>追加规则</Button></div>
    <Field label="Nginx 指令预览"><pre className="acl-preview">{preview}</pre></Field>
  </FormDialog>
}

export default function AccessPolicies({ policies, services, reload, loading }: {
  policies: AccessPolicy[]
  services: Site[]
  reload: () => void
  loading?: boolean
}) {
  const [editing, setEdit] = useState<AccessPolicy>()
  const [deleting, setDelete] = useState<AccessPolicy>()
  if (editing) return <Panel title={editing.id ? '编辑访问策略' : '新建访问策略'}>
    <PolicyEditor initial={editing} close={() => setEdit(undefined)} reload={reload} />
  </Panel>
  return <>
    <Panel title="访问策略组" flush tools={
      <Button type="primary" onClick={() => setEdit({ id: '', name: '', mode: 'allow_only', entries: [] })}>新建策略组</Button>
    }>
      <Grid rows={policies} loading={loading} rowKey={(item) => item.id} empty="暂无访问策略组" columns={[
        { title: '策略名称', cell: (item) => <LinkButton onClick={() => setEdit(item)}>{item.name}</LinkButton> },
        { title: '模式', cell: (item) => <Chip tone={item.mode === 'allow_only' ? 'good' : 'warn'}>{item.mode === 'allow_only' ? '白名单' : '黑名单'}</Chip> },
        { title: '规则', cell: (item) => <><strong>{item.entries.length} 条</strong><small className="subline mono">{item.entries.slice(0, 2).map((row) => row.cidr).join('、')}</small></> },
        { title: '引用服务', cell: (item) => <a href={'#services?tab=sites&policy=' + ident(item.id)} className="link-button">
          {services.filter((site) => referencesPolicy(site, item.id)).length} 个服务</a> },
        { title: '操作', cell: (item) => <div className="actions">
          <LinkButton onClick={() => setEdit(item)}>编辑</LinkButton><LinkButton danger onClick={() => setDelete(item)}>删除</LinkButton>
        </div> },
      ]} />
    </Panel>
    {deleting && <FormDialog danger title={'删除策略组 ' + deleting.name} close={() => setDelete(undefined)} ok="删除"
      submit={async () => {
        await request('/access-policies/' + ident(deleting.id), 'DELETE')
        reload()
        setDelete(undefined)
      }}>
      <p>解除所有服务及路由的引用后，可以删除此策略组。</p>
    </FormDialog>}
  </>
}
