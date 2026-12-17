import { lazy, StrictMode, Suspense, useEffect, useRef, useState, useSyncExternalStore } from 'react'
import { createRoot } from 'react-dom/client'
import { Archive, BookOpen, History, LayoutDashboard, LockKeyhole, Moon, RefreshCw, Server, Settings as SettingsIcon, Sun, Waypoints } from 'lucide-react'
import '@fontsource/inter/400.css'
import '@fontsource/inter/600.css'
import '@fontsource/inter/700.css'
import '@fontsource-variable/geist-mono'
import './theme.css'
import { AppShell } from './yads/components/AppShell'
import { DashboardSetup } from './DashboardSetup'
import { Badge } from './yads/components/Badge'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Link } from './yads/components/Link'
import { MobileNav, NavItem, SideNav } from './yads/components/Nav'
import { Skeleton } from './yads/components/Skeleton'
import { Heading, Text } from './yads/components/Text'
import { TopBar } from './yads/components/TopBar'
import { Settings } from './Settings'
import { Activity } from './Activity'
import { readOverview, type ControllerOverview } from './controller'

const BackupSchedule = lazy(() => import('./BackupSchedule').then(module => ({ default: module.BackupSchedule })))
const HostsDns = lazy(() => import('./HostsDns').then(module => ({ default: module.HostsDns })))

const Rehearsal = lazy(() => import('./Rehearsal').then(module => ({ default: module.Rehearsal })))

const StagedBackup = lazy(() => import('./StagedBackup').then(module => ({ default: module.StagedBackup })))

type Theme = 'light' | 'dark'
const themeKey = 'pangolin-backup-move-theme'
const routeList = [
  { hash: '#overview', title: 'Overview', icon: LayoutDashboard },
  { hash: '#hosts', title: 'Hosts & DNS', icon: Server },
  { hash: '#backups', title: 'Backups', icon: Archive },
  { hash: '#rehearsal', title: 'Rehearsal', icon: Waypoints },
  { hash: '#activity', title: 'Activity', icon: History },
  { hash: '#settings', title: 'Settings', icon: SettingsIcon },
  { hash: '#guide', title: 'Do’s & Don’ts', icon: BookOpen },
] as const

function initialTheme(): Theme {
  try {
    const saved = localStorage.getItem(themeKey)
    if (saved === 'light' || saved === 'dark') return saved
  } catch {
    // The chosen default still works with storage disabled.
  }
  return matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'
}

function applyTheme(theme: Theme) {
  document.documentElement.classList.toggle('dark', theme === 'dark')
}

function subscribeRoute(onChange: () => void) {
  window.addEventListener('hashchange', onChange)
  return () => window.removeEventListener('hashchange', onChange)
}

function getRoute() {
  return routeList.find(route => route.hash === location.hash.split('/')[0]) ?? routeList[0]
}

type OverviewState = {
  snapshot?: ControllerOverview
  error: boolean
  pending: boolean
}

function useController() {
  const [generation, setGeneration] = useState(0)
  const [state, setState] = useState<OverviewState>({ error: false, pending: true })
  const currentRead = useRef<AbortController | null>(null)

  useEffect(() => {
    const controller = new AbortController()
    currentRead.current = controller
    readOverview(controller.signal).then(
      snapshot => { if (!controller.signal.aborted) setState({ snapshot, error: false, pending: false }) },
      () => {
        if (!controller.signal.aborted) setState(previous => ({ ...previous, pending: false, error: true }))
      },
    )
    return () => controller.abort()
  }, [generation])

  function refresh() {
    currentRead.current?.abort()
    setState(previous => ({ ...previous, error: false, pending: true }))
    setGeneration(value => value + 1)
  }

  function remember(snapshot: ControllerOverview) {
    currentRead.current?.abort()
    setState({ snapshot, error: false, pending: false })
  }

  return { ...state, refresh, remember }
}

function Overview({ pending, error, snapshot, refresh }: OverviewState & { refresh: () => void }) {
  const values = snapshot ? [
    ['Controller version', snapshot.version, false],
    ['Compose project', snapshot.project, snapshot.projectLocked],
    ['Backup directory', snapshot.backupDirectory, snapshot.backupDirectoryLocked],
  ] as const : []

  return (
    <section className="flex max-w-240 flex-col gap-4" aria-labelledby="controller-status">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex flex-col gap-1">
          <Heading id="controller-status" level={2} size="lg">Controller status</Heading>
          <Text color="subtle">Check the controller version, Compose project, and backup location.</Text>
        </div>
        <Button startIcon={RefreshCw} appearance="secondary" disabled={pending} onClick={refresh}>
          {pending ? 'Refreshing…' : error ? 'Retry' : 'Refresh'}
        </Button>
      </div>

      <span className="sr-only" role="status">
        {pending ? 'Loading controller status' : snapshot && !error ? 'Controller status loaded' : ''}
      </span>
      {error && (
        <Banner type="danger" title="Couldn’t load controller status">
          {snapshot ? 'Showing the last retrieved values. Retry when the controller is reachable.' :
            'Check that the controller is running and you have access, then retry.'}
        </Banner>
      )}
      {pending && !snapshot && (
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3" aria-hidden="true">
          {[1, 2, 3].map(key => <Card key={key}><Skeleton className="h-4 w-24" /><Skeleton className="h-6 w-32" /></Card>)}
        </div>
      )}
      {snapshot && (
        <dl className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
          {values.map(([label, value, locked]) => (
            <Card key={label} className="min-w-0">
              <dt className="text-content-subtle">{label}</dt>
              <dd className="flex flex-col items-start gap-2">
                <span className="wrap-anywhere max-w-full font-mono">{value}</span>
                {locked && <Badge startIcon={LockKeyhole}>Locked by environment</Badge>}
              </dd>
            </Card>
          ))}
        </dl>
      )}
    </section>
  )
}

