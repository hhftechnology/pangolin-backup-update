import { ApiError, isRecord, requestJson } from './api'
import { apiFetch } from './auth'

export type ControllerOverview = {
  version: string
  project: string
  backupDirectory: string
  projectLocked: boolean
  backupDirectoryLocked: boolean
  vaultDirectory?: string
  stageDirectory?: string
  secondaryVaultDirectory?: string
  readOnly?: boolean
}

export type SettingsValues = Pick<ControllerOverview, 'project' | 'backupDirectory'>

export type ActivityEntry = {
  id: number
  at: string
  action: string
  subject?: string
}

export type ActivityPage = {
  entries: ActivityEntry[]
  nextBefore?: number
}

export function parseOverview(value: unknown): ControllerOverview {
  if (!isRecord(value) ||
      typeof value.version !== 'string' ||
      typeof value.project !== 'string' ||
      typeof value.backupDirectory !== 'string' ||
      typeof value.projectLocked !== 'boolean' ||
      typeof value.backupDirectoryLocked !== 'boolean') {
    throw new Error('Invalid controller response')
  }
  const result: ControllerOverview = {
    version: value.version,
    project: value.project,
    backupDirectory: value.backupDirectory,
    projectLocked: value.projectLocked,
    backupDirectoryLocked: value.backupDirectoryLocked,
  }
  if (typeof value.vaultDirectory === 'string') result.vaultDirectory = value.vaultDirectory
  if (typeof value.stageDirectory === 'string') result.stageDirectory = value.stageDirectory
  if (typeof value.secondaryVaultDirectory === 'string') result.secondaryVaultDirectory = value.secondaryVaultDirectory
  if (value.readOnly === true) result.readOnly = true
  return result
}

function isActivityEntry(record: unknown): record is ActivityEntry {
  return isRecord(record) &&
    Number.isSafeInteger(record.id) &&
    typeof record.at === 'string' && Number.isFinite(Date.parse(record.at)) &&
    typeof record.action === 'string' &&
    (record.subject === undefined || typeof record.subject === 'string')
}

export async function readOverview(signal?: AbortSignal): Promise<ControllerOverview> {
  return parseOverview(await requestJson('/api/v1/overview', {
    signal,
    fallbackError: 'Controller unavailable',
  }))
}

export class SettingsSaveError extends ApiError {}

export async function saveSettings(values: SettingsValues, expected: SettingsValues) {
  const response = await apiFetch('/api/v1/settings', {
    method: 'PUT',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json' },
    signal: AbortSignal.timeout(8000),
    body: JSON.stringify({ ...values, expected }),
  })
  if (!response.ok) {
    const problem: unknown = await response.json().catch(() => null)
    if (isRecord(problem) && typeof problem.error === 'string' && problem.error.length > 0 && problem.error.length <= 240) {
      throw new SettingsSaveError(problem.error, response.status)
    }
    throw new SettingsSaveError('The controller did not accept the save. Check the connection before retrying.', response.status)
  }
  return response
}

export async function readActivity(signal: AbortSignal, options: { action?: string; before?: number; limit?: number } = {}): Promise<ActivityEntry[]> {
  const page = await readActivityPage(signal, options)
  return page.entries
}

export async function readActivityPage(signal: AbortSignal, options: { action?: string; before?: number; limit?: number } = {}): Promise<ActivityPage> {
  const params = new URLSearchParams()
  if (options.action) params.set('action', options.action)
  if (options.before && options.before > 0) params.set('before', String(options.before))
  if (options.limit && options.limit > 0) params.set('limit', String(options.limit))
  const qs = params.toString()
  const result = await requestJson('/api/v1/activity' + (qs ? '?' + qs : ''), {
    signal,
    fallbackError: 'Invalid activity response',
  })
  if (!isRecord(result) || !Array.isArray(result.entries) || !result.entries.every(isActivityEntry)) {
    throw new Error('Invalid activity response')
  }
  return {
    entries: result.entries,
    nextBefore: typeof result.nextBefore === 'number' && result.nextBefore > 0 ? result.nextBefore : undefined,
  }
}
