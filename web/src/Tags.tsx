import { useState } from 'react'
import { Button, Modal, Select } from '@arco-design/web-react'
import { IconPlus, IconTag } from '@arco-design/web-react/icon'
import { ident, request, useResource } from './api'
import { ErrorBox, Field, FormDialog, LinkButton } from './ui'
import './tags.css'

export type TagKind = 'site' | 'upstream'
const colors = [
  ['teal', '青绿'], ['blue', '蓝色'], ['purple', '紫色'],
  ['amber', '琥珀'], ['rose', '玫红'], ['slate', '岩灰'],
] as const
type Tag = { id: string; name: string; color: typeof colors[number][0] }
type TagCatalog = {
  tags: Tag[]
  assignments: Record<TagKind, Record<string, string[]>>
}
type TagTarget = { id: string; name: string }

export function useTagCatalog(kind: TagKind, active = true) {
  const resource = useResource((signal) => active ? request<TagCatalog>('/tags', 'GET', undefined, signal) : Promise.resolve(undefined), [active])
  const [target, setTarget] = useState<TagTarget>()
  const [managing, setManaging] = useState(false)
  const tags = resource.data?.tags || []
  const bindings = resource.data?.assignments[kind] || {}
  const counts = new Map<string, number>()
  for (const ids of Object.values(bindings)) {
    for (const id of ids) counts.set(id, (counts.get(id) || 0) + 1)
  }
  return { ...resource, kind, tags, bindings, counts, target, setTarget, managing, setManaging }
}

export type TagControls = ReturnType<typeof useTagCatalog>
export type RowTags = { catalog: TagControls; filter: (id: string) => void }

function TagName({ tag }: { tag: Tag }) {
  return <span className={`tag-capsule tag-${tag.color}`}>{tag.name}</span>
}

export function TagChips({ rows, target }: { rows: RowTags; target: TagTarget }) {
  const tags = rows.catalog.tags.filter((tag) => rows.catalog.bindings[target.id]?.includes(tag.id))
  if (!tags.length) return null
  return <div className="tag-row">
    {tags.slice(0, 2).map((tag) => <button key={tag.id} type="button" className="tag-chip-button"
      aria-label={'按标签筛选 ' + tag.name} title={tag.name} onClick={() => rows.filter(tag.id)}><TagName tag={tag} /></button>)}
    {tags.length > 2 && <button type="button" className="tag-more" onClick={() => rows.catalog.setTarget(target)}
      aria-label={`查看 ${target.name} 的全部标签`} title={tags.slice(2).map((tag) => tag.name).join('、')}>+{tags.length - 2}</button>}
  </div>
}

export function TagFilter({ catalog, value, onChange }: { catalog: TagControls; value: string; onChange: (id: string) => void }) {
  if (!catalog.tags.length) return null
  const sorted = [...catalog.tags].sort((a, b) => (catalog.counts.get(b.id) || 0) - (catalog.counts.get(a.id) || 0))
  const visible = sorted.slice(0, 5)
  const selected = catalog.tags.find((tag) => tag.id === value)
  if (selected && !visible.includes(selected)) visible[visible.length - 1] = selected
  return <div className="tag-filters" role="group" aria-label="标签筛选">
    <IconTag aria-hidden="true" className="tag-filter-icon" />
    <button type="button" className="tag-filter" aria-pressed={!value} onClick={() => onChange('')}>全部标签</button>
    {visible.map((tag) => <button key={tag.id} type="button" className={`tag-filter tag-${tag.color}`}
      aria-pressed={value === tag.id} onClick={() => onChange(value === tag.id ? '' : tag.id)}>
      <span>{tag.name}</span><small>{catalog.counts.get(tag.id) || 0}</small>
    </button>)}
    {sorted.length > 5 && <Select aria-label="搜索全部标签" showSearch placeholder="搜索全部标签" value={value || undefined}
      allowClear options={catalog.tags.map((tag) => ({ value: tag.id, label: tag.name }))}
      onChange={(id) => onChange(id || '')} className="tag-filter-select" />}
  </div>
}

function TagFields({ tag, onChange }: { tag: Tag; onChange: (tag: Tag) => void }) {
  return <div className="tag-fields">
    <Field label="标签名称">
      <input required maxLength={24} value={tag.name} placeholder="例如 生产环境" onChange={(e) => onChange({ ...tag, name: e.target.value })} />
    </Field>
    <fieldset className="tag-colors">
      <legend>颜色</legend>
      {colors.map(([color, label]) => <label key={color} className={`tag-color tag-${color}`} title={label}>
        <input aria-label={label} type="radio" name="tag-color" checked={tag.color === color} onChange={() => onChange({ ...tag, color })} />
        <span aria-hidden="true" />
      </label>)}
    </fieldset>
  </div>
}

const blankTag: Tag = { id: '', name: '', color: 'teal' }
const saveTag = (tag: Tag) => request<Tag>(tag.id ? '/tags/' + ident(tag.id) : '/tags', tag.id ? 'PUT' : 'POST', tag)

