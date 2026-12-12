import assert from 'node:assert/strict'
import test from 'node:test'
import { computeLineDiff } from '../src/config-diff.ts'
import { logRange, reportMinutes, reportWindows } from '../src/report-windows.ts'

test('line diff preserves order, repetition and final newline through the matrix limit', () => {
  const prefix = 'same\n'.repeat(498)
  const before = prefix + 'allow x;\ndeny all;'
  const after = prefix + 'deny all;\nallow x;'
  const rows = computeLineDiff(before, after)
  assert.deepEqual(rows.filter(r => r.kind !== 'ctx'), [
    { kind: 'del', text: 'allow x;' }, { kind: 'add', text: 'allow x;' },
  ])
  assert.equal(computeLineDiff('line\nline', 'line').at(-1).kind, 'del')
  assert.equal(computeLineDiff('line', 'line\n').at(-1).kind, 'add')
  assert.deepEqual(computeLineDiff('', ''), [])
})

test('large changes are folded, only identical originals compare equal', () => {
  const prefix = 'same\n'.repeat(499)
  assert.equal(computeLineDiff(prefix + 'a\nb', prefix + 'b\na'), null)
  assert.equal(computeLineDiff(prefix + 'a\na', prefix + 'a'), null)
  assert.deepEqual(computeLineDiff(prefix + 'a\nb', prefix + 'a\nb'), [])
})

test('report windows round trip through log links', () => {
  for (const [key] of reportWindows) {
    const minutes = reportMinutes[key]
    assert.equal(logRange(new URLSearchParams({ minutes: String(minutes) })), minutes)
  }
  assert.equal(logRange(new URLSearchParams('minutes=129600')), 129600)
  assert.equal(logRange(new URLSearchParams('minutes=15')), 15)
  assert.equal(logRange(new URLSearchParams('minutes=bad')), 60)
})
