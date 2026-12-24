import { StrictMode, Suspense, useEffect, useRef, useState, useSyncExternalStore } from 'react'
import { createRoot } from 'react-dom/client'
import {
  Archive, Bell, BookOpen, Download, History, LayoutDashboard, LockKeyhole, LogOut,
  Moon, RefreshCw, Server, Settings as SettingsIcon, ShieldAlert, Sun, Waypoints,
} from 'lucide-react'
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
import { BackupSchedule } from './BackupSchedule'
import { TaskLinks } from './TaskLinks'
import { ControlPanel } from './ControlPanel'
import { BackupSetup, UpdateSetup } from './DeploymentSetup'
import { NotificationSettings } from './NotificationDelivery'
import { Settings } from './Settings'
import { Activity } from './Activity'
import { ErrorBoundary, lazyWithRetry } from './ErrorBoundary'
import { ControllerReleaseNote, useControllerRelease } from './ControllerRelease'
import { OperationBanner } from './OperationBanner'
import { SessionOrigin } from './SessionOrigin'
import { logoutSession } from './api'
import { beginSession, clientHeaders, endSession, getSession, showSignedOut, subscribeSession, watchSessionAcrossTabs } from './auth'
import { SignedOut } from './SignedOut'
import { readOverview, type ControllerOverview } from './controller'


const HostsDns = lazyWithRetry(() => import('./HostsDns').then(module => ({ default: module.HostsDns })))
const Rehearsal = lazyWithRetry(() => import('./Rehearsal').then(module => ({ default: module.Rehearsal })))
const StagedBackup = lazyWithRetry(() => import('./StagedBackup').then(module => ({ default: module.StagedBackup })))
const UpdatesPage = lazyWithRetry(() => import('./UpdatesPage').then(module => ({ default: module.UpdatesPage })))
const IncidentMode = lazyWithRetry(() => import('./IncidentMode').then(module => ({ default: module.IncidentMode })))

