// Pure layout for the three-column money-flow Sankey: income sources (left)
// -> one centre node -> destinations (right). No DOM, no React, so the maths
// (flows add up, folding, empty data) is unit-testable.

export type FlowKind = 'income' | 'expense' | 'saving' | 'surplus'

export interface FlowInput {
  key: string
  label: string
  cents: number
  kind: FlowKind
}

export interface FoldedFlow extends FlowInput {
  // True for the synthetic "Other" bucket produced by foldFlows.
  isOther: boolean
}

// More than this many entries on one side fold the smallest into one "Other".
export const MAX_NODES_PER_SIDE = 8

// Sorts descending, drops zero/negative entries and, beyond `max` entries,
// folds the smallest into a single "Other" node so that exactly `max` remain.
// The folded entry takes the kind of the folded entries when they agree and
// `fallbackKind` otherwise. Totals are preserved.
export function foldFlows(
  entries: FlowInput[],
  otherLabel: string,
  fallbackKind: FlowKind,
  max = MAX_NODES_PER_SIDE,
): FoldedFlow[] {
  const sorted = entries.filter((e) => e.cents > 0).sort((a, b) => b.cents - a.cents)
  if (sorted.length <= max) return sorted.map((e) => ({ ...e, isOther: false }))
  const kept = sorted.slice(0, max - 1)
  const rest = sorted.slice(max - 1)
  const kinds = new Set(rest.map((e) => e.kind))
  return [
    ...kept.map((e) => ({ ...e, isOther: false })),
    {
      key: '__other__',
      label: otherLabel,
      cents: rest.reduce((sum, e) => sum + e.cents, 0),
      kind: kinds.size === 1 ? rest[0].kind : fallbackKind,
      isOther: true,
    },
  ]
}

export interface SankeyNode {
  key: string
  side: 'left' | 'hub' | 'right'
  label: string
  cents: number
  kind: FlowKind | 'hub'
  isOther: boolean
  x: number
  y: number
  w: number
  h: number
  // Vertical centre for the label, already spread so labels do not overlap.
  labelY: number
}

export interface SankeyLink {
  key: string
  from: string
  to: string
  label: string
  cents: number
  kind: FlowKind
  // Closed band path (filled, not stroked).
  d: string
}

export interface SankeyLayout {
  nodes: SankeyNode[]
  links: SankeyLink[]
  totalCents: number
  incomeCents: number
  outflowCents: number
}

export interface LayoutOptions {
  width: number
  height: number
  nodeWidth?: number
  gap?: number
  // Horizontal space reserved for the labels on each side.
  leftMargin?: number
  rightMargin?: number
  minLabelGap?: number
  minNodeHeight?: number
}

// Pushes label centres apart so that neighbours are at least `minGap` apart,
// keeping order and staying inside [min, max]. Input must be sorted ascending.
export function spreadLabels(centres: number[], minGap: number, min: number, max: number): number[] {
  const out = [...centres]
  for (let i = 0; i < out.length; i++) {
    const floor = i === 0 ? min : out[i - 1] + minGap
    if (out[i] < floor) out[i] = floor
  }
  for (let i = out.length - 1; i >= 0; i--) {
    const ceil = i === out.length - 1 ? max : out[i + 1] - minGap
    if (out[i] > ceil) out[i] = ceil
  }
  // The backward pass can push the first labels below `min` only when there is
  // not enough room at all; clamp so nothing leaves the drawing area.
  return out.map((c) => Math.min(Math.max(c, min), max))
}

function band(x0: number, y0: number, x1: number, y1: number, h0: number, h1: number): string {
  const m = (x0 + x1) / 2
  const f = (n: number) => Math.round(n * 100) / 100
  return (
    `M${f(x0)} ${f(y0)} C${f(m)} ${f(y0)} ${f(m)} ${f(y1)} ${f(x1)} ${f(y1)} `
    + `L${f(x1)} ${f(y1 + h1)} C${f(m)} ${f(y1 + h1)} ${f(m)} ${f(y0 + h0)} ${f(x0)} ${f(y0 + h0)} Z`
  )
}

