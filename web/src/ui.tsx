import { Alert, Button, Drawer, Dropdown, Empty, Menu, Modal, Skeleton, Table } from '@arco-design/web-react'
import type { TableProps } from '@arco-design/web-react'
import { IconCheck, IconCopy, IconLaunch, IconMore, IconRefresh } from '@arco-design/web-react/icon'
import { cloneElement, isValidElement, useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import type { ComponentProps, FormEvent, MouseEvent as ReactMouseEvent, ReactNode } from 'react'
import { message, time } from './api'

export function ErrorBox({ error, updatedAt, retry }: { error?: string; updatedAt?: number; retry?: () => void }) {
  return error ? <Alert type={updatedAt ? 'warning' : 'error'} content={updatedAt
    ? <div className="actions">
        <span>更新失败 · 数据截至 {time(updatedAt)} · {error}</span>
        {retry && <LinkButton onClick={retry}>重试</LinkButton>}
      </div> : error} className="error" /> : null
}
export function Heading({
  title,
  description,
  children,
}: {
  title: string
  description?: string
  children?: ReactNode
}) {
  return (
    <header className="page-heading">
      <div>
        <h1>{title}</h1>
        {description && <p>{description}</p>}
      </div>
      <div className="actions">{children}</div>
    </header>
  )
}
export function Panel({
  title,
  tools,
  children,
  flush = false,
}: {
  title?: string
  tools?: ReactNode
  children: ReactNode
  flush?: boolean
}) {
  return (
    <section className="panel">
      {(title || tools) && (
        <header className="panel-head">
          {title && <h2>{title}</h2>}
          {tools && <div className="actions">{tools}</div>}
        </header>
      )}
      <div className={flush ? '' : 'panel-body'}>{children}</div>
    </section>
  )
}
export function Refresh({ click, loading }: { click: () => void; loading?: boolean }) {
  return (
    <Button icon={<IconRefresh />} onClick={click} loading={loading}>
      刷新
    </Button>
  )
}
type ChoiceProps<T extends string> = {
  value: T
  items: readonly (readonly [T, ReactNode, { icon?: ReactNode; count?: number; danger?: boolean }?])[]
  onChange: (key: T) => void
}

export function PageTabs<T extends string>({ value, items, onChange, label }: ChoiceProps<T> & { label: string }) {
  const list = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const scroller = list.current
    const active = scroller?.querySelector('[aria-selected="true"]')
    if (!scroller || !active || scroller.scrollWidth <= scroller.clientWidth) return
    const visible = scroller.getBoundingClientRect()
    const bounds = active.getBoundingClientRect()
    const left = bounds.left < visible.left ? bounds.left - visible.left : Math.max(0, bounds.right - visible.right)
    if (left) scroller.scrollBy({ left, behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'instant' : 'smooth' })
  }, [value])
  return <div className="page-tabs" aria-label={label} role="tablist" ref={list}>
    {items.map(([key, text, meta], index) => <button key={key} type="button" role="tab"
      aria-selected={key === value} tabIndex={key === value ? 0 : -1} onClick={() => onChange(key)}
      onKeyDown={(event) => {
        const last = items.length - 1
        const next = event.key === 'ArrowLeft' ? (index || items.length) - 1
          : event.key === 'ArrowRight' ? (index + 1) % items.length : event.key === 'Home' ? 0 : event.key === 'End' ? last : -1
        if (next < 0) return
        event.preventDefault()
        onChange(items[next][0])
        list.current?.querySelectorAll('button')[next]?.focus({ preventScroll: true })
      }}>
      <span className="page-tab-label">{meta?.icon}{text}{meta?.count !== undefined &&
        <span className={'page-tab-count' + (meta.danger ? ' bad' : '')}>{meta.count}</span>}</span>
    </button>)}
  </div>
}

export function Segments<T extends string>({ value, items, onChange }: ChoiceProps<T>) {
  return <div className="segments">{items.map(([key, text]) => <button key={key} type="button"
    aria-pressed={key === value} className={key === value ? 'selected' : ''} onClick={() => onChange(key)}>{text}</button>)}</div>
}

