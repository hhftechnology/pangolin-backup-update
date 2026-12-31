import { apiFetch, beginSession, clientHeaders, endSession, settleRemoteLogout } from './auth'

export function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

export const stageIdPattern = /^[a-z0-9][a-z0-9_-]{0,62}$/
export const sha256Pattern = /^[0-9a-f]{64}$/

export function isValidDateStamp(value: unknown): value is string {
  return typeof value === 'string' && value.length <= 40 && Number.isFinite(Date.parse(value))
}

export function isValidStageId(value: unknown): value is string {
  return typeof value === 'string' && stageIdPattern.test(value)
}

export function isValidSha256(value: unknown): value is string {
  return typeof value === 'string' && sha256Pattern.test(value)
}

export class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
    readonly reason?: string,
    readonly expectedOrigin?: string,
  ) {
    super(message)
  }
}

/** The longest controller error shown as-is; the controller keeps its own messages within it (maxProblemMessage). */
export const MAX_PROBLEM_LENGTH = 600

export async function parseProblem(response: Response, fallback: string): Promise<ApiError> {
  const raw: unknown = await response.json().catch(() => null)
  const msg = isRecord(raw) && typeof raw.error === 'string' && raw.error.length > 0 && raw.error.length <= MAX_PROBLEM_LENGTH
    ? raw.error
    : fallback
  const reason = isRecord(raw) && typeof raw.reason === 'string' ? raw.reason : undefined
  const expectedOrigin = isRecord(raw) && typeof raw.expectedOrigin === 'string' ? raw.expectedOrigin : undefined
  return new ApiError(msg, response.status, reason, expectedOrigin)
}

export async function requestJson(
  path: string,
  options: {
    method?: 'GET' | 'POST' | 'PUT' | 'DELETE'
    body?: unknown
    signal?: AbortSignal
    timeoutMs?: number
    fallbackError?: string
  } = {},
): Promise<unknown> {
  const { method = 'GET', body, signal, timeoutMs = 8000, fallbackError = 'Controller request failed.' } = options
  const timeout = AbortSignal.timeout(timeoutMs)
  const combined = signal ? AbortSignal.any([signal, timeout]) : timeout
  const headers: Record<string, string> = { Accept: 'application/json' }
  if (body !== undefined) headers['Content-Type'] = 'application/json'

  const response = await apiFetch(path, {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
    signal: combined,
  })
  if (!response.ok) {
    throw await parseProblem(response, fallbackError)
  }
  if (response.status === 204) return undefined
  return response.json()
}

/**
 * Signs out. The private screens are removed before the request is sent, so
 * nothing from the old session stays readable while the controller answers.
 */
export async function logoutSession(): Promise<void> {
  endSession('signed-out', 'pending')
  try {
    const response = await fetch('/api/v1/logout', {
      method: 'POST', credentials: 'same-origin', cache: 'no-store', headers: { Accept: 'application/json', ...clientHeaders },
      signal: AbortSignal.timeout(8000),
    })
    const raw: unknown = await response.json().catch(() => null)
    // Only a revoked server session counts as confirmed. A browser password
    // (HTTP Basic) cannot be revoked by the controller.
    settleRemoteLogout(isRecord(raw) && raw.revoked === true ? 'confirmed' : 'unconfirmed')
  } catch {
    settleRemoteLogout('unconfirmed')
  }
}

// Matches the controller's loopback rule (netip.Addr.IsLoopback): 127.0.0.0/8,
// ::1, and IPv4-mapped 127.0.0.0/8, which URL writes as [::ffff:7fXX:XXXX].
function isLoopbackOrigin(origin: string): boolean {
  try {
    const host = new URL(origin).hostname
    return host === 'localhost' || host === '[::1]' || /^127\.\d{1,3}\.\d{1,3}\.\d{1,3}$/.test(host) ||
      /^\[::ffff:7f[0-9a-f]{2}:[0-9a-f]{1,4}\]$/.test(host)
  } catch {
    return false
  }
}

/**
 * Explains a sign-in refused because the page is open on another address
 * than PABU_PUBLIC_ORIGIN. A loopback origin opened from another computer
 * gets the two ways that work, since plain HTTP on a LAN address is refused.
 */
