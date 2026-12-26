import { describe, expect, it } from 'vitest'
import { captureFailure } from '../capture-failure'

describe('captureFailure', () => {
  it('names the archive size limit for size_limit', () => {
    expect(captureFailure('size_limit', 64 * 1024 * 1024)?.message).toBe('The backup is larger than the 64 MiB archive size limit.')
    expect(captureFailure('size_limit')?.message).toBe('The backup is larger than the archive size limit.')
    expect(captureFailure('size_limit', 10)?.message).toBe('The backup is larger than the archive size limit.')
  })
  it('leaves other reasons and unknown codes alone', () => {
    expect(captureFailure('busy', 64 * 1024 * 1024)?.message).toContain('Another VPS operation')
    expect(captureFailure('not-a-reason')).toBeUndefined()
    expect(captureFailure(undefined)).toBeUndefined()
  })
})