export function FilterPill({ active, danger, children, onClick }: {
  active: boolean; danger?: boolean; children: ReactNode; onClick: () => void
}) {
  return <button type="button" className={'filter-pill' + (danger ? ' bad' : '')} aria-pressed={active} onClick={onClick}>{children}</button>
}

export function FilterPills<T extends string>({ value, items, onChange, label }: ChoiceProps<T> & { label: string }) {
  return <div className="filter-pills" role="group" aria-label={label}>
    {items.map(([key, text, meta]) => <FilterPill key={key} active={value === key} danger={meta?.danger}
      onClick={() => onChange(key)}>{text}</FilterPill>)}
  </div>
}

export function SideNavList<T extends string>({ value, items, onChange, label }: ChoiceProps<T> & { label: string }) {
  return <nav className="side-nav-list" aria-label={label}>{items.map(([key, text]) => <button key={key} type="button"
    aria-current={value === key ? 'page' : undefined} onClick={() => onChange(key)}>{text}</button>)}</nav>
}

export function StickyHeader({ children }: { children: ReactNode }) {
  const ref = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    const header = ref.current
    const section = header?.parentElement
    if (!header || !section) return
    const measure = () => section.style.setProperty('--sticky-header-height', header.offsetHeight + 'px')
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(header)
    return () => { observer.disconnect(); section.style.removeProperty('--sticky-header-height') }
  }, [])
  return <div className="sticky-detail-header" ref={ref}>{children}</div>
}

export function StickyFormFooter({ dirty, children }: { dirty: boolean; children: ReactNode }) {
  return <div className="sticky-form-footer">
    <span className="form-dirty" role="status">{dirty && '有未保存的修改'}</span>
    {children}
  </div>
}

export function FloatingBulkBar({ count, clear, children }: { count: number; clear: () => void; children: ReactNode }) {
  if (!count) return null
  return <div className="floating-bulk-bar" role="group" aria-label="批量操作">
    <strong role="status">已选择 {count} 项</strong>
    <div className="actions">{children}<Button onClick={clear}>取消选择</Button></div>
  </div>
}

export function Collapsible({ title, summary, children, className = '', ...props }: Omit<ComponentProps<'details'>, 'title'> & {
  title: ReactNode; summary?: ReactNode
}) {
  return <details className={'collapsible-card ' + className} {...props}>
    <summary><span>{title}</span>{summary && <small>{summary}</small>}</summary>
    {children}
  </details>
}

export function FilterBar({ children, reset, className = '' }: {
  children: ReactNode; reset?: () => void; className?: string
}) {
  return <div className={'filter-bar ' + className} data-filter-bar>
    {children}
    {reset && <Button className="push-right" onClick={reset}>重置</Button>}
  </div>
}

export function TaskProgress({ steps, current, elapsed, waiting, error, retry }: {
  steps: string[]
  current: number
  elapsed?: string
  waiting?: string
  error?: string
  retry?: () => void
}) {
  return <div className="task-progress">
    <ol className="task-steps">{steps.map((step, index) =>
      <li key={step} aria-current={index === current ? 'step' : undefined}>
        <Chip tone={index < current ? 'good' : index === current ? error ? 'bad' : 'blue' : 'neutral'}>
          {index < current ? '✓ ' : ''}{step}
        </Chip>
      </li>)}</ol>
    {(elapsed || waiting || retry) && <div className="actions">
      {elapsed && <small className="hint">用时 {elapsed}</small>}
      {waiting && <span>{waiting}</span>}
      {retry && <LinkButton onClick={retry}>重新检查</LinkButton>}
    </div>}
    {error && <ErrorBox error={error} />}
  </div>
}

