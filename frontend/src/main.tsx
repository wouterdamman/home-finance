import React, { useLayoutEffect } from 'react'
import ReactDOM from 'react-dom/client'
import { MantineProvider, createTheme, useMantineColorScheme, type MantineColorsTuple } from '@mantine/core'
import { Notifications, notifications } from '@mantine/notifications'
import { ModalsProvider } from '@mantine/modals'
import { QueryClient, QueryClientProvider, MutationCache } from '@tanstack/react-query'
import '@mantine/core/styles.css'
import '@mantine/notifications/styles.css'
import '@mantine/charts/styles.css'
import '@mantine/dates/styles.css'
import 'react-swipeable-list/dist/styles.css'
import './styles/themes.css'
import i18n from './i18n/index'
import App from './App'
import { getErrorMessage } from './api/client'
import { ChartPaletteProvider } from './contexts/ChartPaletteContext'
import { AppThemeProvider, useAppTheme } from './contexts/AppThemeContext'
import { THEME_COLOR_SCHEME } from './lib/theme/themes'

// Safety net: any mutation without its own onError still surfaces a
// notification instead of failing silently (button just stops loading).
// v5 runs this IN ADDITION to a mutation's own onError, so the fixed id makes
// Mantine drop the duplicate instead of stacking two identical red toasts.
const MUTATION_ERROR_NOTIFICATION_ID = 'mutation-error'

const queryClient = new QueryClient({
  defaultOptions: {
    queries: { retry: 1, staleTime: 30_000 },
  },
  mutationCache: new MutationCache({
    onError: (error) => {
      notifications.show({
        id: MUTATION_ERROR_NOTIFICATION_ID,
        color: 'red',
        message: getErrorMessage(error, i18n.t('common.error')),
      })
    },
  }),
})

const fontFamily = 'Inter, -apple-system, BlinkMacSystemFont, "Segoe UI", system-ui, sans-serif'

// Brand emerald: #12b886 at shade 6, same ramp as Mantine's teal.
const emerald: MantineColorsTuple = [
  '#e6fcf5', '#c3fae8', '#96f2d7', '#63e6be', '#38d9a9', '#20c997', '#12b886', '#0ca678', '#099268', '#087f5b',
]

const theme = createTheme({
  colors: { emerald },
  primaryColor: 'emerald',
  defaultRadius: 'md',
  fontFamily,
  headings: { fontFamily, fontWeight: '700' },
})

// Mantine's colour scheme is not user-chosen: it always follows the active
// theme (dark/grey are dark, light/pastel are light). Mantine v9 has no
// provider-level setter below the provider, so sync through the hook.
function ColorSchemeSync() {
  const { theme } = useAppTheme()
  const { setColorScheme } = useMantineColorScheme()
  const scheme = THEME_COLOR_SCHEME[theme]
  useLayoutEffect(() => {
    setColorScheme(scheme)
  }, [scheme, setColorScheme])
  return null
}

const rootEl = document.getElementById('root')
if (!rootEl) throw new Error('root element not found')

ReactDOM.createRoot(rootEl).render(
  <React.StrictMode>
    <QueryClientProvider client={queryClient}>
      <MantineProvider theme={theme} defaultColorScheme="auto">
        <AppThemeProvider>
          <ColorSchemeSync />
          <ModalsProvider>
            <Notifications />
            <ChartPaletteProvider>
              <App />
            </ChartPaletteProvider>
          </ModalsProvider>
        </AppThemeProvider>
      </MantineProvider>
    </QueryClientProvider>
  </React.StrictMode>,
)
