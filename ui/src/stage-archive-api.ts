import { ApiError, isRecord, isValidDateStamp, isValidSha256, isValidStageId, parseProblem, requestJson } from './api'
import { apiFetch } from './auth'

export type ArchiveAttempt = {
  status: 'reserved' | 'sealed' | 'unconfirmed'
  substatus?: string
  startedAt: string
  finishedAt?: string
  reviewedAt?: string
  ciphertextSHA256?: string
  failure?: string
}

export type RetentionHold =
  | 'protected'
  | 'unconfirmed'
  | 'unscoped'
  | 'retired'
  | 'retired-scope'
  | 'recent'
  | 'needs-recovery-proof'

export const crowdSecRecoveryProfile = 'pabu-isolated-https-gerbil-newt-crowdsec-v1'
export const transportRecoveryProfile = 'pabu-isolated-https-gerbil-newt-no-crowdsec-v1'
export type RecoveryProfile = typeof crowdSecRecoveryProfile | typeof transportRecoveryProfile

export type ArchiveHistoryEntry = ArchiveAttempt & {
  stageId: string
  protected?: boolean
  retention?: RetentionHold
  recoveryVerifiedAt?: string
  recoveryVerifiedStageJob?: string
  recoveryVerifiedStageReview?: string
  recoveryEvidenceAvailable?: boolean
  recoveryProfile?: RecoveryProfile
  quarantined?: boolean
  quarantineFault?: boolean
  encryptedExportAvailable?: boolean
  offlineRescueAvailable?: boolean
  rescueStageAvailable?: boolean
}

export type StageArchive = ({ enabled: false; attempt: null; history: ArchiveHistoryEntry[] } | {
  enabled: true
  history: ArchiveHistoryEntry[]
  source: 'staged' | 'pangolin-sqlite' | 'pangolin-bundle' | 'pangolin-vps'
  stageId: string
  activeManualStageId?: string
  archiveName: string
  attempt: ArchiveAttempt | null
}) & {
  retentionKeep?: number
  retentionReviewAvailable?: boolean
  retentionQuarantineAvailable?: boolean
  quarantineDeleteAvailable?: boolean
  canAllocateNext?: boolean
  maxArchiveBytes?: number
}

function isRetentionHold(value: unknown): value is RetentionHold {
  return value === 'protected' || value === 'unconfirmed' || value === 'unscoped' ||
    value === 'retired' || value === 'retired-scope' || value === 'recent' || value === 'needs-recovery-proof'
}

function isHistoryEntry(value: unknown): value is ArchiveHistoryEntry {
  return isRecord(value) && isValidStageId(value.stageId) &&
    (value.protected === undefined || typeof value.protected === 'boolean') &&
    (value.retention === undefined || isRetentionHold(value.retention)) &&
    (value.quarantined === undefined || (value.quarantined === true && value.status === 'sealed' &&
      typeof value.ciphertextSHA256 === 'string')) &&
    (value.quarantineFault === undefined || typeof value.quarantineFault === 'boolean') &&
    (value.encryptedExportAvailable === undefined || (value.encryptedExportAvailable === true && value.status === 'sealed' &&
      typeof value.ciphertextSHA256 === 'string' && value.quarantined !== true)) &&
    (value.offlineRescueAvailable === undefined || (value.offlineRescueAvailable === true && value.status === 'sealed' &&
      typeof value.ciphertextSHA256 === 'string' && value.quarantined !== true)) &&
    (value.rescueStageAvailable === undefined || (value.rescueStageAvailable === true && value.offlineRescueAvailable === true)) &&
    (value.recoveryProfile === undefined || value.recoveryProfile === crowdSecRecoveryProfile ||
      value.recoveryProfile === transportRecoveryProfile) &&
    (value.recoveryEvidenceAvailable === undefined || (value.recoveryEvidenceAvailable === true &&
      value.status === 'sealed' && typeof value.ciphertextSHA256 === 'string')) &&
    ((value.recoveryVerifiedStageJob === undefined && value.recoveryVerifiedStageReview === undefined) ||
      (isValidStageId(value.recoveryVerifiedStageJob) &&
       isValidSha256(value.recoveryVerifiedStageReview) && isValidDateStamp(value.recoveryVerifiedAt))) &&
    (value.recoveryVerifiedAt === undefined || (isValidDateStamp(value.recoveryVerifiedAt) &&
      value.status === 'sealed' && typeof value.ciphertextSHA256 === 'string')) &&
    (value.protected !== true || (value.status === 'sealed' && typeof value.ciphertextSHA256 === 'string')) &&
    attempt(value)
}

