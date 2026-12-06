import { useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { IconPlus } from '@arco-design/web-react/icon'
import { ident, request, useResource } from './api'
import {
  Chip,
  ErrorBox,
  Field,
  FormDialog,
  Grid,
  Heading,
  LinkButton,
  Panel,
  Refresh,
  Segments,
} from './ui'
import { blankSite, blankUpstream } from './models'
import type { Backend, Cert, NodeRow, Route, Site, Upstream } from './models'
import { NodeChecks, NodeSheet, PublishDialog, Revisions } from './node-ui'

const algorithms: Record<string, string> = {
  round_robin: '加权轮询',
  least_conn: '最少连接',
  ip_hash: 'IP 哈希',
}
function SiteForm({
  initial,
  nodes,
  upstreams,
  certs,
  close,
  saved,
}: {
  initial: Site
  nodes: NodeRow[]
  upstreams: Upstream[]
  certs: Cert[]
  close: () => void
  saved: () => void
}) {
  const [site, setSite] = useState(initial),
    [domains, setDomains] = useState(initial.domains.join('\n'))
  function field<K extends keyof Site>(key: K, v: Site[K]) {
    setSite((p) => ({ ...p, [key]: v }))
  }
  function route(i: number, patch: Partial<Route>) {
    field(
      'routes',
      site.routes.map((r, j) => (j === i ? { ...r, ...patch } : r)),
    )
  }
  return (
    <FormDialog
      wide
      title={site.id ? '编辑服务' : '新建反向代理服务'}
      close={close}
      ok="保存配置"
      submit={async () => {
        const payload = {
          ...site,
          domains: domains
            .trim()
            .split(/[\s,，]+/)
            .filter(Boolean),
        }
        if (!payload.domains.length || !site.routes.length) throw Error('请至少添加一个域名和一条路由')
        await request(
          '/services' + (site.id ? '/' + ident(site.id) : ''),
          site.id ? 'PUT' : 'POST',
          payload,
        )
        saved()
        close()
        Message.success('服务配置已保存')
      }}
    >
      <div className="form-grid">
        <Field label="服务名称">
          <input required value={site.name} onChange={(e) => field('name', e.target.value)} />
        </Field>
        <Field label="绑定域名" hint="多个域名用空格、逗号或换行分开">
          <textarea
            required
            rows={2}
            value={domains}
            onChange={(e) => setDomains(e.target.value)}
            placeholder="app.example.com"
          />
        </Field>
      </div>
      <div className="form-grid">
        <Field label="HTTP 监听端口">
          <input
            type="number"
            required
            min={0}
            max={65535}
            value={site.httpPort}
            onChange={(e) => field('httpPort', Number(e.target.value))}
          />
        </Field>
        <Field label="HTTPS 监听端口" hint="0 表示关闭该监听">
          <input
            type="number"
            min={0}
            max={65535}
            required
            value={site.httpsPort}
            onChange={(e) => field('httpsPort', Number(e.target.value))}
          />
        </Field>
      </div>
      <Field label="TLS 证书">
        <select
          value={site.certificateId || ''}
          required={site.httpsPort > 0}
          onChange={(e) => field('certificateId', e.target.value)}
        >
          <option value="">选择证书</option>
          {certs.map((c) => (
            <option key={c.id} value={c.id}>
              {c.name}
            </option>
          ))}
        </select>
      </Field>
      <div className="checks">
        <label className="check">
          <input
            type="checkbox"
            checked={site.enabled}
            onChange={(e) => field('enabled', e.target.checked)}
          />
          启用服务
        </label>
        <label className="check">
          <input
            type="checkbox"
            checked={site.redirectHttps}
            onChange={(e) => field('redirectHttps', e.target.checked)}
          />
          HTTP 跳转 HTTPS
        </label>
      </div>
      <h3>目标 Worker</h3>
      <NodeChecks nodes={nodes} value={site.nodeIds || []} change={(v) => field('nodeIds', v)} />
      <div className="panel-head slim">
        <h3>反向代理路由</h3>
        <Button
          onClick={() =>
            field('routes', [
              ...site.routes,
              { path: '/', target: '', webSocket: false, timeoutSeconds: 60 },
            ])
          }
        >
          添加路由
        </Button>
      </div>
      {site.routes.map((r, i) => (
        <div key={i} className="form-block stack">
          <div className="form-grid">
            <Field label="路径前缀">
              <input required value={r.path} onChange={(e) => route(i, { path: e.target.value })} />
            </Field>
            <Field label="代理方式">
              <select
                value={r.target !== undefined || r.upstreamId === undefined ? 'url' : 'group'}
                onChange={(e) =>
                  route(
                    i,
                    e.target.value === 'url'
                      ? { upstreamId: undefined, target: '' }
                      : { upstreamId: upstreams[0]?.id || '', target: undefined },
                  )
                }
              >
                <option value="url">目标 URL</option>
                <option value="group">上游组</option>
              </select>
            </Field>
            {r.target !== undefined || r.upstreamId === undefined ? (
              <Field label="代理目标">
                <input
                  required
                  type="url"
                  value={r.target || ''}
                  placeholder="http://127.0.0.1:8080"
                  onChange={(e) => route(i, { target: e.target.value })}
                />
              </Field>
            ) : (
              <Field label="上游组">
                <select
                  required
                  value={r.upstreamId}
                  onChange={(e) => route(i, { upstreamId: e.target.value })}
                >
                  <option value="">选择上游组</option>
                  {upstreams.map((u) => (
                    <option key={u.id} value={u.id}>
                      {u.name}
                    </option>
                  ))}
                </select>
              </Field>
            )}
            <Field label="超时（秒）">
              <input
                type="number"
                min={1}
                max={3600}
                value={r.timeoutSeconds || 60}
                onChange={(e) => route(i, { timeoutSeconds: Number(e.target.value) })}
              />
            </Field>
          </div>
          <div className="checks">
            <label className="check">
              <input
                type="checkbox"
                checked={r.webSocket}
                onChange={(e) => route(i, { webSocket: e.target.checked })}
              />
              WebSocket
            </label>
            <label className="check">
              <input
                type="checkbox"
                checked={!!r.stripPrefix}
                onChange={(e) => route(i, { stripPrefix: e.target.checked })}
              />
              移除路径前缀
            </label>
            {site.routes.length > 1 && (
              <LinkButton
                onClick={() =>
                  field(
                    'routes',
                    site.routes.filter((_, j) => j !== i),
                  )
                }
              >
                移除此路由
              </LinkButton>
            )}
          </div>
        </div>
      ))}
    </FormDialog>
  )
}
function UpstreamForm({
  initial,
  close,
  saved,
}: {
  initial: Upstream
  close: () => void
  saved: () => void
}) {
  const [item, set] = useState(initial)
  const server = (i: number, fields: Partial<Backend>) =>
    set({ ...item, servers: item.servers.map((s, j) => (i === j ? { ...s, ...fields } : s)) })
  return (
    <FormDialog
      title={item.id ? '编辑上游组' : '创建上游组'}
      close={close}
      submit={async () => {
        await request(
          '/upstreams' + (item.id ? '/' + ident(item.id) : ''),
          item.id ? 'PUT' : 'POST',
          item,
        )
        saved()
        close()
      }}
    >
      <Field label="上游组名称">
        <input required value={item.name} onChange={(e) => set({ ...item, name: e.target.value })} />
      </Field>
      <div className="form-grid">
        <Field label="转发协议">
          <select
            value={item.scheme || 'http'}
            onChange={(e) => set({ ...item, scheme: e.target.value })}
          >
            <option>http</option>
            <option>https</option>
          </select>
        </Field>
        <Field label="负载均衡算法">
          <select value={item.algorithm} onChange={(e) => set({ ...item, algorithm: e.target.value })}>
            {Object.entries(algorithms).map(([id, label]) => (
              <option key={id} value={id}>
                {label}
              </option>
            ))}
          </select>
        </Field>
      </div>
      <div className="panel-head slim">
        <h3>后端服务器</h3>
        <Button
          onClick={() =>
            set({ ...item, servers: [...item.servers, { address: '', weight: 1, backup: false }] })
          }
        >
          添加后端
        </Button>
      </div>
      {item.servers.map((s, i) => (
        <div key={i} className="form-block stack">
          <div className="form-grid">
            <Field label="地址与端口">
              <input
                required
                value={s.address}
                placeholder="10.0.0.10:8080"
                onChange={(e) => server(i, { address: e.target.value })}
              />
            </Field>
            <Field label="权重">
              <input
                required
                type="number"
                min={1}
                value={s.weight || 1}
                onChange={(e) => server(i, { weight: Number(e.target.value) })}
              />
            </Field>
          </div>
          <div className="actions">
            <label className="check">
              <input
                type="checkbox"
                checked={s.backup}
                onChange={(e) => server(i, { backup: e.target.checked })}
              />
              备用节点
            </label>
            {item.servers.length > 1 && (
              <LinkButton
                onClick={() => set({ ...item, servers: item.servers.filter((_, j) => j !== i) })}
              >
                移除
              </LinkButton>
            )}
          </div>
        </div>
      ))}
    </FormDialog>
  )
}
export default function Services() {
  const [tab, setTab] = useState<'sites' | 'upstreams' | 'publish'>('sites'),
    [site, setSite] = useState<Site>(),
    [group, setGroup] = useState<Upstream>(),
    [publish, setPublish] = useState(false),
    [search, setSearch] = useState(''),
    [focus, setFocus] = useState(''),
    [del, setDel] = useState<{ path: string; name: string }>()
  const { data, error, loading, reload } = useResource(
    async (s) => {
      const [sites, groups, nodes, certs] = await Promise.all([
        request<Site[]>('/services', 'GET', undefined, s),
        request<Upstream[]>('/upstreams', 'GET', undefined, s),
        request<NodeRow[]>('/nodes', 'GET', undefined, s),
        request<Cert[]>('/certificates', 'GET', undefined, s),
      ])
      return { sites, groups, nodes, certs }
    },
    [],
    12000,
  )
  const nodes = data?.nodes || [],
    services = data?.sites || [],
    upstreams = data?.groups || [],
    focused = nodes.find((n) => n.id === focus)
  return (
    <>
      <Heading title="服务与路由" description="配置反向代理和上游，按目标节点发布并核对生效版本。">
        <Refresh click={reload} loading={loading} />
        <Button onClick={() => setPublish(true)}>批量发布</Button>
        {tab !== 'publish' && (
          <Button
            type="primary"
            icon={<IconPlus />}
            onClick={() => (tab === 'sites' ? setSite(blankSite()) : setGroup(blankUpstream()))}
          >
            {tab === 'sites' ? '新建服务' : '新建上游组'}
          </Button>
        )}
      </Heading>
      <ErrorBox error={error} />
      <div className="tabs-line">
        <Segments
          value={tab}
          onChange={setTab}
          items={[
            ['sites', '反向代理服务'],
            ['upstreams', '上游组'],
            ['publish', '配置发布'],
          ]}
        />
      </div>
      {tab === 'sites' ? (
        <Panel
          title="服务清单"
          tools={
            <input
              className="compact-select"
              aria-label="搜索服务"
              placeholder="搜索服务或域名"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
            />
          }
          flush
        >
          <Grid
            rows={services.filter((s) =>
              [s.name, ...s.domains].join(' ').toLowerCase().includes(search.toLowerCase()),
            )}
            empty="暂无反向代理服务"
            rowKey={(s) => s.id}
            columns={[
              {
                title: '服务 / 域名',
                cell: (s) => (
                  <>
                    <LinkButton onClick={() => setSite(s)}>{s.name}</LinkButton>
                    <small className="subline">{s.domains.join('、')}</small>
                  </>
                ),
              },
              {
                title: '状态',
                cell: (s) => (
                  <Chip tone={s.enabled ? 'good' : 'neutral'}>{s.enabled ? '启用' : '停用'}</Chip>
                ),
              },
              {
                title: '监听端口',
                cell: (s) =>
                  [s.httpPort ? 'HTTP ' + s.httpPort : '', s.httpsPort ? 'HTTPS ' + s.httpsPort : '']
                    .filter(Boolean)
                    .join(' · '),
              },
              { title: '路由', cell: (s) => s.routes.map((r) => r.path).join('、') },
              {
                title: '目标 Worker',
                cell: (s) =>
                  nodes
                    .filter((n) => s.nodeIds?.includes(n.id))
                    .map((n) => n.name)
                    .join('、') || '未分配',
              },
              {
                title: '操作',
                cell: (s) => (
                  <div className="actions">
                    <LinkButton onClick={() => setSite(s)}>编辑</LinkButton>
                    <LinkButton
                      onClick={() => setDel({ path: '/services/' + ident(s.id), name: s.name })}
                    >
                      删除
                    </LinkButton>
                  </div>
                ),
              },
            ]}
          />
        </Panel>
      ) : tab === 'upstreams' ? (
        <Panel title="负载均衡上游" flush>
          <Grid
            rows={upstreams}
            rowKey={(u) => u.id}
            empty="暂无上游组"
            columns={[
              {
                title: '上游组',
                cell: (u) => <LinkButton onClick={() => setGroup(u)}>{u.name}</LinkButton>,
              },
              { title: '算法', cell: (u) => algorithms[u.algorithm] || u.algorithm },
              { title: '协议', cell: (u) => u.scheme || 'http' },
              { title: '后端地址', cell: (u) => u.servers.map((s) => s.address).join('、') },
              {
                title: '操作',
                cell: (u) => (
                  <div className="actions">
                    <LinkButton onClick={() => setGroup(u)}>编辑</LinkButton>
                    <LinkButton
                      onClick={() => setDel({ path: '/upstreams/' + ident(u.id), name: u.name })}
                    >
                      删除
                    </LinkButton>
                  </div>
                ),
              },
            ]}
          />
        </Panel>
      ) : (
        <Panel title="逐节点发布状态" flush>
          <Grid
            rows={nodes}
            rowKey={(n) => n.id}
            columns={[
              { title: '目标 Worker', cell: (n) => n.name },
              { title: '目标 / 已生效版本', cell: (n) => <Revisions node={n} /> },
              {
                title: '操作',
                cell: (n) => <LinkButton onClick={() => setFocus(n.id)}>预览、发布与回退</LinkButton>,
              },
            ]}
          />
        </Panel>
      )}
      {site && (
        <SiteForm
          initial={site}
          nodes={nodes}
          upstreams={upstreams}
          certs={data?.certs || []}
          close={() => setSite(undefined)}
          saved={reload}
        />
      )}
      {group && <UpstreamForm initial={group} close={() => setGroup(undefined)} saved={reload} />}
      {publish && (
        <PublishDialog nodes={nodes} preselected={[]} close={() => setPublish(false)} saved={reload} />
      )}
      {focused && (
        <NodeSheet node={focused} sites={services} saved={reload} close={() => setFocus('')} />
      )}
      {del && (
        <FormDialog
          title="删除配置"
          close={() => setDel(undefined)}
          ok="删除"
          submit={async () => {
            await request(del.path, 'DELETE')
            setDel(undefined)
            reload()
          }}
        >
          <p>确认删除「{del.name}」？</p>
        </FormDialog>
      )}
    </>
  )
}
