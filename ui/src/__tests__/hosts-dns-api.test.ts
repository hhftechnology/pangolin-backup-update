import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { beginSession, resetSessionForTests } from '../auth'
import { addressProblem, readInventory, usesMountedKey, type Host } from '../hosts-dns-api'

describe('host address help', () => {
  it('accepts IP addresses', () => {
    expect(addressProblem('203.0.113.10', false)).toBeUndefined()
    expect(addressProblem('2001:db8::42', false)).toBeUndefined()
    expect(addressProblem('192.168.1.20', true)).toBeUndefined()
  })

  it('explains localhost', () => {
    expect(addressProblem('localhost', false)).toContain('choose This machine above')
    expect(addressProblem('127.0.0.1', false)).toContain('choose This machine above')
    expect(addressProblem('::1', true)).toContain('network IP address')
    expect(addressProblem('host.docker.internal', true)).toContain('network IP address')
  })

  it('explains names, ports and empty values', () => {
    expect(addressProblem('vps.example.com', false)).toContain('not a name')
    expect(addressProblem('203.0.113.10:22', false)).toContain('without a port')
    expect(addressProblem('', false)).toBe('Enter your VPS’s public IP address.')
    expect(addressProblem(' ', true)).toBe('Enter this machine’s IP address.')
  })
})

describe('mounted SSH key', () => {
  beforeEach(() => { resetSessionForTests(); beginSession() })
  afterEach(() => { vi.unstubAllGlobals(); resetSessionForTests() })
  const host = (id: number, credentialRef: string): Host => ({
    id, revision: 1, name: 'VPS ' + id, role: 'source', ip: '100.64.7.90', sshPort: 22, sshUser: 'pabu',
    hostKeyFingerprint: 'SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA', credentialRef,
  })

  it('is used only for hosts the controller says still match their enrollment', async () => {
    vi.stubGlobal('fetch', vi.fn(async (url: string) => new Response(JSON.stringify(url.endsWith('/hosts')
      ? { hosts: [host(1, 'quickstart'), host(2, 'quickstart')], credentialRefs: ['quickstart'], mountedKeyHosts: [1] }
      : { domains: [] }), { status: 200, headers: { 'Content-Type': 'application/json' } })))
    const inventory = await readInventory(new AbortController().signal)
    // Host 2 names the same reference, but its enrollment changed since it was saved.
    expect(usesMountedKey(inventory, inventory.hosts[0])).toBe(true)
    expect(usesMountedKey(inventory, inventory.hosts[1])).toBe(false)
    expect(usesMountedKey(undefined, inventory.hosts[0])).toBe(false)
    expect(usesMountedKey(inventory, undefined)).toBe(false)
  })

  it('falls back to asking for a key when the list is missing or malformed', async () => {
    vi.stubGlobal('fetch', vi.fn(async (url: string) => new Response(JSON.stringify(url.endsWith('/hosts')
      ? { hosts: [host(1, 'quickstart')], credentialRefs: ['quickstart'], mountedKeyHosts: ['1', -1, 1.5] }
      : { domains: [] }), { status: 200, headers: { 'Content-Type': 'application/json' } })))
    const inventory = await readInventory(new AbortController().signal)
    expect(inventory.mountedKeyHosts).toEqual([])
    expect(usesMountedKey(inventory, inventory.hosts[0])).toBe(false)
  })
})
