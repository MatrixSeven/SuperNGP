import { useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { ident, request, time, useResource } from './api'
import { Chip, Details, ErrorBox, FormDialog, Grid, LinkButton, Panel, Refresh } from './ui'
import { rev, stateNames } from './node-ui'

interface Deployment {
  nodeId: string
  nodeName: string
  nodeStatus: string
  state: string
  desiredRevision: number
  appliedRevision: number
  desiredFingerprint?: string
  appliedFingerprint?: string
  targetFingerprint?: string
  appliedExpiresAt?: string
  lastCheckAt?: string
  lastCheckOk?: boolean
  error?: string
}
export const certificateDeploymentNames: Record<string, string> = {
  draft: '仅草稿引用',
  retired: '已退出管理',
  detaching: '解除管理中',
  deferred: '恢复对账 · 暂缓同步',
  pending: '等待节点生效',
  applied: '已重载 · 指纹匹配',
  outdated: '版本落后',
  removing: '正在移除',
  failed: '应用失败',
}
export function useCertificateDeployments(id: string, interval = 5000) {
  return useResource(
    (signal) => request<Deployment[]>('/certificates/' + ident(id) + '/deployments', 'GET', undefined, signal),
    [id],
    interval,
  )
}
function Fingerprint({ value }: { value?: string }) {
  return value ? (
    <code className="fingerprint" title={value}>
      {value}
    </code>
  ) : (
    <>—</>
  )
}
export default function CertificateDeployments({ id }: { id: string }) {
  const path = '/certificates/' + ident(id)
  const { data, error, loading, reload } = useCertificateDeployments(id)
  const [sync, setSync] = useState(false),
    [expanded, setExpanded] = useState('')
  const deferred = data?.filter((r) => r.state === 'deferred').map((r) => r.nodeName) || []
  const selected = data?.find((r) => r.nodeId === expanded)
  return (
    <Panel
      title="机器生效回报"
      tools={
        <>
          <Refresh click={reload} loading={loading} />
          <Button
            disabled={!data?.some((r) => !!r.desiredFingerprint && !['retired', 'detaching', 'deferred'].includes(r.state)) || !!error}
            onClick={() => setSync(true)}
          >
            同步当前证书
          </Button>
        </>
      }
    >
      <ErrorBox error={error} />
      {!!deferred.length && <p className="note">暂缓同步 · {deferred.join('、')}。重新接入并恢复对账时将核对现行证书。</p>}
      <Grid
        rows={data}
        loading={loading}
        rowKey={(r) => r.nodeId}
        empty={loading ? '正在读取部署回报' : '等待证书绑定并发布到机器'}
        columns={[
          {
            title: '机器',
            cell: (r) => (
              <>
                <LinkButton onClick={() => setExpanded(r.nodeId)}>{r.nodeName}</LinkButton>
                <small className="subline">{stateNames[r.nodeStatus] || r.nodeStatus}</small>
              </>
            ),
          },
          {
            title: '证书状态',
            cell: (r) => (
              <>
                <Chip
                  tone={
                    r.state === 'applied'
                      ? 'good'
                      : r.state === 'failed'
                        ? 'bad'
                        : r.state === 'draft'
                          ? 'neutral'
                          : 'warn'
                  }
                >
                  {r.state === 'applied' && r.nodeStatus !== 'online'
                    ? '最近一次已生效'
                    : certificateDeploymentNames[r.state] || r.state}
                </Chip>
                {r.error && <small className="subline danger-text">{r.error}</small>}
              </>
            ),
          },
          {
            title: '生效 / 目标版本',
            cell: (r) => rev(r.appliedRevision) + ' / ' + rev(r.desiredRevision),
          },
          { title: '已生效证书到期', cell: (r) => time(r.appliedExpiresAt) },
        ]}
      />
      {selected && (
        <section className="form-block gap-top">
          <h3>{selected.nodeName} · 证书指纹</h3>
          <Details
            items={[
              ['Master 当前证书', <Fingerprint value={selected.targetFingerprint} />],
              ['已发布目标', <Fingerprint value={selected.desiredFingerprint} />],
              ['最近生效回报', <Fingerprint value={selected.appliedFingerprint} />],
              [
                '最近 TLS 实测',
                selected.lastCheckAt && time(selected.lastCheckAt) !== '—'
                  ? time(selected.lastCheckAt) + ' · ' + (selected.lastCheckOk ? '通过' : '失败')
                  : '尚无探测记录',
              ],
            ]}
          />
        </section>
      )}
      {sync && (
        <FormDialog
          title="同步当前证书"
          ok="确认同步"
          close={() => setSync(false)}
          submit={async () => {
            const result = await request<{ updated: number; deferred: string[] }>(path + '/sync', 'POST', {})
            setSync(false)
            reload()
            Message.success(
              result.deferred?.length ? `已更新 ${result.updated} 台，暂缓同步 ${result.deferred.length} 台，请查看机器回报` : result.updated
                ? '已更新 ' + result.updated + ' 个机器的目标版本，请查看生效回报'
                : '已发布的目标配置均已包含当前证书',
            )
          }}
        >
          <p>
            将 Master 当前证书同步到已发布配置中引用它的机器。恢复对账中或已退出管理的机器会跳过。收到新版本后，机器会校验并重载 Nginx。
          </p>
        </FormDialog>
      )}
    </Panel>
  )
}