function attempt(value: unknown): value is ArchiveAttempt {
  return isRecord(value) && (value.status === 'reserved' || value.status === 'sealed' || value.status === 'unconfirmed') &&
    isValidDateStamp(value.startedAt) &&
    (value.substatus === undefined || typeof value.substatus === 'string') &&
    (value.failure === undefined || (typeof value.failure === 'string' && value.status === 'unconfirmed')) &&
    (value.reviewedAt === undefined || isValidDateStamp(value.reviewedAt)) &&
    (value.status === 'reserved' ? value.finishedAt === undefined : isValidDateStamp(value.finishedAt)) &&
    (value.ciphertextSHA256 === undefined || (value.status === 'sealed' && isValidSha256(value.ciphertextSHA256)))
}

export async function fetchStageArchive(method: 'GET' | 'POST', abort?: AbortSignal): Promise<StageArchive> {
  const json = await requestJson('/api/v1/staged-archive', {
    method,
    signal: abort,
    timeoutMs: method === 'POST' ? 35_000 : 8000,
    fallbackError: 'The controller did not confirm the request.',
  })
  return parseStageArchiveResponse(json)
}

export async function allocateManualStage(): Promise<StageArchive> {
  const json = await requestJson('/api/v1/staged-archive/allocate', {
    method: 'POST',
    fallbackError: 'Could not prepare a new manual backup slot.',
  })
  return parseStageArchiveResponse(json)
}

export async function acknowledgeStageAttempt(id: string): Promise<StageArchive> {
  const json = await requestJson(`/api/v1/staged-archives/${encodeURIComponent(id)}/acknowledge`, {
    method: 'POST',
    fallbackError: 'Could not mark the unconfirmed attempt reviewed.',
  })
  return parseStageArchiveResponse(json)
}

export async function setArchiveProtection(entry: ArchiveHistoryEntry, protect: boolean): Promise<StageArchive> {
  const json = await requestJson(`/api/v1/staged-archives/${encodeURIComponent(entry.stageId)}/protection`, {
    method: 'PUT',
    body: { ciphertextSHA256: entry.ciphertextSHA256, protect },
    fallbackError: 'Could not update archive protection.',
  })
  return parseStageArchiveResponse(json)
}

export function parseStageArchiveResponse(json: unknown): StageArchive {
  if (!isRecord(json)) throw new Error('The controller returned an invalid archive status.')
  const history = json.history ?? []
  if (!Array.isArray(history) || history.length > 500 || !history.every(isHistoryEntry)) {
    throw new Error('The controller returned invalid backup history.')
  }
  const retentionKeep = json.retentionKeep
  const retentionReviewAvailable = json.retentionReviewAvailable
  const retentionQuarantineAvailable = json.retentionQuarantineAvailable
  const quarantineDeleteAvailable = json.quarantineDeleteAvailable
  const canAllocateNext = json.canAllocateNext
  const maxArchiveBytes = json.maxArchiveBytes
  if (retentionQuarantineAvailable !== undefined && typeof retentionQuarantineAvailable !== 'boolean') throw new Error('Invalid retention quarantine status.')
  if (quarantineDeleteAvailable !== undefined && typeof quarantineDeleteAvailable !== 'boolean') throw new Error('Invalid quarantine deletion status.')
  if (retentionReviewAvailable !== undefined && typeof retentionReviewAvailable !== 'boolean') throw new Error('Invalid retention review status.')
  if (canAllocateNext !== undefined && typeof canAllocateNext !== 'boolean') throw new Error('Invalid allocation flag.')
  if (maxArchiveBytes !== undefined && (typeof maxArchiveBytes !== 'number' || !Number.isSafeInteger(maxArchiveBytes) || maxArchiveBytes < 1)) {
    throw new Error('Invalid archive ceiling.')
  }
  if (retentionKeep !== undefined && (typeof retentionKeep !== 'number' || !Number.isInteger(retentionKeep) || retentionKeep < 1 || retentionKeep > 90)) {
    throw new Error('The controller returned an invalid retention preview.')
  }
  if (json.enabled === false && json.attempt === null) {
    return { enabled: false, attempt: null, history, retentionKeep, maxArchiveBytes }
  }
  if (json.enabled === true && isValidStageId(json.stageId) &&
    json.archiveName === json.stageId + '.age' &&
    (json.attempt === null || attempt(json.attempt))) {
    if (json.source !== undefined && json.source !== 'staged' && json.source !== 'pangolin-sqlite' && json.source !== 'pangolin-bundle' && json.source !== 'pangolin-vps') {
      throw new Error('The controller returned an invalid backup source.')
    }
    return {
      enabled: true,
      source: json.source ?? 'staged',
      history,
      retentionKeep,
      retentionReviewAvailable,
      retentionQuarantineAvailable,
      quarantineDeleteAvailable,
      canAllocateNext,
      maxArchiveBytes,
      stageId: json.stageId,
      activeManualStageId: isValidStageId(json.activeManualStageId) ? json.activeManualStageId : json.stageId,
      archiveName: json.archiveName,
      attempt: json.attempt,
    }
  }
  throw new Error('The controller returned an invalid archive status.')
}

