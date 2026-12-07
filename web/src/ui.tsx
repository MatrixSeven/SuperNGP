import { Alert, Button, Drawer, Empty, Message, Modal, Table } from '@arco-design/web-react'
import type { TableProps } from '@arco-design/web-react'
import { IconCopy, IconRefresh } from '@arco-design/web-react/icon'
import { cloneElement, isValidElement, useId, useState } from 'react'
import type { FormEvent, ReactNode } from 'react'
import { message } from './api'

export function ErrorBox({ error }: { error?: string }) {
  return error ? <Alert type="error" content={error} className="error" /> : null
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
          <h2>{title}</h2>
          <div className="actions">{tools}</div>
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
export function Segments<T extends string>({
  value,
  items,
  onChange,
}: {
  value: T
  items: readonly (readonly [T, string])[]
  onChange: (key: T) => void
}) {
  return (
    <div className="segments">
      {items.map(([key, text]) => (
        <button
          key={key}
          type="button"
          aria-pressed={key === value}
          className={key === value ? 'selected' : ''}
          onClick={() => onChange(key)}
        >
          {text}
        </button>
      ))}
    </div>
  )
}

export type Column<T> = { title: string; cell: (row: T) => ReactNode; width?: number }
export function Grid<T extends object>({
  rows,
  columns,
  rowKey,
  empty = '暂无记录',
  loading,
  rowSelection,
}: {
  rows?: T[] | null
  columns: Column<T>[]
  rowKey: (row: T) => string
  empty?: string
  loading?: boolean
  rowSelection?: TableProps<T>['rowSelection']
}) {
  return (
    <div className="table-wrap">
      <Table<T>
        rowKey={rowKey}
        size="small"
        border={false}
        columns={columns.map((c) => ({
          title: c.title,
          width: c.width,
          render: (_v, row: T) => c.cell(row),
        }))}
        data={rows || []}
        loading={loading}
        rowSelection={rowSelection}
        pagination={rows && rows.length > 15 ? { pageSize: 15, showTotal: true } : false}
        noDataElement={<Empty description={empty} />}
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
    <Drawer title={title} visible width="min(740px, 100vw)" footer={null} onCancel={close} unmountOnExit>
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
  drawer = false,
  reset,
}: {
  title: string
  close: () => void
  submit: () => Promise<void>
  children: ReactNode
  disabled?: boolean
  ok?: string
  wide?: boolean
  drawer?: boolean
  reset?: () => void
}) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const id = useId()
  async function onSubmit(e: FormEvent) {
    e.preventDefault()
    if (busy || disabled) return
    setBusy(true)
    setError('')
    try {
      await submit()
    } catch (e) {
      setError(message(e))
    } finally {
      setBusy(false)
    }
  }
  const onCancel = () => {
    if (!busy) close()
  }
  const footer = (
    <div className="actions end">
      {reset && (
        <Button
          className="form-reset"
          disabled={busy}
          onClick={() => {
            setError('')
            reset()
          }}
        >
          重置
        </Button>
      )}
      <Button disabled={busy} onClick={close}>
        取消
      </Button>
      <Button type="primary" htmlType="submit" form={id} loading={busy} disabled={disabled}>
        {ok}
      </Button>
    </div>
  )
  const form = (
    <form id={id} onSubmit={onSubmit} className="form-stack">
      <ErrorBox error={error} />
      {children}
    </form>
  )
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
export function Copy({ value }: { value: string }) {
  const [manual, setManual] = useState(false)
  const copy = async (event: Event) => {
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
        const owner = button.closest('.arco-modal') || document.body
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
      Message.success('已复制')
    } catch {
      setManual(true)
    }
  }
  return (
    <>
      <Button size="mini" icon={<IconCopy />} onClick={copy}>
        复制
      </Button>
      {manual && <small>请选中命令后复制</small>}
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
export function LinkButton({ children, onClick }: { children: ReactNode; onClick: () => void }) {
  return (
    <button type="button" className="link-button" onClick={onClick}>
      {children}
    </button>
  )
}