// Lays out already folded sources and destinations. The centre node is as tall
// as the larger of the two sides, so a month in which spending exceeds income
// still draws without anything leaving the box.
export function layoutSankey(
  sources: FoldedFlow[],
  destinations: FoldedFlow[],
  hubLabel: string,
  opts: LayoutOptions,
): SankeyLayout {
  const {
    width, height, nodeWidth = 12, gap = 8, leftMargin = 0, rightMargin = 0,
    minLabelGap = 16, minNodeHeight = 2,
  } = opts
  const incomeCents = sources.reduce((s, e) => s + e.cents, 0)
  const outflowCents = destinations.reduce((s, e) => s + e.cents, 0)
  const totalCents = Math.max(incomeCents, outflowCents)
  if (totalCents <= 0 || width <= 0 || height <= 0) {
    return { nodes: [], links: [], totalCents: 0, incomeCents, outflowCents }
  }

  const maxCount = Math.max(sources.length, destinations.length, 1)
  const gaps = maxCount - 1
  // Reserve minNodeHeight per node: a tiny entry is drawn at least that tall,
  // and without the reserve those inflated nodes push a column past the box.
  const k = Math.max(0, height - gaps * gap - maxCount * minNodeHeight) / totalCents
  const innerLeft = leftMargin
  const innerRight = width - rightMargin - nodeWidth
  const hubX = (innerLeft + nodeWidth + innerRight) / 2 - nodeWidth / 2

  const hubH = totalCents * k
  const hubY = (height - hubH) / 2

  const nodes: SankeyNode[] = []
  const links: SankeyLink[] = []

  const place = (items: FoldedFlow[], side: 'left' | 'right', x: number) => {
    // Column height from the drawn heights: tiny entries are inflated to
    // minNodeHeight, and centring on the unclamped total would push the last
    // node past the bottom edge.
    const colH = items.reduce((s, e) => s + Math.max(e.cents * k, minNodeHeight), 0) + (items.length - 1) * gap
    let y = (height - colH) / 2
    const placed = items.map((e) => {
      const h = Math.max(e.cents * k, minNodeHeight)
      const node: SankeyNode = {
        key: `${side}:${e.key}`, side, label: e.label, cents: e.cents, kind: e.kind, isOther: e.isOther,
        x, y, w: nodeWidth, h, labelY: y + h / 2,
      }
      y += h + gap
      return node
    })
    const spread = spreadLabels(placed.map((n) => n.labelY), minLabelGap, minLabelGap / 2, height - minLabelGap / 2)
    placed.forEach((n, i) => { n.labelY = spread[i] })
    return placed
  }

  const left = place(sources, 'left', innerLeft)
  const right = place(destinations, 'right', innerRight)
  nodes.push(...left)
  nodes.push({
    key: 'hub', side: 'hub', label: hubLabel, cents: totalCents, kind: 'hub', isOther: false,
    x: hubX, y: hubY, w: nodeWidth, h: hubH, labelY: hubY,
  })

  nodes.push(...right)

  // Links attach to consecutive slices of the centre node, in node order.
  let inY = hubY
  left.forEach((n, i) => {
    const sliceH = sources[i].cents * k
    links.push({
      key: `${n.key}>hub`, from: n.key, to: 'hub', label: n.label, cents: n.cents, kind: sources[i].kind,
      d: band(n.x + n.w, n.y, hubX, inY, n.h, sliceH),
    })
    inY += sliceH
  })
  let outY = hubY
  right.forEach((n, i) => {
    const sliceH = destinations[i].cents * k
    links.push({
      key: `hub>${n.key}`, from: 'hub', to: n.key, label: n.label, cents: n.cents, kind: destinations[i].kind,
      d: band(hubX + nodeWidth, outY, n.x, n.y, sliceH, n.h),
    })
    outY += sliceH
  })

  return { nodes, links, totalCents, incomeCents, outflowCents }
}
