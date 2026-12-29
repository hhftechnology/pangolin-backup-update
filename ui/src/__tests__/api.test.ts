import { describe, expect, it } from 'vitest'
import { ApiError, isRecord, isValidDateStamp, isValidSha256, isValidStageId, parseProblem, signInOriginMessage } from '../api'

describe('api helpers', () => {
  it('validates stage IDs, date stamps, and sha256 digests', () => {
    expect(isValidStageId('manual-20261218-01')).toBe(true)
    expect(isValidStageId('../escape')).toBe(false)
    expect(isValidStageId('')).toBe(false)

    expect(isValidDateStamp('2026-12-18T00:00:00Z')).toBe(true)
    expect(isValidDateStamp('not-a-date')).toBe(false)
    expect(isValidDateStamp('2026-12-18T00:00:00.0000000000000000000000Z')).toBe(false)

    expect(isValidSha256('a'.repeat(64))).toBe(true)
    expect(isValidSha256('A'.repeat(64))).toBe(false)
    expect(isValidSha256('short')).toBe(false)
  })

  it('narrows plain objects safely', () => {
    expect(isRecord({ a: 1 })).toBe(true)
    expect(isRecord(null)).toBe(false)
    expect(isRecord([])).toBe(false)
    expect(isRecord('text')).toBe(false)
  })

  it('parses structured problem payloads into ApiError', async () => {
    const res = new Response(JSON.stringify({
      error: 'Host profile modified elsewhere',
      reason: 'revision_conflict',
      expectedOrigin: 'https://backup.example.test',
    }), { status: 409, headers: { 'Content-Type': 'application/json' } })
    const parsed = await parseProblem(res, 'fallback')
    expect(parsed).toBeInstanceOf(ApiError)
    expect(parsed.status).toBe(409)
    expect(parsed.message).toBe('Host profile modified elsewhere')
    expect(parsed.reason).toBe('revision_conflict')
    expect(parsed.expectedOrigin).toBe('https://backup.example.test')
  })

  it('explains a sign-in refused for the page address', () => {
    const remote = signInOriginMessage('http://127.0.0.1:8085', 'http://192.168.1.10:8085')
    expect(remote).toContain('This page is open at http://192.168.1.10:8085')
    expect(remote).toContain('SSH tunnel')
    expect(remote).toContain('HTTPS in front')
    expect(signInOriginMessage('https://backup.example.test', 'http://192.168.1.10:8085')).toContain('Open https://backup.example.test instead')
    expect(signInOriginMessage('http://127.0.0.1:8088', 'http://localhost:8088')).toContain('set PABU_PUBLIC_ORIGIN to http://localhost:8088')
    expect(signInOriginMessage(undefined, 'http://192.168.1.10:8085')).toContain('exact address set in PABU_PUBLIC_ORIGIN')
    expect(signInOriginMessage('http://127.0.0.1:8088', 'http://127.0.0.1:8088')).toContain('exact address set in PABU_PUBLIC_ORIGIN')
    expect(signInOriginMessage('https://backup.example.test', 'http://[::ffff:7f00:1]:8088')).toContain('set PABU_PUBLIC_ORIGIN to http://[::ffff:7f00:1]:8088')
    expect(signInOriginMessage('http://[::ffff:7f00:1]:8088', 'http://192.168.1.10:8088')).toContain('SSH tunnel')
    expect(signInOriginMessage('https://backup.example.test', 'http://[::ffff:c0a8:10a]:8088')).toContain('Plain HTTP on a LAN address')
  })
})
