import type { ReactNode } from 'react'
import { Paper, Group, Text, ActionIcon, Tooltip } from '@mantine/core'
import { useSortable } from '@dnd-kit/sortable'
import { CSS } from '@dnd-kit/utilities'
import { IconGripVertical, IconEyeOff, IconSettings, IconTrash } from '@tabler/icons-react'
import { useTranslation } from 'react-i18next'
import type { WidgetWidth, WidgetHeight } from '../../lib/trendsDashboard'

interface Props {
  id: string
  title: string
  editMode: boolean
  width: WidgetWidth
  height: WidgetHeight
  onHide: () => void
  onDelete: () => void
  onConfigure?: () => void
  // Small label-above-number cards (KPI tiles) use a quieter title and less padding.
  compact?: boolean
  children: ReactNode
}

export default function WidgetFrame({ id, title, editMode, width, height, onHide, onDelete, onConfigure, compact, children }: Props) {
  const { t } = useTranslation()
  const { attributes, listeners, setNodeRef, transform, transition, isDragging } = useSortable({ id, disabled: !editMode })
  const style = {
    transform: CSS.Transform.toString(transform),
    transition,
    opacity: isDragging ? 0.5 : 1,
    gridColumn: `span ${width}`,
    gridRow: `span ${height}`,
  }

  return (
    <Paper
      ref={setNodeRef}
      style={{
        ...style,
        height: '100%',
        display: 'flex',
        flexDirection: 'column',
        background: 'var(--hf-surface)',
        border: '1px solid var(--hf-border)',
        borderRadius: 14,
        padding: compact ? '14px 20px' : '18px 20px',
      }}
    >
      <Group justify="space-between" mb={compact ? 2 : 8} wrap="nowrap" style={{ flexShrink: 0 }}>
        <Group gap={4} wrap="nowrap" style={{ minWidth: 0 }}>
          {editMode && (
            <ActionIcon variant="subtle" color="gray" size="sm" style={{ touchAction: 'none', cursor: 'grab' }} aria-label={t('trends.dragHandle')} {...attributes} {...listeners}>
              <IconGripVertical size={16} />
            </ActionIcon>
          )}
          {compact
            ? <Text fz={13} c="var(--hf-text2)" truncate>{title}</Text>
            : <Text fz={16} fw={600} truncate>{title}</Text>}
        </Group>
        {editMode && (
          <Group gap={2} wrap="nowrap">
            {onConfigure && (
              <Tooltip label={t('trends.configureWidget')}>
                <ActionIcon variant="subtle" color="gray" size="sm" aria-label={t('trends.configureWidget')} onClick={onConfigure}>
                  <IconSettings size={16} />
                </ActionIcon>
              </Tooltip>
            )}
            <Tooltip label={t('trends.hideWidget')}>
              <ActionIcon variant="subtle" color="gray" size="sm" aria-label={t('trends.hideWidget')} onClick={onHide}>
                <IconEyeOff size={16} />
              </ActionIcon>
            </Tooltip>
            <Tooltip label={t('trends.deleteWidget')}>
              <ActionIcon variant="subtle" color="red" size="sm" aria-label={t('trends.deleteWidget')} onClick={onDelete}>
                <IconTrash size={16} />
              </ActionIcon>
            </Tooltip>
          </Group>
        )}
      </Group>
      {/* overflow hidden: recharts leaves its tooltip wrapper in the DOM
          after the pointer leaves, still positioned where it last rendered.
          For a chart in the right-hand column that position sticks out past
          the viewport, and a hidden element still counts towards the
          document's scroll width — so the whole page became scrollable
          sideways by a few dozen pixels. Tooltips themselves are kept inside
          the chart's own viewbox by recharts, so nothing visible is clipped. */}
      <div style={{ flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column', overflow: 'hidden' }}>
        {children}
      </div>
    </Paper>
  )
}
