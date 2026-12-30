import { ApiError, isRecord, parseProblem } from './api'
import { apiFetch } from './auth'

export type HostRole = 'source' | 'destination' | 'either'
export type Provider = 'cloudflare' | 'porkbun' | 'manual'

export type HostValues = {
  name: string
  role: HostRole
  ip: string
  sshPort: number
  sshUser: string
  hostKeyFingerprint: string
  credentialRef: string
  /** Pangolin's folder on this VPS. Empty means /opt/pangolin. */
  stackPath?: string
}
export type RecordType = 'A' | 'AAAA'
export type DomainValues = { name: string; provider: Provider; zoneId: string; hostId: number; recordType: RecordType; expectedIp: string }
type ObservationStatus = 'match' | 'different' | 'multiple' | 'not_found'
export type DNSObservation = { status: ObservationStatus; expectedIp: string; answers: string[]; observedAt: string }
export type ProviderObservation = { status: ObservationStatus; proxied: boolean; providerWarning: boolean; observedAt: string }
export type PersistedObservation = {
  kind: string
  targetId: number
  observedAt: string
  fingerprint: string
  status: string
  summary?: string
  fresh: boolean
}

export function observationRecent(stamp: string, now: number): boolean {
  const age = now - Date.parse(stamp)
  return age >= -5000 && age < 5 * 60 * 1000
}

function timestamp(value: unknown): value is string {
  return typeof value === 'string' && Number.isFinite(Date.parse(value))
}

function observationStatus(value: unknown): value is ObservationStatus {
  return value === 'match' || value === 'different' || value === 'multiple' || value === 'not_found'
}
export type PortState = 'listener_seen' | 'no_listener_seen' | 'unknown_forwarding'
export type HostPreflightPort = { protocol: 'tcp' | 'udp'; port: number; busy: boolean; state?: PortState }
export type HostPreflight = { version: 1; project: string; freeBytes: number; observedAt: string; ports: HostPreflightPort[] }
export type Host = HostValues & { id: number; revision?: number }
export type Domain = DomainValues & { id: number; revision?: number; hostIpMismatch?: boolean }
export type Inventory = {
  hosts: Host[]
  domains: Domain[]
  credentialRefs: string[]
  hostObservations?: PersistedObservation[]
  domainObservations?: PersistedObservation[]
  // localHost is Docker's address for the machine running the dashboard, when
  // Docker provides one.
  localHost?: string
  // serviceIpv4 maps host IDs to the public IPv4 a move would use for that
  // host. A host without one cannot be moved natively.
  serviceIpv4?: Record<number, string>
  // mountedKeyHosts lists the hosts whose mounted SSH key the controller will
  // use: each names a key reference and still matches that enrollment. A
  // saved reference alone is not enough once the enrollment has changed.
  mountedKeyHosts: number[]
}

// usesMountedKey says whether the controller will use the mounted key for
// host, so the dashboard can skip asking for an uploaded one.
export function usesMountedKey(inventory: Pick<Inventory, 'mountedKeyHosts'> | undefined, host: Host | undefined): boolean {
  return !!host && !!inventory?.mountedKeyHosts.includes(host.id)
}

export class InventoryError extends ApiError {
  constructor(message: string, status: number) { super(message, status) }
}

const record = isRecord

function positiveId(value: unknown): value is number {
  return typeof value === 'number' && Number.isSafeInteger(value) && value > 0
}
function isHost(value: unknown): value is Host {
  return isRecord(value) && positiveId(value.id) && typeof value.name === 'string' &&
    (value.role === 'source' || value.role === 'destination' || value.role === 'either') &&
    typeof value.ip === 'string' && positiveId(value.sshPort) && value.sshPort <= 65535 &&
    typeof value.sshUser === 'string' && typeof value.hostKeyFingerprint === 'string' &&
    typeof value.credentialRef === 'string' &&
    (value.stackPath === undefined || typeof value.stackPath === 'string') &&
    (value.revision === undefined || positiveId(value.revision))
}
function isDomain(value: unknown): value is Domain {
  return isRecord(value) && positiveId(value.id) && typeof value.name === 'string' &&
    (value.provider === 'cloudflare' || value.provider === 'porkbun' || value.provider === 'manual') &&
    typeof value.zoneId === 'string' && positiveId(value.hostId) &&
    (value.recordType === 'A' || value.recordType === 'AAAA') && typeof value.expectedIp === 'string' &&
    (value.revision === undefined || positiveId(value.revision)) &&
    (value.hostIpMismatch === undefined || typeof value.hostIpMismatch === 'boolean')
}
function isPersistedObservation(value: unknown): value is PersistedObservation {
  return isRecord(value) && typeof value.kind === 'string' && positiveId(value.targetId) &&
    typeof value.observedAt === 'string' && typeof value.fingerprint === 'string' &&
    typeof value.status === 'string' && typeof value.fresh === 'boolean' &&
    (value.summary === undefined || typeof value.summary === 'string')
}

