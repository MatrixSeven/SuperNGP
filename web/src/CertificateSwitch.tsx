import { useState } from 'react'
import { Message } from '@arco-design/web-react'
import { ident, request, time, useResource } from './api'
import type { Cert, Site } from './models'
import { ErrorBox, Field, FormDialog } from './ui'

type Options = { currentCertificateId: string; certificates: Cert[] }

export default function CertificateSwitch({ sites, close, saved }: {
  sites: Site[]
  close: () => void
  saved: (workers: number) => void
}) {
  const [serviceId, setServiceId] = useState('')
  const [certificateId, setCertificateId] = useState('')
  const selected = serviceId ? sites.filter((site) => site.id === serviceId) : sites
  const { data, error, loading } = useResource(async (signal) => Promise.all(selected.map(async (site) => ({
    site,
    ...await request<Options>('/services/' + ident(site.id) + '/certificate-options', 'GET', undefined, signal),
  }))), [serviceId])
  const options = !loading && data?.length
    ? data[0].certificates.filter((cert) =>
      data.some((row) => row.currentCertificateId !== cert.id) &&
      data.every((row) => row.certificates.some((option) => option.id === cert.id)))
    : []
  const target = options.find((cert) => cert.id === certificateId)
  return <FormDialog title="切换已有证书" close={close} ok="切换并同步" disabled={!target}
    submit={async () => {
      if (!target || !data) return
      const result = await request<{ updated: number; revisions: Record<string, number> }>('/services/switch-certificate', 'POST', {
        bindings: data.map((row) => ({
          serviceId: row.site.id, certificateId: target.id, expectedCertificateId: row.currentCertificateId,
        })),
      })
      const workers = Object.keys(result.revisions).length
      Message.success(workers ? `已下发到 ${workers} 台 Worker，请查看生效回报` : '已更新证书绑定')
      saved(workers)
    }}>
    {sites.length > 1
      ? <Field label="切换范围">
        <select value={serviceId} onChange={(event) => {
          setServiceId(event.target.value)
          setCertificateId('')
        }}>
          <option value="">全部 {sites.length} 个关联服务</option>
          {sites.map((site) => <option key={site.id} value={site.id}>{site.name}</option>)}
        </select>
      </Field>
      : <div className="cert-request-site">
        <strong>{sites[0]?.name}</strong>
        <span>{sites[0]?.domains.join('、')}</span>
      </div>}
    <ErrorBox error={error} />
    <Field label="已有证书" hint="只显示有效且覆盖所选服务全部域名的证书。">
      <select required disabled={loading || !options.length} value={target?.id || ''}
        onChange={(event) => setCertificateId(event.target.value)}>
        <option value="">{loading ? '正在匹配证书…' : options.length ? '选择证书' : '没有匹配的其他证书'}</option>
        {options.map((cert) => (
          <option key={cert.id} value={cert.id}>
            {cert.name} · {cert.challenge === 'import' ? '导入' : cert.staging ? 'Staging' : "Let's Encrypt"}
          </option>
        ))}
      </select>
    </Field>
    {target && <div className="cert-request-site">
      <strong>{target.domains.join('、')}</strong>
      <span>到期 {time(target.expiresAt)}</span>
    </div>}
  </FormDialog>
}
