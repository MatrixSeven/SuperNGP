type DiffRow = { kind: 'ctx' | 'add' | 'del'; text: string }

// Empty rows mean byte-for-byte equality. A null result means the texts
// differ, but a line-by-line comparison would exceed the rendering budget.
export function computeLineDiff(before: string, after: string): DiffRow[] | null {
  if (before === after) return []
  const a = before ? before.split('\n') : []
  const b = after ? after.split('\n') : []
  if (a.length * b.length > 250000 || a.length + b.length > 10000) return null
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