export function signInOriginMessage(expected: string | undefined, current: string): string {
  if (!expected || !current || expected === current) {
    return 'The controller only accepts sign-in from its own address. Open the dashboard at the exact address set in PABU_PUBLIC_ORIGIN.'
  }
  if (isLoopbackOrigin(expected) && !isLoopbackOrigin(current)) {
    return 'This page is open at ' + current + ', but the controller only accepts sign-in at ' + expected +
      ', which is the controller’s own machine. From another computer, open an SSH tunnel to that port and browse to ' + expected +
      ', or put HTTPS in front of the controller and set PABU_PUBLIC_ORIGIN to that HTTPS address. Plain HTTP on a LAN address is not accepted.'
  }
  if (current.startsWith('http://') && !isLoopbackOrigin(current)) {
    return 'This page is open at ' + current + ', but the controller only accepts sign-in at ' + expected +
      '. Open ' + expected + ' instead. Plain HTTP on a LAN address is not accepted.'
  }
  return 'This page is open at ' + current + ', but the controller only accepts sign-in at ' + expected +
    '. Open ' + expected + ', or set PABU_PUBLIC_ORIGIN to ' + current + ' and restart the controller.'
}

export type SignInResult =
  | { ok: true }
  | { ok: false; kind: 'password' | 'limited' | 'origin' | 'unavailable' | 'network'; message: string; expectedOrigin?: string }

/** Signs in with the operator password and starts a fresh session. The password is never stored. */
export async function signIn(password: string, signal?: AbortSignal): Promise<SignInResult> {
  let response: Response
  try {
    response = await fetch('/api/v1/login', {
      method: 'POST', credentials: 'same-origin', cache: 'no-store',
      headers: { Accept: 'application/json', 'Content-Type': 'application/json', ...clientHeaders },
      body: JSON.stringify({ password }),
      signal: signal ? AbortSignal.any([signal, AbortSignal.timeout(10_000)]) : AbortSignal.timeout(10_000),
    })
  } catch {
    return { ok: false, kind: 'network', message: 'The controller could not be reached. Check that it is running, then try again.' }
  }
  if (response.ok) {
    beginSession()
    return { ok: true }
  }
  const problem = await parseProblem(response, 'The controller could not sign you in. Try again.')
  if (response.status === 401) return { ok: false, kind: 'password', message: 'That password is not correct. Check the operator password and try again.' }
  if (response.status === 429) return { ok: false, kind: 'limited', message: 'Too many attempts. Wait a few seconds before you try again.' }
  if (response.status === 403) {
    return { ok: false, kind: 'origin', message: signInOriginMessage(problem.expectedOrigin, globalThis.location?.origin ?? ''), expectedOrigin: problem.expectedOrigin }
  }
  return { ok: false, kind: 'unavailable', message: problem.message }
}

export type HealthArchiveSummary = {
  id: string
  finishedAt?: string
  ageHours?: number
  protected?: boolean
}

export type HealthSummary = {
  ok: boolean
  readOnly?: boolean
  newestSealed?: HealthArchiveSummary
  newestVerified?: HealthArchiveSummary
  backupStale?: boolean
  freshnessHours?: number
  scheduleEnabled: boolean
  schedulePaused?: boolean
  scheduleTimezone?: string
  nextScheduledUtc?: string
  lastSkipReason?: string
  vaultConfigured: boolean
  vaultReachable?: boolean
  rescueWorker: {
    enrolled: boolean
    healthy: boolean
    updatedAt?: string
    profile?: string
  }
  notifications: {
    outcome: 'off' | 'none' | 'unconfirmed' | 'delivered'
    event?: string
    eventAt?: string
    pending?: number
  }
  operations?: OperationsSummary
  hostChecks: HostCheckSummary[]
}

export type OperationsSummary = {
  running: boolean
  upgrade: { state: string; host?: string; target?: string; at?: string }
  migration: { revision: number; running: boolean; stage: string; outcome: string; changed: number }
}

export type HostCheckSummary = {
  hostId: number
  hostName: string
  checkedAt: string
  current: boolean
  backupHost: boolean
  ready: Record<string, boolean>
  missing: number
}