type Theme = 'light' | 'dark'
const themeKey = 'pangolin-backup-move-theme'
const navigation = [
  { title: 'Operations', routes: [
    { hash: '#overview', title: 'Overview', icon: LayoutDashboard },
    { hash: '#backups', title: 'Backups', icon: Archive },
    { hash: '#updates', title: 'Updates', icon: Download },
    { hash: '#activity', title: 'Activity', icon: History },
  ] },
  { title: 'Recovery', routes: [
    { hash: '#incident', title: 'Incident triage', icon: ShieldAlert },
    { hash: '#hosts', title: 'Hosts & DNS', icon: Server },
    { hash: '#rehearsal', title: 'VPS migration', icon: Waypoints },
  ] },
  { title: 'Workspace', routes: [
    { hash: '#settings', title: 'Settings', icon: SettingsIcon },
    { hash: '#settings/notifications', title: 'Notifications', icon: Bell },
    { hash: '#guide', title: 'Do’s & Don’ts', icon: BookOpen },
  ] },
]
const routeList = navigation.flatMap(group => group.routes)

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
  return routeList.find(route => route.hash === location.hash) ?? routeList.find(route => route.hash === location.hash.split('/')[0]) ?? routeList[0]!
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
  const release = useControllerRelease()
  const values: [string, string, boolean][] = snapshot ? [
    ['Controller version', snapshot.version, false],
    ['Compose project', snapshot.project, snapshot.projectLocked],
    ['Backup directory', snapshot.backupDirectory, snapshot.backupDirectoryLocked],
    ...(snapshot.vaultDirectory ? [['Encrypted vault', snapshot.vaultDirectory, true] as [string, string, boolean]] : []),
    ...(snapshot.stageDirectory ? [['Staging workspace', snapshot.stageDirectory, true] as [string, string, boolean]] : []),
    ...(snapshot.secondaryVaultDirectory ? [['Secondary vault', snapshot.secondaryVaultDirectory, true] as [string, string, boolean]] : []),
  ] : []

  return (
    <section className="flex flex-col gap-4" aria-labelledby="controller-status">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex flex-col gap-1">
          <Heading id="controller-status" level={2} size="lg">Controller status</Heading>
          <Text color="subtle">Check the controller version, Compose project, and enrolled storage paths.</Text>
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
                {label === 'Controller version' && <ControllerReleaseNote release={release.data} />}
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

const glossary = [
  ['Sealed archive', 'An age ML-KEM-768+X25519 encrypted file written safely without overwriting existing files and matched by SHA-256. Does not guarantee runtime recoverability.'],
  ['Verified rehearsal', 'A cryptographically signed receipt emitted after booting the backup against an isolated test destination with a matching challenge nonce.'],
  ['Quarantine', 'A reversible staging folder inside the vault where older sealed copies await 24+ hours before optional deletion, still restorable without data loss.'],
  ['Rescue copy preparation', 'An explicit worker job ("Prepare a rescue copy") that verifies and decrypts an archive onto an enrolled recovery directory without starting Docker services or touching DNS.'],
  ['DNS move plan', 'The saved draft selecting source VPS, destination VPS, public destination IPv4, and A records. Saving never edits DNS.'],
] as const

function Guide() {
  return (
    <div className="flex flex-col gap-4">
      <Text color="subtle">Use this checklist before backing up, restoring, or moving Pangolin.</Text>
      <div className="grid gap-4 md:grid-cols-2">
        {advice.map(group => (
          <Card key={group.title} padding={4} className="gap-3 sm:p-6">
            <Heading level={2} size="lg">{group.title}</Heading>
            <ul className="flex list-disc flex-col gap-2 ps-5">
              {group.items.map(item => <li key={item}>{item}</li>)}
            </ul>
          </Card>
        ))}
      </div>
      <Card padding={4} className="gap-4 sm:p-6">
        <Heading level={2} size="lg">Glossary</Heading>
        <dl className="grid gap-4 md:grid-cols-2">
          {glossary.map(([term, def]) => (
            <div key={term}>
              <dt className="font-semibold">{term}</dt>
              <dd className="text-content-subtle">{def}</dd>
            </div>
          ))}
        </dl>
      </Card>
      <div className="flex flex-wrap gap-x-4 gap-y-2">
        <Link href="https://github.com/hhftechnology/pangolin-backup-update/releases" external>GitHub releases</Link>
        <Link href="https://forum.hhf.technology/" external>HHF community forum</Link>
      </div>
    </div>
  )
}

// Kept outside App, which remounts on every sign-in.
let currentTheme = initialTheme()
applyTheme(currentTheme)

function App() {
  const hash = useSyncExternalStore(subscribeRoute, () => location.hash)
  const route = getRoute()
  const controller = useController()
  const [theme, setTheme] = useState(() => currentTheme)
  const pageHeading = useRef<HTMLHeadingElement>(null)
  const firstRender = useRef(true)

  useEffect(() => {
    document.title = route.title + ' | Pangolin Backup & Move'
    if (firstRender.current) {
      firstRender.current = false
      return
    }
    if (!hash.startsWith('#hosts/')) {
      document.getElementById('main-content')?.scrollTo(0, 0)
      const frame = requestAnimationFrame(() => pageHeading.current?.focus())
      return () => cancelAnimationFrame(frame)
    }
  }, [route, hash])

  const panel = hash === '#settings/backups' ? <BackupSetup readOnly={controller.snapshot?.readOnly} />
    : hash === '#settings/updates' ? <UpdateSetup readOnly={controller.snapshot?.readOnly} />
    : hash === '#settings/notifications' ? <NotificationSettings /> : null
  const themeLabel = theme === 'dark' ? 'Light mode' : 'Dark mode'
  const themeIcon = theme === 'dark' ? Sun : Moon
  const logo = <img src="/logo.svg" alt="HHF Technology" className="h-auto w-9" />
  const items = navigation.map(group => (
    <SideNav.Section key={group.title} header={group.title}>
      {group.routes.map(item => (
        <NavItem key={item.hash} href={item.hash} startIcon={item.icon} selected={route === item}>
          {item.title}
        </NavItem>
      ))}
    </SideNav.Section>
  ))

  function toggleTheme() {
    const next = theme === 'dark' ? 'light' : 'dark'
    applyTheme(next)
    currentTheme = next
    setTheme(next)
    try {
      localStorage.setItem(themeKey, next)
    } catch {
      // Theme remains applied for this session.
    }
  }

  return (
    <>
      <a href="#main-content" className="sr-only focus:not-sr-only focus:fixed focus:start-3 focus:top-3 focus:z-50 focus:rounded-input focus:bg-surface-background-primary focus:px-4 focus:py-3 focus:font-semibold focus:text-content-primary" onClick={event => { event.preventDefault(); document.getElementById('main-content')?.focus() }}>Skip to main content</a>
      <AppShell page="contained">
        <SideNav
          aria-label="Main navigation"
          logo={logo}
          utilities={(
            <>
              <NavItem startIcon={themeIcon} onClick={toggleTheme}>{themeLabel}</NavItem>
              <NavItem startIcon={LogOut} onClick={() => { void logoutSession() }}>Sign out</NavItem>
            </>
          )}
        >
          {items}
        </SideNav>
        <AppShell.Page>
          <TopBar
            className="px-4"
            start={<Heading ref={pageHeading} tabIndex={-1} level={1} size="lg" className="outline-none">{route.title}</Heading>}
            end={<Text className="hidden sm:block" color="subtle">Pangolin Backup &amp; Move</Text>}
          />
          <AppShell.Content id="main-content" tabIndex={-1}>
            <div className="mx-auto flex w-full max-w-300 flex-col gap-4">
              {controller.snapshot?.readOnly && (
                <div className="min-w-0">
                  <Banner type="warning" title="Controller is in read-only mode (PABU_READ_ONLY=1)">
                    Write actions are disabled until read-only mode is turned off.
                  </Banner>
                </div>
              )}
              <OperationBanner />
              <SessionOrigin />
              <ErrorBoundary routeKey={route.hash}>
                {route.hash === '#overview' && <div className="flex flex-col gap-4">
                  <DashboardSetup />
                  <Overview {...controller} />
                </div>}
                {panel && <div className="flex flex-col gap-4">
                  <Link href="#settings">Back to controller settings</Link>
                  {panel}
                </div>}
                <div hidden={route.hash !== '#settings' || !!panel}>
                  {route.hash === '#settings' && !panel && <div className="mb-4"><ControlPanel ready={!!controller.snapshot} /></div>}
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
                  <div className="motion-safe:animate-fade-in"><HostsDns readOnly={controller.snapshot?.readOnly} section={hash === '#hosts/vps' ? 'vps' : hash === '#hosts/domains' ? 'domains' : undefined} /></div>
                </Suspense>}
                {route.hash === '#backups' && <Suspense fallback={<Text role="status">Loading backups…</Text>}>
                  <div className="flex flex-col gap-4">
                    <TaskLinks label="Backup tasks" tasks={[
                      { label: 'Set up backups', href: '#settings/backups' },
                      { label: 'Manual capture', target: 'manual-capture' },
                      { label: 'Manage schedule', target: 'backup-schedule-heading' },
                      { label: 'History & recovery', target: 'backup-history' },
                      { label: 'Review recovery options', href: '#incident' },
                    ]} />
                    <StagedBackup readOnly={controller.snapshot?.readOnly} />
                    <BackupSchedule readOnly={controller.snapshot?.readOnly} />
                  </div>
                </Suspense>}
                {route.hash === '#rehearsal' && <Suspense fallback={<Text role="status">Loading DNS move plan…</Text>}>
                  <Rehearsal />
                </Suspense>}
                {route.hash === '#updates' && <Suspense fallback={<Text role="status">Loading updates…</Text>}>
                  <UpdatesPage />
                </Suspense>}
                {route.hash === '#incident' && <Suspense fallback={<Text role="status">Loading incident triage…</Text>}>
                  <IncidentMode readOnly={controller.snapshot?.readOnly} />
                </Suspense>}
                {route.hash === '#activity' && <div className="motion-safe:animate-fade-in"><Activity /></div>}
                {route.hash === '#guide' && <div className="motion-safe:animate-fade-in"><Guide /></div>}
              </ErrorBoundary>
            </div>
          </AppShell.Content>
        </AppShell.Page>
        <MobileNav
          aria-label="Mobile navigation"
          logo={logo}
          utilities={(
            <>
              <NavItem startIcon={themeIcon} aria-label={themeLabel} onClick={toggleTheme} />
              <NavItem startIcon={LogOut} aria-label="Sign out" onClick={() => { void logoutSession() }} />
            </>
          )}
        >
          {items}
        </MobileNav>
      </AppShell>
    </>
  )
}

