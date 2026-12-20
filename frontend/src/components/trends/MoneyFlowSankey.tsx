import { useMemo, useState } from 'react'
import { Anchor, Group, Table, Text } from '@mantine/core'
import { useElementSize } from '@mantine/hooks'
import { useTranslation } from 'react-i18next'
import { useChartPalette } from '../../contexts/ChartPaletteContext'
import { paletteColorValue } from '../../lib/chartPalette'
import { layoutSankey, type FlowKind, type FoldedFlow, type SankeyNode } from '../../lib/sankeyLayout'

interface Props {
  sources: FoldedFlow[]
  destinations: FoldedFlow[]
  hubLabel: string
  locale: string
}

// Below this container width three label columns no longer fit; the design's
// mobile alternative (one stacked share bar plus a list) takes over.
const NARROW_PX = 560
const HUB_LABEL_SPACE = 30
const LABEL_FONT = 12.5
// Rough average glyph width of Inter at LABEL_FONT, used to cut labels so
// they stay inside their margin instead of running off the card.
const CHAR_PX = 6.6
const EXPENSE_OPACITY = [1, 0.85, 0.7, 0.58, 0.46, 0.36]

interface Hover { key: string; x: number; y: number }

function ellipsize(text: string, maxChars: number): string {
  if (maxChars < 2) return ''
  return text.length > maxChars ? `${text.slice(0, maxChars - 1).trimEnd()}…` : text
}