async function api(
  resource: 'hosts' | 'domains' | 'rehearsal-draft', method: 'GET' | 'POST' | 'PUT' | 'DELETE',
  id?: number,
  body?: (HostValues & { expectedRevision?: number }) | (DomainValues & { expectedRevision?: number }) | RehearsalSelection | { revision: number } | (Omit<RehearsalRecoveryReference, 'profile'> & { revision: number }),
  signal?: AbortSignal,
  operation?: 'check' | 'preflight' | 'provider-check' | 'recovery-reference',
  query?: string,
): Promise<Response> {
  const timeout = AbortSignal.timeout(operation === 'preflight' || operation === 'recovery-reference' ? 16000 : 8000)
  const response = await apiFetch('/api/v1/' + resource + (id === undefined ? '' : '/' + id) + (operation ? '/' + operation : '') + (query ?? ''), {
    method, credentials: 'same-origin', cache: 'no-store',
    headers: body === undefined ? { Accept: 'application/json' } : { Accept: 'application/json', 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
    signal: signal ? AbortSignal.any([signal, timeout]) : timeout,
  })
  if (!response.ok) {
    const failure = await parseProblem(response, 'The controller rejected the request.')
    throw new InventoryError(failure.message, response.status)
  }
  return response
}

export async function readInventory(signal: AbortSignal): Promise<Inventory> {
  const [hostsReply, domainsReply] = await Promise.all([
    api('hosts', 'GET', undefined, undefined, signal), api('domains', 'GET', undefined, undefined, signal),
  ])
  const hosts: unknown = await hostsReply.json()
  const domains: unknown = await domainsReply.json()
  if (!isRecord(hosts) || !Array.isArray(hosts.hosts) || !hosts.hosts.every(isHost) ||
      !Array.isArray(hosts.credentialRefs) ||
      !hosts.credentialRefs.every((value: unknown): value is string => typeof value === 'string') ||
      !isRecord(domains) || !Array.isArray(domains.domains) || !domains.domains.every(isDomain)) {
    throw new Error('Invalid host or domain inventory response')
  }
  const hostObservations = Array.isArray(hosts.observations) ? hosts.observations.filter(isPersistedObservation) : undefined
  const domainObservations = Array.isArray(domains.observations) ? domains.observations.filter(isPersistedObservation) : undefined
  return {
    hosts: hosts.hosts,
    domains: domains.domains,
    credentialRefs: hosts.credentialRefs,
    hostObservations,
    domainObservations,
    ...(typeof hosts.localHost === 'string' && literalAddress(hosts.localHost) ? { localHost: hosts.localHost } : {}),
    serviceIpv4: serviceAddresses(hosts.serviceIpv4),
    mountedKeyHosts: Array.isArray(hosts.mountedKeyHosts) ? hosts.mountedKeyHosts.filter(positiveId) : [],
  }
}

function serviceAddresses(value: unknown): Record<number, string> {
  const out: Record<number, string> = {}
  if (!isRecord(value)) return out
  for (const [id, ip] of Object.entries(value)) {
    const n = Number(id)
    if (positiveId(n) && typeof ip === 'string' && /^\d{1,3}(?:\.\d{1,3}){3}$/.test(ip)) out[n] = ip
  }
  return out
}

// addressProblem explains why a value isn't a usable IP address, in words a
// first-time user can act on.
export function addressProblem(value: string, local: boolean): string | undefined {
  const lower = value.trim().toLowerCase()
  if (lower === 'localhost' || lower.startsWith('127.') || lower === '::1' || lower === 'host.docker.internal') {
    return local ? 'localhost points at the dashboard’s own container. Enter this machine’s network IP address instead, such as 192.168.1.20.'
      : 'localhost points at the dashboard’s own container, not at this machine. If Pangolin runs here, choose This machine above.'
  }
  if (literalAddress(value)) return undefined
  if (!lower) return local ? 'Enter this machine’s IP address.' : 'Enter your VPS’s public IP address.'
  if (/[a-z]/.test(lower.replace(/^\[|\]$/g, '')) && !lower.includes(':')) {
    return 'Enter the IP address, not a name. On the server, run curl -4 ifconfig.me, or look it up in your provider’s control panel.'
  }
  return 'Enter only the IP address, such as 203.0.113.10, without a port or brackets.'
}

export async function storeHost(values: HostValues & { expectedRevision?: number }, id?: number) {
  await api('hosts', id === undefined ? 'POST' : 'PUT', id, values)
}
export async function storeDomain(values: DomainValues & { expectedRevision?: number }, id?: number) {
  await api('domains', id === undefined ? 'POST' : 'PUT', id, values)
}
export async function removeInventory(kind: 'hosts' | 'domains', id: number, revision?: number) {
  const query = revision && revision > 0 ? `?revision=${revision}` : ''
  await api(kind, 'DELETE', id, undefined, undefined, undefined, query)
}

export async function exportInventoryJson(signal?: AbortSignal): Promise<{ filename: string; text: string }> {
  const timeout = AbortSignal.timeout(8000)
  const response = await apiFetch('/api/v1/export-inventory', {
    method: 'GET',
    credentials: 'same-origin',
    cache: 'no-store',
    headers: { Accept: 'application/json' },
    signal: signal ? AbortSignal.any([signal, timeout]) : timeout,
  })
  if (!response.ok) {
    const failure = await parseProblem(response, 'Could not export hosts and DNS inventory.')
    throw new InventoryError(failure.message, response.status)
  }
  const disposition = response.headers.get('Content-Disposition') ?? ''
  const match = /filename="?([A-Za-z0-9._-]+)"?/i.exec(disposition)
  return {
    filename: match?.[1] ?? 'pabu-inventory.json',
    text: await response.text(),
  }
}

export function literalAddress(value: string) {
  if (!value.includes(':')) {
    const parts = value.split('.')
    return parts.length === 4 && parts.every(part => /^(0|[1-9][0-9]{0,2})$/.test(part) && Number(part) <= 255)
  }
  if (!/^[0-9a-f:.]+$/i.test(value)) return false
  try { return new URL('http://[' + value + ']/').hostname.startsWith('[') } catch { return false }
}

export function exactDomain(value: string) {
  return value.length <= 253 && !literalAddress(value) && value.includes('.') &&
    value.split('.').every(label => /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(label))
}

export async function observeDNS(id: number): Promise<DNSObservation> {
  const response = await api('domains', 'POST', id, undefined, undefined, 'check')
  const data: unknown = await response.json()
  if (!record(data) || !observationStatus(data.status) ||
      typeof data.expectedIp !== 'string' || !timestamp(data.observedAt) || !Array.isArray(data.answers) ||
      !data.answers.every((answer: unknown) => typeof answer === 'string')) {
    throw new Error('Invalid controller DNS observation')
  }
  return { status: data.status, expectedIp: data.expectedIp, answers: data.answers, observedAt: data.observedAt }
}
export async function observeHost(id: number): Promise<HostPreflight> {
  const response = await api('hosts', 'POST', id, undefined, undefined, 'preflight')
  const data: unknown = await response.json()
  return parseHostPreflight(data)
}

function parseHostPreflight(data: unknown): HostPreflight {
  if (!record(data) || data.version !== 1 || typeof data.project !== 'string' || !timestamp(data.observedAt) ||
      typeof data.freeBytes !== 'number' || !Number.isSafeInteger(data.freeBytes) || data.freeBytes < 0 ||
      !Array.isArray(data.ports) || !data.ports.every((port: unknown) => record(port) &&
        (port.protocol === 'tcp' || port.protocol === 'udp') && positiveId(port.port) && port.port <= 65535 && typeof port.busy === 'boolean')) {
    throw new Error('Invalid host preflight result')
  }
  return { version: 1, project: data.project, freeBytes: data.freeBytes, observedAt: data.observedAt, ports: data.ports }
}

export async function observeProvider(id: number): Promise<ProviderObservation> {
  const response = await api('domains', 'POST', id, undefined, undefined, 'provider-check')
  const data: unknown = await response.json()
  if (!record(data) || !observationStatus(data.status) || !timestamp(data.observedAt) ||
      (data.proxied !== undefined && typeof data.proxied !== 'boolean') ||
      (data.providerWarning !== undefined && typeof data.providerWarning !== 'boolean')) {
    throw new Error('Invalid provider record observation')
  }
  return { status: data.status, proxied: data.proxied === true, providerWarning: data.providerWarning === true, observedAt: data.observedAt }
}

type RehearsalPeer = { id: number; name: string; ip: string }
type RehearsalRecord = { id: number; name: string; recordType: RecordType; provider: Provider; sourceIp: string; destinationIp?: string }
export type RehearsalSelection = { expectedRevision: number; sourceId: number; destinationId: number; domainIds: number[]; destinationIpv4: string; moveMode?: 'automatic' | 'assisted' | 'manual' }
export type RehearsalRecoveryReference = {
  backupId: string; ciphertextSha256: string; stageJobId: string; stageReviewSha256: string; profile: string; completedAt: number
}
function isRehearsalRecoveryReference(value: unknown): value is RehearsalRecoveryReference {
  const id = /^[a-z0-9][a-z0-9_-]{0,62}$/
  const digest = /^[0-9a-f]{64}$/
  return record(value) && typeof value.backupId === 'string' && id.test(value.backupId) &&
    typeof value.stageJobId === 'string' && id.test(value.stageJobId) &&
    typeof value.ciphertextSha256 === 'string' && digest.test(value.ciphertextSha256) &&
    typeof value.stageReviewSha256 === 'string' && digest.test(value.stageReviewSha256) &&
    typeof value.profile === 'string' && value.profile.length <= 80 && positiveId(value.completedAt) && value.completedAt < 8.64e12
}
export type RehearsalDraft = {
  recoveryReference?: RehearsalRecoveryReference
  revision: number; savedAt: string; stale: boolean; source: RehearsalPeer; destination: RehearsalPeer
  selection: Omit<RehearsalSelection, 'expectedRevision' | 'destinationIpv4'> & { destinationIpv4?: string }; records: RehearsalRecord[]; blockers: string[]
}

function rehearsalPeer(v: unknown): v is RehearsalPeer {
  return record(v) && positiveId(v.id) && typeof v.name === 'string' && typeof v.ip === 'string'
}

function rehearsalRecord(v: unknown): v is RehearsalRecord {
  return record(v) && positiveId(v.id) && typeof v.name === 'string' &&
    (v.recordType === 'A' || v.recordType === 'AAAA') &&
    (v.provider === 'cloudflare' || v.provider === 'porkbun' || v.provider === 'manual') &&
    typeof v.sourceIp === 'string' && (v.destinationIp === undefined || typeof v.destinationIp === 'string')
}

function isRehearsalDraft(v: unknown): v is RehearsalDraft {
  return record(v) && positiveId(v.revision) && typeof v.savedAt === 'string' && typeof v.stale === 'boolean' &&
    rehearsalPeer(v.source) && rehearsalPeer(v.destination) &&
    (v.recoveryReference === undefined || isRehearsalRecoveryReference(v.recoveryReference)) &&
    record(v.selection) && positiveId(v.selection.sourceId) && positiveId(v.selection.destinationId) &&
    (v.selection.destinationIpv4 === undefined || typeof v.selection.destinationIpv4 === 'string') &&
    (v.selection.moveMode === undefined || v.selection.moveMode === 'automatic' || v.selection.moveMode === 'assisted' || v.selection.moveMode === 'manual') &&
    Array.isArray(v.selection.domainIds) && v.selection.domainIds.length <= 256 && v.selection.domainIds.every(positiveId) &&
    Array.isArray(v.records) && v.records.length <= 256 && v.records.every(rehearsalRecord) &&
    Array.isArray(v.blockers) && v.blockers.length <= 16 && v.blockers.every((b: unknown) => typeof b === 'string')
}

export async function readRehearsal(signal: AbortSignal): Promise<RehearsalDraft | null> {
  return (await readRehearsalWithModes(signal)).draft
}

export type MoveModeName = 'automatic' | 'assisted' | 'manual'

// readRehearsalWithModes also returns the move modes this controller offers.
// An older controller that lists none offers only automatic moves.
export async function readRehearsalWithModes(signal: AbortSignal): Promise<{ draft: RehearsalDraft | null; modes: MoveModeName[] }> {
  const data: unknown = await (await api('rehearsal-draft', 'GET', undefined, undefined, signal)).json()
  if (!record(data) || (data.draft !== null && !isRehearsalDraft(data.draft))) throw new Error('Invalid rehearsal draft')
  const listed = Array.isArray(data.moveModes) ? data.moveModes.filter((m: unknown): m is MoveModeName =>
    m === 'automatic' || m === 'assisted' || m === 'manual') : []
  return { draft: data.draft, modes: listed.length ? [...new Set(listed)] : ['automatic'] }
}

export async function saveRehearsal(selection: RehearsalSelection): Promise<RehearsalDraft> {
  const data: unknown = await (await api('rehearsal-draft', 'PUT', undefined, selection)).json()
  if (!record(data) || !isRehearsalDraft(data.draft)) throw new Error('Invalid rehearsal draft')
  return data.draft
}

export async function observeRehearsalHosts(revision: number, signal: AbortSignal) {
  const response = await api('rehearsal-draft', 'POST', undefined, { revision }, signal, 'preflight')
  const data: unknown = await response.json()
  if (!record(data) || data.revision !== revision) throw new Error('The controller returned a different draft revision.')
  return { source: parseHostPreflight(data.source), destination: parseHostPreflight(data.destination) }
}


export async function attachRehearsalRecovery(revision: number, reference: RehearsalRecoveryReference, signal: AbortSignal) {
  const { backupId, ciphertextSha256, stageJobId, stageReviewSha256, completedAt } = reference
  await api('rehearsal-draft', 'POST', undefined, { revision, backupId, ciphertextSha256, stageJobId, stageReviewSha256, completedAt }, signal, 'recovery-reference')
}
