import { Paper, Text, Group, ColorSwatch } from '@mantine/core'
import { paletteColorValue } from '../../lib/chartPalette'

interface Payload {
  name?: string
  value?: number
  payload?: { color?: string }
}

// Compact tooltip for the small Trends donuts: name over amount, at most as
// wide as the donut itself. Recharts keeps a tooltip inside the chart's view
// box only if it fits; Mantine's default row (name and amount side by side)
// was wider than a 150px donut and got cut off by the widget frame.
export function DonutTooltip({ active, payload, format }: { active?: boolean; payload?: Payload[]; format: (v: number) => string }) {
  const item = payload?.[0]
  if (!active || !item || item.value == null) return null
  return (
    <Paper withBorder shadow="md" radius="md" px="sm" py={6} style={{ maxWidth: 150 }}>
      <Group gap={6} wrap="nowrap" align="flex-start">
        {item.payload?.color && <ColorSwatch color={paletteColorValue(item.payload.color)} size={10} mt={4} style={{ flexShrink: 0 }} />}
        <div style={{ minWidth: 0 }}>
          <Text fz="xs" c="dimmed" lh={1.3} style={{ overflowWrap: 'anywhere' }}>{item.name}</Text>
          <Text fz="sm" fw={600} lh={1.3}>{format(item.value)}</Text>
        </div>
      </Group>
    </Paper>
  )
}
