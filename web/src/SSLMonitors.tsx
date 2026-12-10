import { useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { IconPlus } from '@arco-design/web-react/icon'
import { ident, message, request, time, useResource } from './api'
import { Chip, ErrorBox, Field, FloatingBulkBar, FormDialog, Grid, Heading, LinkButton, Panel, Refresh } from './ui'

interface Monitor {
  id: string
  name: string
  host: string
  port: number
  warningDays: number
  enabled: boolean
  status?: string
  verified?: boolean
  expiresAt?: string
  issuedAt?: string
  checkedAt?: string
  lastError?: string
  issuer?: string
}
const empty: Monitor = { id: '', name: '', host: '', port: 443, warningDays: 30, enabled: true }
function Editor({ initial, saved, close }: { initial: Monitor; saved: () => void; close: () => void }) {
  const [m, set] = useState(initial)
  return (
    <FormDialog
      title={m.id ? '编辑 SSL 监控' : '添加 SSL 到期监控'}
      ok="保存监控"
      close={close}
      submit={async () => {
        const payload = {
          name: m.name,
          host: m.host,
          port: m.port,
          warningDays: m.warningDays,
          enabled: m.enabled,
        }
        await request('/ssl-monitors' + (m.id ? '/' + ident(m.id) : ''), m.id ? 'PUT' : 'POST', payload)
        saved()
        close()
      }}
    >
      <Field label="监控名称">
        <input required value={m.name} onChange={(e) => set({ ...m, name: e.target.value })} />
      </Field>
      <Field
        label="TLS 主机名"
        hint="填写提供 HTTPS 的域名。Master 会通过 SNI 检查证书主机名、信任链与有效期。"
      >
        <input
          required
          value={m.host}
          placeholder="www.example.com"
          onChange={(e) => set({ ...m, host: e.target.value })}
        />
      </Field>
      <div className="form-grid">
        <Field label="TLS 端口">
          <input
            required
            type="number"
            min={1}
            max={65535}
            value={m.port}
            onChange={(e) => set({ ...m, port: Number(e.target.value) })}
          />
        </Field>
        <Field label="提前告警（天）">
          <input
            required
            type="number"
            min={1}
            max={365}
            value={m.warningDays}
            onChange={(e) => set({ ...m, warningDays: Number(e.target.value) })}
          />
        </Field>
      </div>
      <label className="check">
        <input
          type="checkbox"
          checked={m.enabled}
          onChange={(e) => set({ ...m, enabled: e.target.checked })}
        />
        启用定时检查
      </label>
    </FormDialog>
  )
}
export default function SSLMonitors({ embedded = false }: { embedded?: boolean }) {
  const [edit, setEdit] = useState<Monitor>(),
    [del, setDel] = useState<Monitor[]>(),
    [selection, setSelection] = useState<string[]>([]),
    [checking, setChecking] = useState(''),
    [importing, setImporting] = useState(false),
    [checkError, setError] = useState('')
  const { data, error, loading, reload } = useResource(
    (s) => request<Monitor[]>('/ssl-monitors', 'GET', undefined, s),
    [],
    20000,
  )
  const selected = (data || []).filter((item) => selection.includes(item.id))
  async function importServices() {
    setImporting(true)
    setError('')
    try {
      const result = await request<{ added: number; existing: number; skippedWildcard: number }>(
        '/ssl-monitors/import-services', 'POST', {},
      )
      const parts = ['新增 ' + result.added + ' 个', '已存在 ' + result.existing + ' 个']
      if (result.skippedWildcard) parts.push('跳过 ' + result.skippedWildcard + ' 个泛域名')
      Message.success(parts.join('，'))
      reload()
    } catch (e) {
      setError(message(e))
    } finally {
      setImporting(false)
    }
  }
  async function check(m: Monitor) {
    if (checking) return
    setChecking(m.id)
    setError('')
    try {
      await request('/ssl-monitors/' + ident(m.id) + '/check', 'POST', {})
      Message.info('检查已完成，请查看检查结果')
    } catch (e) {
      setError(message(e))
    } finally {
      setChecking('')
      reload()
    }
  }
  const labels: Record<string, string> = {
    ok: '有效',
    pending: '待检查',
    expiring: '即将到期',
    expired: '已过期',
    invalid: '信任验证失败',
    unreachable: '无法连接',
  }
  return (
    <>
      {!embedded && (
        <Heading
          title="SSL 到期监控"
          description="独立检查 HTTPS 域名的证书到期时间和信任链，按提前天数告警。"
        >
          <Refresh click={reload} loading={loading} />
          <Button type="primary" icon={<IconPlus />} onClick={() => setEdit({ ...empty })}>
            添加 SSL 监控
          </Button>
        </Heading>
      )}
      <ErrorBox error={checkError || error} />
      <Panel
        title="独立 SSL 监控目标"
        tools={
          <>
            <Button size="small" onClick={importServices} loading={importing}>
              导入服务域名
            </Button>
            <a className="link-button" href="#alerts">
              配置告警渠道 →
            </a>
            {embedded && <Refresh click={reload} loading={loading} />}
            {embedded && (
              <Button type="primary" size="small" icon={<IconPlus />} onClick={() => setEdit({ ...empty })}>
                添加 SSL 监控
              </Button>
            )}
          </>
        }
        flush
      >
        <Grid
          rows={data}
          loading={loading}
          rowKey={(m) => m.id}
          empty="暂无 SSL 监控目标"
          rowSelection={{
            selectedRowKeys: selected.map((item) => item.id),
            checkCrossPage: true,
            checkboxProps: (item) => ({ 'aria-label': '选择 ' + item.name }),
            onChange: (keys) => setSelection(keys.map(String)),
          }}
          columns={[
            {
              title: '名称 / 目标',
              cell: (m) => (
                <>
                  <LinkButton onClick={() => setEdit(m)}>{m.name}</LinkButton>
                  <small className="subline">
                    {m.host}:{m.port}
                  </small>
                </>
              ),
            },
            {
              title: '定时检查',
              cell: (m) => (
                <Chip tone={m.enabled ? 'good' : 'neutral'}>{m.enabled ? '已启用' : '暂停'}</Chip>
              ),
            },
            {
              title: '检查结果',
              cell: (m) => (
                <Chip
                  tone={
                    m.status === 'ok'
                      ? 'good'
                      : m.status === 'pending'
                        ? 'neutral'
                        : m.status === 'expiring'
                          ? 'warn'
                          : 'bad'
                  }
                >
                  {labels[m.status || ''] || m.status || '待检查'}
                </Chip>
              ),
            },
            {
              title: '证书有效期',
              cell: (m) => (
                <>
                  <span>签发 {time(m.issuedAt)}</span>
                  <small className="subline">到期 {time(m.expiresAt)} · 提前 {m.warningDays} 天告警</small>
                </>
              ),
            },
            {
              title: '证书信任',
              cell: (m) =>
                time(m.checkedAt) === '—' || m.status === 'unreachable'
                  ? '—'
                  : m.verified
                    ? '已验证'
                    : '未通过',
            },
            { title: '签发方', cell: (m) => m.issuer || '—' },
            { title: '上次检查', cell: (m) => time(m.checkedAt) },
            { title: '异常原因', cell: (m) => m.lastError || '—' },
            {
              title: '操作',
              cell: (m) => (
                <div className="actions">
                  <Button
                    size="mini"
                    disabled={!!checking && checking !== m.id}
                    loading={checking === m.id}
                    onClick={() => check(m)}
                  >
                    立即检查
                  </Button>
                  <LinkButton onClick={() => setEdit(m)}>编辑</LinkButton>
                  <LinkButton danger onClick={() => setDel([m])}>删除</LinkButton>
                </div>
              ),
            },
          ]}
        />
      </Panel>
      <FloatingBulkBar count={selected.length} clear={() => setSelection([])}>
        <Button status="danger" onClick={() => setDel(selected)}>批量删除</Button>
      </FloatingBulkBar>
      {edit && <Editor initial={edit} saved={reload} close={() => setEdit(undefined)} />}
      {del && (
        <FormDialog
          title={del.length > 1 ? `删除 ${del.length} 个 SSL 监控目标` : `删除 SSL 监控 · ${del[0].name}`}
          ok="删除"
          danger
          close={() => setDel(undefined)}
          submit={async () => {
            const ids = del.map((item) => item.id)
            const { deleted } = await request<{ deleted: number }>('/ssl-monitors/batch-delete', 'POST', { ids })
            setSelection((prior) => prior.filter((id) => !ids.includes(id)))
            Message.success('已删除 ' + deleted + ' 个监控目标')
            setDel(undefined)
            reload()
          }}
        >
          <p>删除后将停止以下目标的定时 SSL 检查和到期告警。证书、域名解析和代理服务继续按各自配置运行。</p>
          <ul>{del.map((item) => <li key={item.id}>{item.name} · {item.host}:{item.port}</li>)}</ul>
        </FormDialog>
      )}
    </>
  )
}
