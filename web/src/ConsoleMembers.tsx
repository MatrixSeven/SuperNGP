import { useState } from 'react'
import { Button, Modal } from '@arco-design/web-react'
import { ident, request, time, useResource } from './api'
import { Copy, ErrorBox, Field, FormDialog, Grid, LinkButton, Panel, Segments } from './ui'

type Invite = { id: string; name: string; expiresAt: string }
type Member = { id: string; name: string; joinedAt?: string }

export default function ConsoleMembers() {
  const catalog = useResource((signal) => request<{ enabled: boolean; members: Member[]; invitations: Invite[] }>(
    '/account/invitations', 'GET', undefined, signal), [])
  const [tab, setTab] = useState<'members' | 'invites'>('members')
  const [creating, setCreating] = useState(false)
  const [name, setName] = useState('')
  const [created, setCreated] = useState<{ url: string; expiresAt: string }>()
  const [revoking, setRevoking] = useState<Invite>()
  return <>
    <Panel title="成员与邀请" tools={<Button type="primary" disabled={!catalog.data?.enabled} onClick={() => {
      setName('')
      setCreating(true)
    }}>生成邀请链接</Button>} flush>
      <ErrorBox error={catalog.error} retry={catalog.reload} />
      <div className="panel-toolbar">
        <Segments value={tab} onChange={setTab} items={[[ 'members', '已加入成员' ], [ 'invites', '待使用邀请' ]]} />
      </div>
      {tab === 'members' ? <Grid rows={catalog.data?.members} rowKey={(row) => row.id}
        loading={catalog.loading} paginate={false} empty="暂无已加入成员" columns={[
          { title: '成员名称', cell: (row) => row.name },
          { title: '加入时间', cell: (row) => time(row.joinedAt) },
        ]} /> : <Grid rows={catalog.data?.invitations} rowKey={(row) => row.id}
        loading={catalog.loading} paginate={false} empty="暂无待使用邀请" columns={[
          { title: '邀请名称', cell: (row) => row.name },
          { title: '有效期至', cell: (row) => time(row.expiresAt) },
          { title: '操作', width: 90, cell: (row) => <LinkButton onClick={() => setRevoking(row)}>撤销</LinkButton> },
        ]} />}
    </Panel>
    {creating && <FormDialog title="生成邀请链接" close={() => setCreating(false)} ok="生成链接" submit={async () => {
      const result = await request<{ url: string; expiresAt: string }>('/account/invitations', 'POST', { name: name.trim() })
      setCreating(false)
      setCreated(result)
      setTab('invites')
      catalog.reload()
    }}>
      <Field label="成员名称"><input required maxLength={48} placeholder="例如 小林" value={name} onChange={(e) => setName(e.target.value)} /></Field>
      <p className="hint">邀请有效期为 24 小时，可使用一次。加入后即可访问整个控制台。</p>
    </FormDialog>}
    {created && <Modal visible title="邀请链接已生成" maskClosable={false} onCancel={() => setCreated(undefined)}
      style={{ width: 540, maxWidth: 'calc(100vw - 24px)' }} footer={<Button onClick={() => setCreated(undefined)}>完成</Button>}>
      <div className="form-stack">
        <Field label="邀请链接"><input readOnly value={created.url} onFocus={(e) => e.target.select()} /></Field>
        <div className="actions"><Copy value={created.url} /><small className="hint">有效期至 {time(created.expiresAt)}</small></div>
      </div>
    </Modal>}
    {revoking && <FormDialog title="撤销邀请" close={() => setRevoking(undefined)} ok="撤销" danger submit={async () => {
      await request('/account/invitations/' + ident(revoking.id), 'DELETE')
      setRevoking(undefined)
      catalog.reload()
    }}><p>撤销后，「{revoking.name}」的邀请链接立即失效。</p></FormDialog>}
  </>
}
