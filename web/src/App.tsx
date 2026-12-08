import { lazy, Suspense, useEffect, useState } from 'react'
import type { FormEvent } from 'react'
import { Button } from '@arco-design/web-react'
import {
  IconApps,
  IconBranch,
  IconCodeBlock,
  IconDashboard,
  IconDesktop,
  IconExport,
  IconLocation,
  IconLock,
  IconMenu,
  IconNotification,
  IconRight,
  IconSafe,
  IconSearch,
  IconSettings,
  IconShareAlt,
  IconStorage,
} from '@arco-design/web-react/icon'
import { ApiError, message, request, useResource } from './api'
import { ErrorBox } from './ui'
import Overview from './Overview'
import { useHashRoute } from './router'
import Nodes from './Nodes'
import Certificates from './Certificates'
import Logs from './Logs'
import Settings from './Settings'
import SystemSettings from './SystemSettings'
import WechatLogin from './WechatLogin'
import CommandPalette from './CommandPalette'
import { Blocklist } from './BlockIP'

const TopologyPage = lazy(() => import('./TopologyPage'))
const Services = lazy(() => import('./Services'))
const ServiceTrafficPage = lazy(() => import('./ServiceTrafficPage'))
const GeoIP = lazy(() => import('./GeoIP'))

const pages = [
  { id: 'overview', name: '运行总览', icon: IconDashboard, view: Overview, group: '总览与观测' },
  { id: 'topology', name: '流量拓扑', icon: IconShareAlt, view: TopologyPage, group: '总览与观测' },
  { id: 'logs', name: '日志中心', icon: IconCodeBlock, view: Logs, group: '总览与观测' },
  { id: 'services', name: '代理服务', icon: IconBranch, view: Services, group: '流量与证书' },
  { id: 'domains', name: '域名入口', icon: IconShareAlt, view: Services, group: '流量与证书' },
  { id: 'upstreams', name: '上游服务', icon: IconStorage, view: Services, group: '流量与证书' },
  { id: 'blocklist', name: 'IP 黑名单', icon: IconLock, view: Blocklist, group: '流量与证书' },
  { id: 'certificates', name: '证书与安全', icon: IconSafe, view: Certificates, group: '流量与证书' },
  { id: 'nodes', name: '机器管理', icon: IconDesktop, view: Nodes, group: '节点与运维' },
  { id: 'alerts', name: '告警中心', icon: IconNotification, view: Settings, group: '告警与系统' },
  { id: 'geoip', name: 'IP 地理位置', icon: IconLocation, view: GeoIP, group: '告警与系统' },
  { id: 'system', name: '系统设置', icon: IconSettings, view: SystemSettings, group: '告警与系统' },
]

const trafficPages = {
  'overview/service': { id: 'overview/service', name: '服务流量详情', view: ServiceTrafficPage },
  'overview/node': { id: 'overview/node', name: '机器流量详情', view: ServiceTrafficPage },
}

const groups = ['总览与观测', '流量与证书', '节点与运维', '告警与系统'] as const

export interface Session {
  username: string
  version: string
}

function Brand() {
  return (
    <div className="brand">
      <img src="/ngp.svg" width={36} height={36} alt="" />
      <div>
        <b>Super NGP</b>
        <small>NGINX CONTROL PLANE</small>
      </div>
    </div>
  )
}

