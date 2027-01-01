import { describe, expect, it } from 'vitest'

// The dashboard is served with Referrer-Policy: no-referrer. A browser then
// sends "Origin: null" on a POST whose fetch mode is anything but "cors", and
// the controller's CSRF check refuses it with "Request origin is not allowed".
// The dashboard calls its own controller, so the default "cors" mode already
// stays same-origin and keeps the page's real origin on the request.
const sources = import.meta.glob(['../**/*.{ts,tsx}', '!../__tests__/**'], {
  query: '?raw',
  import: 'default',
  eager: true,
}) as Record<string, string>

describe('dashboard requests', () => {
  it('keep the default cors mode so a no-referrer page still sends its origin', () => {
    expect(Object.keys(sources)).toContain('../stage-archive-api.ts')
    expect(Object.keys(sources)).toContain('../SelectiveUpdatePreview.tsx')
    const nonCors = Object.entries(sources).flatMap(([file, text]) =>
      [...text.matchAll(/\bmode\s*:\s*['"](?:same-origin|no-cors|navigate)['"]/g)].map(match => `${file}: ${match[0]}`))
    expect(nonCors).toEqual([])
  })
})