/** Asks the controller whether this page is signed in, without opening any private screen. */
async function checkSession(): Promise<boolean | undefined> {
  try {
    const response = await fetch('/api/v1/session', {
      credentials: 'same-origin', cache: 'no-store', headers: { Accept: 'application/json', ...clientHeaders }, signal: AbortSignal.timeout(8000),
    })
    if (response.status === 401) return false
    if (!response.ok) return undefined
    // An unreadable body is a connection problem, not a sign-out.
    const raw: unknown = await response.json()
    const authenticated = typeof raw === 'object' && raw !== null ? (raw as { authenticated?: unknown }).authenticated : undefined
    return typeof authenticated === 'boolean' ? authenticated : undefined
  } catch {
    return undefined
  }
}

function recheckSession() {
  // An answer about an older session must not end one that started since.
  const started = getSession().generation
  void checkSession().then(signedIn => {
    const now = getSession()
    if (signedIn === false && now.status === 'signed-in' && now.generation === started) endSession('expired')
  })
}

/**
 * The only place that decides whether private screens exist. The signed-in app
 * is keyed by the session generation, so a new sign-in never reuses state,
 * timers or open dialogs from an earlier one.
 */
function AuthBoundary() {
  const session = useSyncExternalStore(subscribeSession, getSession)
  const [checkFailed, setCheckFailed] = useState(false)

  useEffect(() => watchSessionAcrossTabs(recheckSession), [])
  useEffect(() => {
    if (session.status !== 'checking' || checkFailed) return
    let active = true
    void checkSession().then(signedIn => {
      if (!active) return
      if (signedIn === true) beginSession()
      else if (signedIn === false) showSignedOut('initial')
      else setCheckFailed(true)
    })
    return () => { active = false }
  }, [session.status, checkFailed])

  if (session.status === 'signed-in') return <App key={session.generation} />
  if (session.status === 'checking') {
    return checkFailed ? (
      <SignedOut reason="initial">
        <Text role="alert">The controller could not be reached. Check that it is running, then try again.</Text>
        <div><Button type="button" onClick={() => setCheckFailed(false)}>Try again</Button></div>
      </SignedOut>
    ) : <span className="sr-only" role="status">Checking your sign-in</span>
  }
  return <SignedOut reason={session.reason} remoteLogout={session.remoteLogout} />
}

const root = document.getElementById('root')
if (!root) throw new Error('Missing application root')
createRoot(root).render(<StrictMode><AuthBoundary /></StrictMode>)