export type StoredCopyStatus = 'matches' | 'changed' | 'missing' | 'unavailable'

export async function checkStoredCopy(entry: ArchiveHistoryEntry): Promise<StoredCopyStatus> {
  const json = await requestJson(`/api/v1/staged-archives/${encodeURIComponent(entry.stageId)}/check-copy`, {
    method: 'POST',
    body: { ciphertextSHA256: entry.ciphertextSHA256 },
    timeoutMs: 12_000,
    fallbackError: 'Could not check the stored copy.',
  })
  if (isRecord(json) && isValidDateStamp(json.checkedAt) &&
    (json.status === 'matches' || json.status === 'changed' || json.status === 'missing' || json.status === 'unavailable')) {
    return json.status
  }
  throw new Error('Could not check the stored copy.')
}

export async function relocateRetentionArchive(id: string, digest: string, plan?: string): Promise<StageArchive> {
  const action = plan ? 'quarantine' : 'return-from-quarantine'
  const json = await requestJson(`/api/v1/staged-archives/${encodeURIComponent(id)}/${action}`, {
    method: 'POST',
    body: { ciphertextSHA256: digest, confirmArchive: id + '.age', ...(plan ? { planSHA256: plan } : {}) },
    timeoutMs: 18_000,
    fallbackError: 'Could not confirm archive relocation.',
  })
  return parseStageArchiveResponse(json)
}

export async function retireMissingArchive(id: string, digest: string): Promise<StageArchive> {
  const json = await requestJson(`/api/v1/staged-archives/${encodeURIComponent(id)}/retire-missing`, {
    method: 'POST',
    body: { ciphertextSHA256: digest, confirmArchive: id + '.age' },
    timeoutMs: 12_000,
    fallbackError: 'Could not retire missing archive entry.',
  })
  return parseStageArchiveResponse(json)
}

export async function deleteQuarantinedArchive(id: string, digest: string): Promise<StageArchive> {
  const json = await requestJson(`/api/v1/staged-archives/${encodeURIComponent(id)}/quarantine-delete`, {
    method: 'POST',
    body: { ciphertextSHA256: digest, confirmArchive: id + '.age' },
    timeoutMs: 18_000,
    fallbackError: 'Could not delete quarantined archive.',
  })
  return parseStageArchiveResponse(json)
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
  state: 'reviewed' | 'blocked'
  stageId: string
  source: Extract<StageArchive, { enabled: true }>['source']
  preparedEntries?: number
  preparedBytes: number
  maxBytes?: number
  warningBytes?: number
  sizeWarning?: boolean
  stackStageStale?: boolean
  stackUpdatedAt?: string
  reason?: PreflightReason
}

export async function fetchArchivePreflight(abort: AbortSignal): Promise<ArchivePreflight> {
  const value = await requestJson('/api/v1/staged-archive/preflight', {
    signal: abort,
    fallbackError: 'Invalid backup review',
  })
  if (!isRecord(value) || (value.state !== 'reviewed' && value.state !== 'blocked') ||
    !isValidStageId(value.stageId) ||
    (value.source !== 'staged' && value.source !== 'pangolin-sqlite' && value.source !== 'pangolin-bundle' && value.source !== 'pangolin-vps') ||
    typeof value.preparedBytes !== 'number' || !Number.isInteger(value.preparedBytes) ||
    value.preparedBytes < 0 ||
    (value.preparedEntries !== undefined && (typeof value.preparedEntries !== 'number' ||
      !Number.isInteger(value.preparedEntries) || value.preparedEntries < 1 || value.preparedEntries > 1000)) ||
    (value.state === 'blocked' && (typeof value.reason !== 'string' || !Object.hasOwn(archivePreflightReasons, value.reason))) ||
    (value.state === 'reviewed' && value.reason !== undefined)) {
    throw new Error('Invalid backup review')
  }
  return {
    state: value.state,
    stageId: value.stageId,
    source: value.source,
    preparedEntries: value.preparedEntries,
    preparedBytes: value.preparedBytes,
    maxBytes: typeof value.maxBytes === 'number' ? value.maxBytes : undefined,
    warningBytes: typeof value.warningBytes === 'number' ? value.warningBytes : undefined,
    sizeWarning: value.sizeWarning === true,
    stackStageStale: value.stackStageStale === true,
    stackUpdatedAt: typeof value.stackUpdatedAt === 'string' ? value.stackUpdatedAt : undefined,
    reason: value.reason as PreflightReason | undefined,
  }
}

