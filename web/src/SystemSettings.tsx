import { useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { request, useResource } from './api'
import type { Policy } from './models'
import { Chip, Details, ErrorBox, Field, FormDialog, Heading, Panel, Refresh } from './ui'

interface HistoryRetention {
  days: number
  keep: number
}

export function NginxPolicyDialog({
  initial,
  close,
  saved,
}: {
  initial: Policy
  close: () => void
  saved: () => void
}) {
  const [draft, set] = useState(() => ({
    ...initial,
    workerProcesses: initial.workerProcesses || '',
    workerConnections: initial.workerConnections || 1024,
  }))
  return (
    <FormDialog
      title="Nginx 运行与日志策略"
      close={close}
      ok="保存策略"
      submit={async () => {
        if (draft.workerProcesses !== 'auto' && Number(draft.workerProcesses) > 256)
          throw Error('工作进程数应为 auto 或 1–256。')
        await request('/log-policy', 'PUT', draft)
        saved()
        close()
        Message.success('运行与日志策略已保存，下次发布配置时生效')
      }}
    >
      <p className="note">这是全局草稿。保存后，在下一次配置发布时下发到选中的机器。</p>
      <div className="form-grid">
        <Field label="Nginx 工作进程数" hint="留空使用默认值。Linux 可填 auto 或 1–256，Windows 固定为 1。">
          <input
            pattern="auto|[1-9][0-9]{0,2}"
            placeholder="auto（Linux 默认）"
            value={draft.workerProcesses}
            onChange={(e) => set({ ...draft, workerProcesses: e.target.value })}
          />
        </Field>
        <Field label="每进程连接数" hint="64–65535，含上游连接；受系统文件描述符上限约束。">
          <input
            required
            type="number"
            min={64}
            max={65535}
            value={draft.workerConnections || ''}
            onChange={(e) => set({ ...draft, workerConnections: Number(e.target.value) })}
          />
        </Field>
      </div>
      <label className="check">
        <input
          type="checkbox"
          checked={draft.enabled}
          onChange={(e) => set({ ...draft, enabled: e.target.checked })}
        />
        启用 Nginx 访问日志（Access Log）
      </label>
      <div className="form-grid">
        <Field label="单日志文件上限（MiB）">
          <input
            type="number"
            required
            min={1}
            max={4096}
            value={draft.maxMegabytes}
            onChange={(e) => set({ ...draft, maxMegabytes: Number(e.target.value) })}
          />
        </Field>
        <Field label="保留轮转文件数">
          <input
            type="number"
            required
            min={1}
            max={100}
            value={draft.keepFiles}
            onChange={(e) => set({ ...draft, keepFiles: Number(e.target.value) })}
          />
        </Field>
      </div>
      <Field label="Error 日志等级">
        <select
          value={draft.errorLevel || 'warn'}
          onChange={(e) => set({ ...draft, errorLevel: e.target.value })}
        >
          {['debug', 'info', 'notice', 'warn', 'error', 'crit', 'alert', 'emerg'].map((l) => (
            <option key={l}>{l}</option>
          ))}
        </select>
      </Field>
    </FormDialog>
  )
}

export default function SystemSettings() {
  const [editPolicy, setEditPolicy] = useState(false)
  const [editMetricDays, setEditMetricDays] = useState<number>()
  const [editHistory, setEditHistory] = useState<HistoryRetention>()

  const { data, error, loading, reload } = useResource(async (s) => {
    const [policy, retention, history] = await Promise.all([
      request<Policy>('/log-policy', 'GET', undefined, s),
      request<{ days: number }>('/retention', 'GET', undefined, s),
      request<HistoryRetention>('/history-retention', 'GET', undefined, s),
    ])
    return { policy, retention, history }
  }, [])

  return (
    <>
      <Heading
        title="系统设置"
        description="统一管理全局 Nginx 并发与日志轮转策略、历史指标保留周期与配置修订保留规则。"
      >
        <Refresh click={reload} loading={loading} />
      </Heading>
      <ErrorBox error={error} />

      <div className="settings-grid">
        <Panel
          title="Nginx 运行与日志轮转策略"
          tools={
            <Button type="primary" disabled={!data} onClick={() => setEditPolicy(true)}>
              编辑策略
            </Button>
          }
        >
          <Details
            items={[
              ['工作进程数 (worker_processes)', data?.policy.workerProcesses || 'auto（Linux 默认）'],
              ['每进程连接数 (worker_connections)', data?.policy.workerConnections || 1024],
              [
                '访问日志',
                data ? (
                  <Chip tone={data.policy.enabled ? 'good' : 'neutral'}>
                    {data.policy.enabled ? '已启用' : '已关闭'}
                  </Chip>
                ) : (
                  '—'
                ),
              ],
              ['Error 日志等级', data?.policy.errorLevel || 'warn'],
              ['单文件轮转上限', data ? `${data.policy.maxMegabytes} MiB` : '—'],
              ['保留轮转份数', data ? `${data.policy.keepFiles} 份` : '—'],
            ]}
          />
          <p className="hint gap-top">
            修改此策略后，需在「服务与路由 → 配置发布」中将新版本下发到对应机器才会生效。
          </p>
        </Panel>

        <Panel
          title="数据与历史保留策略"
          tools={
            <div className="actions">
              <Button disabled={!data} onClick={() => setEditMetricDays(data?.retention.days)}>
                修改指标保留
              </Button>
              <Button disabled={!data} onClick={() => setEditHistory(data?.history)}>
                修改修订保留
              </Button>
            </div>
          }
        >
          <Details
            items={[
              ['历史指标采样保留', data ? `最近 ${data.retention.days} 天（范围 1–90 天）` : '—'],
              ['配置修订保留天数', data ? `最近 ${data.history.days} 天` : '—'],
              ['单节点最少保留版本', data ? `至少 ${data.history.keep} 个修订` : '—'],
              ['保护机制', '在用版本、未确认下发、恢复与迁移相关修订不会被清理'],
            ]}
          />
        </Panel>
      </div>

      {editPolicy && data && (
        <NginxPolicyDialog initial={data.policy} close={() => setEditPolicy(false)} saved={reload} />
      )}

      {editMetricDays !== undefined && (
        <FormDialog
          title="修改历史指标保留天数"
          ok="保存"
          close={() => setEditMetricDays(undefined)}
          submit={async () => {
            await request('/retention', 'PUT', { days: editMetricDays })
            setEditMetricDays(undefined)
            reload()
            Message.success('指标保留天数已更新')
          }}
        >
          <Field label="保留天数" hint="缩短保留周期后，超出期限的历史采样将在维护周期被清理。">
            <input
              required
              type="number"
              min={1}
              max={90}
              value={editMetricDays}
              onChange={(e) => setEditMetricDays(Number(e.target.value))}
            />
          </Field>
        </FormDialog>
      )}

      {editHistory && (
        <FormDialog
          title="修改节点修订保留策略"
          ok="保存"
          close={() => setEditHistory(undefined)}
          submit={async () => {
            await request('/history-retention', 'PUT', editHistory)
            setEditHistory(undefined)
            reload()
            Message.success('修订保留策略已保存')
          }}
        >
          <Field label="保留最近天数">
            <input
              type="number"
              min={1}
              max={3650}
              required
              value={editHistory.days}
              onChange={(e) => setEditHistory({ ...editHistory, days: Number(e.target.value) })}
            />
          </Field>
          <Field label="每个节点至少保留的版本数">
            <input
              type="number"
              min={1}
              max={1000}
              required
              value={editHistory.keep}
              onChange={(e) => setEditHistory({ ...editHistory, keep: Number(e.target.value) })}
            />
          </Field>
          <p className="hint">
            正在使用的版本、未确认的下发版本，以及恢复、迁移和 HTTP-01 签发任务涉及的历史会额外保留。
          </p>
        </FormDialog>
      )}
    </>
  )
}
