import { useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { IconSafe } from '@arco-design/web-react/icon'
import {
  browserSupportsWebAuthn, startAuthentication, startRegistration, WebAuthnError,
  type PublicKeyCredentialCreationOptionsJSON, type PublicKeyCredentialRequestOptionsJSON,
} from '@simplewebauthn/browser'
import { ident, message, request, time, useResource } from './api'
import type { Session } from './App'
import { ErrorBox, Field, FormDialog, Grid, LinkButton, Panel } from './ui'

function supported() {
  return window.isSecureContext && browserSupportsWebAuthn()
}

function passkeyError(error: unknown) {
  const name = error instanceof Error ? error.name : ''
  if (name === 'NotAllowedError' || error instanceof WebAuthnError && error.code === 'ERROR_CEREMONY_ABORTED') {
    return '通行密钥验证已取消或超时，请重试'
  }
  if (error instanceof WebAuthnError && error.code === 'ERROR_AUTHENTICATOR_PREVIOUSLY_REGISTERED') {
    return '此设备的通行密钥已有登记'
  }
  return message(error)
}

export function PasskeyLogin({ done, disabled, setBusy, onError }: {
  done: (session: Session) => void
  disabled: boolean
  setBusy: (value: boolean) => void
  onError: (error: string) => void
}) {
  const available = useResource((signal) => supported()
    ? request<{ enabled: boolean }>('/auth/passkey', 'GET', undefined, signal) : Promise.resolve(undefined), [])
  const [active, setActive] = useState(false)
  if (!available.data?.enabled) return null
  async function signIn() {
    setActive(true)
    setBusy(true)
    onError('')
    try {
      const { publicKey } = await request<{ publicKey: PublicKeyCredentialRequestOptionsJSON }>('/auth/passkey/login/options', 'POST')
      const assertion = await startAuthentication({ optionsJSON: publicKey })
      done(await request<Session>('/auth/passkey/login/finish', 'POST', assertion))
    } catch (error) {
      onError(passkeyError(error))
    } finally {
      setActive(false)
      setBusy(false)
    }
  }
  return <Button htmlType="button" size="large" type="outline" icon={<IconSafe />} loading={active}
    disabled={disabled} onClick={() => void signIn()}>使用 Passkey 登录</Button>
}

type Passkey = { id: string; name: string; createdAt: string; lastUsedAt?: string }

export function PasskeySettings() {
  const rows = useResource((signal) => request<{ enabled: boolean; items: Passkey[] }>('/account/passkeys', 'GET', undefined, signal), [])
  const [adding, setAdding] = useState(false)
  const [name, setName] = useState('')
  const [password, setPassword] = useState('')
  const [removing, setRemoving] = useState<Passkey>()
  function closeAdd() {
    setAdding(false)
    setPassword('')
    setName('')
  }
  const canAdd = !!rows.data?.enabled && supported()
  return <>
    <Panel title="通行密钥（Passkey）" tools={<Button type="primary" disabled={!canAdd} onClick={() => setAdding(true)}>添加通行密钥</Button>} flush>
      <ErrorBox error={rows.error} retry={rows.reload} />
      {rows.data && !canAdd && <p className="panel-toolbar hint">请在支持 Passkey 的浏览器中打开控制台 HTTPS 地址。</p>}
      <Grid rows={rows.data?.items} rowKey={(item) => item.id} loading={rows.loading} paginate={false}
        empty="尚未添加通行密钥" columns={[
          { title: '设备名称', cell: (item) => item.name },
          { title: '添加时间', cell: (item) => time(item.createdAt) },
          { title: '最近使用', cell: (item) => time(item.lastUsedAt) },
          { title: '操作', width: 90, cell: (item) => <LinkButton onClick={() => setRemoving(item)}>移除</LinkButton> },
        ]} />
    </Panel>
    {adding && <FormDialog title="添加通行密钥" close={closeAdd} ok="创建 Passkey" submit={async () => {
      try {
        const { publicKey } = await request<{ publicKey: PublicKeyCredentialCreationOptionsJSON }>('/account/passkeys/register/options', 'POST', {
          name: name.trim(), currentPassword: password,
        })
        const attestation = await startRegistration({ optionsJSON: publicKey })
        await request('/account/passkeys/register/finish', 'POST', attestation)
      } catch (error) {
        throw Error(passkeyError(error))
      }
      closeAdd()
      rows.reload()
      Message.success('通行密钥已添加')
    }}>
      <Field label="设备名称">
        <input required maxLength={48} placeholder="例如 我的手机" value={name} onChange={(e) => setName(e.target.value)} />
      </Field>
      <Field label="当前管理员密码">
        <input required type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} />
      </Field>
    </FormDialog>}
    {removing && <FormDialog title="移除通行密钥" close={() => setRemoving(undefined)} ok="确认移除" danger submit={async () => {
      await request('/account/passkeys/' + ident(removing.id), 'DELETE')
      setRemoving(undefined)
      rows.reload()
      Message.success('通行密钥已移除')
    }}>
      <p>移除后，「{removing.name}」的通行密钥将失去登录权限。</p>
    </FormDialog>}
  </>
}
