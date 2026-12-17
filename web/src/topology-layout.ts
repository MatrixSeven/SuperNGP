import { hierarchy, pack, partition, treemap } from 'd3-hierarchy'
import type { NodeRow, Report, Site, Upstream } from './models'
import type { Flow, Target } from './topology-graph'

export const layouts = { tree: '树形', vertical: '竖向', radial: '径向', sankey: '桑基', sun: '旭日', map: '矩形树图', bubbles: '气泡' }
export type Layout = keyof typeof layouts
export type Weight = 'requests' | 'bytes'
export type Item = {
  key: string; name: string; note: string; flow: Flow; children: Item[]
  node?: NodeRow; site?: Site; target?: Target; paths?: string[]; group?: Upstream; report?: Report
}

type Card = { item: Item; x: number; w: number; y: number; level: number }
type Link = { key: string; d: string; thickness?: number }
type Shape = {
  item: Item; x: number; y: number; w: number; h: number; value: number; color: string
  path?: string; r?: number; anchor?: 'start'; container?: boolean
}
export type Graph = { width: number; height: number; cards: Card[]; links: Link[]; shapes: Shape[] }

const columns = [[16, 66], [126, 172], [352, 222], [630, 212]]
const tau = 2 * Math.PI
const point = (cx: number, cy: number, r: number, angle: number) => [cx + r * Math.sin(angle), cy - r * Math.cos(angle)]
function curve(x: number, y: number, u: number, v: number) {
  const mid = (x + u) / 2
  return ['M', x, y, 'C', mid, y, mid, v, u, v].join(' ')
}

export function layout(root: Item, folded: Set<string>, mode: Layout, weight: Weight): Graph {
  const graph: Graph = { width: 858, height: 560, cards: [], links: [], shapes: [] }
  const { cards, links, shapes } = graph
  const tree = hierarchy(root, i => folded.has(i.key) || (i.site && !isTree(mode)) ? [] : i.children)
  if (isTree(mode)) {
    const count = tree.leaves().length
    const vertical = mode === 'vertical', radial = mode === 'radial'
    const radius = Math.max(146, 152 * count / (tau * 2), 152 * root.children.length / tau)
    if (vertical) {
      graph.width = Math.max(858, count * 232 + 20)
      graph.height = tree.height * 150 + 112
    } else if (radial) {
      graph.width = graph.height = radius * tree.height * 2 + 168
    } else graph.height = count * 78 + 34
    let row = 0
    function visit(n: typeof tree): { card: Card; pos: number } {
      const level = n.depth
      const kids = n.children?.map(visit) || []
      const pos = kids.length ? (kids[0].pos + kids[kids.length - 1].pos) / 2 : row++ + .5
      const w = radial && level ? 122 : columns[level][1]
      const [x, y] = radial ? point(graph.width / 2, graph.height / 2, level * radius, tau * pos / count)
        : vertical ? [pos * graph.width / count, 56 + level * 150] : [columns[level][0] + w / 2, pos * 78 + 17]
      const card = { item: n.data, x: x - w / 2, y, w, level }
      cards.push(card)
      for (const { card: child } of kids) {
        const u = child.x + child.w / 2, v = child.y, mid = (y + v) / 2
        const d = radial ? ['M', x, y, 'L', u, v].join(' ')
          : vertical ? ['M', x, y, 'C', x, mid, u, mid, u, v].join(' ') : curve(x + w / 2, y, child.x, v)
        links.push({ key: child.item.key, d })
      }
      return { card, pos }
    }
    visit(tree)
    return graph
  }

  // Worker samples stop at the service. Never divide those totals across configured destinations.
  const value = (i: Item) => i.report?.[weight] || 0
  tree.sum(i => i.site ? value(i) : folded.has(i.key) ? i.children.reduce((sum, child) => sum + value(child), 0) : 0)
  if (!tree.value) return graph
  const palette = ['#117c72', '#426fad', '#7864ac', '#ac6a30', '#317e94', '#9f4c72']
  const colors = new Map(root.children.map((child, i) => [child.key, palette[i % palette.length]]))
  function color(n: typeof tree) {
    return colors.get(n.depth === 2 ? n.parent!.data.key : n.data.key) || '#245465'
  }
  const { width, height } = graph
  if (mode === 'sankey') {
    const leaves = tree.leaves().filter(n => n.value)
    graph.height = Math.max(height, leaves.length * 58 + 40)
    const unit = (graph.height - 44 - (leaves.length - 1) * 46) / tree.value
    const x = [32, 330, 622]
    let top = 22
    function visit(n: typeof tree) {
      const h = unit * n.value!, left = x[n.depth]
      const start = top
      const kids = (n.children || []).filter(c => c.value).map(visit)
      if (!kids.length) top += h + 46
      const y = (start + top - 46) / 2
      let next = y - h / 2
      for (const child of kids) {
        links.push({ key: child.key, d: curve(left + 12, next + child.h / 2, x[n.depth + 1], child.y), thickness: child.h })
        next += child.h
      }
      shapes.push({ item: n.data, x: left + 6, y, w: 12, h: Math.max(2, h), value: n.value!, color: color(n), anchor: 'start' })
      return { key: n.data.key, y, h }
    }
    visit(tree)
  } else if (mode === 'map') {
    const boxes = treemap<Item>().size([width, height]).paddingOuter(8).paddingTop(n => n.depth ? 38 : 8).paddingInner(4)(tree)
    boxes.each(n => {
      if (!n.value || !n.depth) return
      const w = n.x1 - n.x0, h = n.y1 - n.y0
      shapes.push({ item: n.data, x: n.x0 + w / 2, y: n.y0 + h / 2, w, h, container: !!n.children, color: color(n), value: n.value })
    })
  } else if (mode === 'bubbles') {
    const circles = pack<Item>().size([width, height]).padding(9)(tree)
    circles.each(n => {
      if (n.value && n.depth) shapes.push({ item: n.data, x: n.x, y: n.y, r: n.r, container: !!n.children, w: n.r * 2, h: n.r * 2, color: color(n), value: n.value })
    })
  } else {
    const cx = width / 2, cy = height / 2
    const rings = partition<Item>().size([tau, cy - 12])(tree)
    rings.each(n => {
      if (!n.value) return
      const inner = n.y0, outer = n.y1
      const end = Math.min(n.x1, n.x0 + tau - .00001)
      const arc = end - n.x0 > Math.PI ? 1 : 0
      const r = (inner + outer) / 2
      const [x, y] = point(cx, cy, r, (n.x0 + end) / 2)
      const path = ['M', ...point(cx, cy, outer, n.x0), 'A', outer, outer, 0, arc, 1, ...point(cx, cy, outer, end),
        'L', ...point(cx, cy, inner, end), 'A', inner, inner, 0, arc, 0, ...point(cx, cy, inner, n.x0), 'Z'].join(' ')
      shapes.push({ item: n.data, x: n.depth ? x : cx, y: n.depth ? y : cy, path, w: n.depth ? Math.min(outer - inner, r * (end - n.x0)) : 148,
        h: outer - inner, value: n.value, color: color(n) })
    })
  }
  return graph
}

export function isTree(mode: Layout) {
  return mode === 'tree' || mode === 'vertical' || mode === 'radial'
}
