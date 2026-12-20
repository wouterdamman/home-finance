import { useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { Avatar, Badge, Box, Button, Checkbox, FileInput, Group, Paper, SegmentedControl, Stack, Text, TextInput, Title } from '@mantine/core'
import { notifications } from '@mantine/notifications'
import { IconCheck, IconShieldCheck, IconUpload } from '@tabler/icons-react'
import { useTranslation } from 'react-i18next'
import { useMe } from '../../api/hooks/useMe'
import { useUpdateMe, useUploadAvatar } from '../../api/hooks/useUsers'
import type { PaletteId } from '../../lib/chartPalette'
import { CHART_PALETTES, PALETTE_IDS, paletteColorValue } from '../../lib/chartPalette'
import { useChartPalette } from '../../contexts/ChartPaletteContext'
import { useAppTheme } from '../../contexts/AppThemeContext'
import { FALLBACK_COORDS, roundCoord, sunTimes } from '../../lib/sun'
import { isTimeString, type ThemeMode } from '../../lib/theme/themeSettings'
import { THEME_IDS, type ThemeId } from '../../lib/theme/themes'

const MAX_AVATAR_UPLOAD_BYTES = 10 * 1024 * 1024 // must match backend maxAvatarUploadBytes
const GEOLOCATION_TIMEOUT_MS = 10_000

function SettingsCard({ title, children }: { title?: string; children: ReactNode }) {
  return (
    <Paper
      withBorder
      radius={14}
      p="md"
      style={{ background: 'var(--hf-surface, var(--mantine-color-default))', borderColor: 'var(--hf-border, var(--mantine-color-default-border))' }}
    >
      <Stack gap="sm">
        {title && <Title order={4} size="h5">{title}</Title>}
        {children}
      </Stack>
    </Paper>
  )
}

interface RadioOption {
  value: string
  label: string
  description?: string
  preview: ReactNode
}

// Radio cards: a radiogroup of role=radio buttons with roving tabindex and
// arrow-key navigation, like native radios.
function RadioCards({ label, value, onChange, options, columns }: {
  label: string
  value: string
  onChange: (v: string) => void
  options: RadioOption[]
  columns: string
}) {
  const refs = useRef<(HTMLButtonElement | null)[]>([])
  const selectedIdx = Math.max(0, options.findIndex((o) => o.value === value))

  const onKeyDown = (e: KeyboardEvent<HTMLButtonElement>, idx: number) => {
    const next =
      e.key === 'ArrowRight' || e.key === 'ArrowDown' ? (idx + 1) % options.length
      : e.key === 'ArrowLeft' || e.key === 'ArrowUp' ? (idx - 1 + options.length) % options.length
      : null
    if (next === null) return
    e.preventDefault()
    onChange(options[next].value)
    refs.current[next]?.focus()
  }

  return (
    <div role="radiogroup" aria-label={label} style={{ display: 'grid', gridTemplateColumns: columns, gap: 8 }}>
      {options.map((o, idx) => {
        const selected = o.value === value
        return (
          <button
            key={o.value}
            ref={(el) => { refs.current[idx] = el }}
            type="button"
            role="radio"
            aria-checked={selected}
            tabIndex={idx === selectedIdx ? 0 : -1}
            onClick={() => onChange(o.value)}
            onKeyDown={(e) => onKeyDown(e, idx)}
            style={{
              position: 'relative',
              textAlign: 'left',
              cursor: 'pointer',
              padding: 8,
              borderRadius: 12,
              color: 'inherit',
              font: 'inherit',
              background: 'transparent',
              border: `2px solid ${selected ? 'var(--hf-accent, var(--mantine-primary-color-filled))' : 'var(--hf-border, var(--mantine-color-default-border))'}`,
            }}
          >
            {o.preview}
            <Text size="sm" fw={600} mt={6}>{o.label}</Text>
            {o.description && <Text size="xs" c="dimmed">{o.description}</Text>}
            {selected && (
              <span
                aria-hidden
                style={{
                  position: 'absolute', top: 12, right: 12, width: 18, height: 18, borderRadius: '50%',
                  display: 'flex', alignItems: 'center', justifyContent: 'center',
                  background: 'var(--hf-primary, var(--mantine-primary-color-filled))',
                  color: 'var(--hf-on-primary, var(--mantine-primary-color-contrast))',
                }}
              >
                <IconCheck size={12} stroke={3} />
              </span>
            )}
          </button>
        )
      })}
    </div>
  )
}

// Mini app preview. The wrapper carries data-hf-theme so the --hf-* tokens
// resolve to that theme, whichever theme is active for the page.
function ThemePreview({ id }: { id: ThemeId }) {
  const bars: [number, string][] = [
    [45, 'var(--hf-chart-income)'],
    [75, 'var(--hf-chart-surplus)'],
    [55, 'var(--hf-chart-expenses)'],
    [90, 'var(--hf-primary)'],
  ]
  return (
    <div
      data-hf-theme={id}
      aria-hidden
      style={{ display: 'flex', height: 52, borderRadius: 8, overflow: 'hidden', background: 'var(--hf-bg)', border: '1px solid var(--hf-border)' }}
    >
      <div style={{ width: 14, background: 'var(--hf-surface)', borderRight: '1px solid var(--hf-border)' }} />
      <div style={{ flex: 1, display: 'flex', alignItems: 'flex-end', gap: 4, padding: '6px 8px' }}>
        {bars.map(([h, color], i) => (
          <div key={i} style={{ flex: 1, height: `${h}%`, background: color, borderRadius: 2 }} />
        ))}
      </div>
    </div>
  )
}

function PalettePreview({ id }: { id: PaletteId }) {
  const p = CHART_PALETTES[id]
  return (
    <div aria-hidden style={{ display: 'flex', height: 10, borderRadius: 5, overflow: 'hidden' }}>
      {[p.income, p.surplus, p.expenses].map((c, i) => (
        <div key={i} style={{ flex: 1, background: paletteColorValue(c) }} />
      ))}
    </div>
  )
}

const timeFmt = new Intl.DateTimeFormat(undefined, { hour: '2-digit', minute: '2-digit', hour12: false })

function ThemeCard() {
  const { t } = useTranslation()
  const { settings, update, theme, period } = useAppTheme()
  const [locating, setLocating] = useState(false)
  const [locationError, setLocationError] = useState<string | null>(null)

  const themeOptions: RadioOption[] = THEME_IDS.map((id) => ({
    value: id,
    label: t(`theme.name_${id}`),
    preview: <ThemePreview id={id} />,
  }))
  const themeColumns = 'repeat(auto-fill, minmax(140px, 1fr))'

  const sun = useMemo(
    () => sunTimes(new Date(), settings.useLocation && settings.coords ? settings.coords : FALLBACK_COORDS),
    [settings.useLocation, settings.coords],
  )

  const status = period
    ? t('theme.activeNow', { theme: t(`theme.name_${theme}`), period: t(`theme.period_${period}`) })
    : t('theme.activeNowFixed', { theme: t(`theme.name_${theme}`) })

  // Geolocation is requested only here, from the user's tick, never on load.
  const onLocationChange = (checked: boolean) => {
    setLocationError(null)
    if (!checked) {
      update({ useLocation: false, coords: null })
      return
    }
    if (!('geolocation' in navigator)) {
      setLocationError(t('theme.locationUnavailable'))
      return
    }
    setLocating(true)
    navigator.geolocation.getCurrentPosition(
      (pos) => {
        setLocating(false)
        update({
          useLocation: true,
          coords: { lat: roundCoord(pos.coords.latitude), lon: roundCoord(pos.coords.longitude) },
        })
      },
      (err) => {
        setLocating(false)
        update({ useLocation: false, coords: null })
        setLocationError(err.code === err.PERMISSION_DENIED ? t('theme.locationDenied') : t('theme.locationUnavailable'))
      },
      { timeout: GEOLOCATION_TIMEOUT_MS, maximumAge: 60 * 60 * 1000 },
    )
  }

  return (
    <SettingsCard title={t('theme.title')}>
      <Badge
        w="fit-content"
        variant="light"
        size="lg"
        radius="xl"
        tt="none"
        data-testid="theme-status"
        role="status"
        aria-live="polite"
      >
        {status}
      </Badge>

      <SegmentedControl
        fullWidth
        value={settings.mode}
        onChange={(v) => update({ mode: v as ThemeMode })}
        aria-label={t('theme.modeLabel')}
        data={[
          { value: 'fixed', label: t('theme.mode_fixed') },
          { value: 'time', label: t('theme.mode_time') },
          { value: 'sun', label: t('theme.mode_sun') },
        ]}
      />

      {settings.mode === 'fixed' ? (
        <Stack gap={6}>
          <Text size="sm" fw={600}>{t('theme.fixedTheme')}</Text>
          <RadioCards
            label={t('theme.fixedTheme')}
            value={settings.fixed}
            onChange={(v) => update({ fixed: v as ThemeId })}
            options={themeOptions}
            columns={themeColumns}
          />
        </Stack>
      ) : (
        <>
          <Stack gap={6}>
            <Text size="sm" fw={600}>{t('theme.dayTheme')}</Text>
            <RadioCards
              label={t('theme.dayTheme')}
              value={settings.day}
              onChange={(v) => update({ day: v as ThemeId })}
              options={themeOptions}
              columns={themeColumns}
            />
          </Stack>
          <Stack gap={6}>
            <Text size="sm" fw={600}>{t('theme.eveningTheme')}</Text>
            <RadioCards
              label={t('theme.eveningTheme')}
              value={settings.night}
              onChange={(v) => update({ night: v as ThemeId })}
              options={themeOptions}
              columns={themeColumns}
            />
          </Stack>
        </>
      )}

      {settings.mode === 'time' && (
        <Group grow align="flex-start">
          <TextInput
            type="time"
            label={t('theme.dayFrom')}
            value={settings.dayFrom}
            onChange={(e) => isTimeString(e.target.value) && update({ dayFrom: e.target.value })}
          />
          <TextInput
            type="time"
            label={t('theme.nightFrom')}
            value={settings.nightFrom}
            onChange={(e) => isTimeString(e.target.value) && update({ nightFrom: e.target.value })}
          />
        </Group>
      )}

      {settings.mode === 'sun' && (
        <Stack gap="xs">
          <Text size="sm" fw={500}>
            {sun
              ? t('theme.sunToday', { rise: timeFmt.format(sun.sunrise), set: timeFmt.format(sun.sunset) })
              : t('theme.sunNone')}
          </Text>
          <Text size="xs" c="dimmed">{t('theme.sunExplain')}</Text>
          <Checkbox
            label={t('theme.useLocation')}
            checked={settings.useLocation}
            disabled={locating}
            onChange={(e) => onLocationChange(e.currentTarget.checked)}
          />
          {locationError && <Text size="xs" c="red" role="alert">{locationError}</Text>}
        </Stack>
      )}
    </SettingsCard>
  )
}

function PaletteCard() {
  const { t } = useTranslation()
  const { paletteId, setPaletteId } = useChartPalette()
  return (
    <SettingsCard title={t('settings.chartPalette')}>
      <RadioCards
        label={t('settings.chartPalette')}
        value={paletteId}
        onChange={(v) => setPaletteId(v as PaletteId)}
        columns="1fr"
        options={PALETTE_IDS.map((id) => ({
          value: id,
          label: t(`settings.palette_${id}`),
          description: t(`settings.paletteDesc_${id}`),
          preview: <PalettePreview id={id} />,
        }))}
      />
    </SettingsCard>
  )
}

export default function ProfileTab() {
  const { t } = useTranslation()
  const { data: me } = useMe()
  const updateMe = useUpdateMe()
  const uploadAvatar = useUploadAvatar()
  // Null means "untouched, show the server's value". Mirroring me.displayName
  // into state through an effect re-seeded it on every ['me'] refetch, wiping
  // what the user had typed (e.g. right after an avatar upload).
  const [editedName, setEditedName] = useState<string | null>(null)
  const name = editedName ?? me?.displayName ?? ''

  const handleAvatarChange = (file: File | null) => {
    if (!file) return
    if (file.size > MAX_AVATAR_UPLOAD_BYTES) {
      notifications.show({ color: 'red', message: t('settings.avatarTooLarge') })
      return
    }
    uploadAvatar.mutate(file)
  }

  return (
    <Stack gap="md" maw={640}>
      <SettingsCard>
        <Group>
          <Avatar src={me?.avatarUrl ?? undefined} size={64} radius="xl">
            {me?.displayName ? me.displayName[0].toUpperCase() : '?'}
          </Avatar>
          <FileInput
            placeholder={t('settings.uploadAvatar')}
            leftSection={<IconUpload size={16} />}
            accept="image/png,image/jpeg"
            onChange={handleAvatarChange}
            loading={uploadAvatar.isPending}
            clearable
          />
        </Group>
        <TextInput label={t('settings.name')} value={name} onChange={e => setEditedName(e.target.value)} />
        <Badge
          w="fit-content"
          color={me?.role === 'admin' ? 'emerald' : 'gray'}
          leftSection={<IconShieldCheck size={12} />}
        >
          {me?.role === 'admin' ? t('settings.roleAdmin') : t('settings.roleUser')}
        </Badge>
        <Box>
          <Button onClick={() => updateMe.mutate(name.trim())} loading={updateMe.isPending} disabled={!name.trim()}>
            {t('common.save')}
          </Button>
        </Box>
      </SettingsCard>

      <ThemeCard />
      <PaletteCard />
    </Stack>
  )
}
