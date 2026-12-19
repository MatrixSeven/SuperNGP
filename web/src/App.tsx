import { Component, lazy, Suspense, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { Button } from '@arco-design/web-react'
import {
  IconApps,
  IconBranch,
  IconCodeBlock,
  IconDashboard,
  IconDesktop,
  IconExport,
  IconLock,
  IconMenu,
  IconNotification,
  IconRight,
  IconSafe,
  IconSearch,
  IconSettings,
  IconHeart,
  IconShareAlt,
  IconStorage,
  IconSwap,
} from '@arco-design/web-react/icon'
import { ApiError, message, request, useResource } from './api'
import { ErrorBox, PageTabs } from './ui'
import Overview from './Overview'
import { normalizeRoute, routeURL, useHashRoute } from './router'
import Nodes from './Nodes'
import Certificates from './Certificates'
import Logs from './Logs'
import Settings from './Settings'
import SystemSettings from './SystemSettings'
import WechatLogin from './WechatLogin'
import { PasskeyLogin } from './Passkeys'
import { PasswordLogin } from './PasswordLogin'
import CommandPalette from './CommandPalette'
import { Blocklist, SecurityActivity } from './BlockIP'
import { NetworkLists } from './NetworkLists'
import SecurityOverview from './SecurityOverview'
import AccessPolicies from './AccessPolicies'
import { GlobalPublishCenter } from './PublishCenter'
import type { AccessPolicy, Site } from './models'

const TopologyPage = lazy(() => import('./TopologyPage'))
const UptimeMonitors = lazy(() => import('./UptimeMonitors'))
const Services = lazy(() => import('./Services'))
const Upstreams = lazy(() => import('./Upstreams'))
const GeoRules = lazy(() => import('./GeoRules'))
const Streams = lazy(() => import('./Streams'))

function Policies() {
  const resource = useResource(async (signal) => {
    const [policies, services] = await Promise.all([
      request<AccessPolicy[]>('/access-policies', 'GET', undefined, signal),
      request<Site[]>('/services?view=summary', 'GET', undefined, signal),
    ])
    return { policies, services }
  }, [])
  return <>
    <ErrorBox error={resource.error} />
    <AccessPolicies policies={resource.data?.policies || []} services={resource.data?.services || []}
      reload={resource.reload} loading={resource.loading} />
  </>
}

const securityTabs: [string, string][] = [
  ['overview', '安全概览'], ['auto', '自动封禁'], ['blacklist', 'IP 黑名单'], ['geo', '地区访问控制'],
  ['policies', '访问策略组'], ['networks', 'IP 数据集'], ['events', '安全事件'],
]
function Security() {
  const { params, setParams } = useHashRoute()
  const tab = params.get('tab') || 'overview'
  return <>
    <PageTabs label="安全与拦截" value={tab} onChange={(tab) => setParams({ tab, q: undefined, blacklistTab: undefined })}
      items={securityTabs} />
    {tab === 'policies' ? <Policies /> : tab === 'geo' ? <GeoRules /> : tab === 'blacklist' ? <Blocklist /> :
      tab === 'networks' ? <NetworkLists /> : tab === 'auto' || tab === 'events' ? <SecurityActivity key={tab} eventsOnly={tab === 'events'} /> :
      <SecurityOverview />}
  </>
}

function Alerts() {
  const { params, setParams } = useHashRoute()
  const tab = params.get('tab') === 'settings' ? 'settings' : 'alerts'
  return <>
    <PageTabs label="告警与系统设置" value={tab} onChange={(tab) => setParams({ tab, section: undefined })}
      items={[[ 'alerts', '告警', { icon: <IconNotification /> } ], [ 'settings', '系统设置', { icon: <IconSettings /> } ]]} />
    {tab === 'settings' ? <SystemSettings /> : <Settings />}
  </>
}

const pages = [
  { id: 'overview', name: '运行总览', icon: IconDashboard, view: Overview, group: '总览与观测' },
  { id: 'logs', name: '日志中心', icon: IconCodeBlock, view: Logs, group: '总览与观测' },
  { id: 'monitors', name: '服务监控', icon: IconHeart, view: UptimeMonitors, group: '总览与观测' },
  { id: 'topology', name: '流量拓扑', icon: IconShareAlt, view: TopologyPage, group: '总览与观测' },
  { id: 'services', name: '服务与域名', icon: IconBranch, view: Services, group: '流量与安全' },
  { id: 'upstreams', name: '上游服务', icon: IconStorage, view: Upstreams, group: '流量与安全' },
  { id: 'streams', name: '四层转发', icon: IconSwap, view: Streams, group: '流量与安全' },
  { id: 'security', name: '安全与拦截', icon: IconLock, view: Security, group: '流量与安全' },
  { id: 'certificates', name: '证书与域名', icon: IconSafe, view: Certificates, group: '流量与安全' },
  { id: 'nodes', name: '机器管理', icon: IconDesktop, view: Nodes, group: '基础设施与系统' },
  { id: 'alerts', name: '告警与设置', icon: IconNotification, view: Alerts, group: '基础设施与系统' },
]

const groups = ['总览与观测', '流量与安全', '基础设施与系统'] as const

export interface Session {
  username: string
  version: string
}

const brandImage = '/ngp.svg?v=5'

function Brand() {
  return (
    <div className="brand">
      <img src={brandImage} width={36} height={36} alt="" />
      <div>
        <b>Super NGP</b>
        <small>反向代理管理</small>
      </div>
    </div>
  )
}

function Login({ done, expired }: { done: (s: Session) => void; expired: boolean }) {
  const [error, setError] = useState(''),
    [finishing, setFinishing] = useState(false),
    [passkeyBusy, setPasskeyBusy] = useState(false),
    [passwordBusy, setPasswordBusy] = useState(false)
  return (
    <main className="login">
      <div className="login-aside">
        <Brand />
        <div className="login-intro">
          <IconBranch aria-hidden="true" />
          <p className="login-title">Nginx 管理控制台</p>
          <p>集中管理域名、反向代理与 HTTPS 证书。</p>
          <div className="login-network" aria-hidden="true"><i /><i /><i /></div>
        </div>
      </div>
      <section className="login-panel" aria-labelledby="login-title">
        <div className="form-stack login-actions">
          <span className="login-lock" aria-hidden="true"><IconLock /></span>
          <h1 id="login-title">登录控制台</h1>
          <ErrorBox error={error || (expired ? '登录已过期，请重新登录' : '')} />
          <PasswordLogin done={done} disabled={finishing || passkeyBusy} setBusy={setPasswordBusy} />
          <div className="login-alternatives">其他登录方式</div>
          <PasskeyLogin done={done} disabled={finishing || passwordBusy} setBusy={setPasskeyBusy} onError={setError} />
          <WechatLogin disabled={passkeyBusy || passwordBusy}
            done={done} setFinishing={setFinishing} />
        </div>
      </section>
    </main>
  )
}

function GlobalPublishPill() {
  const { params, setParams } = useHashRoute()
  const { data, error, reload } = useResource(
    (s) => request<{ failed: number; syncing: number; offline: number }>('/publish/status?view=summary', 'GET', undefined, s),
    [],
    60000,
  )
  const { failed, syncing } = data || { failed: 0, syncing: 0 }
  const open = params.get('publishCenter') === '1'
  useEffect(() => {
    let afterChange: number | undefined
    const changed = () => {
      window.clearTimeout(afterChange)
      afterChange = window.setTimeout(reload, 200)
    }
    window.addEventListener('publication-changed', changed)
    return () => {
      window.removeEventListener('publication-changed', changed)
      window.clearTimeout(afterChange)
    }
  }, [reload])
  return <>
    <button
      type="button"
      className={'topbar-status ' + (error || !data ? 'neutral' : failed ? 'bad' : syncing ? 'warn' : 'good')}
      onClick={() => setParams({ publishCenter: 1 })}
      title={data?.offline ? data.offline + ' 台离线待生效' : '查看待发布变更'}
    >
      <span className="pulse-dot" aria-hidden="true">{!error && data && !failed && !syncing ? '✓' : ''}</span>
      {error || !data ? '状态未知' : failed ? `${failed} 台失败` : syncing ? `${syncing} 台待发布或同步` : '全部已同步'}
    </button>
    {open && <GlobalPublishCenter close={() => setParams({ publishCenter: undefined }, { replace: true })} updated={reload} />}
  </>
}

class PageBoundary extends Component<{ route: string; children: ReactNode }> {
  state = { failed: false }
  static getDerivedStateFromError() { return { failed: true } }
  componentDidUpdate(previous: { route: string }) {
    if (this.state.failed && previous.route !== this.props.route) this.setState({ failed: false })
  }
  render() {
    if (!this.state.failed) return this.props.children
    return <div role="alert">
      <ErrorBox error="页面内容无法显示，请刷新重试或返回运行总览。" />
      <div className="actions">
        <Button onClick={() => location.reload()}>刷新页面</Button>
        <a href="#overview">返回运行总览</a>
      </div>
    </div>
  }
}

export default function App() {
  const [scrolledWorkspace, setScrolledWorkspace] = useState('')
  const [session, setSession] = useState<Session | null>(),
    [error, setError] = useState(''),
    [mobile, setMobile] = useState(false),
    [palette, setPalette] = useState(false),
    [expired, setExpired] = useState(false)

  const { page: pageId, params, setParams } = useHashRoute()
  const sectionId = pageId === 'domains/detail' ? 'services' : pageId.split('/')[0]
  const page = pages.find((item) => item.id === sectionId) || pages[0]
  const activePage = page.id
  const contentKey = page.view === Services ? 'services' : page.id
  const hasDetail = pageId.endsWith('/detail')
  const section = params.get('tab')
  const sectionName = page.id === 'nodes' && section === 'publish' ? '配置发布'
    : page.id === 'alerts' && section === 'settings' ? '系统设置'
    : page.id === 'security' ? securityTabs.find(([key]) => key === section)?.[1] || '安全概览'
    : ''
  useEffect(() => setMobile(false), [pageId])
  const menuButton = useRef<HTMLButtonElement>(null)
  const sidebar = useRef<HTMLElement>(null)
  const main = useRef<HTMLElement>(null)
  useLayoutEffect(() => {
    if (!mobile || !main.current) return
    const content = main.current
    const media = matchMedia('(max-width: 760px)')
    const close = () => setMobile(false)
    const escape = (event: KeyboardEvent) => {
      if (event.key === 'Escape') close()
    }
    content.inert = true
    sidebar.current?.querySelector<HTMLElement>('a[aria-current], a')?.focus()
    media.addEventListener('change', close)
    window.addEventListener('keydown', escape)
    return () => {
      content.inert = false
      media.removeEventListener('change', close)
      window.removeEventListener('keydown', escape)
      menuButton.current?.focus()
    }
  }, [mobile])
  useEffect(() => {
    normalizeRoute()
    window.addEventListener('hashchange', normalizeRoute)
    return () => window.removeEventListener('hashchange', normalizeRoute)
  }, [])

  async function check() {
    setError('')
    try {
      setSession(await request('/session'))
    } catch (e) {
      if (e instanceof ApiError && e.status === 401) setSession(null)
      else setError(message(e))
    }
  }
  useEffect(() => {
    void check()
    const expired = () => { setExpired(true); setSession(null); setPalette(false) }
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault()
        setPalette((v) => !v)
      } else if (e.key === '/' && !(e.target instanceof HTMLElement && e.target.closest('input, textarea, select, [contenteditable]'))) {
        const filter = document.querySelector<HTMLElement>('[data-filter-bar] input, input[type="search"]')
        if (filter) { e.preventDefault(); filter.focus() }
      }
    }
    window.addEventListener('session-ended', expired)
    window.addEventListener('keydown', onKey)
    return () => {
      window.removeEventListener('session-ended', expired)
      window.removeEventListener('keydown', onKey)
    }
  }, [])
  useEffect(() => {
    document.title = (session ? page.name : '管理员登录') + ' · Super NGP'
  }, [page, session, pageId])

  if (session === undefined)
    return (
      <div className="boot">
        <Brand />
        {error ? (
          <>
            <ErrorBox error={error} />
            <Button onClick={check}>重试连接</Button>
          </>
        ) : (
          <p>正在连接 Master…</p>
        )}
      </div>
    )
  if (!session) return <Login expired={expired} done={(next) => {
    setExpired(false)
    setSession(next)
  }} />
  const Page = page.view
  return (
    <div className="shell">
      {mobile && <button className="scrim" aria-label="关闭导航" onClick={() => setMobile(false)} />}
      <aside id="sidebar" ref={sidebar} className={'sidebar ' + (mobile ? 'open' : '')}>
        <Brand />
        <nav>
          {groups.map((group) => (
            <div key={group}>
              <p className="nav-group">{group}</p>
              {pages
                .filter((i) => i.group === group)
                .map((p) => (
                  <a
                    key={p.id}
                    href={routeURL(p.id)}
                    onClick={() => setMobile(false)}
                    aria-current={activePage === p.id ? 'page' : undefined}
                    className={activePage === p.id ? 'active' : ''}
                  >
                    <p.icon />
                    {p.name}
                  </a>
                ))}
            </div>
          ))}
        </nav>
        {mobile && <button className="mobile-publish-link" type="button" onClick={() => {
          setMobile(false); setParams({ publishCenter: 1 })
        }}>待发布变更中心</button>}
        <footer className="side-footer">
          <span className="status-dot" />
          Master <span className="mono">{session.version}</span>
        </footer>
      </aside>
      <main className="main" ref={main}>
        <div className={'topbar' + (scrolledWorkspace === contentKey ? ' scrolled' : '')}>
          <div className="crumb">
            <button aria-label="展开导航" aria-expanded={mobile} aria-controls="sidebar" ref={menuButton}
              className="mobile-menu" onClick={() => setMobile(true)}>
              <IconMenu />
            </button>
            <IconApps /> 控制台 <IconRight />
            {hasDetail || sectionName ? <a href={pageId === 'domains/detail' ? '#services?view=domains' : '#' + page.id}>{page.name}</a> : <strong>{page.name}</strong>}
            {sectionName && <><IconRight /><strong>{sectionName}</strong></>}
          </div>
          <div className="topbar-right">
            <GlobalPublishPill />
            <button
              type="button"
              className="cmd-trigger"
              onClick={() => setPalette(true)}
              aria-label="全局搜索"
            >
              <IconSearch />
              <span>快速跳转…</span>
              <kbd>{/Mac|iPhone|iPad/.test(navigator.platform) ? '⌘K' : 'Ctrl+K'}</kbd>
            </button>
            <div className="account">
              <span className="avatar">{session.username.slice(0, 1).toUpperCase()}</span>
              <span className="account-name">{session.username}</span>
              <button
                aria-label="退出登录"
                title="退出登录"
                onClick={async () => {
                  try {
                    await request('/logout', 'POST', {})
                    setSession(null)
                  } catch (e) {
                    setError(message(e))
                  }
                }}
              >
                <IconExport />
              </button>
            </div>
          </div>
        </div>
        <div className={page.id === 'monitors' ? 'workspace workspace-monitors' : 'workspace'} key={contentKey}
          onScroll={(event) => setScrolledWorkspace(event.currentTarget.scrollTop > 0 ? contentKey : '')}>
          <div className={'workspace-inner' + (page.id === 'topology' ? ' workspace-full' : '')}>
            <ErrorBox error={error} />
            <PageBoundary route={location.hash}>
              <Suspense fallback={<p className="hint">正在加载页面…</p>}><Page key={contentKey} /></Suspense>
            </PageBoundary>
          </div>
        </div>
      </main>
      <CommandPalette open={palette} close={() => setPalette(false)} />
    </div>
  )
}
