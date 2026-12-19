import { isRecord, requestJson } from './api'
import { useResource } from './useResource'

export type Managed = {
  revision: number
  backups: {
    enabled: boolean; managed: boolean; hostId?: number; stageId?: string; recipient?: string; time?: string; timezone?: string
    sudo?: boolean
    safety?: {
      freshnessHours: number; maxRetries: number; catchUp: boolean; keepRecent: string; maxArchiveMb: string
      captureTimeout: string; secondaryVault: boolean
    }
  }
  notifications: { enabled: boolean; activeRevision: number }
  updates: { enabled: boolean; installed: string }
}

function parse(value: unknown): Managed {
  if (!isRecord(value) || !Number.isSafeInteger(value.revision) ||
    !isRecord(value.backups) || typeof value.backups.enabled !== 'boolean' || typeof value.backups.managed !== 'boolean' ||
    !isRecord(value.notifications) || typeof value.notifications.enabled !== 'boolean' || !Number.isSafeInteger(value.notifications.activeRevision) ||
    !isRecord(value.updates) || typeof value.updates.enabled !== 'boolean' || typeof value.updates.installed !== 'string') {
    throw new Error('Could not verify controller settings.')
  }
  return value as Managed
}

export function useManaged() {
  return useResource(async signal => parse(await requestJson('/api/v1/managed', { signal })))
}

export async function saveManaged(module: string, body: object) {
  return parse(await requestJson('/api/v1/managed/' + module, {
    method: 'POST', body, timeoutMs: 15000, fallbackError: 'Change unconfirmed. Refresh the current settings before retrying.',
  }))
}

export async function verifyRecoveryKey(revision: number, identity: string, recipient: string): Promise<boolean> {
  const value = await requestJson('/api/v1/managed/recovery-key', {
    method: 'POST', body: { revision, action: 'verify', identity, recipient },
    fallbackError: 'Could not check the key file. Try again.',
  })
  return isRecord(value) && value.matches === true
}
