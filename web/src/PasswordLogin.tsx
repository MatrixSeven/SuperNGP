import { useState } from 'react'
import type { FormEvent } from 'react'
import { Button, Message, Switch } from '@arco-design/web-react'
import { ApiError, message, request, useResource } from './api'
import type { Session } from './App'
import { ErrorBox, Field, FormDialog, LinkButton, Panel } from './ui'

const passwordDisabled = '当前禁止帐号密码登录'

export function PasswordLogin({ done, disabled, setBusy }: {
  done: (session: Session) => void
  disabled: boolean
  setBusy: (value: boolean) => void
}) {
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [active, setActive] = useState(false)
  const [error, setError] = useState('')
  const blocked = disabled || active

  async function signIn(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (blocked) return
    setActive(true)
    setBusy(true)
    setError('')
    try {
      const { enabled } = await request<{ enabled: boolean }>('/auth/password')
      if (!enabled) {
        setPassword('')
        setError(passwordDisabled)
        return
      }
      if (!username.trim() || !password) {
        setError('请输入帐号和密码')
        return
      }
      done(await request<Session>('/login', 'POST', { username, password }))
    } catch (cause) {
      if (cause instanceof ApiError && cause.status === 403 && cause.message === passwordDisabled) {
        setPassword('')
      }
      setError(message(cause))
    } finally {
      setActive(false)
      setBusy(false)
    }
  }

  return <form className="form-stack login-password" aria-label="帐号密码登录" noValidate onSubmit={signIn}>
    <Field label="帐号">
      <input name="username" autoComplete="username" autoCapitalize="none" spellCheck={false} placeholder="输入登录帐号"
        maxLength={40} required disabled={blocked} value={username} onChange={(event) => setUsername(event.target.value)} />
    </Field>
    <Field label="密码">
      <input name="password" type="password" autoComplete="current-password" placeholder="输入密码"
        maxLength={72} required disabled={blocked} value={password} onChange={(event) => setPassword(event.target.value)} />
    </Field>
    <ErrorBox error={error} />
    <Button htmlType="submit" size="large" type="primary" loading={active}
      disabled={blocked}>帐号密码登录</Button>
  </form>
}

export function PasswordLoginSettings() {
  const settings = useResource((signal) => request<{ enabled: boolean; username: string }>('/account/password', 'GET', undefined, signal), [])
  const [enabled, setEnabled] = useState<boolean>()
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const [editing, setEditing] = useState(false)
  const currentName = settings.data?.username
  const isEnabled = enabled ?? settings.data?.enabled ?? false

  async function updatePolicy(next: boolean) {
    setSaving(true)
    setError('')
    try {
      const result = await request<{ enabled: boolean }>('/system/password-login', 'PUT', { enabled: next })
      setEnabled(result.enabled)
      Message.success(result.enabled ? '已开启帐号密码登录' : '已关闭帐号密码登录')
    } catch (cause) {
      setError(message(cause))
    } finally {
      setSaving(false)
    }
  }

  return <>
    <Panel title="帐号密码登录">
      <ErrorBox error={settings.error || error} />
      {settings.error && <LinkButton onClick={settings.reload}>重试</LinkButton>}
      <div className="password-setting">
        <div>
          <strong>允许帐号密码登录</strong>
          <p className="hint">此开关适用于所有成员。关闭后仍可用 Passkey 或微信登录。</p>
        </div>
        <Switch aria-label="允许帐号密码登录" checked={isEnabled} loading={saving}
          disabled={!settings.data || !!settings.error} onChange={(next) => void updatePolicy(next)} />
      </div>
      <div className="password-setting">
        <div>
          <strong>我的登录帐号</strong>
          <p className="hint">{currentName || (settings.data ? '尚未设置' : '—')}</p>
        </div>
        <Button disabled={!settings.data || !!settings.error} onClick={() => setEditing(true)}>
          {currentName ? '修改帐号密码' : '设置帐号密码'}
        </Button>
      </div>
    </Panel>
    {editing && <PasswordSettingsDialog currentName={currentName || ''} close={() => setEditing(false)} saved={() => {
      setEditing(false)
      settings.reload()
      Message.success('登录帐号和密码已保存')
    }} />}
  </>
}

function PasswordSettingsDialog({ currentName, close, saved }: {
  currentName: string
  close: () => void
  saved: () => void
}) {
  const [username, setUsername] = useState(currentName)
  const [password, setPassword] = useState('')
  const [confirmation, setConfirmation] = useState('')
  return <FormDialog title={currentName ? '修改帐号密码' : '设置帐号密码'} close={close} submit={async () => {
    if (password !== confirmation) throw new Error('两次输入的密码不一致')
    await request('/account/password', 'PUT', { username, password })
    saved()
  }}>
    <Field label="登录帐号" hint="3–40 位字母、数字、点、下划线或短横线，以字母或数字开头。">
      <input name="username" autoComplete="username" autoCapitalize="none" spellCheck={false} required
        minLength={3} maxLength={40} value={username} onChange={(event) => setUsername(event.target.value)} />
    </Field>
    <Field label="新密码" hint="12–72 字节，英文字符每个占 1 字节。">
      <input name="new-password" type="password" autoComplete="new-password" required
        maxLength={72} value={password} onChange={(event) => setPassword(event.target.value)} />
    </Field>
    <Field label="确认新密码">
      <input name="confirm-password" type="password" autoComplete="new-password" required
        maxLength={72} value={confirmation} onChange={(event) => setConfirmation(event.target.value)} />
    </Field>
  </FormDialog>
}
