export type ArchiveAttempt = {
  status: 'reserved' | 'sealed' | 'unconfirmed'
  startedAt: string
  finishedAt?: string
  ciphertextSHA256?: string
}

export type RetentionHold = 'protected' | 'unconfirmed' | 'unscoped' | 'recent' | 'needs-recovery-proof'

export const crowdSecRecoveryProfile = 'pabu-isolated-https-gerbil-newt-crowdsec-v1'
export const transportRecoveryProfile = 'pabu-isolated-https-gerbil-newt-no-crowdsec-v1'
export type RecoveryProfile = typeof crowdSecRecoveryProfile | typeof transportRecoveryProfile

export type ArchiveHistoryEntry = ArchiveAttempt & { stageId: string; protected?: boolean; retention?: RetentionHold; recoveryVerifiedAt?: string; recoveryVerifiedStageJob?: string; recoveryVerifiedStageReview?: string; recoveryEvidenceAvailable?: boolean; recoveryProfile?: RecoveryProfile; quarantined?: boolean; encryptedExportAvailable?: boolean; offlineRescueAvailable?: boolean; rescueStageAvailable?: boolean }

export type StageArchive = ({ enabled: false; attempt: null; history: ArchiveHistoryEntry[] } |
  { enabled: true; history: ArchiveHistoryEntry[]; source: 'staged' | 'pangolin-sqlite' | 'pangolin-bundle'; stageId: string; archiveName: string; attempt: ArchiveAttempt | null }) & { retentionKeep?: number; retentionReviewAvailable?: boolean; retentionQuarantineAvailable?: boolean }