function TagAssignment({ catalog, target }: { catalog: TagControls; target: TagTarget }) {
  const [picked, setPicked] = useState(catalog.bindings[target.id] || [])
  const [search, setSearch] = useState('')
  const [creating, setCreating] = useState(false)
  const [draft, setDraft] = useState(blankTag)
  const visible = catalog.tags.filter((tag) => tag.name.toLowerCase().includes(search.trim().toLowerCase()))
  return <FormDialog title={'设置标签 · ' + target.name} close={() => catalog.setTarget(undefined)} ok={creating ? '创建并保存' : '保存标签'}
    submit={async () => {
      let ids = picked
      if (creating) {
        const added = await saveTag(draft)
        ids = [...picked, added.id]
        setPicked(ids)
        setCreating(false)
        catalog.reload()
      }
      await request('/tags/assignments', 'PUT', { kind: catalog.kind, id: target.id, tagIds: ids })
      catalog.reload()
      catalog.setTarget(undefined)
    }}>
    {!!catalog.tags.length && <input type="search" aria-label="搜索可选标签" placeholder="搜索可选标签" value={search} onChange={(e) => setSearch(e.target.value)} />}
    {!!visible.length && <div className="tag-options">
      {visible.map((tag) => <label className="tag-option" key={tag.id}>
        <input type="checkbox" aria-label={tag.name} checked={picked.includes(tag.id)} onChange={(e) =>
          setPicked(e.target.checked ? [...picked, tag.id] : picked.filter((id) => id !== tag.id))} />
        <TagName tag={tag} />
      </label>)}
    </div>}
    {!creating && <div><Button onClick={() => setCreating(true)} icon={<IconPlus />}>新建标签</Button></div>}
    {creating && <div className="tag-create">
      <TagFields tag={draft} onChange={setDraft} />
      <LinkButton onClick={() => setCreating(false)}>取消新建</LinkButton>
    </div>}
  </FormDialog>
}

function TagManager({ catalog, removed }: { catalog: TagControls; removed: (id: string) => void }) {
  const [editing, setEditing] = useState<Tag>()
  const [deleting, setDeleting] = useState<Tag>()
  const [search, setSearch] = useState('')
  const visible = catalog.tags.filter((tag) => tag.name.toLowerCase().includes(search.trim().toLowerCase()))
  const usage = (tag: Tag, kind: TagKind) => Object.values(catalog.data?.assignments[kind] || {}).filter((ids) => ids.includes(tag.id)).length
  return <>
    <Modal visible={!editing && !deleting} title="管理标签" onCancel={() => catalog.setManaging(false)} footer={null}
      style={{ width: 540, maxWidth: 'calc(100vw - 24px)' }}>
      <div className="tag-manager-tools">
        <input type="search" aria-label="搜索标签" placeholder="搜索标签" value={search} onChange={(e) => setSearch(e.target.value)} />
        <Button type="primary" icon={<IconPlus />} onClick={() => setEditing(blankTag)}>新建标签</Button>
      </div>
      {!visible.length && <p className="tag-empty">{search.trim() ? '没有匹配的标签' : '还没有标签'}</p>}
      <div className="tag-manager-list">
        {visible.map((tag) => <div className="tag-manager-row" key={tag.id}>
          <div><TagName tag={tag} /><small className="subline">{usage(tag, 'site')} 个服务 · {usage(tag, 'upstream')} 个上游</small></div>
          <div className="actions">
            <LinkButton onClick={() => setEditing(tag)}>编辑</LinkButton>
            <Button type="text" status="danger" size="small" onClick={() => setDeleting(tag)}>删除</Button>
          </div>
        </div>)}
      </div>
    </Modal>
    {editing && <FormDialog title={editing.id ? '编辑标签' : '新建标签'} close={() => setEditing(undefined)} submit={async () => {
      await saveTag(editing)
      setEditing(undefined)
      catalog.reload()
    }}>
      <TagFields tag={editing} onChange={setEditing} />
    </FormDialog>}
    {deleting && <FormDialog title={'删除标签「' + deleting.name + '」'} close={() => setDeleting(undefined)} ok="删除标签" danger submit={async () => {
      await request('/tags/' + ident(deleting.id), 'DELETE')
      removed(deleting.id)
      setDeleting(undefined)
      catalog.reload()
    }}>
      <p>此标签将从 {usage(deleting, 'site')} 个服务和 {usage(deleting, 'upstream')} 个上游中移除。</p>
    </FormDialog>}
  </>
}

export function TagDialogs({ catalog, removed }: { catalog: TagControls; removed: (id: string) => void }) {
  return <>
    <ErrorBox error={catalog.error} retry={catalog.reload} />
    {catalog.target && <TagAssignment key={catalog.target.id} catalog={catalog} target={catalog.target} />}
    {catalog.managing && <TagManager catalog={catalog} removed={removed} />}
  </>
}
