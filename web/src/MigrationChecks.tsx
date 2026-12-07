import { Field } from './ui'
import type { Site } from './models'

export interface MigrationCheck {
  method: 'HEAD' | 'GET'
  path: string
  expectedStatus: string
}
export type MigrationChecks = Record<string, MigrationCheck>

export function CheckFields({
  sites,
  checks,
  change,
}: {
  sites: Site[]
  checks: MigrationChecks
  change: (checks: MigrationChecks) => void
}) {
  function update(id: string, value?: MigrationCheck) {
    const next = { ...checks }
    if (value) next[id] = value
    else delete next[id]
    change(next)
  }
  return (
    <div className="stack">
      <p className="hint">
        默认对每条路由发送 HEAD，接受 HTTP
        200–399。自定义检查对服务的每个域名和监听端口请求指定路径；HTTP 跳转到 HTTPS
        时，接受状态应包含对应的跳转码。
      </p>
      {sites.map((site) => {
        const rule = checks[site.id]
        return (
          <section className="form-block stack" key={site.id}>
            <label className="check">
              <input
                type="checkbox"
                checked={!!rule}
                onChange={(e) =>
                  update(
                    site.id,
                    e.target.checked
                      ? { method: 'GET', path: site.routes?.[0]?.path || '/', expectedStatus: '200-299' }
                      : undefined,
                  )
                }
              />
              {site.name} · 自定义健康检查
            </label>
            {rule && (
              <>
                <div className="form-grid">
                  <Field label="请求方法">
                    <select
                      value={rule.method}
                      onChange={(e) =>
                        update(site.id, { ...rule, method: e.target.value as MigrationCheck['method'] })
                      }
                    >
                      <option>GET</option>
                      <option>HEAD</option>
                    </select>
                  </Field>
                  <Field label="健康路径" hint="填写已配置路由内可安全读取的绝对路径。">
                    <input
                      required
                      maxLength={2048}
                      placeholder="/health"
                      value={rule.path}
                      onChange={(e) => update(site.id, { ...rule, path: e.target.value })}
                    />
                  </Field>
                </div>
                <Field
                  label="接受的 HTTP 状态"
                  hint="以逗号分隔明确状态码或范围，例如 200-299,401。服务器错误始终视为失败。"
                >
                  <input
                    required
                    maxLength={128}
                    value={rule.expectedStatus}
                    onChange={(e) => update(site.id, { ...rule, expectedStatus: e.target.value })}
                  />
                </Field>
              </>
            )}
          </section>
        )
      })}
    </div>
  )
}
