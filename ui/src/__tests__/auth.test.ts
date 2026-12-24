import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  apiFetch, beginSession, endSession, getSession, resetSessionForTests, sessionSignal, settleRemoteLogout,
  showSignedOut, subscribeSession,
} from '../auth'
import { logoutSession, requestJson } from '../api'

class MemoryStorage {
  private values = new Map<string, string>()
  get length() { return this.values.size }
  key(index: number) { return [...this.values.keys()][index] ?? null }
  getItem(key: string) { return this.values.get(key) ?? null }
  setItem(key: string, value: string) { this.values.set(key, value) }
  removeItem(key: string) { this.values.delete(key) }
}

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>(done => { resolve = done })
  return { promise, resolve }
}

describe('operator session boundary', () => {
  beforeEach(() => resetSessionForTests())
  afterEach(() => vi.unstubAllGlobals())

  it('refuses private requests before a session starts', async () => {
    const fetch = vi.fn()
    vi.stubGlobal('fetch', fetch)
    await expect(apiFetch('/api/v1/activity')).rejects.toMatchObject({ name: 'AbortError' })
    expect(fetch).not.toHaveBeenCalled()
  })

  it('aborts requests in flight and discards a late response from the old session', async () => {
    beginSession()
    const pending = deferred<Response>()
    let seen: AbortSignal | undefined
    vi.stubGlobal('fetch', vi.fn((_: string, init: RequestInit) => { seen = init.signal ?? undefined; return pending.promise }))
    const request = apiFetch('/api/v1/activity')
    endSession('signed-out')
    expect(seen?.aborted).toBe(true)
    pending.resolve(new Response(JSON.stringify({ entries: [{ id: 1 }] }), { status: 200 }))
    await expect(request).rejects.toMatchObject({ name: 'AbortError' })
  })

  it('does not hand an older session’s answer to a new session', async () => {
    beginSession()
    const pending = deferred<Response>()
    vi.stubGlobal('fetch', vi.fn(() => pending.promise))
    const request = apiFetch('/api/v1/hosts')
    endSession('expired')
    beginSession()
    pending.resolve(new Response('{}', { status: 200 }))
    await expect(request).rejects.toMatchObject({ name: 'AbortError' })
    expect(getSession().status).toBe('signed-in')
  })

  it('ends the session on a real 401 but not on 403 or a network error', async () => {
    beginSession()
    vi.stubGlobal('fetch', vi.fn(async () => new Response('{"error":"read-only"}', { status: 403 })))
    await expect(requestJson('/api/v1/settings', { method: 'PUT', body: {} })).rejects.toMatchObject({ status: 403 })
    expect(getSession().status).toBe('signed-in')

    vi.stubGlobal('fetch', vi.fn(async () => { throw new TypeError('network down') }))
    await expect(apiFetch('/api/v1/overview')).rejects.toThrow('network down')
    expect(getSession().status).toBe('signed-in')

    const signal = sessionSignal()
    vi.stubGlobal('fetch', vi.fn(async () => new Response('', { status: 401 })))
    await expect(apiFetch('/api/v1/overview')).rejects.toMatchObject({ name: 'AbortError' })
    expect(getSession()).toMatchObject({ status: 'signed-out', reason: 'expired' })
    expect(signal.aborted).toBe(true)
  })

  it('marks dashboard requests so the controller never answers with a native sign-in box', async () => {
    beginSession()
    let headers: Headers | undefined
    vi.stubGlobal('fetch', vi.fn(async (_: string, init: RequestInit) => { headers = new Headers(init.headers); return new Response('{}') }))
    await apiFetch('/api/v1/overview', { headers: { Accept: 'application/json' } })
    expect(headers?.get('X-Requested-With')).toBe('pabu-ui')
    expect(headers?.get('Accept')).toBe('application/json')
  })

  it('clears tab storage but keeps the theme', () => {
    const session = new MemoryStorage()
    const local = new MemoryStorage()
    session.setItem('pabu-rescue-stage:manual-1:abc', '{"submitted":true}')
    session.setItem('unrelated', 'kept')
    local.setItem('pangolin-backup-move-theme', 'dark')
    local.setItem('pabu-cached-hosts', '[]')
    vi.stubGlobal('sessionStorage', session)
    vi.stubGlobal('localStorage', local)
    beginSession()
    endSession('signed-out')
    expect(session.getItem('pabu-rescue-stage:manual-1:abc')).toBeNull()
    expect(session.getItem('unrelated')).toBe('kept')
    expect(local.getItem('pabu-cached-hosts')).toBeNull()
    expect(local.getItem('pangolin-backup-move-theme')).toBe('dark')
  })

  it('signs out locally before the network answers and reports an unconfirmed remote sign-out honestly', async () => {
    beginSession()
    const states: string[] = []
    subscribeSession(() => states.push(getSession().status + ':' + (getSession().remoteLogout ?? '')))
    const pending = deferred<Response>()
    vi.stubGlobal('fetch', vi.fn(() => pending.promise))
    const logout = logoutSession()
    expect(getSession()).toMatchObject({ status: 'signed-out', reason: 'signed-out', remoteLogout: 'pending' })
    pending.resolve(new Response('{"signedOut":true}', { status: 401 }))
    await logout
    expect(getSession().remoteLogout).toBe('unconfirmed')
    expect(states[0]).toBe('signed-out:pending')

    beginSession()
    vi.stubGlobal('fetch', vi.fn(async () => new Response('{"signedOut":true,"revoked":true}', { status: 200 })))
    await logoutSession()
    expect(getSession().remoteLogout).toBe('confirmed')

    beginSession()
    vi.stubGlobal('fetch', vi.fn(async () => { throw new TypeError('offline') }))
    await logoutSession()
    expect(getSession()).toMatchObject({ status: 'signed-out', remoteLogout: 'unconfirmed' })
  })

  it('clears saved jobs when a reloaded page finds its session gone', () => {
    const session = new MemoryStorage()
    const local = new MemoryStorage()
    session.setItem('pabu-rescue-job', '{"id":"old"}')
    local.setItem('pabu-saved-plan', 'x')
    local.setItem('pangolin-backup-move-theme', 'dark')
    vi.stubGlobal('sessionStorage', session)
    vi.stubGlobal('localStorage', local)
    showSignedOut('initial')
    expect(session.getItem('pabu-rescue-job')).toBeNull()
    expect(local.getItem('pabu-saved-plan')).toBeNull()
    expect(local.getItem('pangolin-backup-move-theme')).toBe('dark')
    expect(getSession()).toMatchObject({ status: 'signed-out', reason: 'initial' })
  })

  it('starts each sign-in as a new generation and ignores remote results once signed in', () => {
    showSignedOut('initial')
    expect(getSession()).toMatchObject({ status: 'signed-out', reason: 'initial' })
    beginSession()
    const first = getSession().generation
    settleRemoteLogout('confirmed')
    expect(getSession().remoteLogout).toBeUndefined()
    endSession('signed-out')
    beginSession()
    expect(getSession().generation).toBeGreaterThan(first)
  })
})