function Login({ done }: { done: (s: Session) => void }) {
  const [name, setName] = useState('admin'),
    [password, setPassword] = useState(''),
    [error, setError] = useState(''),
    [busy, setBusy] = useState(false),
    [finishing, setFinishing] = useState(false)
  async function submit(e: FormEvent) {
    e.preventDefault()
    if (finishing || busy) return
    setBusy(true)
    setError('')
    try {
      done(await request('/login', 'POST', { username: name, password }))
    } catch (e) {
      setError(message(e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <main className="login">
      <section className="login-aside">
        <Brand />
        <div className="login-intro">
          <IconBranch />
          <h1>Nginx 管理控制台</h1>
          <p>统一管理多节点反向代理、自动化证书、配置发布与实时观测。</p>
          <div className="login-network" aria-hidden="true">
            <i />
            <i />
            <i />
          </div>
        </div>
      </section>
      <section className="login-form">
        <form className="form-stack" onSubmit={submit}>
          <span className="login-lock">
            <IconLock />
          </span>
          <h2>管理员登录</h2>
          <ErrorBox error={error} />
          <label className="field">
            <span>账号</span>
            <input
              required
              autoComplete="username"
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </label>
          <label className="field">
            <span>密码</span>
            <input
              required
              type="password"
              autoComplete="current-password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
            />
          </label>
          <Button htmlType="submit" size="large" type="primary" loading={busy || finishing}>
            登录控制台
          </Button>
          <WechatLogin done={done} setFinishing={setFinishing} />
        </form>
      </section>
    </main>
  )
}

function GlobalPublishPill() {
  const { data } = useResource(
    (s) => request<{ failed: number; syncing: number }>('/nodes?view=status', 'GET', undefined, s),
    [],
    15000,
  )
  const { failed, syncing } = data || { failed: 0, syncing: 0 }
  if (!failed && !syncing) return null
  return (
    <a
      className={'topbar-status ' + (failed ? 'bad' : 'warn')}
      href="#services?tab=publish"
      title="查看逐节点配置同步状态"
    >
      <i className="pulse-dot" />
      {failed ? `${failed} 节点发布失败` : `${syncing} 节点等待生效`}
    </a>
  )
}

export default function App() {
  const [session, setSession] = useState<Session | null>(),
    [error, setError] = useState(''),
    [mobile, setMobile] = useState(false),
    [palette, setPalette] = useState(false)

  const { page: pageId } = useHashRoute()
  const trafficPage = trafficPages[pageId as keyof typeof trafficPages]
  const page = trafficPage || pages.find((item) => item.id === pageId) || pages[0]
  const activePage = trafficPage ? 'overview' : page.id
  useEffect(() => setMobile(false), [pageId])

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
    const expired = () => setSession(null)
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault()
        setPalette((v) => !v)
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
  }, [page, session])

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
  if (!session) return <Login done={setSession} />
  const Page = page.view
  return (
    <div className="shell">
      {mobile && <button className="scrim" aria-label="关闭导航" onClick={() => setMobile(false)} />}
      <aside className={'sidebar ' + (mobile ? 'open' : '')}>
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
                    href={'#' + p.id}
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
        <footer className="side-footer">
          <span className="status-dot" />
          Master <span className="mono">{session.version}</span>
        </footer>
      </aside>
      <main className="main">
        <div className="topbar">
          <div className="crumb">
            <button aria-label="展开导航" className="mobile-menu" onClick={() => setMobile(true)}>
              <IconMenu />
            </button>
            <IconApps /> 控制台 <IconRight />
            {trafficPage && <><a href="#overview">运行总览</a><IconRight /></>}
            <strong>{page.name}</strong>
          </div>
          <div className="topbar-right">
            {page.id !== 'overview' && <GlobalPublishPill />}
            <button
              type="button"
              className="cmd-trigger"
              onClick={() => setPalette(true)}
              aria-label="全局搜索"
            >
              <IconSearch />
              <span>快速跳转…</span>
              <kbd>⌘K</kbd>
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
        <div className="workspace" key={page.id}>
          <div className={'workspace-inner' + (page.id === 'topology' ? ' workspace-full' : '')}>
            <ErrorBox error={error} />
            <Suspense fallback={<p className="hint">正在加载页面…</p>}><Page key={page.id} /></Suspense>
          </div>
        </div>
      </main>
      <CommandPalette open={palette} close={() => setPalette(false)} />
    </div>
  )
}
