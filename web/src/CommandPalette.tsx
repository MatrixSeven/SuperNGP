import { useEffect, useMemo, useRef, useState } from 'react'
import { Modal } from '@arco-design/web-react'
import { IconSearch } from '@arco-design/web-react/icon'
import { ident, request } from './api'
import type { Cert, NodeRow, Site } from './models'

interface Item {
  id: string
  group: string
  title: string
  subtitle?: string
  href: string
  keywords: string
}

const staticPages: Item[] = [
  { id: 'p-overview', group: '页面导航', title: '运行总览', subtitle: '集群态势、趋势图与统计报表', href: '#overview', keywords: 'overview 总览 趋势 报表' },
  { id: 'p-logs', group: '页面导航', title: '日志中心', subtitle: '访问日志、错误日志与实时跟随', href: '#logs', keywords: 'logs 日志 access error tail' },
  { id: 'p-topology', group: '页面导航', title: '流量拓扑', subtitle: '域名、服务、机器与上游的流量路径', href: '#topology', keywords: 'topology 流量 拓扑' },
  { id: 'p-services', group: '页面导航', title: '服务与域名', subtitle: '站点代理、域名入口与配置发布', href: '#services', keywords: 'services domains 站点 服务 域名 入口 路由 发布' },
  { id: 'p-upstreams', group: '页面导航', title: '上游服务', subtitle: '后端组与负载均衡策略', href: '#upstreams', keywords: 'upstreams 上游 后端 负载均衡' },
  { id: 'p-streams', group: '页面导航', title: '四层转发', subtitle: '按机器配置 TCP 和 UDP 端口转发', href: '#streams', keywords: 'stream tcp udp 端口转发' },
  { id: 'p-security', group: '页面导航', title: '安全概览', subtitle: '服务防护与维护页', href: '#security', keywords: '限流 请求拦截 UA 维护页 安全中心' },
  { id: 'p-auto', group: '页面导航', title: '自动封禁', subtitle: '敏感文件探测与批量 404 扫描', href: '#security?tab=auto', keywords: '扫描 404 封禁 预设 fail2ban' },
  { id: 'p-events', group: '页面导航', title: '安全事件', href: '#security?tab=events', keywords: '触发记录 黑名单操作记录' },
  { id: 'p-blocklist', group: '页面导航', title: 'IP 黑名单', subtitle: '按机器或域名阻止请求', href: '#security?tab=blacklist', keywords: 'blocklist ip blacklist 黑名单 封禁' },
  { id: 'p-geo-rules', group: '页面导航', title: '地区访问控制', subtitle: '按国家或地区设置黑白名单', href: '#security?tab=geo', keywords: 'geoip 地区 国家 拦截 允许 白名单 黑名单' },
  { id: 'p-policies', group: '页面导航', title: '访问策略组', href: '#security?tab=policies', keywords: 'acl 策略 访问' },
  { id: 'p-networks', group: '页面导航', title: 'IP 数据集', subtitle: '地区拦截与外部 IP 库', href: '#security?tab=networks', keywords: 'geoip 地区 国家 订阅 威胁名单' },
  { id: 'p-geoip', group: '页面导航', title: 'IP 地理位置', subtitle: '更新日志和地区拦截使用的地理位置库', href: '#alerts?tab=settings&section=logs', keywords: 'geoip mmdb 地理 位置 归属地' },
  { id: 'p-publish', group: '页面导航', title: '配置发布', subtitle: '逐节点预览、发布与回退', href: '#nodes?tab=publish', keywords: 'publish 发布 回退 diff' },
  { id: 'p-certs', group: '页面导航', title: '证书与域名', subtitle: 'ACME 证书申请、续期与核验', href: '#certificates', keywords: 'certificates 证书 tls ssl acme' },
  { id: 'p-dns', group: '页面导航', title: 'DNS 托管', subtitle: '阿里云 / 腾讯云 DNS 凭据与解析', href: '#certificates?tab=dns', keywords: 'dns 域名 解析' },
  { id: 'p-monitors', group: '页面导航', title: 'SSL 到期监控', subtitle: '独立 HTTPS 域名证书到期探测', href: '#certificates?tab=monitors', keywords: 'ssl monitors 到期 监控' },
  { id: 'p-nodes', group: '页面导航', title: '机器管理', subtitle: '节点状态、接入命令与版本历史', href: '#nodes', keywords: 'nodes worker 节点机器' },
  { id: 'p-migrations', group: '页面导航', title: '机器迁移', subtitle: '跨机器迁移站点并健康验证', href: '#nodes?tab=migrations', keywords: 'migrations 迁移' },
  { id: 'p-releases', group: '页面导航', title: '版本与升级', subtitle: '上传机器二进制并滚动升级', href: '#nodes?tab=releases', keywords: 'releases 升级 版本' },
  { id: 'p-alerts', group: '页面导航', title: '告警与设置', subtitle: 'Bark / Webhook 渠道与投递记录', href: '#alerts', keywords: 'alerts webhook bark 告警 通知' },
  { id: 'p-system', group: '页面导航', title: '系统设置', subtitle: 'Nginx 并发、日志轮转与数据保留', href: '#alerts?tab=settings', keywords: 'system settings 设置 保留 策略' },
]

