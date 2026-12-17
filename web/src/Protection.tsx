import { useEffect, useRef, useState } from 'react'
import { Button } from '@arco-design/web-react'
import { IconDelete, IconPlus } from '@arco-design/web-react/icon'
import type { MatchRule, Protection } from './models'
import { Field, ErrorBox, LinkButton } from './ui'
import { useNetworkLists } from './NetworkLists'
import './protection.css'

function ListPicker({ selected, change }: {
  selected: { id: string }[]
  change: (value: { id: string }[]) => void
}) {
  const { data, reload, loading, error } = useNetworkLists()
  return <div className="guard-section">
    <div className="guard-title"><strong>IP 数据集拦截</strong>
      <div className="actions"><LinkButton onClick={reload}>{loading ? '加载中…' : '刷新'}</LinkButton>
        <a className="link-button" target="_blank" rel="noreferrer" href="#security?tab=networks">管理数据集 ↗</a>
      </div>
    </div>
    <ErrorBox error={error} />
    <small className="hint">按国家或地区设置黑白名单，请前往 <a className="link-button" target="_blank" rel="noreferrer" href="#security?tab=geo">地区访问控制 ↗</a>。</small>
    <small className="hint">{data?.length ? '拦截选中数据集中的来源 IP。请先确认 CDN 或前置代理的真实 IP 设置。' :
      '在「管理数据集」添加国家或地区、订阅 IP 库，返回这里刷新后即可勾选。'}</small>
    {data?.map(item => {
      const checked = selected.some(ref => ref.id === item.id)
      return <label className="check" key={item.id}>
        <input type="checkbox" checked={checked} onChange={() => change(checked ? selected.filter(x => x.id !== item.id) : [...selected, { id: item.id }])} />
        {item.name}<small className="hint">{item.regions?.join('、') || '外部订阅'} · {item.count.toLocaleString()} 个网段</small>
      </label>
    })}
  </div>
}

export function ProtectionEditor({ value, change, focus }: { focus?: boolean; value?: Protection; change: (p?: Protection) => void }) {
  const [opened, setOpened] = useState(!!value || !!focus)
  const section = useRef<HTMLDetailsElement>(null)
  useEffect(() => {
    if (focus) section.current?.scrollIntoView({ block: 'center' })
  }, [focus])
  const { rate, blocks = [], lists = [], maintenance } = value || {}
  const update = (patch: Protection) => {
    const next = { ...value, ...patch }
    change(next.rate || next.blocks?.length || next.lists?.length || next.maintenance ? next : undefined)
  }
  const edit = (index: number, patch: Partial<MatchRule>) =>
    update({ blocks: blocks.map((rule, i) => i === index ? { ...rule, ...patch } : rule) })
  const summary = [rate && (rate.observe ? '限流观察' : '限流'), (blocks.length + lists.length > 0) && '拦截 ' + (blocks.length + lists.length), maintenance && '维护中']
  return <details ref={section} className="form-section-collapse" open={opened} onToggle={e => setOpened(e.currentTarget.open)}>
    <summary>HTTP 防护与维护页 <small>{summary.filter(Boolean).join(' · ') || '未启用'}</small></summary>
    <div className="guard-section">
      <label className="check"><input type="checkbox" checked={!!rate}
        onChange={e => update({ rate: e.target.checked ? { prefix: '/', rps: 10, burst: 20, observe: true } : undefined })} />按来源 IP 限流</label>
      {rate && <>
        <div className="guard-rate">
          <Field label="路径前缀"><input required value={rate.prefix || ''} placeholder="/" onChange={e => update({ rate: { ...rate, prefix: e.target.value } })} /></Field>
          <Field label="每秒次数"><input type="number" required min={1} max={100000} value={rate.rps || ''} onChange={e => update({ rate: { ...rate, rps: Number(e.target.value) } })} /></Field>
          <Field label="突发量"><input type="number" min={0} max={100000} value={rate.burst ?? 0} onChange={e => update({ rate: { ...rate, burst: Number(e.target.value) } })} /></Field>
        </div>
        <label className="check"><input type="checkbox" checked={!!rate.observe} onChange={e => update({ rate: { ...rate, observe: e.target.checked } })} />仅观察，不拦截</label>
        <small className="hint">{rate.observe ? '超限时继续放行。启用访问日志后可查看「限流观察」记录。' : '超出频率且用完突发量时，直接返回 429。'}</small>
      </>}
    </div>
    <div className="guard-section">
      <div className="guard-title"><strong>请求拦截</strong><Button size="small" icon={<IconPlus />} disabled={blocks.length >= 32}
        onClick={() => update({ blocks: [...blocks, { field: 'ua', match: 'contains', value: '' }] })}>添加条件</Button></div>
      {blocks.length > 0 && <small className="hint">任一条件命中即返回 403。按文字匹配，仅路径区分大小写。</small>}
      {blocks.map((rule, i) => <div className="guard-rule" key={i}>
        <select aria-label="匹配字段" value={rule.field} onChange={e => edit(i, { field: e.target.value as MatchRule['field'], header: undefined })}>
          <option value="ua">User-Agent</option><option value="path">请求路径</option><option value="header">请求头</option>
        </select>
        {rule.field === 'header' && <input aria-label="请求头名称" required maxLength={43} value={rule.header || ''} onChange={e => edit(i, { header: e.target.value })} placeholder="X-Client" />}
        <select aria-label="匹配方式" value={rule.match} onChange={e => edit(i, { match: e.target.value as MatchRule['match'] })}>
          <option value="contains">包含</option><option value="equals">等于</option><option value="prefix">开头是</option>
        </select>
        <input aria-label="匹配文字" required value={rule.value} onChange={e => edit(i, { value: e.target.value })} placeholder={rule.field === 'path' ? '/.git/' : '匹配文字'} />
        <Button aria-label="删除条件" type="text" status="danger" icon={<IconDelete />} onClick={() => update({ blocks: blocks.filter((_, j) => i !== j) })} />
      </div>)}
    </div>
    {opened && <ListPicker selected={lists} change={lists => update({ lists })} />}
    <div className="guard-section">
      <label className="check"><input type="checkbox" checked={!!maintenance}
        onChange={e => update({ maintenance: e.target.checked ? {} : undefined })} />启用维护页</label>
      {maintenance && <>
        <Field label="维护提示" hint="发布后生效。除例外路径与当前证书验证外，所有域名返回 503。">
          <input value={maintenance.message || ''} onChange={e => update({ maintenance: { ...maintenance, message: e.target.value } })} placeholder="服务维护中，请稍后重试。" />
        </Field>
        <Field label="例外路径前缀（可选）" hint="每行一个，仍执行访问控制。">
          <textarea rows={2} placeholder="/health" value={maintenance.except?.join('\n') || ''} onChange={e =>
            update({ maintenance: { ...maintenance, except: e.target.value.split('\n') } })} />
        </Field>
      </>}
    </div>
  </details>
}