export type DownloadProgress = { receivedBytes: number; totalBytes: number }

// The controller can verify a large encrypted file before sending headers.
// Once the response starts, only idle time (not total transfer time) is limited.
export async function downloadEncryptedBackup(
  entry: ArchiveHistoryEntry,
  signal: AbortSignal,
  onProgress?: (progress: DownloadProgress) => void,
): Promise<void> {
  if (!entry.encryptedExportAvailable || !entry.ciphertextSHA256 || !globalThis.crypto?.subtle) {
    throw new Error('Use the private HTTPS controller to download an available encrypted backup.')
  }

  const fallback = 'The controller could not verify the encrypted copy. Refresh backup history and try again.'
  const headers = new AbortController()
  // Allow the controller's bounded preverification of its largest supported file.
  const headersTimer = setTimeout(() => headers.abort(new Error('Timed out waiting for the controller to verify the encrypted copy.')), 300_000)
  let response: Response
  try {
    response = await apiFetch(`/api/v1/staged-archives/${encodeURIComponent(entry.stageId)}/export`, {
      method: 'POST',
      credentials: 'same-origin',
      cache: 'no-store',
      redirect: 'error',
      // Keep the default "cors" mode. The page is served with
      // Referrer-Policy: no-referrer, and browsers then send "Origin: null"
      // on a POST in any other mode, which the controller refuses.
      headers: { 'Content-Type': 'application/json', Accept: 'application/octet-stream' },
      body: JSON.stringify({ ciphertextSHA256: entry.ciphertextSHA256 }),
      signal: AbortSignal.any([signal, headers.signal]),
    })
    if (!response.ok) throw await parseProblem(response, fallback)
  } finally {
    clearTimeout(headersTimer)
  }

  const maxBytes = 2056 * 1024 * 1024
  const length = Number(response.headers.get('Content-Length'))
  if (!response.body || response.headers.get('Content-Type') !== 'application/octet-stream' ||
    !Number.isSafeInteger(length) || length < 1 || length > maxBytes) {
    void response.body?.cancel().catch(() => undefined)
    throw new Error(fallback)
  }

  // Web Crypto digests a complete buffer, so this still needs space for the
  // validated response size plus the download Blob. It is not file streaming.
  const reader = response.body.getReader()
  let buffer: ArrayBuffer
  let received = 0
  let finished = false
  try {
    if (signal.aborted) throw new ApiError('Encrypted backup download cancelled.', 0)
    buffer = new ArrayBuffer(length)
    const data = new Uint8Array(buffer)
    onProgress?.({ receivedBytes: 0, totalBytes: length })
    while (true) {
      let idleTimer: ReturnType<typeof setTimeout> | undefined
      const idle = new Promise<never>((_, reject) => {
        idleTimer = setTimeout(() => reject(new Error('Download stalled without incoming data for 15 seconds.')), 15_000)
      })
      let step: ReadableStreamReadResult<Uint8Array>
      try {
        step = await Promise.race([reader.read(), idle])
      } finally {
        clearTimeout(idleTimer)
      }
      if (signal.aborted) throw new ApiError('Encrypted backup download cancelled.', 0)
      if (step.done) break
      if (step.value.byteLength > length - received) throw new Error('The controller sent more bytes than declared.')
      data.set(step.value, received)
      received += step.value.byteLength
      onProgress?.({ receivedBytes: received, totalBytes: length })
    }
    if (received !== length) throw new Error('The encrypted copy did not finish downloading.')
    finished = true
  } finally {
    if (!finished) void reader.cancel().catch(() => undefined)
    reader.releaseLock()
  }

  const digest = Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', buffer)),
    byte => byte.toString(16).padStart(2, '0')).join('')
  if (signal.aborted) throw new ApiError('Encrypted backup download cancelled.', 0)
  if (digest !== entry.ciphertextSHA256) throw new Error('The encrypted copy did not match the recorded fingerprint.')
  const url = URL.createObjectURL(new Blob([buffer], { type: 'application/octet-stream' }))
  const link = document.createElement('a')
  link.href = url
  link.download = `${entry.stageId}.age`
  document.body.append(link)
  link.click()
  link.remove()
  setTimeout(() => URL.revokeObjectURL(url), 15000)
}