export default function MoneyFlowSankey({ sources, destinations, hubLabel, locale }: Props) {
  const { t } = useTranslation()
  const { palette } = useChartPalette()
  const { ref, width, height } = useElementSize()
  const [hover, setHover] = useState<Hover | null>(null)
  const [asTable, setAsTable] = useState(false)

  const money = useMemo(
    () => new Intl.NumberFormat(locale, { style: 'currency', currency: 'EUR', maximumFractionDigits: 0 }),
    [locale],
  )
  const fmt = (cents: number) => money.format(cents / 100)

  const color = (kind: FlowKind | 'hub'): string => {
    if (kind === 'hub') return 'var(--hf-text2)'
    if (kind === 'expense') return paletteColorValue(palette.expenses)
    if (kind === 'surplus') return paletteColorValue(palette.surplus)
    return paletteColorValue(palette.income)
  }

  const narrow = width > 0 && width < NARROW_PX
  const sideMargin = Math.round(Math.min(220, Math.max(130, width * 0.22)))
  const drawH = Math.max(0, height - HUB_LABEL_SPACE)
  const layout = useMemo(
    () => layoutSankey(sources, destinations, hubLabel, {
      width, height: drawH, leftMargin: sideMargin, rightMargin: sideMargin, nodeWidth: 12, gap: 8,
    }),
    [sources, destinations, hubLabel, width, drawH, sideMargin],
  )

  const total = layout.totalCents
  const summary = t('trends.sankeyAria', {
    income: fmt(layout.incomeCents),
    flows: destinations.map((d) => `${d.label} ${fmt(d.cents)}`).join(', '),
  })

  const table = (
    <Table withRowBorders={false} verticalSpacing={4} fz="sm" aria-label={summary}>
      <Table.Thead>
        <Table.Tr>
          <Table.Th>{t('trends.sankeyTableFlow')}</Table.Th>
          <Table.Th ta="right">{t('trends.sankeyTableAmount')}</Table.Th>
        </Table.Tr>
      </Table.Thead>
      <Table.Tbody>
        {sources.map((s) => (
          <Table.Tr key={`s-${s.key}`}>
            <Table.Td>{s.label} → {hubLabel}</Table.Td>
            <Table.Td ta="right">{fmt(s.cents)}</Table.Td>
          </Table.Tr>
        ))}
        {destinations.map((d) => (
          <Table.Tr key={`d-${d.key}`}>
            <Table.Td>{hubLabel} → {d.label}</Table.Td>
            <Table.Td ta="right">{fmt(d.cents)}</Table.Td>
          </Table.Tr>
        ))}
      </Table.Tbody>
    </Table>
  )

  const toggle = (
    <Group justify="flex-end" style={{ flexShrink: 0 }}>
      <Anchor component="button" type="button" size="xs" onClick={() => setAsTable((v) => !v)}>
        {asTable ? t('trends.sankeyShowDiagram') : t('trends.sankeyShowTable')}
      </Anchor>
    </Group>
  )

  if (asTable) {
    return (
      <div style={{ flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column', gap: 8 }}>
        {toggle}
        <div style={{ flex: 1, minHeight: 0, overflow: 'auto' }}>{table}</div>
      </div>
    )
  }

  if (narrow) {
    let expenseIdx = -1
    const rows = destinations.map((d) => {
      if (d.kind === 'expense') expenseIdx += 1
      const opacity = d.kind === 'expense' ? EXPENSE_OPACITY[Math.min(expenseIdx, EXPENSE_OPACITY.length - 1)] : 1
      return { d, opacity }
    })
    return (
      <div ref={ref} style={{ flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column', gap: 10, overflow: 'auto' }}>
        <Text size="xs" c="var(--hf-text2)">{t('trends.sankeyMobileLead', { income: fmt(layout.incomeCents) })}</Text>
        <div role="img" aria-label={summary} style={{ display: 'flex', height: 16, gap: 2, borderRadius: 6, overflow: 'hidden', flexShrink: 0 }}>
          {rows.map(({ d, opacity }) => (
            <span key={d.key} style={{ width: `${(d.cents / Math.max(total, 1)) * 100}%`, background: color(d.kind), opacity }} />
          ))}
        </div>
        <div>
          {rows.map(({ d, opacity }) => (
            <div key={d.key} style={{ display: 'flex', alignItems: 'center', gap: 10, padding: '7px 0', fontSize: 14 }}>
              <span aria-hidden="true" style={{ width: 10, height: 10, borderRadius: 3, background: color(d.kind), opacity, flexShrink: 0 }} />
              <span style={{ flex: 1, minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{d.label}</span>
              <span style={{ color: 'var(--hf-text2)', fontSize: 12 }}>{Math.round((d.cents / Math.max(total, 1)) * 100)}%</span>
              <span style={{ minWidth: 72, textAlign: 'right', fontWeight: 600 }}>{fmt(d.cents)}</span>
            </div>
          ))}
        </div>
        <Text size="xs" c="var(--hf-muted)">{t('trends.sankeyMobileHint')}</Text>
      </div>
    )
  }

  const byKey = new Map(layout.nodes.map((n) => [n.key, n]))
  const activeLink = (key: string, from: string, to: string) =>
    hover != null && (hover.key === key || hover.key === from || hover.key === to)
  const hovered = hover ? layout.links.find((l) => l.key === hover.key) ?? null : null
  const hoveredNode = hover ? byKey.get(hover.key) ?? null : null

  const maxChars = (amountText: string) => Math.floor((sideMargin - 16) / CHAR_PX) - amountText.length

  const renderLabel = (n: SankeyNode) => {
    const amount = fmt(n.cents)
    const left = n.side === 'left'
    const x = left ? n.x - 8 : n.x + n.w + 8
    const name = ellipsize(n.label, maxChars(amount))
    return (
      <text
        key={`label-${n.key}`}
        x={x}
        y={n.labelY}
        dy="0.35em"
        textAnchor={left ? 'end' : 'start'}
        fontSize={LABEL_FONT}
        style={{ fill: 'var(--hf-text)', pointerEvents: 'none' }}
      >
        <tspan fontWeight={600}>{name}</tspan>
        <tspan dx={5} style={{ fill: 'var(--hf-text2)' }}>{amount}</tspan>
      </text>
    )
  }

  const move = (key: string) => (e: React.MouseEvent<SVGElement>) => {
    const box = e.currentTarget.ownerSVGElement?.getBoundingClientRect()
    if (!box) return
    setHover({ key, x: e.clientX - box.left, y: e.clientY - box.top })
  }

  const tooltipText = hovered
    ? hovered.to === 'hub' ? `${hovered.label} → ${hubLabel}` : `${hubLabel} → ${hovered.label}`
    : hoveredNode ? hoveredNode.label : ''
  const tooltipCents = hovered ? hovered.cents : hoveredNode ? hoveredNode.cents : 0
  const tipLeft = hover ? Math.min(Math.max(hover.x + 12, 0), Math.max(0, width - 190)) : 0
  const tipTop = hover ? Math.max(0, hover.y - 44) : 0

  return (
    <div style={{ flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column', gap: 4 }}>
      {toggle}
      <div ref={ref} style={{ flex: 1, minHeight: 200, position: 'relative' }}>
        {width > 0 && layout.nodes.length > 0 && (
          <svg
            width={width}
            height={height}
            role="img"
            aria-label={summary}
            style={{ display: 'block', overflow: 'hidden', position: 'absolute', left: 0, top: 0 }}
            onMouseLeave={() => setHover(null)}
          >
            <g transform={`translate(0 ${HUB_LABEL_SPACE})`}>
              {layout.links.map((l) => {
                const active = activeLink(l.key, l.from, l.to)
                const dim = hover != null && !active
                return (
                  <path
                    key={l.key}
                    d={l.d}
                    fill={color(l.kind)}
                    style={{ opacity: dim ? 0.12 : active ? 0.75 : 0.32, transition: 'opacity 120ms', cursor: 'pointer' }}
                    onMouseMove={move(l.key)}
                    onMouseEnter={move(l.key)}
                  />
                )
              })}
              {layout.nodes.map((n) => (
                <rect
                  key={n.key}
                  x={n.x}
                  y={n.y}
                  width={n.w}
                  height={n.h}
                  rx={3}
                  fill={color(n.kind)}
                  onMouseMove={n.side === 'hub' ? undefined : move(n.key)}
                  onMouseEnter={n.side === 'hub' ? undefined : move(n.key)}
                />
              ))}
              {layout.nodes.filter((n) => n.side !== 'hub').map(renderLabel)}
              {(() => {
                const hub = byKey.get('hub')
                if (!hub) return null
                return (
                  <text
                    x={hub.x + hub.w / 2}
                    y={hub.y - 10}
                    textAnchor="middle"
                    fontSize={13}
                    style={{ fill: 'var(--hf-text)', pointerEvents: 'none' }}
                  >
                    <tspan fontWeight={700}>{hubLabel}</tspan>
                    <tspan dx={5} style={{ fill: 'var(--hf-text2)' }}>{fmt(layout.incomeCents)}</tspan>
                  </text>
                )
              })()}
            </g>
          </svg>
        )}
        {hover && (hovered || hoveredNode) && (
          <div
            role="presentation"
            style={{
              position: 'absolute', left: tipLeft, top: tipTop + 8, pointerEvents: 'none', zIndex: 2,
              background: 'var(--hf-elevated)', border: '1px solid var(--hf-border)', borderRadius: 8,
              padding: '4px 10px', fontSize: 12, whiteSpace: 'nowrap', maxWidth: 220,
            }}
          >
            <div style={{ fontWeight: 600, overflow: 'hidden', textOverflow: 'ellipsis' }}>{tooltipText}</div>
            <div style={{ color: 'var(--hf-text2)' }}>
              {fmt(tooltipCents)}
              {total > 0 ? ` · ${Math.round((tooltipCents / total) * 100)}%` : ''}
            </div>
          </div>
        )}
      </div>
    </div>
  )
}
