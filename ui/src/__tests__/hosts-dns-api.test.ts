import { describe, expect, it } from 'vitest'
import { addressProblem } from '../hosts-dns-api'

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
