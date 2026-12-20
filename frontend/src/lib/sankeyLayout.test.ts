import { describe, expect, it } from 'vitest'
import { foldFlows, layoutSankey, spreadLabels, type FlowInput } from './sankeyLayout'

const flow = (key: string, cents: number, kind: FlowInput['kind'] = 'expense'): FlowInput => ({ key, label: key, cents, kind })

describe('foldFlows', () => {
  it('keeps everything up to the maximum, sorted descending, without Other', () => {
    const out = foldFlows([flow('a', 10), flow('b', 30), flow('c', 20)], 'Other', 'expense')
    expect(out.map((e) => e.key)).toEqual(['b', 'c', 'a'])
    expect(out.some((e) => e.isOther)).toBe(false)
  })

  it('folds the smallest entries into one Other and preserves the total', () => {
    const entries = Array.from({ length: 12 }, (_, i) => flow(`c${i}`, (i + 1) * 100))
    const out = foldFlows(entries, 'Other', 'expense')
    expect(out).toHaveLength(8)
    const other = out[out.length - 1]
    expect(other.isOther).toBe(true)
    expect(other.label).toBe('Other')
    // 12 entries, 7 kept: the 5 smallest (100..500) are folded.
    expect(other.cents).toBe(entries.slice(0, 5).reduce((s, e) => s + e.cents, 0))
    expect(out.reduce((s, e) => s + e.cents, 0)).toBe(entries.reduce((s, e) => s + e.cents, 0))
  })

  it('drops zero and negative entries', () => {
    expect(foldFlows([flow('a', 0), flow('b', -5)], 'Other', 'expense')).toEqual([])
  })

  it('uses the fallback kind when folded entries disagree', () => {
    const entries = [...Array.from({ length: 8 }, (_, i) => flow(`e${i}`, 1000 - i)), flow('s', 1, 'saving'), flow('x', 2, 'expense')]
    const out = foldFlows(entries, 'Other', 'expense', 8)
    expect(out[out.length - 1].kind).toBe('expense')
  })
})

describe('spreadLabels', () => {
  it('keeps labels at least minGap apart and inside the bounds', () => {
    const out = spreadLabels([10, 11, 12, 13], 16, 8, 100)
    for (let i = 1; i < out.length; i++) expect(out[i] - out[i - 1]).toBeGreaterThanOrEqual(16)
    expect(Math.min(...out)).toBeGreaterThanOrEqual(8)
    expect(Math.max(...out)).toBeLessThanOrEqual(100)
  })

  it('pushes labels back up from the bottom edge', () => {
    const out = spreadLabels([95, 96, 97], 16, 8, 100)
    expect(out[2]).toBe(100)
    expect(out[0]).toBe(68)
  })
})

describe('layoutSankey', () => {
  const opts = { width: 1000, height: 400, leftMargin: 200, rightMargin: 200 }

  it('returns an empty layout for empty data', () => {
    const out = layoutSankey([], [], 'Income', opts)
    expect(out.nodes).toEqual([])
    expect(out.links).toEqual([])
    expect(out.totalCents).toBe(0)
  })

  it('returns an empty layout for a zero size box', () => {
    const src = foldFlows([flow('s', 100, 'income')], 'Other', 'income')
    expect(layoutSankey(src, src, 'Income', { ...opts, width: 0 }).nodes).toEqual([])
  })

  it('draws node heights proportional to amounts and links that match their nodes', () => {
    const src = foldFlows([flow('a', 6000, 'income'), flow('b', 4000, 'income')], 'Other', 'income')
    const dst = foldFlows([flow('rent', 5000), flow('food', 2000), flow('left', 3000, 'surplus')], 'Other', 'expense')
    const out = layoutSankey(src, dst, 'Income', opts)
    expect(out.incomeCents).toBe(10000)
    expect(out.outflowCents).toBe(10000)
    const hub = out.nodes.find((n) => n.side === 'hub')!
    const left = out.nodes.filter((n) => n.side === 'left')
    const right = out.nodes.filter((n) => n.side === 'right')
    // Both sides add up to the hub: the heights are proportional, no loss.
    expect(left.reduce((s, n) => s + n.h, 0)).toBeCloseTo(hub.h, 6)
    expect(right.reduce((s, n) => s + n.h, 0)).toBeCloseTo(hub.h, 6)
    expect(left[0].h / left[1].h).toBeCloseTo(6000 / 4000, 6)
    // One link per non-hub node, carrying the same amount.
    expect(out.links).toHaveLength(5)
    for (const n of [...left, ...right]) {
      const link = out.links.find((l) => l.from === n.key || l.to === n.key)!
      expect(link.cents).toBe(n.cents)
    }
    expect(out.links.filter((l) => l.to === 'hub').reduce((s, l) => s + l.cents, 0)).toBe(10000)
    expect(out.links.filter((l) => l.from === 'hub').reduce((s, l) => s + l.cents, 0)).toBe(10000)
  })

  it('keeps every node inside the box and puts labels in the side margins', () => {
    const dst = foldFlows(Array.from({ length: 14 }, (_, i) => flow(`c${i}`, 100 + i)), 'Other', 'expense')
    const src = foldFlows([flow('s', 5000, 'income')], 'Other', 'income')
    const out = layoutSankey(src, dst, 'Income', opts)
    const right = out.nodes.filter((n) => n.side === 'right')
    expect(right).toHaveLength(8)
    for (const n of out.nodes) {
      expect(n.y).toBeGreaterThanOrEqual(-0.001)
      expect(n.y + n.h).toBeLessThanOrEqual(opts.height + 2 * 8)
      expect(n.x).toBeGreaterThanOrEqual(opts.leftMargin)
      expect(n.x + n.w).toBeLessThanOrEqual(opts.width - opts.rightMargin + 0.001)
    }
    const ys = right.map((n) => n.labelY)
    for (let i = 1; i < ys.length; i++) expect(ys[i] - ys[i - 1]).toBeGreaterThanOrEqual(16)
  })

  it('makes the hub as tall as the larger side when spending exceeds income', () => {
    const src = foldFlows([flow('s', 1000, 'income')], 'Other', 'income')
    const dst = foldFlows([flow('rent', 1500)], 'Other', 'expense')
    const out = layoutSankey(src, dst, 'Income', opts)
    expect(out.totalCents).toBe(1500)
    const hub = out.nodes.find((n) => n.side === 'hub')!
    const left = out.nodes.find((n) => n.side === 'left')!
    expect(left.h).toBeLessThan(hub.h)
  })

  it('gives tiny flows a visible minimum height', () => {
    const src = foldFlows([flow('s', 1_000_000, 'income')], 'Other', 'income')
    const dst = foldFlows([flow('big', 999_999), flow('tiny', 1)], 'Other', 'expense')
    const tiny = layoutSankey(src, dst, 'Income', opts).nodes.find((n) => n.label === 'tiny')!
    expect(tiny.h).toBeGreaterThanOrEqual(2)
  })

  it('keeps every node inside the box when several tiny nodes are inflated', () => {
    const src = foldFlows([flow('in', 1_000_000, 'income')], 'Other', 'income')
    const dst = foldFlows([flow('big', 999_993), ...Array.from({ length: 7 }, (_, i) => flow(`t${i}`, 1))], 'Other', 'expense')
    const out = layoutSankey(src, dst, 'Income', { ...opts, minNodeHeight: 6 })
    for (const n of out.nodes) {
      expect(n.y).toBeGreaterThanOrEqual(0)
      expect(n.y + n.h).toBeLessThanOrEqual(opts.height + 1e-9)
    }
  })
})
