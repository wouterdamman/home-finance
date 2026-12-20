import { Outlet, NavLink as RouterNavLink, useLocation } from 'react-router-dom'
import { AppShell as MantineAppShell, Group, Text, ActionIcon, Stack, Avatar, UnstyledButton } from '@mantine/core'
import { IconWallet, IconLogout, IconPigMoney, IconLayoutDashboard, IconChartLine, IconUsers } from '@tabler/icons-react'
import { useTranslation } from 'react-i18next'
import { useQueryClient } from '@tanstack/react-query'
import { useMe } from '../api/hooks/useMe'
import { useYears } from '../api/hooks/usePeriods'
import { useCurrentYear } from '../api/hooks/useCurrentYear'
import BottomTabBar from './BottomTabBar'

// Legacy key from the collapsible sidebar; still purged on logout.
const NAV_PINNED_KEY = 'nav-pinned'

// Every localStorage key this app writes. Kept here (rather than imported
// from each owner module) so logout can wipe them without pulling the Trends
// dashboard and chart-palette modules into the shell's bundle.
const APP_STORAGE_KEYS = [NAV_PINNED_KEY, 'trends-dashboard-v1', 'trends-year-filter', 'chart-palette']

export default function AppShell() {
  const { t } = useTranslation()
  const { data: user } = useMe()
  const { data: years } = useYears()
  const queryClient = useQueryClient()
  const currentYear = useCurrentYear()
  // A client-side navigate() would leave the whole TanStack cache (every
  // period, transaction and the ['me'] record) in memory, so pressing Back
  // repaints the previous user's finances on a shared machine. Purge every
  // client-side store, then hard-navigate so no React state survives.
  const handleLogout = () => {
    const purgeAndLeave = async () => {
      queryClient.clear()
      for (const key of APP_STORAGE_KEYS) {
        try {
          localStorage.removeItem(key)
        } catch {
          // storage unavailable — nothing to purge
        }
      }
      try {
        if ('caches' in window) {
          const names = await caches.keys()
          await Promise.all(names.map((name) => caches.delete(name)))
        }
      } catch {
        // CacheStorage unavailable (or blocked) — nothing to purge
      }
      window.location.assign('/login')
    }
    fetch('/auth/logout', { method: 'POST' }).then(purgeAndLeave, purgeAndLeave)
  }

  const itemStyle = (isActive: boolean, dense = false): React.CSSProperties => ({
    display: 'flex',
    alignItems: 'center',
    gap: 12,
    minHeight: dense ? 36 : 40,
    padding: '0 12px',
    borderRadius: 10,
    textDecoration: 'none',
    fontSize: 14,
    fontWeight: isActive ? 600 : 500,
    color: isActive ? 'var(--hf-accent)' : 'var(--hf-text2)',
    background: isActive ? (dense ? 'var(--hf-elevated)' : 'var(--hf-soft)') : 'transparent',
  })

  const mainLinks = [
    { key: 'home', label: t('nav.home'), icon: IconLayoutDashboard, to: `/years/${currentYear}`, match: (p: string) => p.startsWith('/years/') || p.startsWith('/months/') },
    { key: 'pots', label: t('nav.pots'), icon: IconPigMoney, to: '/pots', match: (p: string) => p.startsWith('/pots') },
    { key: 'kids', label: t('nav.kids'), icon: IconUsers, to: '/kids', match: (p: string) => p.startsWith('/kids') },
    { key: 'trends', label: t('nav.trends'), icon: IconChartLine, to: '/trends', match: (p: string) => p.startsWith('/trends') },
  ]
  const { pathname } = useLocation()

  const displayName = user?.displayName || user?.email || ''

  return (
    <MantineAppShell
      header={{ height: { base: 52, sm: 0 } }}
      navbar={{ width: 248, breakpoint: 'sm', collapsed: { mobile: true } }}
      footer={{ height: { base: 68, sm: 0 } }}
      padding={{ base: 'md', sm: 'xl' }}
      styles={{
        main: {
          backgroundColor: 'var(--hf-bg)',
          backgroundImage: 'linear-gradient(var(--hf-grid) 1px, transparent 1px), linear-gradient(90deg, var(--hf-grid) 1px, transparent 1px)',
          backgroundSize: '32px 32px',
        },
      }}
    >
      <MantineAppShell.Header hiddenFrom="sm" style={{ background: 'var(--hf-surface)', borderColor: 'var(--hf-border)' }}>
        <Group h="100%" px="md" justify="space-between" wrap="nowrap">
          <Group gap="xs" wrap="nowrap">
            <IconWallet size={22} color="var(--hf-accent)" />
            <Text fw={700} size="lg">Home Finance</Text>
          </Group>
          {user && (
            <ActionIcon variant="subtle" color="gray" size="lg" aria-label={t('auth.signOut')} title={t('auth.signOut')} onClick={handleLogout}>
              <IconLogout size={18} />
            </ActionIcon>
          )}
        </Group>
      </MantineAppShell.Header>
      <MantineAppShell.Navbar p="md" style={{ background: 'var(--hf-surface)', borderColor: 'var(--hf-border)' }}>
        <Stack gap="lg" h="100%">
          <Group gap={10} px={8} wrap="nowrap">
            <IconWallet size={28} stroke={1.7} color="var(--hf-accent)" />
            <Text fw={700} fz={17} style={{ letterSpacing: '-0.01em' }}>Home Finance</Text>
          </Group>
          <Stack gap={2} component="nav" aria-label={t('shell.mainMenu')}>
            {mainLinks.map(({ key, label, icon: Icon, to, match }) => (
              <RouterNavLink
                key={key}
                to={to}
                style={() => itemStyle(match(pathname))}
                aria-current={match(pathname) ? 'page' : undefined}
              >
                <Icon size={18} stroke={1.8} />
                {label}
              </RouterNavLink>
            ))}
          </Stack>
          {(years ?? []).length > 0 && (
            <Stack gap={2} component="nav" aria-label={t('shell.years')} style={{ overflowY: 'auto', minHeight: 0 }}>
              <Text fz={11} fw={600} tt="uppercase" c="var(--hf-muted)" px={12} pb={6} style={{ letterSpacing: '0.08em' }}>{t('shell.years')}</Text>
              {(years ?? []).map((y) => (
                <RouterNavLink key={y} to={`/years/${y}`} style={({ isActive }) => itemStyle(isActive || pathname.startsWith(`/months/${y}/`), true)}>
                  {y}
                </RouterNavLink>
              ))}
            </Stack>
          )}
          {user && (
            <Group
              mt="auto"
              gap={4}
              wrap="nowrap"
              style={{ border: '1px solid var(--hf-border)', borderRadius: 12, padding: '8px 6px 8px 10px' }}
            >
              <UnstyledButton component={RouterNavLink} to="/settings" aria-label={t('shell.profile')} style={{ flex: 1, minWidth: 0, textDecoration: 'none' }}>
                <Group gap={12} wrap="nowrap">
                  <Avatar src={user.avatarUrl ?? undefined} size={32} radius="xl" color="emerald">{displayName ? displayName[0].toUpperCase() : '?'}</Avatar>
                  <Stack gap={0} style={{ minWidth: 0 }}>
                    <Text fz={13} fw={600} truncate c="var(--hf-text)">{displayName}</Text>
                    <Text fz={12} c="var(--hf-muted)">{t('shell.profile')}</Text>
                  </Stack>
                </Group>
              </UnstyledButton>
              <ActionIcon variant="subtle" color="gray" size="lg" aria-label={t('auth.signOut')} title={t('auth.signOut')} onClick={handleLogout}>
                <IconLogout size={18} />
              </ActionIcon>
            </Group>
          )}
        </Stack>
      </MantineAppShell.Navbar>
      <MantineAppShell.Main>
        <Outlet />
      </MantineAppShell.Main>
      <MantineAppShell.Footer hiddenFrom="sm" style={{ background: 'var(--hf-surface)', borderColor: 'var(--hf-border)' }}>
        <BottomTabBar />
      </MantineAppShell.Footer>
    </MantineAppShell>
  )
}
