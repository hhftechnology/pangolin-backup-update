/**
 * One operator session boundary for the whole dashboard.
 *
 * Private screens render only while the session is signed in. Ending the
 * session (sign out, a real 401, or a sign out in another tab) aborts every
 * request that is still in flight, drops tab-local storage and bumps the
 * generation, so a response that arrives late from the old session is thrown
 * away instead of filling a screen again. The private tree is keyed by the
 * generation, so signing in again starts from a clean app instance.
 */

export type SessionStatus = 'checking' | 'signed-in' | 'signed-out'
export type SignedOutReason = 'initial' | 'signed-out' | 'expired' | 'other-tab'
/** Whether the controller confirmed that the old session no longer works. */
export type RemoteLogout = 'pending' | 'confirmed' | 'unconfirmed'

export type SessionSnapshot = {
  status: SessionStatus
  generation: number
  reason?: SignedOutReason
  remoteLogout?: RemoteLogout
}

type Listener = () => void

const channelName = 'pabu-session'
/** Marks dashboard requests so the controller never answers with the browser's native sign-in box. */
export const clientHeaders = { 'X-Requested-With': 'pabu-ui' } as const
const storagePrefix = 'pabu-'
// Keys that hold no controller data and may outlive a session.
const keptStorageKeys = new Set(['pangolin-backup-move-theme'])

let snapshot: SessionSnapshot = { status: 'checking', generation: 0 }
let controller = new AbortController()
const listeners = new Set<Listener>()
let channel: BroadcastChannel | undefined

function emit() {
  for (const listener of listeners) listener()
}

function update(next: SessionSnapshot) {
  snapshot = next
  emit()
}

export function subscribeSession(listener: Listener): () => void {
  listeners.add(listener)
  return () => { listeners.delete(listener) }
}

export function getSession(): SessionSnapshot {
  return snapshot
}

/** Aborted as soon as the current session ends. */
export function sessionSignal(): AbortSignal {
  return controller.signal
}

/** Starts a fresh signed-in generation with its own abort signal. */
export function beginSession() {
  if (snapshot.status === 'signed-in') return
  controller = new AbortController()
  update({ status: 'signed-in', generation: snapshot.generation + 1 })
}

/** Marks that the page has not yet confirmed a session (used before login). */
export function showSignedOut(reason: SignedOutReason = 'initial') {
  if (snapshot.status === 'signed-in') {
    endSession(reason)
    return
  }
  // A page reloaded after its session ended may still hold saved jobs from it.
  clearTabStorage()
  update({ status: 'signed-out', generation: snapshot.generation, reason })
}

function clearTabStorage() {
  try {
    const keys: string[] = []
    for (let index = 0; index < sessionStorage.length; index += 1) {
      const key = sessionStorage.key(index)
      if (key && key.startsWith(storagePrefix)) keys.push(key)
    }
    for (const key of keys) sessionStorage.removeItem(key)
  } catch {
    // Storage may be disabled; nothing private was kept there then.
  }
  try {
    const keys: string[] = []
    for (let index = 0; index < localStorage.length; index += 1) {
      const key = localStorage.key(index)
      if (key && key.startsWith(storagePrefix) && !keptStorageKeys.has(key)) keys.push(key)
    }
    for (const key of keys) localStorage.removeItem(key)
  } catch {
    // Same as above.
  }
}

/**
 * Tears the private app down at once: aborts requests, clears tab storage and
 * renders the signed-out view. It does not wait for the network.
 */
export function endSession(reason: SignedOutReason, remoteLogout?: RemoteLogout) {
  const wasSignedIn = snapshot.status === 'signed-in'
  controller.abort(new DOMException('The operator session ended.', 'AbortError'))
  controller = new AbortController()
  clearTabStorage()
  update({
    status: 'signed-out',
    generation: snapshot.generation + 1,
    reason: wasSignedIn || snapshot.status === 'checking' ? reason : snapshot.reason ?? reason,
    remoteLogout,
  })
  if (wasSignedIn && reason !== 'other-tab') {
    try { channel?.postMessage('signed-out') } catch { /* other tabs recheck on their next request */ }
  }
}

/** Records whether the controller confirmed the sign-out, without reopening anything. */
export function settleRemoteLogout(result: RemoteLogout) {
  if (snapshot.status !== 'signed-out') return
  update({ ...snapshot, remoteLogout: result })
}

export class SessionEndedError extends DOMException {
  constructor() {
    super('The operator session ended.', 'AbortError')
  }
}

/**
 * fetch for private controller endpoints. It is cancelled when the session
 * ends, refuses to hand a late response from an older session to the caller,
 * and ends the session on a real 401. A 403 or a network error is returned or
 * thrown as usual, because it does not mean the operator is signed out.
 */
export async function apiFetch(input: string, init: RequestInit = {}): Promise<Response> {
  const generation = snapshot.generation
  const current = controller.signal
  if (snapshot.status !== 'signed-in' || current.aborted) throw new SessionEndedError()
  const signal = init.signal ? AbortSignal.any([init.signal, current]) : current
  const headers = new Headers(init.headers)
  headers.set('X-Requested-With', clientHeaders['X-Requested-With'])
  const response = await fetch(input, { credentials: 'same-origin', cache: 'no-store', ...init, headers, signal })
  if (generation !== snapshot.generation || current.aborted) {
    void response.body?.cancel().catch(() => undefined)
    throw new SessionEndedError()
  }
  if (response.status === 401) {
    endSession('expired')
    void response.body?.cancel().catch(() => undefined)
    throw new SessionEndedError()
  }
  return response
}

/** Listens for sign out in other tabs and for pages restored from the back/forward cache. */
export function watchSessionAcrossTabs(recheck: () => void): () => void {
  if (typeof BroadcastChannel !== 'undefined') {
    channel = new BroadcastChannel(channelName)
    channel.onmessage = event => {
      if (event.data === 'signed-out' && snapshot.status === 'signed-in') endSession('other-tab')
    }
  }
  const onPageShow = (event: PageTransitionEvent) => {
    if (event.persisted) recheck()
  }
  window.addEventListener('pageshow', onPageShow)
  return () => {
    channel?.close()
    channel = undefined
    window.removeEventListener('pageshow', onPageShow)
  }
}

/** Test hook: puts the module back to its first state. */
export function resetSessionForTests() {
  controller.abort()
  controller = new AbortController()
  snapshot = { status: 'checking', generation: 0 }
  listeners.clear()
  channel = undefined
}
