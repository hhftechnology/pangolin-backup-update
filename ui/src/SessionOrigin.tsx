import { isRecord, requestJson } from './api'
import { useResource } from './useResource'
import { Banner } from './yads/components/Banner'

export type Session = { authenticated: boolean; readOnly: boolean; origin?: string }

export async function readSession(signal?: AbortSignal): Promise<Session> {
  const raw = await requestJson('/api/v1/session', { signal, fallbackError: 'Could not read the operator session.' })
  if (!isRecord(raw) || typeof raw.authenticated !== 'boolean') throw new Error('Unrecognized session response.')
  return {
    authenticated: raw.authenticated,
    readOnly: raw.readOnly === true,
    origin: typeof raw.origin === 'string' && raw.origin.length <= 256 ? raw.origin : undefined,
  }
}

/** True when the page is open on an address the controller will refuse changes from. */
export function originMismatch(session: Session | undefined, current: string): boolean {
  return !!session?.origin && session.origin !== current
}

/** Warns before a save fails because the page is open on another address. */
export function SessionOrigin() {
  const session = useResource(readSession)
  if (!originMismatch(session.data, location.origin)) return null
  return <div className="min-w-0">
    <Banner type="warning" title="Changes will be refused from this address">
      The controller accepts changes only from {session.data?.origin}. You opened it at {location.origin}. Open the configured address to save settings, run backups or update a VPS.
    </Banner>
  </div>
}
