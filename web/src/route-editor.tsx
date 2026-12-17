import type { AccessPolicy, NodeRow, Route, Upstream } from './models'
import { nodeName, scopeLabel, usable } from './upstream-editor'
import { Field, LinkButton } from './ui'
import { PolicySelect } from './AccessPolicies'
import { OriginTLSFields, UpstreamProbe } from './origin'

export function RouteEditor({
  route: r,
  savedSiteId,
  routeIndex,
  nodes,
  targetIds,
  upstreams,
  policies,
  change,
  remove,
}: {
  route: Route
  savedSiteId?: string
  routeIndex: number
  nodes: NodeRow[]
  targetIds: string[]
  upstreams: Upstream[]
  policies?: AccessPolicy[]
  change: (v: Route) => void
  remove?: () => void
}) {
  const isStatic = r.type === 'static',
    useGroup = !isStatic && r.upstreamId !== undefined && r.target === undefined
  const choices = upstreams.filter((u) => usable(u, targetIds)),
    selected = upstreams.find((u) => u.id === r.upstreamId)
  const incompatible = useGroup && r.upstreamId && !choices.some((u) => u.id === r.upstreamId)
  const paths = r.staticPaths || {},
    pathIds = [...new Set([...targetIds, ...Object.keys(paths)])]
  const patch = (v: Partial<Route>) => change({ ...r, ...v })
  function switchType(type: string) {
    if (type === 'static') {
      change({
        path: r.path,
        accessPolicyId: r.accessPolicyId,
        type: 'static',
        webSocket: false,
        staticPaths: {},
        index: 'index.html',
        spaFallback: false,
      })
      return
    }
    change({
      path: r.path,
      accessPolicyId: r.accessPolicyId,
      type: 'proxy',
      match: r.match,
      proxyHost: r.proxyHost,
      webSocket: !isStatic && r.webSocket,
      sse: !isStatic && r.sse,
      cacheStatic: !isStatic && r.cacheStatic,
      stripPrefix: !isStatic && r.stripPrefix,
      timeoutSeconds: r.timeoutSeconds || 60,
      ...(type === 'group' ? { upstreamId: choices[0]?.id || '' } : { target: '' }),
    })
  }
  return (
    <div className="form-block stack">
      <div className="form-grid">
        <Field label={isStatic ? '路径前缀' : '匹配路径'} hint={isStatic ? '静态前缀以 / 结尾，例如 /assets/' : undefined}>
          <input required value={r.path} onChange={(e) => patch({ path: e.target.value })} />
        </Field>
        <Field label="路由方式">
          <select
            value={isStatic ? 'static' : useGroup ? 'group' : 'url'}
            onChange={(e) => switchType(e.target.value)}
          >
            <option value="url">代理到 URL</option>
            <option value="group">代理到上游组</option>
            <option value="static">机器本地静态目录</option>
          </select>
        </Field>
      </div>
      {policies && (
        <PolicySelect route value={r.accessPolicyId} policies={policies} onChange={(id) => patch({ accessPolicyId: id || undefined })} />
      )}
      {isStatic ? (
        <>
          <p className="hint">
            填写每台机器上已存在且可读取的绝对目录。发布时由对应机器检查目录。
          </p>
          {pathIds.map((id) => (
            <div className="static-path" key={id}>
              <Field
                label={nodeName(nodes, id) + ' · 静态目录'}
                hint={targetIds.includes(id) ? undefined : '预留给后续迁移的目录'}
              >
                <input
                  required={targetIds.includes(id)}
                  value={paths[id] || ''}
                  placeholder={
                    nodes.find((n) => n.id === id)?.os === 'windows' ? 'D:\\www\\site' : '/srv/www/site'
                  }
                  onChange={(e) => patch({ staticPaths: { ...paths, [id]: e.target.value } })}
                />
              </Field>
              {!targetIds.includes(id) && (
                <LinkButton
                  onClick={() => {
                    const next = { ...paths }
                    delete next[id]
                    patch({ staticPaths: next })
                  }}
                >
                  移除映射
                </LinkButton>
              )}
            </div>
          ))}
          <div className="form-grid">
            <Field label="为其他机器预设目录">
              <select
                value=""
                onChange={(e) => {
                  if (e.target.value) patch({ staticPaths: { ...paths, [e.target.value]: '' } })
                }}
              >
                <option value="">选择迁移目标机器</option>
                {nodes
                  .filter((n) => n.status !== 'retired' && !n.detachPending && !pathIds.includes(n.id))
                  .map((n) => (
                    <option key={n.id} value={n.id}>
                      {n.name}
                    </option>
                  ))}
              </select>
            </Field>
            <Field label="首页文件">
              <input
                required
                value={r.index ?? 'index.html'}
                onChange={(e) => patch({ index: e.target.value })}
              />
            </Field>
          </div>
          <label className="check">
            <input
              type="checkbox"
              checked={!!r.spaFallback}
              onChange={(e) => patch({ spaFallback: e.target.checked })}
            />
            SPA 回退到首页
          </label>
        </>
      ) : (
        <>
          <div className="form-grid">
            <Field label="匹配方式">
              <select value={r.match || 'prefix'} onChange={(e) => patch({ match: e.target.value === 'exact' ? 'exact' : 'prefix' })}>
                <option value="prefix">前缀匹配</option>
                <option value="exact">精确匹配</option>
              </select>
            </Field>
            <Field label="上游 Host" hint="留空时转发客户端请求的域名。">
              <input value={r.proxyHost || ''} placeholder="app.example.com" onChange={(e) => patch({ proxyHost: e.target.value })} />
            </Field>
          </div>
          <div className="form-grid">
            {useGroup ? (
              <Field label="上游组" hint="候选上游需覆盖全部已选机器。">
                <select
                  required
                  value={r.upstreamId || ''}
                  onChange={(e) => patch({ upstreamId: e.target.value })}
                >
                  <option value="">选择上游组</option>
                  {incompatible && (
                    <option value={r.upstreamId} disabled>
                      {selected?.name || r.upstreamId}（当前范围不匹配）
                    </option>
                  )}
                  {choices.map((u) => (
                    <option key={u.id} value={u.id}>
                      {u.name} · {scopeLabel(u, nodes)} · {u.id.slice(0, 6)}
                    </option>
                  ))}
                </select>
              </Field>
            ) : (
              <Field label="代理目标">
                <input
                  required
                  type="url"
                  value={r.target || ''}
                  placeholder="http://127.0.0.1:8080"
                  onChange={(e) => patch({ target: e.target.value,
                    originTls: /^http:\/\//i.test(e.target.value) ? undefined : r.originTls })}
                />
              </Field>
            )}
            <Field label="超时（秒）" hint={r.sse ? '两次上游读取之间允许的最长等待时间' : undefined}>
              <input
                required
                type="number"
                min={1}
                max={86400}
                value={r.timeoutSeconds || (r.sse ? 3600 : 60)}
                onChange={(e) => patch({ timeoutSeconds: Number(e.target.value) })}
              />
            </Field>
          </div>
          {incompatible && (
            <p className="danger-text">当前上游未覆盖全部目标机器，请更换上游组或调整目标节点。</p>
          )}
          {!useGroup && (r.originTls || /^https:\/\//i.test(r.target || '')) && (
            <OriginTLSFields policy={r.originTls} change={(originTls) => patch({ originTls })} />
          )}
          {useGroup && selected?.scheme === 'https' && (
            <small className="hint">回源证书校验由上游组设置。{selected.originTls ? '期望域名为 ' + selected.originTls.serverName : '当前未开启校验。'}</small>
          )}
          {savedSiteId && (useGroup ? !!selected : !!r.target) ? (
            <UpstreamProbe siteId={savedSiteId} routeIndex={routeIndex} group={selected}
              nodes={nodes.filter((n) => targetIds.includes(n.id))} />
          ) : <small className="hint">保存路由草稿后即可在目标机器测试连接，无需发布。</small>}
          <div className="checks">
            <label className="check">
              <input
                type="checkbox"
                checked={!!r.webSocket}
                onChange={(e) => patch({ webSocket: e.target.checked, sse: false })}
              />
              WebSocket
            </label>
            <label className="check">
              <input
                type="checkbox"
                checked={!!r.sse}
                onChange={(e) =>
                  patch({
                    sse: e.target.checked,
                    cacheStatic: !e.target.checked && r.cacheStatic,
                    webSocket: false,
                    timeoutSeconds:
                      e.target.checked && (!r.timeoutSeconds || r.timeoutSeconds === 60)
                        ? 3600
                        : r.timeoutSeconds,
                  })
                }
              />
              SSE 事件流
            </label>
            <label className="check">
              <input type="checkbox" checked={!!r.cacheStatic} disabled={!!r.sse}
                onChange={(e) => patch({ cacheStatic: e.target.checked })} />
              缓存静态资源响应
            </label>
            <label className="check">
              <input
                type="checkbox"
                checked={!!r.stripPrefix}
                onChange={(e) => patch({ stripPrefix: e.target.checked })}
              />
              移除路径前缀
            </label>
          </div>
          {r.cacheStatic && (
            <small className="hint">在机器本地缓存脚本、样式、图片及字体。带 Cookie、授权或协议升级的请求会直达上游。</small>
          )}
        </>
      )}
      {remove && <LinkButton danger onClick={remove}>移除此路由</LinkButton>}
    </div>
  )
}