/** Upgrade and migration results that need the operator before anything else. */
export const failedUpgradeStates = ['recovery_required', 'rollback_failed', 'unknown'] as const
export const failedMigrationOutcomes = ['interrupted', 'check-source', 'check-destination', 'check-writers', 'check-dns'] as const

function parseOperations(value: unknown): OperationsSummary | undefined {
  if (!isRecord(value) || typeof value.running !== 'boolean' || !isRecord(value.upgrade) || !isRecord(value.migration)) return undefined
  const u = value.upgrade
  const m = value.migration
  const word = (v: unknown) => typeof v === 'string' && /^[a-z_-]{0,40}$/.test(v) ? v : ''
  return {
    running: value.running,
    upgrade: {
      state: word(u.state),
      host: typeof u.host === 'string' && u.host.length <= 64 ? u.host : undefined,
      target: typeof u.target === 'string' && u.target.length <= 64 ? u.target : undefined,
      at: isValidDateStamp(u.at) ? u.at : undefined,
    },
    migration: {
      revision: Number.isSafeInteger(m.revision) ? m.revision as number : 0,
      running: m.running === true,
      stage: typeof m.stage === 'string' && m.stage.length <= 160 ? m.stage : '',
      outcome: word(m.outcome),
      changed: Number.isSafeInteger(m.changed) ? m.changed as number : 0,
    },
  }
}

function parseHostCheckSummary(value: unknown): HostCheckSummary | undefined {
  if (!isRecord(value) || !Number.isSafeInteger(value.hostId) || typeof value.hostName !== 'string' ||
    !isValidDateStamp(value.checkedAt) || !isRecord(value.ready)) return undefined
  const ready: Record<string, boolean> = {}
  for (const [key, flag] of Object.entries(value.ready)) {
    if (/^[a-zA-Z]{1,32}$/.test(key) && typeof flag === 'boolean') ready[key] = flag
  }
  return {
    hostId: value.hostId as number, hostName: value.hostName.slice(0, 64), checkedAt: value.checkedAt,
    current: value.current === true, backupHost: value.backupHost === true, ready,
    missing: Number.isSafeInteger(value.missing) ? value.missing as number : 0,
  }
}

function parseHealthArchive(value: unknown): HealthArchiveSummary | undefined {
  if (value === undefined) return undefined
  if (!isRecord(value) || typeof value.id !== 'string') throw new Error('Invalid health archive summary')
  return {
    id: value.id,
    finishedAt: typeof value.finishedAt === 'string' ? value.finishedAt : undefined,
    ageHours: typeof value.ageHours === 'number' ? value.ageHours : undefined,
    protected: value.protected === true,
  }
}

export async function readHealth(signal?: AbortSignal): Promise<HealthSummary> {
  const raw = await requestJson('/api/v1/health', { signal, fallbackError: 'Could not read recovery readiness.' })
  if (!isRecord(raw) || typeof raw.ok !== 'boolean' || typeof raw.scheduleEnabled !== 'boolean' ||
    typeof raw.vaultConfigured !== 'boolean' || !isRecord(raw.rescueWorker) || !isRecord(raw.notifications)) {
    throw new Error('Invalid health status response')
  }
  const outcome = raw.notifications.outcome
  if (outcome !== 'off' && outcome !== 'none' && outcome !== 'unconfirmed' && outcome !== 'delivered') {
    throw new Error('Invalid notification outcome')
  }
  return {
    ok: raw.ok,
    readOnly: raw.readOnly === true,
    newestSealed: parseHealthArchive(raw.newestSealed),
    newestVerified: parseHealthArchive(raw.newestVerified),
    backupStale: raw.backupStale === true,
    freshnessHours: typeof raw.freshnessHours === 'number' ? raw.freshnessHours : undefined,
    scheduleEnabled: raw.scheduleEnabled,
    schedulePaused: raw.schedulePaused === true,
    scheduleTimezone: typeof raw.scheduleTimezone === 'string' ? raw.scheduleTimezone : undefined,
    nextScheduledUtc: typeof raw.nextScheduledUtc === 'string' ? raw.nextScheduledUtc : undefined,
    lastSkipReason: typeof raw.lastSkipReason === 'string' ? raw.lastSkipReason : undefined,
    vaultConfigured: raw.vaultConfigured,
    vaultReachable: raw.vaultReachable === true,
    rescueWorker: {
      enrolled: raw.rescueWorker.enrolled === true,
      healthy: raw.rescueWorker.healthy === true,
      updatedAt: typeof raw.rescueWorker.updatedAt === 'string' ? raw.rescueWorker.updatedAt : undefined,
      profile: typeof raw.rescueWorker.profile === 'string' ? raw.rescueWorker.profile : undefined,
    },
    notifications: {
      outcome,
      event: typeof raw.notifications.event === 'string' ? raw.notifications.event : undefined,
      eventAt: typeof raw.notifications.eventAt === 'string' ? raw.notifications.eventAt : undefined,
      pending: typeof raw.notifications.pending === 'number' ? raw.notifications.pending : undefined,
    },
    operations: parseOperations(raw.operations),
    hostChecks: Array.isArray(raw.hostChecks) ? raw.hostChecks.slice(0, 64).map(parseHostCheckSummary)
      .filter((c): c is HostCheckSummary => c !== undefined) : [],
  }
}

