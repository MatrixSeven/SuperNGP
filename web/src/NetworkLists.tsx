import { useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { IconPlus } from '@arco-design/web-react/icon'
import { ident, message, request, time, useResource } from './api'
import { bytes } from './models'
import { Chip, ErrorBox, Field, FormDialog, Grid, LinkButton, Panel, Refresh, Segments } from './ui'

interface NetworkList {
  id: string
  name: string
  regions?: string[]
  url?: string
  daily?: boolean
  count: number
  size: number
  updated: string
  error?: string
  digest: string
}
export function useNetworkLists() {
  return useResource((signal) => request<NetworkList[]>('/network-lists', 'GET', undefined, signal), [])
}

export function NetworkLists() {
  const { data, loading, error, reload } = useNetworkLists()
  const [create, setCreate] = useState(false)
  const [deleting, setDeleting] = useState<NetworkList>()
  const [busy, setBusy] = useState('')
  const [kind, setKind] = useState('geo')
  const [name, setName] = useState('')
  const [regions, setRegions] = useState('')
  const [url, setURL] = useState('')
  const [daily, setDaily] = useState(false)

  async function refresh(item: NetworkList) {
    setBusy(item.id)
    try {
      const updated = await request<NetworkList>('/network-lists/' + ident(item.id) + '/refresh', 'POST')
      Message.success(item.digest === updated.digest ? '网段未变化，无需下发' : '网段已更新，已发布的引用会自动同步')
      reload()
    } catch (e) { Message.error(message(e)) }
    finally { setBusy('') }
  }
  return <>
    <Panel title="地区与外部 IP 库" tools={<>
      <Refresh loading={loading} click={reload} />
      <Button type="primary" icon={<IconPlus />} onClick={() => {
        setName(''); setRegions(''); setURL(''); setDaily(false); setKind('geo'); setCreate(true)
      }}>新建数据集</Button>
    </>}>
      <p className="hint">按国家或地区设置黑白名单，请前往 <a className="link-button" href="#security?tab=geo">安全与拦截 → 地区访问控制</a>。</p>
      <p className="hint">新建后在服务编辑的「HTTP 防护与维护页」中勾选并发布。同机共享文件，后续网段变化会自动下发到已引用的机器。</p>
      <p className="hint">地区数据来自 <a className="link-button" href="#geoip">IP 地理位置库</a>。更新 MMDB 后自动重新生成。大量网段会增加机器内存和热加载耗时。</p>
      <ErrorBox error={error} />
      <Grid<NetworkList> loading={loading} rows={data || []} rowKey={item => item.id} empty="暂无数据集，支持按地区生成或订阅外部 IP 名单" columns={[
        { title: '名称与来源', cell: item => <><strong>{item.name}</strong><small className="subline">
          {item.regions?.join('、') || (item.url && new URL(item.url).hostname)}</small></> },
        { title: '网段', cell: item => <>{item.count.toLocaleString()}<small className="subline">{bytes(item.size)}</small></> },
        { title: '更新方式', cell: item => <Chip>{item.regions?.length ? '跟随 MMDB' : item.daily ? '每天' : '手动'}</Chip> },
        { title: '最近成功', cell: item => <>{time(item.updated)}{item.error && <ErrorBox error={'沿用上次版本 · ' + item.error} />}</> },
        { title: '操作', cell: item => <div className="actions">
          <Button type="text" size="small" disabled={!!busy} loading={busy === item.id} onClick={() => refresh(item)}>更新</Button>
          <LinkButton danger onClick={() => setDeleting(item)}>删除</LinkButton>
        </div> },
      ]} />
    </Panel>
    {create && <FormDialog title="新建 IP 数据集" ok="生成数据集" close={() => setCreate(false)} submit={async () => {
      const item = await request<NetworkList>('/network-lists', 'POST', kind === 'geo' ?
        { name, regions: regions.split(/[,，、\n]+/).map(v => v.trim()).filter(Boolean) } : { name, url, daily })
      Message.success('已合并为 ' + item.count.toLocaleString() + ' 个网段')
      setCreate(false)
      reload()
    }}>
      <Segments items={[['geo', '国家或地区'], ['feed', '外部订阅']]} value={kind} onChange={setKind} />
      <Field label="数据集名称"><input required value={name} onChange={e => setName(e.target.value)} /></Field>
      {kind === 'geo' ? <Field label="国家或地区" hint="国家填两位代码，如 US、JP。省份可填 CN/Guangdong。每行一个，地区名称以当前数据库为准。">
        <textarea rows={4} value={regions} required placeholder={'US\nJP'} onChange={e => setRegions(e.target.value)} />
      </Field> : <>
        <Field label="公开 HTTPS 订阅地址" hint="每行一个 IP 或 CIDR。支持 # 和分号注释，最多 32 MiB。">
          <input type="url" required value={url} onChange={e => setURL(e.target.value)} placeholder="https://example.com/deny.txt" />
        </Field>
        <label className="check"><input type="checkbox" checked={daily} onChange={e => setDaily(e.target.checked)} />每日更新，失败时继续使用上个有效版本</label>
      </>}
    </FormDialog>}
    {deleting && <FormDialog danger title={'删除数据集 ' + deleting.name} close={() => setDeleting(undefined)} ok="删除" submit={async () => {
      await request('/network-lists/' + ident(deleting.id), 'DELETE')
      setDeleting(undefined)
      reload()
    }}>删除后无法再次选择。请先解除服务引用并发布。</FormDialog>}
  </>
}
