import { useEffect, useState } from 'react'
import { Button, Modal } from '@arco-design/web-react'
import { IconWechat } from '@arco-design/web-react/icon'
import { QRCodeSVG } from 'qrcode.react'
import { ident, message, request, useResource } from './api'
import type { Session } from './App'
import { ErrorBox } from './ui'

interface QR {
  id: string
  url: string
  expires_in: number
}
const messages: Record<string, string> = {
  expired: '授权已过期，请重新获取二维码。',
  denied: '此微信账号尚未加入，请通过邀请链接扫码。',
  invite_invalid: '邀请已失效，请联系成员重新生成链接。',
  already_joined: '此微信账号已加入，请从控制台登录页直接登录。',
  invalid: '微信授权校验未通过，请重新登录。',
  unavailable: '微信登录服务暂时不可用。',
}
export default function WechatLogin({
  done,
  setFinishing,
  invite,
  disabled,
}: {
  done: (s: Session) => void
  setFinishing: (v: boolean) => void
  invite: string
  disabled: boolean
}) {
  const settings = useResource(
    (s) => request<{ enabled: boolean; mobile: boolean }>('/auth/wechat', 'GET', undefined, s),
    [],
  )
  const [open, setOpen] = useState(false),
    [attempt, setAttempt] = useState(0),
    [qr, setQR] = useState<QR>(),
    [scanned, setScanned] = useState(false),
    [error, setError] = useState(''),
    [mobileError, setMobileError] = useState('')
  const mobile =
    /MicroMessenger/i.test(navigator.userAgent) &&
    /Android|iPhone|iPad|iPod/i.test(navigator.userAgent) &&
    settings.data?.mobile
  useEffect(() => {
    const url = new URL(location.href),
      status = url.searchParams.get('wechat')
    if (!status) return
    const state = url.searchParams.get('state') || ''
    url.searchParams.delete('wechat')
    url.searchParams.delete('state')
    history.replaceState(history.state, '', url)
    if (status !== 'ready' || !state) {
      setMobileError(messages[status] || messages.invalid)
      return
    }
    const ctl = new AbortController()
    setFinishing(true)
    async function finish() {
      try {
        await request('/auth/wechat/finish?' + new URLSearchParams({ state }), 'POST', {}, ctl.signal)
        const session = await request<Session>('/session', 'GET', undefined, ctl.signal)
        if (!ctl.signal.aborted) done(session)
      } catch (e) {
        if (!ctl.signal.aborted) setMobileError(message(e))
      } finally {
        if (!ctl.signal.aborted) setFinishing(false)
      }
    }
    void finish()
    return () => ctl.abort()
  }, [done, setFinishing])
  useEffect(() => {
    if (!open) return
    const ctl = new AbortController()
    let timer: number
    setError('')
    setQR(undefined)
    setScanned(false)
    async function start() {
      try {
        const code = await request<QR>('/auth/wechat/qr', 'POST', invite ? { invite } : {}, ctl.signal)
        if (ctl.signal.aborted) return
        if (!code.id || !code.url || !(code.expires_in > 0)) throw Error('微信服务未返回有效二维码')
        setQR(code)
        const deadline = Date.now() + code.expires_in * 1000
        const poll = async () => {
          try {
            if (Date.now() >= deadline) throw Error(messages.expired)
            const res = await request<{ status: string }>(
              '/auth/wechat/qr/' + ident(code.id),
              'GET',
              undefined,
              ctl.signal,
            )
            if (ctl.signal.aborted) return
            if (res.status === 'confirmed') {
              const session = await request<Session>('/session', 'GET', undefined, ctl.signal)
              if (!ctl.signal.aborted) done(session)
            } else if (res.status === 'pending' || res.status === 'scanned') {
              setScanned(res.status === 'scanned')
              timer = window.setTimeout(poll, 2000)
            } else throw Error(messages[res.status] || messages.unavailable)
          } catch (e) {
            if (!ctl.signal.aborted) setError(message(e))
          }
        }
        timer = window.setTimeout(poll, Math.min(2000, code.expires_in * 1000))
      } catch (e) {
        if (!ctl.signal.aborted) setError(message(e))
      }
    }
    void start()
    return () => {
      ctl.abort()
      window.clearTimeout(timer)
    }
  }, [attempt, open, done, invite])

  return (
    <>
      <ErrorBox error={mobileError} />
      <div className="wechat-entry">
        <form method="post" action="/api/auth/wechat/start">
          <input type="hidden" name="next" value={invite ? '#overview' : location.hash} />
          {invite && <input type="hidden" name="invite" value={invite} />}
          <Button long size="large" icon={<IconWechat />}
            disabled={disabled || !settings.data?.enabled}
            htmlType={mobile ? 'submit' : 'button'}
            onClick={mobile ? undefined : () => setOpen(true)}
          >
            {invite ? mobile ? '微信授权加入' : '微信扫码加入' : mobile ? '微信授权登录' : '微信扫码登录'}
          </Button>
        </form>
        {settings.error ? (
          <div className="hint">
            微信登录状态读取失败{' '}
            <button type="button" className="link-button" onClick={settings.reload}>
              重试
            </button>
          </div>
        ) : (
          !settings.loading && !settings.data?.enabled && <p className="hint">Master 尚未配置微信登录</p>
        )}
      </div>
      <Modal
        title={invite ? '微信扫码加入' : '微信扫码登录'}
        visible={open}
        footer={null}
        onCancel={() => setOpen(false)}
        style={{ width: 'min(370px, calc(100vw - 24px))' }}
      >
        <div className="wechat-code">
          {error ? (
            <>
              <ErrorBox error={error} />
              <Button onClick={() => setAttempt((v) => v + 1)}>重新获取二维码</Button>
            </>
          ) : qr ? (
            <>
              <QRCodeSVG value={qr.url} title="微信登录二维码" size={190} marginSize={3} />
              <p>{scanned ? '已扫码，请在微信确认登录' : '打开微信扫一扫，在手机上确认登录'}</p>
            </>
          ) : (
            <p>正在获取微信登录二维码…</p>
          )}
        </div>
      </Modal>
    </>
  )
}
