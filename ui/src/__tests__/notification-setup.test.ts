import { describe, expect, it } from 'vitest'
import { generateSigningKey, receiverExamples, receiverHost } from '../NotificationSetupReview'

describe('receiver setup help', () => {
  it('gives every format an HTTPS example', () => {
    for (const example of Object.values(receiverExamples)) {
      expect(example.url.startsWith('https://')).toBe(true)
      expect(example.where.length).toBeGreaterThan(10)
    }
  })

  it('names the host to look up', () => {
    expect(receiverHost('https://discord.com/api/webhooks/1/x', 'discord')).toBe('discord.com')
    expect(receiverHost('  https://ntfy.example.net/topic ', 'ntfy')).toBe('ntfy.example.net')
    expect(receiverHost('', 'slack')).toBe('hooks.slack.com')
    expect(receiverHost('http://plain.example/', 'healthchecks')).toBe('hc-ping.com')
  })

  it('generates a long printable key', () => {
    const key = generateSigningKey()
    expect(key).toMatch(/^[A-Za-z0-9_-]{43}$/)
    expect(generateSigningKey()).not.toBe(key)
  })
})