const advice = [
  {
    title: 'Do',
    items: [
      'Keep your recovery key outside the controller and test that you can unlock an off-host copy.',
      'Restore to a disposable destination before relying on a backup.',
      'Review the exact DNS record changes and approve cutover only after the destination passes its checks.',
    ],
  },
  {
    title: 'Don’t',
    items: [
      'Don’t overwrite the only working copy of your data.',
      'Don’t let both stacks accept writes during a move. Keep the source intact until the destination is verified.',
      'Don’t move traffic back after the destination has accepted writes until you decide how to reconcile the data.',
    ],
  },
]

function Guide() {
  return (
    <div className="flex max-w-240 flex-col gap-4">
      <Text color="subtle">Use this checklist before backing up, restoring, or moving Pangolin.</Text>
      <div className="grid gap-3 sm:grid-cols-2">
        {advice.map(group => (
          <Card key={group.title} padding={4}>
            <Heading level={2} size="lg">{group.title}</Heading>
            <ul className="flex list-disc flex-col gap-2 ps-5">
              {group.items.map(item => <li key={item}>{item}</li>)}
            </ul>
          </Card>
        ))}
      </div>
      <div className="flex flex-wrap gap-x-4 gap-y-2">
        <Link href="https://github.com/hhftechnology/pangolin-backup-update/releases" external>GitHub releases</Link>
        <Link href="https://forum.hhf.technology/" external>HHF community forum</Link>
      </div>
    </div>
  )
}

const firstTheme = initialTheme()
applyTheme(firstTheme)

function App() {
  const hash = useSyncExternalStore(subscribeRoute, () => location.hash)
  const route = getRoute()
  const controller = useController()
  const [theme, setTheme] = useState(firstTheme)
  useEffect(() => { document.title = route.title + " | Pangolin Backup & Move" }, [route])
  const themeLabel = theme === 'dark' ? 'Light mode' : 'Dark mode'
  const themeIcon = theme === 'dark' ? Sun : Moon
  const logo = <img src="/logo.svg" alt="HHF Technology" className="h-auto w-9" />
  const items = (
    <SideNav.Section header="Workspace">
      {routeList.map(item => (
        <NavItem key={item.hash} href={item.hash} startIcon={item.icon} selected={route === item}>
          {item.title}
        </NavItem>
      ))}
    </SideNav.Section>
  )

  function toggleTheme() {
    const next = theme === 'dark' ? 'light' : 'dark'
    applyTheme(next)
    setTheme(next)
    try {
      localStorage.setItem(themeKey, next)
    } catch {
      // Theme remains applied for this session.
    }
  }

  return (
    <AppShell mode="contained">
      <SideNav aria-label="Main navigation" logo={logo}
        utilities={<NavItem startIcon={themeIcon} onClick={toggleTheme}>{themeLabel}</NavItem>}>
        {items}
      </SideNav>
      <AppShell.Page>
        <TopBar start={<Heading level={1} size="base" weight="semibold">{route.title}</Heading>} />
        <AppShell.Content>
          {route.hash === '#overview' && <div className="flex max-w-300 flex-col gap-6">
            <DashboardSetup />
            <Overview {...controller} />
          </div>}
          <div hidden={route.hash !== '#settings'}>
            {controller.snapshot ? (
              <Settings snapshot={controller.snapshot} onSaved={controller.remember} />
            ) : (
              <div className="flex max-w-160 flex-col gap-4">
                {controller.error ? (
                  <>
                    <Banner type="danger" title="Couldn’t load settings">Check the connection and retry.</Banner>
                    <div><Button onClick={controller.refresh}>Retry</Button></div>
                  </>
                ) : (
                  <>
                    <span className="sr-only" role="status">Loading settings</span>
                    <Card aria-hidden="true"><Skeleton className="h-5 w-32" /><Skeleton className="h-8 w-64 max-w-full" /></Card>
                  </>
                )}
              </div>
            )}
          </div>
          {route.hash === '#hosts' && <Suspense fallback={<div className="flex max-w-200 flex-col gap-3" role="status"><span className="sr-only">Loading host and DNS setup</span><Skeleton className="h-6 w-40" /><Skeleton className="h-12 w-full" /></div>}>
            <div className="motion-safe:animate-fade-in"><HostsDns section={hash === '#hosts/vps' ? 'vps' : hash === '#hosts/domains' ? 'domains' : undefined} /></div>
          </Suspense>}
          {route.hash === '#backups' && <Suspense fallback={<Text role="status">Loading backups…</Text>}>
            <div className="flex flex-col gap-4"><StagedBackup /><BackupSchedule /></div>
          </Suspense>}
          {route.hash === '#rehearsal' && <Suspense fallback={<Text role="status">Loading rehearsal…</Text>}>
            <Rehearsal />
          </Suspense>}
          {route.hash === '#activity' && <div className="motion-safe:animate-fade-in"><Activity /></div>}
          {route.hash === '#guide' && <div className="motion-safe:animate-fade-in"><Guide /></div>}
        </AppShell.Content>
      </AppShell.Page>
      <MobileNav aria-label="Mobile navigation" logo={logo}
        utilities={<NavItem startIcon={themeIcon} aria-label={themeLabel} onClick={toggleTheme} />}>
        {items}
      </MobileNav>
    </AppShell>
  )
}

const root = document.getElementById('root')
if (!root) throw new Error('Missing application root')
createRoot(root).render(<StrictMode><App /></StrictMode>)
