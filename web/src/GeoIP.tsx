import { useEffect, useState } from 'react'
import type { FormEvent } from 'react'
import { Button, Progress } from '@arco-design/web-react'
import { message, request, time, useResource } from './api'
import { bytes } from './models'
import { Chip, Details, ErrorBox, Field, Heading, Panel, Refresh } from './ui'

interface GeoIPStatus {
  sourceUrl: string
  proxyPrefix: string
  defaultUrl: string
  gitHubUrl: string
  dataset?: { type: string; builtAt: string; updatedAt: string; size: number }
  phase: 'idle' | 'downloading' | 'verifying'
  downloaded: number
  total: number
  error?: string
}

export default function GeoIP({ embedded = false }: { embedded?: boolean }) {
  const [source, setSource] = useState<string>()
  const [proxy, setProxy] = useState<string>()
  const [watching, setWatching] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [submitError, setSubmitError] = useState('')
  const { data, error, loading, reload } = useResource(
    (signal) => request<GeoIPStatus>('/geoip', 'GET', undefined, signal), [], watching ? 1200 : 0,
  )

  useEffect(() => {
    if (data) setWatching(data.phase !== 'idle')
  }, [data])

  const busy = submitting || watching || (!!data && data.phase !== 'idle')
  const status = data?.phase === 'verifying' ? '正在校验' : busy ? '正在下载' : data?.dataset ? '已启用' : '未下载'
  const percent = data?.total ? Math.min(100, Math.floor((data.downloaded / data.total) * 100)) : 0
  const databaseType = data?.dataset?.type.toLowerCase() || ''

  async function start(event: FormEvent) {
    event.preventDefault()
    if (!data || busy) return
    setSubmitting(true)
    setSubmitError('')
    try {
      await request('/geoip/update', 'POST', { sourceUrl: source ?? data.sourceUrl, proxyPrefix: proxy ?? data.proxyPrefix })
      setWatching(true)
      reload()
    } catch (error) {
      setSubmitError(message(error))
      reload()
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <>
      {!embedded && <Heading title="IP 地理位置" description="在 Master 上解析访问日志中的客户端 IP。">
        <Refresh loading={loading && !watching} click={reload} />
      </Heading>}
      <ErrorBox error={error} />
      <div className="settings-grid">
        <Panel title="IP 地理位置" tools={<Chip tone={busy ? 'warn' : data?.dataset ? 'good' : 'neutral'}>{status}</Chip>}>
          {data?.dataset ? (
            <Details items={[
              ['数据库', data.dataset.type],
              ['构建时间', time(data.dataset.builtAt)],
              ['启用时间', time(data.dataset.updatedAt)],
              ['文件大小', bytes(data.dataset.size)],
              ['来源', databaseType.startsWith('dbip')
                ? <a href="https://db-ip.com/" target="_blank" rel="noreferrer">IP Geolocation by DB-IP</a>
                : /^geo(ip|lite)2/.test(databaseType)
                  ? <a href="https://www.maxmind.com/" target="_blank" rel="noreferrer">MaxMind 数据</a> : '自定义数据库'],
            ]} />
          ) : !loading && (
            <p className="hint">下载并校验成功后，访问日志的来源 IP 下方会显示国家或地区和城市。</p>
          )}
          {busy && (
            <div className="form-stack" role="status">
              {data?.total ? <Progress percent={percent} /> : null}
              <small className="hint">{data?.phase === 'verifying' ? '正在校验 MMDB 文件' : `已下载 ${bytes(data?.downloaded ?? 0)}`}</small>
            </div>
          )}
          <ErrorBox error={submitError || data?.error || ''} />
        </Panel>
        <Panel title="手动更新">
          <form className="form-stack" onSubmit={start}>
            <Field label="MMDB 下载链接" hint="留空使用 DB-IP 本月城市库。支持 HTTPS 的 .mmdb 或 .mmdb.gz。">
              <input type="url" maxLength={4096} value={source ?? data?.sourceUrl ?? ''} disabled={busy}
                placeholder={data?.defaultUrl}
                onChange={(event) => setSource(event.target.value)} />
            </Field>
            <Field label="下载加速前缀（可选）" hint="Master 会在前缀后拼接原下载链接，格式为 加速地址/原下载链接。">
              <input type="url" maxLength={4096} value={proxy ?? data?.proxyPrefix ?? ''} disabled={busy}
                placeholder="https://你的加速域名" onChange={(event) => setProxy(event.target.value)} />
            </Field>
            <small className="hint">更新会重新生成<a className="link-button" href="#alerts?tab=settings&section=networks">地区数据集</a>。网段有变化时，已引用的机器会自动更新配置。</small>
            <div className="actions">
              <Button loading={busy} disabled={!data} htmlType="submit" type="primary">下载并更新</Button>
              <Button disabled={busy || !data} onClick={() => setSource('')}>使用本月 DB-IP</Button>
              <Button disabled={busy || !data} onClick={() => setSource(data?.gitHubUrl)}>使用 GitHub 固定地址</Button>
            </div>
          </form>
        </Panel>
      </div>
    </>
  )
}
