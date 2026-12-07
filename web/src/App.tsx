import { useEffect, useState } from 'react'
import type { FormEvent } from 'react'
import { Button } from '@arco-design/web-react'
import {
  IconApps,
  IconBranch,
  IconCloudDownload,
  IconCloud,
  IconCodeBlock,
  IconDashboard,
  IconDesktop,
  IconExport,
  IconLock,
  IconMenu,
  IconRight,
  IconSafe,
  IconSettings,
  IconSwap,
} from '@arco-design/web-react/icon'
import { ApiError, message, request } from './api'
import { ErrorBox } from './ui'
import Overview from './Overview'
import Services from './Services'
import Upstreams from './Upstreams'
import Nodes from './Nodes'
import Migrations from './Migrations'
import Certificates from './Certificates'
import Logs from './Logs'
import Releases from './Releases'
import Settings from './Settings'
import SSLMonitors from './SSLMonitors'
import WechatLogin from './WechatLogin'

const pages = [
  { id: 'overview', name: '运行总览', icon: IconDashboard, view: Overview, group: '工作空间' },
  { id: 'services', name: '服务与路由', icon: IconBranch, view: Services, group: '工作空间' },
  { id: 'upstreams', name: '上游服务', icon: IconCloud, view: Upstreams, group: '工作空间' },
  { id: 'nodes', name: '机器与 Worker', icon: IconDesktop, view: Nodes, group: '工作空间' },
  { id: 'migrations', name: '节点迁移', icon: IconSwap, view: Migrations, group: '工作空间' },
  {
    id: 'certificates',
    name: '证书自动申请与域名',
    icon: IconSafe,
    view: Certificates,
    group: '工作空间',
  },
  { id: 'ssl-monitors', name: 'SSL 到期监控', icon: IconLock, view: SSLMonitors, group: '工作空间' },
  { id: 'logs', name: '日志查询', icon: IconCodeBlock, view: Logs, group: '运维管理' },
  { id: 'releases', name: '版本与升级', icon: IconCloudDownload, view: Releases, group: '运维管理' },
  { id: 'settings', name: 'Webhook 与告警', icon: IconSettings, view: Settings, group: '运维管理' },
]
export interface Session {
  username: string
  version: string
}
function Brand() {
  return (
    <div className="brand">
      <img src="/ngp.svg" width={38} height={38} alt="" />
      <div>
        <b>Super NGP</b>
        <small>Nginx 管理控制台</small>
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
          <p>管理反向代理、证书和多节点发布。</p>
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

const currentPage = () => pages.find((p) => p.id === location.hash.slice(1).split('?')[0]) || pages[0]
export default function App() {
  const [session, setSession] = useState<Session | null>(),
    [error, setError] = useState(''),
    [page, setPage] = useState(currentPage),
    [mobile, setMobile] = useState(false)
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
      setPage(currentPage())
      setMobile(false)
    }
    window.addEventListener('session-ended', expired)
    window.addEventListener('hashchange', route)
    return () => {
      window.removeEventListener('session-ended', expired)
      window.removeEventListener('hashchange', route)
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
          {['工作空间', '运维管理'].map((group) => (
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
            <IconApps /> 管理控制台 <IconRight />
            <strong>{page.name}</strong>
          </div>
          <div className="account">
            <span className="avatar">{session.username.slice(0, 1).toUpperCase()}</span>
            {session.username}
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
        <div className="workspace" key={page.id}>
          <div className="workspace-inner">
            <ErrorBox error={error} />
            <Page />
          </div>
        </div>
      </main>
    </div>
  )
}