export type NotificationAttempt = {
  eventId: number
  action: string
  occurredAt: string
  attempts: number
  status: 'pending' | 'inflight' | 'delivered' | 'failed'
  nextAttemptAt?: string
}

function parseNotificationAttempt(value: unknown): NotificationAttempt | undefined {
  if (!isRecord(value) ||
    typeof value.eventId !== 'number' || !Number.isSafeInteger(value.eventId) || value.eventId <= 0 ||
    typeof value.action !== 'string' || !/^[a-z_]{1,64}$/.test(value.action) ||
    !isValidDateStamp(value.occurredAt) ||
    typeof value.attempts !== 'number' || !Number.isSafeInteger(value.attempts) || value.attempts < 0 ||
    (value.status !== 'pending' && value.status !== 'inflight' && value.status !== 'delivered' && value.status !== 'failed')) return undefined
  return {
    eventId: value.eventId, action: value.action, occurredAt: value.occurredAt, attempts: value.attempts, status: value.status,
    nextAttemptAt: isValidDateStamp(value.nextAttemptAt) ? value.nextAttemptAt : undefined,
  }
}

export type NotificationStatus = {
  outcome: 'off' | 'none' | 'unconfirmed' | 'delivered'
  event?: string
  eventAt?: string
  pending?: number
  recentAttempts?: NotificationAttempt[]
}

export async function readNotificationStatus(signal?: AbortSignal): Promise<NotificationStatus> {
  const raw = await requestJson('/api/v1/notification-status', {
    signal, fallbackError: 'Could not read notification delivery status.',
  })
  if (!isRecord(raw) ||
    (raw.outcome !== 'off' && raw.outcome !== 'none' && raw.outcome !== 'unconfirmed' && raw.outcome !== 'delivered')) {
    throw new Error('Invalid notification delivery status')
  }
  return {
    outcome: raw.outcome,
    recentAttempts: Array.isArray(raw.recentAttempts) ? raw.recentAttempts.slice(0, 10)
      .map(parseNotificationAttempt).filter((entry): entry is NotificationAttempt => entry !== undefined) : undefined,
    event: typeof raw.event === 'string' && /^[a-z_]{1,64}$/.test(raw.event) ? raw.event : undefined,
    eventAt: isValidDateStamp(raw.eventAt) ? raw.eventAt : undefined,
    pending: typeof raw.pending === 'number' && Number.isSafeInteger(raw.pending) && raw.pending >= 0
      ? raw.pending : undefined,
  }
}

export async function triggerNotificationTest(): Promise<'off' | 'unconfirmed' | 'delivered'> {
  const raw = await requestJson('/api/v1/notification-test', { method: 'POST', fallbackError: 'Notification test failed.' })
  if (!isRecord(raw) ||
    (raw.outcome !== 'off' && raw.outcome !== 'unconfirmed' && raw.outcome !== 'delivered')) {
    throw new Error('Could not confirm whether the test reached the receiver.')
  }
  return raw.outcome
}
