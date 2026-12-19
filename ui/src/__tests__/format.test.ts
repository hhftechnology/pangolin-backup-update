import { describe, expect, it } from 'vitest'
import { formatAgeHours, formatBytes, formatDateTime, formatDateTimeInZone, formatElapsedSince } from '../format'

describe('format helpers', () => {
  it('formats byte sizes in human-readable binary units', () => {
    expect(formatBytes(0)).toBe('0 B')
    expect(formatBytes(512)).toBe('512 B')
    expect(formatBytes(2048)).toBe('2.0 KiB')
    expect(formatBytes(5 * 1024 * 1024)).toBe('5.0 MiB')
    expect(formatBytes(Number.NaN)).toBe('0 B')
  })

  it('formats elapsed durations and age hours cleanly', () => {
    const base = Date.UTC(2026, 11, 18, 12, 0, 0)
    expect(formatElapsedSince(new Date(base - 45_000).toISOString(), base)).toBe('45s ago')
    expect(formatElapsedSince(new Date(base - 150_000).toISOString(), base)).toBe('2m 30s ago')
    expect(formatElapsedSince(new Date(base - 3_900_000).toISOString(), base)).toBe('1h 5m ago')
    expect(formatAgeHours(0.5)).toBe('30m ago')
    expect(formatAgeHours(36)).toBe('36.0h ago')
    expect(formatAgeHours(72)).toBe('3.0d ago')
  })

  it('handles invalid timestamps and fallback timezones without throwing', () => {
    expect(formatDateTime('not-a-date')).toBe('not-a-date')
    expect(formatDateTimeInZone('2026-12-18T12:00:00Z', 'Invalid/Zone')).toBeTruthy()
  })
})
