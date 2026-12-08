import { useEffect, useState } from 'react'
import type { FormEvent } from 'react'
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
} from '@arco-design/web-react/icon'
import { ApiError, message, request, useResource } from './api'
import type { NodeRow } from './models'
import { ErrorBox } from './ui'
import Overview from './Overview'
import Services from './Services'
import Nodes from './Nodes'
import Certificates from './Certificates'
import Logs from './Logs'
import Settings from './Settings'
import SystemSettings from './SystemSettings'
import WechatLogin from './WechatLogin'
import CommandPalette from './CommandPalette'

const pages = [
  { id: 'overview', name: '运行总览', icon: IconDashboard, view: Overview, group: '总览与观测' },
  { id: 'logs', name: '日志中心', icon: IconCodeBlock, view: Logs, group: '总览与观测' },
  { id: 'services', name: '流量与入口', icon: IconBranch, view: Services, group: '流量与证书' },
  { id: 'certificates', name: '证书与安全', icon: IconSafe, view: Certificates, group: '流量与证书' },
  { id: 'nodes', name: '机器与 Worker', icon: IconDesktop, view: Nodes, group: '节点与运维' },
  { id: 'alerts', name: '告警中心', icon: IconNotification, view: Settings, group: '告警与系统' },
  { id: 'system', name: '系统设置', icon: IconSettings, view: SystemSettings, group: '告警与系统' },
]

const groups = ['总览与观测', '流量与证书', '节点与运维', '告警与系统'] as const

// Map legacy flat hash routes to the reorganized IA so existing links & bookmarks keep working.
const legacyAliases: Record<string, string> = {
  upstreams: 'services',
  migrations: 'nodes',
  releases: 'nodes',
  'ssl-monitors': 'certificates',
  settings: 'alerts',
}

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

function resolvePage() {
  const raw = location.hash.slice(1).split('?')[0]
  const id = legacyAliases[raw] || raw
  return pages.find((p) => p.id === id) || pages[0]
}

function GlobalPublishPill() {
  const { data } = useResource(
    (s) => request<NodeRow[]>('/nodes', 'GET', undefined, s),
    [],
    15000,
  )
  const active = (data || []).filter((n) => n.status !== 'retired')
  const failed = active.filter((n) => n.applyError).length
  const syncing = active.filter((n) => !n.applyError && n.desiredRevision !== n.appliedRevision).length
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
    [page, setPage] = useState(resolvePage),
    [mobile, setMobile] = useState(false),
    [palette, setPalette] = useState(false)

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
    const route = () => {
      setPage(resolvePage())
      setMobile(false)
    }
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault()
        setPalette((v) => !v)
      }
    }
    window.addEventListener('session-ended', expired)
    window.addEventListener('hashchange', route)
    window.addEventListener('keydown', onKey)
    return () => {
      window.removeEventListener('session-ended', expired)
      window.removeEventListener('hashchange', route)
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
                    aria-current={page.id === p.id ? 'page' : undefined}
                    className={page.id === p.id ? 'active' : ''}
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
            <strong>{page.name}</strong>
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
          <div className="workspace-inner">
            <ErrorBox error={error} />
            <Page />
          </div>
        </div>
      </main>
      <CommandPalette open={palette} close={() => setPalette(false)} />
    </div>
  )
}