function object(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

const stagePattern = /^[a-z0-9][a-z0-9_-]{0,62}$/

function validDate(value: unknown): value is string {
  return typeof value === 'string' && value.length <= 35 && Number.isFinite(Date.parse(value))
}

function isHistoryEntry(value: unknown): value is ArchiveHistoryEntry {
  return object(value) && typeof value.stageId === 'string' && stagePattern.test(value.stageId) &&
    (value.protected === undefined || typeof value.protected === 'boolean') &&
    (value.retention === undefined || value.retention === 'protected' || value.retention === 'unconfirmed' ||
      value.retention === 'unscoped' || value.retention === 'recent' || value.retention === 'needs-recovery-proof') &&
    (value.quarantined === undefined || (value.quarantined === true && value.status === 'sealed' &&
      typeof value.ciphertextSHA256 === 'string')) &&
    (value.encryptedExportAvailable === undefined || (value.encryptedExportAvailable === true && value.status === 'sealed' &&
      typeof value.ciphertextSHA256 === 'string' && value.quarantined !== true)) &&
    (value.offlineRescueAvailable === undefined || (value.offlineRescueAvailable === true && value.status === 'sealed' &&
      typeof value.ciphertextSHA256 === 'string' && value.quarantined !== true)) &&
    (value.rescueStageAvailable === undefined || (value.rescueStageAvailable === true && value.offlineRescueAvailable === true)) &&
    (value.recoveryProfile === undefined || ((value.recoveryProfile === crowdSecRecoveryProfile ||
      value.recoveryProfile === transportRecoveryProfile) && value.recoveryEvidenceAvailable === true)) &&
    (value.recoveryEvidenceAvailable === undefined || (value.recoveryEvidenceAvailable === true &&
      value.status === 'sealed' && typeof value.ciphertextSHA256 === 'string')) &&
    ((value.recoveryVerifiedStageJob === undefined && value.recoveryVerifiedStageReview === undefined) ||
      (typeof value.recoveryVerifiedStageJob === 'string' && stagePattern.test(value.recoveryVerifiedStageJob) &&
       typeof value.recoveryVerifiedStageReview === 'string' && /^[0-9a-f]{64}$/.test(value.recoveryVerifiedStageReview) && validDate(value.recoveryVerifiedAt))) &&
    (value.recoveryVerifiedAt === undefined || (validDate(value.recoveryVerifiedAt) &&
      value.status === 'sealed' && typeof value.ciphertextSHA256 === 'string')) &&
    (value.protected !== true || (value.status === 'sealed' && typeof value.ciphertextSHA256 === 'string')) && attempt(value)
}

function attempt(value: unknown): value is ArchiveAttempt {
  return object(value) && (value.status === 'reserved' || value.status === 'sealed' || value.status === 'unconfirmed') &&
    validDate(value.startedAt) && (value.status === 'reserved' ? value.finishedAt === undefined : validDate(value.finishedAt)) &&
    (value.ciphertextSHA256 === undefined || (value.status === 'sealed' && typeof value.ciphertextSHA256 === 'string' && /^[0-9a-f]{64}$/.test(value.ciphertextSHA256)))
}

export async function fetchStageArchive(method: 'GET' | 'POST', abort?: AbortSignal): Promise<StageArchive> {
  const timeout = AbortSignal.timeout(method === 'POST' ? 16000 : 8000)
  const response = await fetch('/api/v1/staged-archive', {
    method, credentials: 'same-origin', cache: 'no-store',
    headers: { Accept: 'application/json' }, signal: abort ? AbortSignal.any([abort, timeout]) : timeout,
  })
  return readStageArchiveResponse(response)
}

export async function setArchiveProtection(entry: ArchiveHistoryEntry, protect: boolean): Promise<StageArchive> {
  const response = await fetch(`/api/v1/staged-archives/${encodeURIComponent(entry.stageId)}/protection`, {
    method: 'PUT', credentials: 'same-origin', cache: 'no-store',
    headers: { Accept: 'application/json', 'Content-Type': 'application/json' },
    body: JSON.stringify({ ciphertextSHA256: entry.ciphertextSHA256, protect }),
    signal: AbortSignal.timeout(8000),
  })
  return readStageArchiveResponse(response)
}

async function readStageArchiveResponse(response: Response): Promise<StageArchive> {
  const json: unknown = await response.json().catch(() => null)
  if (!response.ok) throw new Error(object(json) && typeof json.error === 'string' && json.error.length <= 240 ? json.error : 'The controller did not confirm the request.')
  if (!object(json)) throw new Error('The controller returned an invalid archive status.')
  const history = json.history ?? []
  if (!Array.isArray(history) || history.length > 30 || !history.every(isHistoryEntry)) throw new Error('The controller returned invalid backup history.')
  const retentionKeep = json.retentionKeep
  const retentionReviewAvailable = json.retentionReviewAvailable
  const retentionQuarantineAvailable = json.retentionQuarantineAvailable
  if (retentionQuarantineAvailable !== undefined && typeof retentionQuarantineAvailable !== 'boolean') throw new Error('Invalid retention quarantine status.')
  if (retentionReviewAvailable !== undefined && typeof retentionReviewAvailable !== 'boolean') throw new Error('Invalid retention review status.')
  if (retentionKeep !== undefined && (typeof retentionKeep !== 'number' || !Number.isInteger(retentionKeep) || retentionKeep < 1 || retentionKeep > 30)) {
    throw new Error('The controller returned an invalid retention preview.')
  }
  if (json.enabled === false && json.attempt === null) return { enabled: false, attempt: null, history, retentionKeep }
  if (json.enabled === true && typeof json.stageId === 'string' &&
    stagePattern.test(json.stageId) && json.archiveName === json.stageId + '.age' &&
    (json.attempt === null || attempt(json.attempt))) {
    if (json.source !== undefined && json.source !== 'staged' && json.source !== 'pangolin-sqlite' && json.source !== 'pangolin-bundle') throw new Error('The controller returned an invalid backup source.')
    return { enabled: true, source: json.source ?? 'staged', history, retentionKeep, retentionReviewAvailable, retentionQuarantineAvailable, stageId: json.stageId, archiveName: json.archiveName, attempt: json.attempt }
  }
  throw new Error('The controller returned an invalid archive status.')
}

export type StoredCopyStatus = 'matches' | 'changed' | 'missing' | 'unavailable'

export async function checkStoredCopy(entry: ArchiveHistoryEntry): Promise<StoredCopyStatus> {
  const response = await fetch(`/api/v1/staged-archives/${encodeURIComponent(entry.stageId)}/check-copy`, {
    method: 'POST', credentials: 'same-origin', cache: 'no-store',
    headers: { Accept: 'application/json', 'Content-Type': 'application/json' },
    body: JSON.stringify({ ciphertextSHA256: entry.ciphertextSHA256 }),
    signal: AbortSignal.timeout(10_000),
  })
  const json: unknown = await response.json().catch(() => null)
  if (response.ok && object(json) && validDate(json.checkedAt) &&
    (json.status === 'matches' || json.status === 'changed' || json.status === 'missing' || json.status === 'unavailable')) {
    return json.status
  }
  throw new Error(object(json) && typeof json.error === 'string' && json.error.length <= 240 ? json.error : 'Could not check the stored copy.')
}

export async function relocateRetentionArchive(id: string, digest: string, plan?: string): Promise<StageArchive> {
  const action = plan ? 'quarantine' : 'return-from-quarantine'
  const response = await fetch(`/api/v1/staged-archives/${encodeURIComponent(id)}/${action}`, {
    method: 'POST', credentials: 'same-origin', cache: 'no-store',
    headers: { Accept: 'application/json', 'Content-Type': 'application/json' },
    body: JSON.stringify({ ciphertextSHA256: digest, confirmArchive: id + '.age', ...(plan && {planSHA256: plan}) }),
    signal: AbortSignal.timeout(15_000),
  })
  return readStageArchiveResponse(response)
}

export const archivePreflightReasons = {
  'status-unavailable': 'Could not read the archive history.',
  'attempt-exists': 'An attempt already exists for this stage. Refresh its recorded result.',
  'directory-unavailable': 'An enrolled source, stage, or private vault is no longer available.',
  'destination-exists': 'The archive filename already exists in the vault. Nothing will be overwritten.',
  'destination-unavailable': 'Could not check the destination filename.',
  'sqlite-unavailable': 'The enrolled SQLite file is missing, unsupported, or not ready to capture.',
  'stage-invalid': 'The prepared stage is empty, invalid, or over its limits. Ask the administrator to check the approved files.',
} as const

type PreflightReason = keyof typeof archivePreflightReasons
export type ArchivePreflight = {
  state: 'reviewed' | 'blocked'; stageId: string; source: Extract<StageArchive, { enabled: true }>['source'];
  preparedEntries?: number; preparedBytes: number; reason?: PreflightReason;
}

export async function fetchArchivePreflight(abort: AbortSignal): Promise<ArchivePreflight> {
  const response = await fetch('/api/v1/staged-archive/preflight', {
    signal: AbortSignal.any([abort, AbortSignal.timeout(8000)]),
    credentials: 'same-origin', cache: 'no-store', headers: { Accept: 'application/json' },
  })
  const value: unknown = response.ok ? await response.json() : null
  if (!object(value) || (value.state !== 'reviewed' && value.state !== 'blocked') ||
    typeof value.stageId !== 'string' || !stagePattern.test(value.stageId) ||
    (value.source !== 'staged' && value.source !== 'pangolin-sqlite' && value.source !== 'pangolin-bundle') ||
    typeof value.preparedBytes !== 'number' || !Number.isInteger(value.preparedBytes) ||
    value.preparedBytes < 0 || value.preparedBytes > 64 * 1024 * 1024 ||
    (value.preparedEntries !== undefined && (typeof value.preparedEntries !== 'number' ||
      !Number.isInteger(value.preparedEntries) || value.preparedEntries < 1 || value.preparedEntries > 1000)) ||
    (value.state === 'blocked' && (typeof value.reason !== 'string' || !Object.hasOwn(archivePreflightReasons, value.reason))) ||
    (value.state === 'reviewed' && value.reason !== undefined)) throw new Error('Invalid backup review')
  return {
    state: value.state, stageId: value.stageId, source: value.source, preparedEntries: value.preparedEntries,
    preparedBytes: value.preparedBytes, reason: value.reason as PreflightReason | undefined,
  }
}

// The response is ciphertext only; the decryption identity is never needed here.
export async function downloadEncryptedBackup(entry: ArchiveHistoryEntry, signal: AbortSignal): Promise<void> {
  if (!entry.encryptedExportAvailable || !entry.ciphertextSHA256 || !globalThis.crypto?.subtle) {
    throw new Error('Use the private HTTPS controller to download an available encrypted backup.')
  }
  const response = await fetch(`/api/v1/staged-archives/${encodeURIComponent(entry.stageId)}/export`, {
    method: 'POST', credentials: 'same-origin', cache: 'no-store', redirect: 'error', mode: 'same-origin',
    headers: { 'Content-Type': 'application/json', Accept: 'application/octet-stream' },
    body: JSON.stringify({ ciphertextSHA256: entry.ciphertextSHA256 }),
    signal: AbortSignal.any([signal, AbortSignal.timeout(18000)]),
  })
  const maxBytes = 72 * 1024 * 1024
  const length = Number(response.headers.get('Content-Length'))
  if (!response.ok || response.headers.get('Content-Type') !== 'application/octet-stream' ||
    !Number.isSafeInteger(length) || length < 1 || length > maxBytes) {
    if (response.body) await response.body.cancel().catch(() => undefined)
    throw new Error('The controller could not verify the encrypted copy. Refresh backup history and try again.')
  }
  const data = await response.arrayBuffer()
  if (data.byteLength !== length || signal.aborted) throw new Error('The encrypted copy did not finish downloading.')
  const digest = Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', data)),
    byte => byte.toString(16).padStart(2, '0')).join('')
  if (digest !== entry.ciphertextSHA256 || signal.aborted) throw new Error('The encrypted copy did not match the recorded fingerprint.')
  const url = URL.createObjectURL(new Blob([data], { type: 'application/octet-stream' }))
  const link = document.createElement('a')
  link.href = url
  link.download = `${entry.stageId}.age`
  document.body.append(link)
  link.click()
  link.remove()
  setTimeout(() => URL.revokeObjectURL(url), 15000)
}
