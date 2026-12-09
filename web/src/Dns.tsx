import { useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { ident, request, useResource } from './api'
import { Chip, Details, ErrorBox, Field, FormDialog, Grid, LinkButton, Panel, Sheet } from './ui'

export interface Domain {
  id: string
  name: string
  provider: string
  hasCredentials: boolean
}
interface RecordRow {
  id?: string
  zone: string
  name: string
  type: string
  value: string
  ttl: number
  line?: string
}
export const providers: Record<string, string> = {
  alidns: '阿里云云解析',
  tencentcloud: '腾讯云 DNSPod',
}
export function DomainForm({
  initial,
  close,
  saved,
}: {
  initial?: Domain
  close: () => void
  saved: () => void
}) {
  const [name, setName] = useState(initial?.name || ''),
    [provider, setProvider] = useState(initial?.provider || 'alidns'),
    [replace, setReplace] = useState(!initial?.hasCredentials)
  const [credentials, set] = useState<Record<string, string>>({})
  const fields =
    provider === 'alidns'
      ? [
          ['accessKeyId', 'AccessKey ID'],
          ['accessKeySecret', 'AccessKey Secret'],
          ['securityToken', '临时 SecurityToken（可选）'],
        ]
      : [
          ['secretId', 'SecretId'],
          ['secretKey', 'SecretKey'],
          ['sessionToken', '临时 Token（可选）'],
        ]
  return (
    <FormDialog
      title={initial ? '编辑托管域名' : '添加托管域名'}
      close={close}
      submit={async () => {
        const payload = { name, provider, ...(replace ? { credentials } : {}) }
        await request(
          '/domains' + (initial ? '/' + ident(initial.id) : ''),
          initial ? 'PUT' : 'POST',
          payload,
        )
        saved()
        close()
      }}
    >
      <Field label="解析区域" hint="填写 DNS 服务商已托管的根域名。">
        <input
          required
          placeholder="example.com"
          value={name}
          onChange={(e) => setName(e.target.value)}
        />
      </Field>
      <Field label="DNS 服务商">
        <select
          value={provider}
          onChange={(e) => {
            setProvider(e.target.value)
            setReplace(true)
            set({})
          }}
        >
          {Object.entries(providers).map(([k, v]) => (
            <option value={k} key={k}>
              {v}
            </option>
          ))}
        </select>
      </Field>
      {initial?.hasCredentials && provider === initial.provider && (
        <label className="check">
          <input type="checkbox" checked={replace} onChange={(e) => setReplace(e.target.checked)} />
          更新已保存的 API 凭据
        </label>
      )}
      {replace &&
        fields.map(([key, label], i) => (
          <Field key={key} label={label}>
            <input
              required={i < 2}
              autoComplete="new-password"
              type={i === 0 ? 'text' : 'password'}
              value={credentials[key] || ''}
              onChange={(e) => set({ ...credentials, [key]: e.target.value })}
            />
          </Field>
        ))}
    </FormDialog>
  )
}
function RecordForm({
  domain,
  initial,
  close,
  saved,
}: {
  domain: Domain
  initial?: RecordRow
  close: () => void
  saved: () => void
}) {
  const [record, set] = useState<RecordRow>(
      initial || { zone: domain.name, name: '@', type: 'A', value: '', ttl: 600 },
    ),
    [preview, setPreview] = useState(false)
  return (
    <FormDialog
      title={preview ? '核对 DNS 变更' : initial ? '修改 DNS 记录' : '新增 DNS 记录'}
      ok={preview ? '应用到 DNS 服务商' : '预览变更'}
      close={close}
      submit={async () => {
        if (!preview) {
          setPreview(true)
          return
        }
        await request('/domains/' + ident(domain.id) + '/records', 'POST', record)
        saved()
        close()
        Message.success('已应用 DNS 记录')
      }}
    >
      {preview ? (
        <>
          <Details
            items={[
              ['解析区域', domain.name],
              ['服务商', providers[domain.provider]],
              ['主机记录', record.name],
              ['记录类型', record.type],
              ['原值', initial?.value || '无'],
              ['新值', record.value],
              ['原 TTL', initial?.ttl],
              ['新 TTL（秒）', record.ttl],
            ]}
          />
          <Button onClick={() => setPreview(false)}>返回编辑</Button>
        </>
      ) : (
        <>
          <p className="hint">业务记录决定用户访问的入口。证书验证所需的临时 TXT 由签发任务管理。</p>
          <Field label="主机记录">
            <input
              required
              value={record.name}
              placeholder="www 或 @"
              onChange={(e) => set({ ...record, name: e.target.value })}
            />
          </Field>
          <div className="form-grid">
            <Field label="类型">
              <select value={record.type} onChange={(e) => set({ ...record, type: e.target.value })}>
                {['A', 'AAAA', 'CNAME'].map((t) => (
                  <option key={t}>{t}</option>
                ))}
              </select>
            </Field>
            <Field label="TTL（秒）">
              <input
                type="number"
                required
                min={1}
                max={86400}
                value={record.ttl}
                onChange={(e) => set({ ...record, ttl: Number(e.target.value) })}
              />
            </Field>
          </div>
          <Field label="记录值">
            <input
              required
              value={record.value}
              onChange={(e) => set({ ...record, value: e.target.value })}
            />
          </Field>
        </>
      )}
    </FormDialog>
  )
}
export function Records({ domain, close }: { domain: Domain; close: () => void }) {
  const [edit, setEdit] = useState<RecordRow | null>(),
    [del, setDel] = useState<RecordRow>(),
    [pull, setPull] = useState(0)
  const rows = useResource(
    (s) =>
      request<RecordRow[]>(
        '/domains/' + ident(domain.id) + '/records' + (pull ? '?refresh=1' : ''),
        'GET',
        undefined,
        s,
      ),
    [domain.id, pull],
  )
  return (
    <Sheet title={'DNS 解析 · ' + domain.name} close={close}>
      <Panel title="域名托管">
        <Details
          items={[
            ['区域', domain.name],
            ['服务商', providers[domain.provider]],
            ['API 凭据', domain.hasCredentials ? '已配置' : '未配置'],
          ]}
        />
      </Panel>
      <Panel
        title="DNS 解析记录"
        tools={
          <>
            <Button loading={rows.loading} onClick={() => setPull((v) => v + 1)}>
              从服务商读取
            </Button>
            <Button type="primary" onClick={() => setEdit(null)}>
              新增记录
            </Button>
          </>
        }
        flush
      >
        <ErrorBox error={rows.error} />
        <Grid
          loading={rows.loading}
          rows={rows.data?.filter((r) => ['A', 'AAAA', 'CNAME'].includes(r.type))}
          rowKey={(r) => r.id || r.name + r.type + r.value}
          empty="暂无已读取的 DNS 解析记录"
          columns={[
            { title: '主机记录', cell: (r) => r.name },
            { title: '类型', cell: (r) => <Chip>{r.type}</Chip> },
            { title: '值', cell: (r) => r.value },
            { title: 'TTL', cell: (r) => r.ttl },
            {
              title: '操作',
              cell: (r) => (
                <div className="actions">
                  <LinkButton onClick={() => setEdit(r)}>修改</LinkButton>
                  <LinkButton onClick={() => setDel(r)}>删除</LinkButton>
                </div>
              ),
            },
          ]}
        />
      </Panel>
      {edit !== undefined && (
        <RecordForm
          domain={domain}
          initial={edit || undefined}
          close={() => setEdit(undefined)}
          saved={rows.reload}
        />
      )}
      {del && (
        <FormDialog
          title="删除 DNS 记录"
          ok="确认删除"
          close={() => setDel(undefined)}
          submit={async () => {
            await request('/domains/' + ident(domain.id) + '/records/' + ident(del.id!), 'DELETE')
            setDel(undefined)
            rows.reload()
          }}
        >
          <Details
            items={[
              ['区域', domain.name],
              ['主机', del.name],
              ['类型', del.type],
              ['当前值', del.value],
              ['TTL（秒）', del.ttl],
            ]}
          />
        </FormDialog>
      )}
    </Sheet>
  )
}