export default function CommandPalette({ open, close }: { open: boolean; close: () => void }) {
  const [query, setQuery] = useState('')
  const [index, setIndex] = useState(0)
  const [dynamic, setDynamic] = useState<Item[]>([])
  const inputRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    if (!open) return
    setQuery('')
    setIndex(0)
    const timer = window.setTimeout(() => inputRef.current?.focus(), 40)
    const controller = new AbortController()
    Promise.all([
      request<Site[]>('/services?view=summary', 'GET', undefined, controller.signal).catch(() => []),
      request<NodeRow[]>('/nodes?view=summary', 'GET', undefined, controller.signal).catch(() => []),
      request<Cert[]>('/certificates', 'GET', undefined, controller.signal).catch(() => []),
    ]).then(([sites, nodes, certs]) => {
      if (controller.signal.aborted) return
      const items: Item[] = [
        ...sites.map((s) => ({
          id: 'site-' + s.id,
          group: '服务',
          title: s.name,
          subtitle: s.domains.join(' · '),
          href: '#services/detail?id=' + ident(s.id),
          keywords: [s.name, ...s.domains].join(' '),
        })),
        ...nodes
          .filter((n) => n.status !== 'retired')
          .map((n) => ({
            id: 'node-' + n.id,
            group: '机器',
            title: n.name,
            subtitle: [n.hostname || n.address, n.status === 'online' ? '在线' : n.status].filter(Boolean).join(' · '),
            href: '#nodes/detail?id=' + ident(n.id),
            keywords: [n.name, n.hostname, n.address, n.id].filter(Boolean).join(' '),
          })),
        ...certs.map((c) => ({
          id: 'cert-' + c.id,
          group: '托管证书',
          title: c.name,
          subtitle: c.domains.join(' · '),
          href: '#certificates?id=' + ident(c.id),
          keywords: [c.name, ...c.domains].join(' '),
        })),
      ]
      setDynamic(items)
    })
    return () => {
      window.clearTimeout(timer)
      controller.abort()
    }
  }, [open])

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase()
    const all = [...staticPages, ...dynamic]
    if (!q) return staticPages
    return all
      .filter((item) => (item.title + ' ' + (item.subtitle || '') + ' ' + item.keywords).toLowerCase().includes(q))
      .slice(0, 16)
  }, [query, dynamic])

  useEffect(() => {
    setIndex(0)
  }, [query])

  function choose(item?: Item) {
    if (!item) return
    location.hash = item.href
    close()
  }

  return (
    <Modal
      visible={open}
      onCancel={close}
      maskClosable={false}
      footer={null}
      closable={false}
      className="cmd-modal"
      style={{ width: 560, maxWidth: 'calc(100vw - 24px)', top: '12vh' }}
    >
      <div className="cmd-palette">
        <div className="cmd-input-row">
          <IconSearch />
          <input
            ref={inputRef}
            value={query}
            placeholder="搜索页面、服务域名、机器或证书…"
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'ArrowDown') {
                e.preventDefault()
                setIndex((i) => Math.min(filtered.length - 1, i + 1))
              } else if (e.key === 'ArrowUp') {
                e.preventDefault()
                setIndex((i) => Math.max(0, i - 1))
              } else if (e.key === 'Enter') {
                e.preventDefault()
                choose(filtered[index])
              }
            }}
          />
          <kbd>ESC</kbd>
        </div>
        <div className="cmd-list" role="listbox">
          {filtered.length ? (
            filtered.map((item, i) => (
              <button
                key={item.id}
                type="button"
                role="option"
                aria-selected={i === index}
                className={'cmd-item' + (i === index ? ' active' : '')}
                onMouseEnter={() => setIndex(i)}
                onClick={() => choose(item)}
              >
                <span className="cmd-group">{item.group}</span>
                <span className="cmd-main">
                  <b>{item.title}</b>
                  {item.subtitle && <small>{item.subtitle}</small>}
                </span>
              </button>
            ))
          ) : (
            <p className="cmd-empty">没有匹配的结果</p>
          )}
        </div>
      </div>
    </Modal>
  )
}
