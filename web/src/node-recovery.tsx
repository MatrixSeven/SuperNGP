import { Button, Message } from '@arco-design/web-react'
import { useState } from 'react'
import { ident, request, time, useResource } from './api'
import { Details, ErrorBox, Field, FormDialog, Panel } from './ui'
import type { NodeRow } from './models'

interface Recovery {
  restoreId: string
  state: string
  reportedApplied: number
  reportedAttempted: number
  highWater: number
  backupDesired: number
  backupServices: string[]
  revision: number
  durableWatermark: boolean
  observedAt?: string
  error?: string
}
export type RecoveryNode = NodeRow & { recovery?: Recovery }

const stages: Record<string, string> = {
  waiting: '等待节点回报',
  observed: '等待管理员确认',
  reconciling: '等待新版本生效',
  complete: '已恢复',
  revoked: '凭据已撤销',
}
const version = (id: number) => (id ? '#' + id : '无')
export function RecoveryPanel({ node, saved }: { node: RecoveryNode; saved: () => void }) {
  const info = node.recovery
  const [action, setAction] = useState(''),
    [reviewed, setReviewed] = useState(false),
    [legacyFloor, setLegacyFloor] = useState('')
  if (!info) return null
  const path = '/nodes/' + ident(node.id) + '/recover'
  const empty = !info.backupServices?.length
  const canApply = info.state === 'observed' || (info.state === 'reconciling' && !!info.error)
  return (
    <Panel title="备份恢复对账">
      <p className="note">恢复批次初始化时已作废旧邀请和会话。请复核控制台成员、登录开关和通知渠道的接收地址。</p>
      <Details
        items={[
          ['恢复批次', info.restoreId],
          ['状态', stages[info.state] || info.state],
          ['备份中的发布目标', version(info.backupDesired)],
          ['备份快照中的站点', info.backupServices?.join('、') || '空配置'],
          [
            '机器回报的运行 / 尝试版本',
            info.observedAt
              ? version(info.reportedApplied) + ' / ' + version(info.reportedAttempted)
              : '等待回报',
          ],
          ['修订高水位', info.observedAt ? version(info.highWater) : '等待回报'],
          ['最近回报', time(info.observedAt)],
          ['本次恢复版本', version(info.revision)],
        ]}
      />
      {info.state === 'revoked' && <p className="hint">证书同步已暂停。可重新生成接入命令并恢复对账，或移除分配并完成本机卸载后，在机器列表选择「彻底移除」。</p>}
      {info.error && <p className="danger-text">{info.error}</p>}
      {info.state !== 'complete' && (
        <div className="actions gap-top">
          {canApply && (
            <Button
              type="primary"
              disabled={node.status !== 'online'}
              onClick={() => {
                setReviewed(false)
                setLegacyFloor('')
                setAction('apply')
              }}
            >
              确认恢复备份配置
            </Button>
          )}
          {info.state !== 'revoked' && (
            <Button status="danger" onClick={() => setAction('revoke')}>
              撤销此机器凭据
            </Button>
          )}
        </div>
      )}
      {action === 'apply' && (
        <FormDialog
          title={'恢复 ' + node.name}
          ok="创建恢复版本"
          close={() => setAction('')}
          disabled={
            !reviewed ||
            (!info.durableWatermark &&
              (!legacyFloor || Number(legacyFloor) < Math.max(info.highWater, info.revision)))
          }
          submit={async () => {
            await request(path, 'POST', {
              restoreId: info.restoreId,
              highWater: info.highWater,
              allowEmpty: empty,
              allowLegacy: !info.durableWatermark,
              legacyHighWater: info.durableWatermark ? undefined : Number(legacyFloor),
            })
            setAction('')
            saved()
            Message.success('已创建恢复版本，等待机器校验并重载')
          }}
        >
          <p>
            确认原 Master 已停止，且该机器仍应受管。机器
            将用备份快照替换当前站点配置，证书使用证书库中同一 ID 的现行材料。新版本生效后才会更新生效回执。
          </p>
          {empty && (
            <p className="danger-text">
              备份中的站点清单为空，本次恢复会移除该节点当前承载的所有站点。
            </p>
          )}
          {!info.durableWatermark && (
            <Field
              label="本机核验过的最高修订号"
              hint="旧机器未持久记录失败的尝试。请核对本地运行记录；无法确定上界时先升级机器。"
            >
              <input
                type="number"
                min={Math.max(info.highWater, info.revision)}
                max={2 ** 52}
                required
                step={1}
                value={legacyFloor}
                onChange={(e) => setLegacyFloor(e.target.value)}
              />
            </Field>
          )}
          <label>
            <input
              type="checkbox"
              checked={reviewed}
              onChange={(e) => setReviewed(e.target.checked)}
            />{' '}
            已核对节点身份、版本和将恢复的站点
          </label>
        </FormDialog>
      )}
      {action === 'revoke' && (
        <FormDialog
          title="撤销待恢复节点凭据"
          ok="撤销凭据"
          close={() => setAction('')}
          submit={async () => {
            await request(path + '/revoke', 'POST', {})
            setAction('')
            saved()
            Message.success('该节点的接入和运行凭据已撤销')
          }}
        >
          <p>
            {node.name} 将无法继续回连。主机上当前运行的 Nginx
            会继续提供服务。需要恢复管理时，可重新生成接入命令。
          </p>
        </FormDialog>
      )}
    </Panel>
  )
}

export function HistorySettings({ close }: { close: () => void }) {
  const data = useResource(
    (s) => request<{ days: number; keep: number }>('/history-retention', 'GET', undefined, s),
    [],
  )
  const [days, setDays] = useState<number>(),
    [keep, setKeep] = useState<number>()
  return (
    <FormDialog
      title="所有节点的修订保留策略"
      close={close}
      disabled={!data.data}
      submit={async () => {
        await request('/history-retention', 'PUT', {
          days: days ?? data.data?.days,
          keep: keep ?? data.data?.keep,
        })
        Message.success('保留策略已保存，将在维护周期执行')
        close()
      }}
    >
      <ErrorBox error={data.error} />
      <Field label="保留最近天数">
        <input
          type="number"
          min={1}
          max={3650}
          required
          value={days ?? data.data?.days ?? ''}
          onChange={(e) => setDays(Number(e.target.value))}
        />
      </Field>
      <Field label="每个节点至少保留的版本数">
        <input
          type="number"
          min={1}
          max={1000}
          required
          value={keep ?? data.data?.keep ?? ''}
          onChange={(e) => setKeep(Number(e.target.value))}
        />
      </Field>
      <p className="hint">
        正在使用的版本、未确认的下发版本，以及恢复、迁移和 HTTP-01 签发任务涉及的历史会额外保留。
      </p>
    </FormDialog>
  )
}
