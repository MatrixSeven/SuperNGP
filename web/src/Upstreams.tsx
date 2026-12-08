import { useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { IconDelete, IconPlus } from '@arco-design/web-react/icon'
import { ident, request, useResource } from './api'
import { blankUpstream } from './models'
import type { Backend, NodeRow, Site, Upstream } from './models'
import UpstreamForm, { algorithms, backendsFor, scopeLabel, usable } from './upstream-editor'
import { bindingNodes } from './node-ui'
import { Chip, ErrorBox, FormDialog, Grid, Heading, LinkButton, Panel, Refresh } from './ui'

function BackendSummary({ rows }: { rows: Backend[] }) {
  if (!rows.length) return <span className="hint">—</span>
  return (
    <div className="upstream-addresses" title={rows.map((row) => row.address).join('、')}>
      {rows.slice(0, 2).map((row, index) => (
        <code key={index}>
          {row.address}
          {row.backup ? ' · 备用' : ''}
        </code>
      ))}
      {rows.length > 2 && <span className="hint">还有 {rows.length - 2} 个后端</span>}
    </div>
  )
}

import { useHashRoute } from './router'

export default function Upstreams({ embedded = false, saved }: { embedded?: boolean; saved?: () => void }) {
  const { params, setParams } = useHashRoute()
  const search = params.get('q') || '', scope = params.get('upstreamScope') || '', worker = params.get('upstreamNode') || ''
  const setSearch = (q: string) => setParams({ tab: 'upstreams', q }, { replace: true })
  const setScope = (upstreamScope: string) => setParams({ tab: 'upstreams', upstreamScope })
  const setWorker = (upstreamNode: string) => setParams({ tab: 'upstreams', upstreamNode })
  const [selected, setSelected] = useState<string[]>([])
  const [editor, setEditor] = useState<Upstream>()
  const [deletion, setDeletion] = useState<Upstream[]>([])
  const { data, error, loading, reload } = useResource(async (signal) => {
    const [upstreams, nodes, sites] = await Promise.all([
      request<Upstream[]>('/upstreams', 'GET', undefined, signal),
      request<NodeRow[]>('/nodes?view=summary', 'GET', undefined, signal),
      request<Site[]>('/services?view=summary', 'GET', undefined, signal),
    ])
    return { upstreams, nodes, sites }
  }, [])
  const refresh = () => { reload(); saved?.() }
  const nodes = (data?.nodes || []).filter((n) => n.status !== 'retired')
  const upstreams = data?.upstreams || []
  const refs = new Map<string, Site[]>()
  for (const site of data?.sites || []) {
    const ids = new Set(site.routes.map((route) => route.upstreamId))
    for (const id of ids) {
      if (id) refs.set(id, [...(refs.get(id) || []), site])
    }
  }
  const query = search.trim().toLowerCase()
  const rows = upstreams.filter((group) => {
    if ((scope && (group.scope || 'shared') !== scope) || (worker && !usable(group, [worker]))) return false
    if (!query) return true
    const text = [
      group.name,
      scopeLabel(group, nodes),
      algorithms[group.algorithm || 'round_robin'],
      ...backendsFor(group, '').map((row) => row.address),
      ...Object.values(group.nodeServers || {}).flatMap((servers) => servers.map((row) => row.address)),
      ...(refs.get(group.id) || []).map((site) => site.name),
    ]
    return text.join(' ').toLowerCase().includes(query)
  })
  const checked = rows.filter((group) => selected.includes(group.id) && !refs.has(group.id))
  const filtersActive = !!(query || scope || worker)

  function create() {
    const draft = blankUpstream()
    if (scope === 'shared') draft.scope = 'shared'
    else if (worker) draft.nodeIds = [worker]
    setEditor(draft)
  }

  return (
    <>
      {!embedded && (
        <Heading title="上游服务" description="为反向代理配置后端、负载均衡和机器使用范围。">
          <Refresh click={reload} loading={loading} />
          <Button type="primary" icon={<IconPlus />} onClick={create}>
            新建上游组
          </Button>
        </Heading>
      )}
      <ErrorBox error={error} />
      <Panel
        title={embedded ? '上游服务组' : undefined}
        tools={
          embedded ? (
            <>
              <Refresh click={reload} loading={loading} />
              <Button type="primary" size="small" icon={<IconPlus />} onClick={create}>
                新建上游组
              </Button>
            </>
          ) : undefined
        }
        flush
      >
        <div className="toolbar upstream-toolbar">
          <input
            type="search"
            aria-label="搜索上游组"
            placeholder="搜索名称、后端地址或引用服务"
            value={search}
            onChange={(event) => {
              setSearch(event.target.value)
              setSelected([])
            }}
          />
          <select
            aria-label="筛选上游范围"
            value={scope}
            onChange={(event) => {
              setScope(event.target.value)
              setSelected([])
            }}
          >
            <option value="">全部范围</option>
            <option value="shared">共享上游</option>
            <option value="workers">指定机器</option>
          </select>
          <select
            aria-label="筛选机器"
            value={worker}
            onChange={(event) => {
              setWorker(event.target.value)
              setSelected([])
            }}
          >
            <option value="">全部机器</option>
            {nodes.map((node) => (
              <option key={node.id} value={node.id}>
                {node.name}
              </option>
            ))}
          </select>
          {filtersActive && (
            <LinkButton
              onClick={() => {
                setSearch('')
                setScope('')
                setWorker('')
                setSelected([])
              }}
            >
              清除筛选
            </LinkButton>
          )}
          <div className="actions upstream-bulk">
            <small className="hint">
              {filtersActive ? `匹配 ${rows.length} / ${upstreams.length} 组` : `共 ${upstreams.length} 组`}
            </small>
            <Button
              status="danger"
              icon={<IconDelete />}
              disabled={!checked.length || checked.length > 100}
              onClick={() => setDeletion(checked)}
            >
              {checked.length ? `删除所选（${checked.length}）` : '删除所选'}
            </Button>
            {checked.length > 100 && <small className="hint">单次最多删除 100 组</small>}
          </div>
        </div>
        <Grid
          rows={rows}
          rowKey={(group) => group.id}
          loading={loading && !data}
          empty={filtersActive ? '没有匹配的上游组' : '暂无上游组'}
          rowSelection={{
            selectedRowKeys: checked.map((group) => group.id),
            checkboxProps: (group) => ({
              disabled: refs.has(group.id),
              title: refs.has(group.id) ? '有服务引用' : '选择 ' + group.name,
            }),
            onChange: (keys) => setSelected(keys.map(String)),
          }}
          columns={[
            {
              title: '上游组',
              cell: (group) => (
                <>
                  <LinkButton onClick={() => setEditor(group)}>{group.name}</LinkButton>
                  <small className="subline">
                    {(group.scheme || 'http').toUpperCase()} · {algorithms[group.algorithm || 'round_robin']}
                  </small>
                </>
              ),
            },
            {
              title: '适用范围',
              cell: (group) => (
                <>
                  <Chip tone={group.scope === 'workers' ? 'neutral' : 'blue'}>
                    {group.scope === 'workers' ? '指定机器' : '共享'}
                  </Chip>
                  {group.scope === 'workers' && <small className="subline">{scopeLabel(group, nodes)}</small>}
                </>
              ),
            },
            {
              title: worker ? '当前机器的后端' : '后端配置',
              cell: (group) => {
                const overrides = Object.keys(group.nodeServers || {}).length
                return (
                  <>
                    <BackendSummary rows={backendsFor(group, worker)} />
                    {worker ? (
                      <small className="subline">
                        {group.nodeServers?.[worker] ? '节点专用' : '沿用默认'}
                      </small>
                    ) : (
                      overrides > 0 && <small className="subline">{overrides} 台机器有专用后端</small>
                    )}
                  </>
                )
              },
            },
            {
              title: '服务引用',
              cell: (group) => {
                const used = refs.get(group.id)
                return used ? (
                  <a
                    className="link-button"
                    title={used.map((site) => site.name).join('、')}
                    href={'#services?upstream=' + ident(group.id)}
                  >
                    {used.length} 个服务
                  </a>
                ) : (
                  <span className="hint">未引用</span>
                )
              },
            },
            {
              title: '操作',
              cell: (group) => (
                <div className="actions">
                  <LinkButton onClick={() => setEditor(group)}>配置</LinkButton>
                  {!refs.has(group.id) && <LinkButton onClick={() => setDeletion([group])}>删除</LinkButton>}
                </div>
              ),
            },
          ]}
        />
      </Panel>
      {editor && (
        <UpstreamForm initial={editor} nodes={bindingNodes(data?.nodes || [], [...(editor.nodeIds || []), ...Object.keys(editor.nodeServers || {})])}
          close={() => setEditor(undefined)} saved={refresh} />
      )}
      {deletion.length > 0 && (
        <FormDialog
          title="删除上游组"
          close={() => setDeletion([])}
          ok="确认删除"
          submit={async () => {
            await request('/upstreams/batch-delete', 'POST', { ids: deletion.map((group) => group.id) })
            Message.success(`已删除 ${deletion.length} 个上游组`)
            setDeletion([])
            setSelected([])
            refresh()
          }}
        >
          <p>将删除以下 {deletion.length} 个上游草稿。仍有服务引用的上游无法删除。</p>
          <ul className="upstream-delete-list">
            {deletion.map((group) => (
              <li key={group.id}>{group.name}</li>
            ))}
          </ul>
        </FormDialog>
      )}
    </>
  )
}