export function RowMenu({ items, triggerLabel }: {
  items: { label: string; run: () => void; danger?: boolean; disabled?: boolean }[]
  triggerLabel?: string
}) {
  if (!items.length) return null
  const danger = items.findIndex((item) => item.danger)
  return <Dropdown trigger="click" position="br" triggerProps={{ autoFitPosition: true }}
    droplist={<Menu className="row-action-menu" onClickMenuItem={(key) => items[Number(key)]?.run()}>
    {items.map((item, index) => (
      <Menu.Item key={String(index)} disabled={item.disabled}
        className={item.danger ? 'danger-text' + (index === danger ? ' menu-danger-start' : '') : undefined}>
        {item.label}
      </Menu.Item>
    ))}
  </Menu>}>
    <Button className="row-menu-trigger" size="mini" icon={triggerLabel ? undefined : <IconMore />} aria-label={triggerLabel ? '更多机器' : '更多操作'}>{triggerLabel}</Button>
  </Dropdown>
}

export type Column<T> = {
  title: ReactNode
  cell: (row: T) => ReactNode
  width?: number | string
  label?: string
  className?: string
}
export function Grid<T extends object>({
  rows,
  columns,
  rowKey,
  empty = '暂无记录',
  loading,
  rowSelection,
  rowClassName,
  paginate = true,
  className,
}: {
  rows?: T[] | null
  columns: Column<T>[]
  rowKey: (row: T) => string
  empty?: string
  loading?: boolean
  rowSelection?: TableProps<T>['rowSelection']
  rowClassName?: TableProps<T>['rowClassName']
  paginate?: boolean
  className?: string
}) {
  return (
    <div className={className ? 'table-wrap ' + (className.endsWith('-inventory') ? 'data-table ' : '') + className : 'table-wrap'}>
      <Table<T>
        rowKey={rowKey}
        size="small"
        border={false}
        columns={columns.map((c) => ({
          title: c.title,
          width: c.width,
          className: c.className,
          render: (_v, row: T) => className?.endsWith('-inventory') ? <div className="data-cell" data-label={c.label || (typeof c.title === 'string' ? c.title : undefined)}>{c.cell(row)}</div> : c.cell(row),
        }))}
        data={rows || []}
        loading={!!loading && !!rows?.length}
        rowSelection={rowSelection}
        rowClassName={rowClassName}
        pagination={paginate && rows && rows.length > 15 ? { pageSize: 15, showTotal: true } : false}
        noDataElement={loading
          ? <div aria-busy="true" aria-label="正在加载"><Skeleton animation text={{ rows: 5 }} /></div>
          : <Empty description={empty} />}
      />
    </div>
  )
}
export function Chip({
  children,
  tone = 'neutral',
}: {
  children: ReactNode
  tone?: 'good' | 'bad' | 'warn' | 'neutral' | 'blue'
}) {
  return <span className={'chip ' + tone}>{children}</span>
}
export function MeterBar({ label, value }: { label: string; value?: number }) {
  const percent = value == null || !Number.isFinite(value) ? undefined : Math.min(100, Math.max(0, value))
  const tone = percent == null ? 'idle' : percent > 85 ? 'bad' : percent >= 70 ? 'warn' : 'good'
  return (
    <div className={'meter ' + tone}>
      <span>{label}</span><strong>{percent == null ? '—' : Math.round(percent) + '%'}</strong>
      <span className="meter-track" role={percent == null ? undefined : 'meter'}
        aria-label={label} aria-valuemin={0} aria-valuemax={100} aria-valuenow={percent}>
        <span style={{ width: (percent || 0) + '%' }} />
      </span>
    </div>
  )
}
export function DomainActions({ domain, href, detailHref, suffix }: {
  domain: string; href?: string; detailHref?: string; suffix?: ReactNode
}) {
  return (
    <span className="domain-actions">
      {detailHref ? <a className="link-button domain-report-link" href={detailHref}>{domain}</a> : <span>{domain}</span>}
      {suffix}
      <Copy value={domain} iconOnly label="复制域名" />
      {href && <a className="domain-action-icon" href={href} target="_blank" rel="noopener noreferrer" aria-label="在新标签页访问" title="在新标签页访问"><IconLaunch /></a>}
    </span>
  )
}
export function Details({ items }: { items: [string, ReactNode][] }) {
  return (
    <dl className="details">
      {items.map(([k, v]) => (
        <div key={k}>
          <dt>{k}</dt>
          <dd>{v ?? '—'}</dd>
        </div>
      ))}
    </dl>
  )
}
export function Sheet({ title, close, children }: { title: string; close: () => void; children: ReactNode }) {
  return (
    <Drawer title={title} visible width="min(560px, 100vw)" footer={null} onCancel={close} maskClosable={false} unmountOnExit>
      {children}
    </Drawer>
  )
}
export function FormDialog({
  title,
  close,
  submit,
  children,
  ok = '保存',
  disabled = false,
  wide = false,
  danger = false,
  drawer = false,
  embedded = false,
  reset,
  secondarySubmit,
  secondaryOK = '仅保存草稿',
  changed,
}: {
  title: string
  close: () => void
  submit: () => Promise<void>
  children: ReactNode
  disabled?: boolean
  ok?: string
  wide?: boolean
  danger?: boolean
  drawer?: boolean
  embedded?: boolean
  reset?: () => void
  secondarySubmit?: () => Promise<void>
  secondaryOK?: string
  changed?: boolean
}) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [edited, setEdited] = useState(false)
  const dirty = useRef(false)
  const unsaved = changed ?? edited
  dirty.current = unsaved
  const clearDirty = () => { dirty.current = false; setEdited(false) }
  const closing = useRef<() => void>()
  const formRef = useRef<HTMLFormElement>(null)
  const id = useId()
  useLayoutEffect(() => {
    if (embedded) formRef.current?.scrollIntoView({ block: 'start' })
  }, [embedded])
  async function save(action: () => Promise<void>) {
    if (busy || disabled) return
    setBusy(true)
    setError('')
    try {
      await action()
      clearDirty()
    } catch (e) {
      setError(message(e))
    } finally {
      setBusy(false)
    }
  }
  function onSubmit(e: FormEvent) {
    e.preventDefault()
    void save((e.nativeEvent as SubmitEvent).submitter?.getAttribute('value') === 'secondary' && secondarySubmit ? secondarySubmit : submit)
  }
  const onCancel = () => {
    if (busy) return
    if (!dirty.current) { close(); return }
    Modal.confirm({
      title: '放弃更改？',
      content: '当前表单有未保存的更改。',
      okText: '放弃更改',
      okButtonProps: { status: 'danger' },
      cancelText: '继续编辑',
      onOk: () => { clearDirty(); close() },
    })
  }
  closing.current = onCancel
  useEffect(() => {
    const openingHash = location.hash
    const allowLeave = () => {
      if (!dirty.current) return true
      if (!window.confirm('当前表单有未保存的更改。放弃更改？')) return false
      dirty.current = false
      return true
    }
    const onBeforeUnload = (event: BeforeUnloadEvent) => {
      if (dirty.current) event.preventDefault()
    }
    const onNavigate = (event: MouseEvent) => {
      const target = event.target as HTMLElement
      const link = target.closest<HTMLAnchorElement>('a[href^="#"]')
      const tab = embedded && target.closest('.page-tabs [aria-selected="false"], .side-nav-list button:not([aria-current])')
      if ((!tab && (!link || link.hash === location.hash || link.target === '_blank')) ||
        event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return
      if (!allowLeave()) {
        event.preventDefault()
        if (tab) event.stopPropagation()
      }
    }
    const onTabKey = (event: KeyboardEvent) => {
      if (!embedded || !['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(event.key) ||
        !(event.target as HTMLElement).closest('.page-tabs button')) return
      if (!allowLeave()) { event.preventDefault(); event.stopPropagation() }
    }
    const onBack = () => {
      if (!dirty.current || location.hash === openingHash) return
      history.replaceState(history.state, '', openingHash)
      closing.current?.()
    }
    window.addEventListener('beforeunload', onBeforeUnload)
    document.addEventListener('click', onNavigate, true)
    document.addEventListener('keydown', onTabKey, true)
    window.addEventListener('popstate', onBack)
    return () => {
      window.removeEventListener('beforeunload', onBeforeUnload)
      document.removeEventListener('click', onNavigate, true)
      document.removeEventListener('keydown', onTabKey, true)
      window.removeEventListener('popstate', onBack)
    }
  }, [embedded])
  const buttons = (
    <div className="actions end">
      {reset && (
        <Button
          className="form-reset"
          disabled={busy}
          onClick={() => {
            setError('')
            reset()
            clearDirty()
          }}
        >
          重置
        </Button>
      )}
      <Button disabled={busy} onClick={onCancel}>
        取消
      </Button>
      {secondarySubmit && (
        <Button htmlType="submit" form={id} value="secondary" disabled={busy || disabled}>{secondaryOK}</Button>
      )}
      <Button type="primary" status={danger ? 'danger' : undefined} htmlType="submit" form={id} loading={busy} disabled={disabled}>
        {ok}
      </Button>
    </div>
  )
  const form = (
    <form id={id} ref={formRef} aria-label={title} onSubmit={onSubmit} onChange={() => { if (changed === undefined) setEdited(true) }} className="form-stack">
      <ErrorBox error={error} />
      {children}
    </form>
  )
  const footer = <StickyFormFooter dirty={unsaved}>{buttons}</StickyFormFooter>
  if (embedded) return <section className="embedded-form">{form}{footer}</section>
  if (drawer)
    return (
      <Drawer
        title={title}
        visible
        width="min(760px, 100vw)"
        footer={footer}
        onCancel={onCancel}
        maskClosable={false}
        unmountOnExit
      >
        {form}
      </Drawer>
    )
  return (
    <Modal
      title={title}
      visible
      style={{ width: wide ? 780 : 540, maxWidth: 'calc(100vw - 24px)' }}
      onCancel={onCancel}
      maskClosable={false}
      footer={footer}
    >
      {form}
    </Modal>
  )
}
export function Field({ label, hint, children }: { label: string; hint?: string; children: ReactNode }) {
  const id = useId()
  const formControl =
    isValidElement<{ id?: string; 'aria-describedby'?: string }>(children) &&
    typeof children.type === 'string' &&
    ['input', 'select', 'textarea'].includes(children.type)
  return (
    <div className="field">
      {formControl ? <label htmlFor={id}>{label}</label> : <span>{label}</span>}
      {formControl
        ? cloneElement(children, { id, 'aria-describedby': hint ? id + '-hint' : undefined })
        : children}
      {hint && <small id={id + '-hint'}>{hint}</small>}
    </div>
  )
}
export function Copy({ value, iconOnly = false, label = '复制' }: { value: string; iconOnly?: boolean; label?: string }) {
  const [manual, setManual] = useState(false)
  const [copied, setCopied] = useState(false)
  const timer = useRef<number>()
  useEffect(() => () => window.clearTimeout(timer.current), [])
  const copy = async (event: ReactMouseEvent<HTMLElement> | Event) => {
    const button = event.currentTarget as HTMLElement
    try {
      if (navigator.clipboard && window.isSecureContext) await navigator.clipboard.writeText(value)
      else {
        const el = document.createElement('textarea')
        el.value = value
        el.style.position = 'fixed'
        el.style.opacity = '0'
        el.readOnly = true
        // A modal keeps focus inside its own DOM. Keep the temporary selection
        // there too, and supply the exact original string to the copy event.
        const owner = button.closest('.arco-modal, .arco-drawer') || document.body
        owner.appendChild(el)
        el.focus({ preventScroll: true })
        el.select()
        let wrote = false
        const onCopy = (e: ClipboardEvent) => {
          if (!e.clipboardData) return
          e.clipboardData.setData('text/plain', value)
          e.preventDefault()
          wrote = true
        }
        document.addEventListener('copy', onCopy)
        try {
          if (!document.execCommand('copy') || !wrote) throw new Error('copy')
        } finally {
          document.removeEventListener('copy', onCopy)
          el.remove()
          button.focus({ preventScroll: true })
        }
      }
      setManual(false)
      setCopied(true)
      window.clearTimeout(timer.current)
      timer.current = window.setTimeout(() => setCopied(false), 1500)
    } catch {
      setManual(true)
    }
  }
  return (
    <>
      {iconOnly ? <button type="button" className={'domain-action-icon copy-control' + (copied ? ' copied' : '')}
        title={label} aria-label={label} onClick={copy}>{copied ? <IconCheck /> : <IconCopy />}</button> :
        <Button size="mini" className={'copy-control' + (copied ? ' copied' : '')}
          icon={copied ? <IconCheck /> : <IconCopy />} onClick={copy}>{label}</Button>}
      <span className={manual ? 'hint' : 'visually-hidden'} role="status">{manual ? '请选中文本后复制' : copied ? '已复制' : ''}</span>
    </>
  )
}
export function KVCode({ label, value, children }: { label: string; value: string; children?: ReactNode }) {
  return (
    <div className="code-box">
      <header>
        {label}
        <Copy value={value} />
      </header>
      <pre>{children ?? value}</pre>
    </div>
  )
}
export function LinkButton({ children, onClick, danger = false }: { children: ReactNode; onClick: () => void; danger?: boolean }) {
  return (
    <button type="button" className={'link-button' + (danger ? ' danger-action' : '')} onClick={onClick}>
      {children}
    </button>
  )
}

type DiffRow = { kind: 'ctx' | 'add' | 'del'; text: string }

function computeLineDiff(before: string, after: string): DiffRow[] {
  const a = before ? before.split('\n') : []
  const b = after ? after.split('\n') : []
  if (a.length * b.length > 250000) {
    // Fallback for very large configs: simple set-based diff
    const aSet = new Set(a)
    const bSet = new Set(b)
    return [
      ...a.filter((l) => !bSet.has(l)).map((text): DiffRow => ({ kind: 'del', text })),
      ...b.map((text): DiffRow => ({ kind: aSet.has(text) ? 'ctx' : 'add', text })),
    ]
  }
  const m = a.length,
    n = b.length
  const dp = Array.from({ length: m + 1 }, () => new Uint16Array(n + 1))
  for (let i = m - 1; i >= 0; i--) {
    for (let j = n - 1; j >= 0; j--) {
      dp[i][j] = a[i] === b[j] ? dp[i + 1][j + 1] + 1 : Math.max(dp[i + 1][j], dp[i][j + 1])
    }
  }
  const rows: DiffRow[] = []
  let i = 0,
    j = 0
  while (i < m && j < n) {
    if (a[i] === b[j]) {
      rows.push({ kind: 'ctx', text: a[i] })
      i++
      j++
    } else if (dp[i + 1][j] >= dp[i][j + 1]) {
      rows.push({ kind: 'del', text: a[i++] })
    } else {
      rows.push({ kind: 'add', text: b[j++] })
    }
  }
  while (i < m) rows.push({ kind: 'del', text: a[i++] })
  while (j < n) rows.push({ kind: 'add', text: b[j++] })
  return rows
}

export function DiffView({ before, after, empty = '这两个版本的 Nginx 配置文本一致。' }: { before: string; after: string; empty?: string }) {
  const rows = computeLineDiff(before, after)
  const changed = rows.some((r) => r.kind !== 'ctx')
  if (!changed) {
    return <p className="note gap-top">{empty}</p>
  }
  return (
    <div className="diff-box" role="region" aria-label="配置变更对比">
      {rows.map((row, idx) => (
        <div key={idx} className={'diff-line ' + row.kind}>
          <span className="diff-mark">{row.kind === 'add' ? '+' : row.kind === 'del' ? '−' : ' '}</span>
          <span>{row.text || ' '}</span>
        </div>
      ))}
    </div>
  )
}
