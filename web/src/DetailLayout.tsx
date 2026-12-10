import { useEffect } from 'react'
import type { ReactNode } from 'react'
import { IconLeft } from '@arco-design/web-react/icon'
import { Heading, StickyHeader } from './ui'

export function DetailLayout({ title, section, from, fallback, description, actions, tabs, children }: {
  title: string
  section: string
  from?: string | null
  fallback: string
  description?: string
  actions?: ReactNode
  tabs?: ReactNode
  children: ReactNode
}) {
  const back = from && /^#[a-z]+(?:\/[a-z]+)?(?:\?|$)/.test(from) ? from : fallback
  useEffect(() => {
    const previous = document.title
    document.title = title + ' · Super NGP'
    return () => { document.title = previous }
  }, [title])
  return <div className="report-detail">
    <StickyHeader>
      <nav className="report-back" aria-label="面包屑">
        <a className="back-control" href={back}><IconLeft /> 返回列表</a>
        <span className="hint">{section} / {title}</span>
      </nav>
      <Heading title={title} description={description}>{actions}</Heading>
      {tabs}
    </StickyHeader>
    {children}
  </div>
}
