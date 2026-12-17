export type ControllerOverview = {
  version: string
  project: string
  backupDirectory: string
  projectLocked: boolean
  backupDirectoryLocked: boolean
}

export type SettingsValues = Pick<ControllerOverview, 'project' | 'backupDirectory'>

export type ActivityEntry = {
  id: number
  at: string
  action: string
}

export function parseOverview(value: unknown): ControllerOverview {
  if (typeof value !== 'object' || value === null ||
      !('version' in value) || typeof value.version !== 'string' ||
      !('project' in value) || typeof value.project !== 'string' ||
      !('backupDirectory' in value) || typeof value.backupDirectory !== 'string' ||
      !('projectLocked' in value) || typeof value.projectLocked !== 'boolean' ||
      !('backupDirectoryLocked' in value) || typeof value.backupDirectoryLocked !== 'boolean') {
    throw new Error('Invalid controller response')
  }
  const { version, project, backupDirectory, projectLocked, backupDirectoryLocked } = value
  return { version, project, backupDirectory, projectLocked, backupDirectoryLocked }
}

function isActivityEntry(record: unknown): record is ActivityEntry {
  return typeof record === 'object' && record !== null &&
    'id' in record && Number.isSafeInteger(record.id) &&
    'at' in record && typeof record.at === 'string' && Number.isFinite(Date.parse(record.at)) &&
    'action' in record && typeof record.action === 'string'
}

async function get(path: string, signal?: AbortSignal): Promise<unknown> {
  const timeout = AbortSignal.timeout(8000)
  const response = await fetch(path, {
    credentials: 'same-origin',
    cache: 'no-store',
    headers: { Accept: 'application/json' },
    signal: signal ? AbortSignal.any([signal, timeout]) : timeout,
  })
  if (!response.ok) throw new Error('Controller unavailable')
  return response.json()
}

export async function readOverview(signal?: AbortSignal): Promise<ControllerOverview> {
  return parseOverview(await get('/api/v1/overview', signal))
}

export class SettingsSaveError extends Error {
  constructor(message: string, readonly status: number) { super(message) }
}

export async function saveSettings(values: SettingsValues, expected: SettingsValues) {
  const response = await fetch('/api/v1/settings', {
    method: 'PUT',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json' },
    signal: AbortSignal.timeout(8000),
    body: JSON.stringify({ ...values, expected }),
  })
  if (!response.ok) {
    const problem: unknown = await response.json().catch(() => null)
    if (typeof problem === 'object' && problem !== null && 'error' in problem &&
      typeof problem.error === 'string' && problem.error.length > 0 && problem.error.length <= 240) {
      throw new SettingsSaveError(problem.error, response.status)
    }
    throw new SettingsSaveError('The controller did not accept the save. Check the connection before retrying.', response.status)
  }
  return response
}

export async function readActivity(signal: AbortSignal): Promise<ActivityEntry[]> {
  const result = await get('/api/v1/activity', signal)
  if (typeof result !== 'object' || result === null || !('entries' in result) ||
      !Array.isArray(result.entries) || !result.entries.every(isActivityEntry)) {
    throw new Error('Invalid activity response')
  }
  return result.entries
}
