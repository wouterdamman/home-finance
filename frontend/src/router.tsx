import { createBrowserRouter, Navigate } from 'react-router-dom'
import { Suspense, lazy } from 'react'
import { LoadingOverlay } from '@mantine/core'
import AuthGuard from './components/AuthGuard'
import AppShell from './components/AppShell'
import RouteErrorBoundary from './components/ErrorBoundary'
import NotFound from './pages/NotFound'
import { useCurrentYearState } from './api/hooks/useCurrentYear'

const Login = lazy(() => import('./pages/Login'))
const YearDashboard = lazy(() => import('./pages/YearDashboard'))
const Trends = lazy(() => import('./pages/Trends'))
const MonthCompareDetail = lazy(() => import('./pages/MonthCompareDetail'))
const MonthOverview = lazy(() => import('./pages/MonthOverview'))
const MonthTransactions = lazy(() => import('./pages/MonthTransactions'))
const MonthReconcile = lazy(() => import('./pages/MonthReconcile'))
const IncomeTransactions = lazy(() => import('./pages/IncomeTransactions'))
const Settings = lazy(() => import('./pages/Settings'))
const Pots = lazy(() => import('./pages/Pots'))
const PotDetail = lazy(() => import('./pages/PotDetail'))
const KidsSavings = lazy(() => import('./pages/KidsSavings'))
const KidSavingsDetail = lazy(() => import('./pages/KidSavingsDetail'))

const fallback = <LoadingOverlay visible />

// Resolved per render, not at module load: a PWA tab left open across New
// Year would otherwise keep redirecting to last year, and a fresh install has
// no period for the calendar year at all.
function IndexRedirect() {
  const { year, isPending } = useCurrentYearState()
  if (isPending) return fallback
  return <Navigate to={`/years/${year}`} replace />
}

export const router = createBrowserRouter([
  {
    path: '/login',
    element: <Suspense fallback={fallback}><Login /></Suspense>,
    errorElement: <RouteErrorBoundary />,
  },
  {
    element: <AuthGuard><AppShell /></AuthGuard>,
    errorElement: <RouteErrorBoundary />,
    children: [
      { index: true, element: <IndexRedirect /> },
      { path: '/years/:year', element: <Suspense fallback={fallback}><YearDashboard /></Suspense> },
      { path: '/trends', element: <Suspense fallback={fallback}><Trends /></Suspense> },
      { path: '/trends/months', element: <Suspense fallback={fallback}><MonthCompareDetail /></Suspense> },
      { path: '/months/:year/:month', element: <Suspense fallback={fallback}><MonthOverview /></Suspense> },
      { path: '/months/:year/:month/transactions', element: <Suspense fallback={fallback}><MonthTransactions /></Suspense> },
      { path: '/months/:year/:month/reconcile', element: <Suspense fallback={fallback}><MonthReconcile /></Suspense> },
      { path: '/months/:year/:month/income', element: <Suspense fallback={fallback}><IncomeTransactions /></Suspense> },
      { path: '/pots', element: <Suspense fallback={fallback}><Pots /></Suspense> },
      { path: '/pots/:id', element: <Suspense fallback={fallback}><PotDetail /></Suspense> },
      { path: '/kids', element: <Suspense fallback={fallback}><KidsSavings /></Suspense> },
      { path: '/kids/:id', element: <Suspense fallback={fallback}><KidSavingsDetail /></Suspense> },
      { path: '/settings', element: <Suspense fallback={fallback}><Settings /></Suspense> },
      { path: '*', element: <NotFound /> },
    ],
  },
])
