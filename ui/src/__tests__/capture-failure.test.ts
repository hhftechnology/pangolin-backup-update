import { describe, expect, it } from 'vitest'
import { captureFailure } from '../capture-failure'

describe('captureFailure', () => {
  it('names the archive size limit for size_limit without asserting it was exceeded', () => {
    // A 65 MiB VPS database trips the 64 MiB SSH limit under a 512 MiB
    // archive limit, and only size_limit is stored, so 512 MiB is a
    // condition, never the stated cause.
    const configured = captureFailure('size_limit', 512 * 1024 * 1024)
    expect(configured?.message).toBe('The backup is over one of its size limits.')
    expect(configured?.message).not.toContain('512')
    expect(configured?.next).toContain('If it is over the 512 MiB archive size limit, raise PABU_MAX_ARCHIVE_MB above 512 (up to 2048)')
    expect(configured?.next).toContain('64 MiB of database')
    expect(configured?.next).toContain('1000 files and folders')
    expect(captureFailure('size_limit')?.next).toContain('If it is over the archive size limit, raise PABU_MAX_ARCHIVE_MB (up to 2048)')
    expect(captureFailure('size_limit', 10)).toEqual(captureFailure('size_limit'))
  })
  it('does not offer raising the archive limit at its maximum', () => {
    // PABU_MAX_ARCHIVE_MB above 2048 fails configuration checks.
    const top = captureFailure('size_limit', 2048 * 1024 * 1024)?.next
    expect(top).toContain('If it is over the 2048 MiB archive size limit, the largest PABU_MAX_ARCHIVE_MB allows, remove large files from the Pangolin config folder.')
    expect(top).not.toContain('raise')
    expect(top).not.toContain('above 2048')
    expect(top).toContain('64 MiB of database')
    expect(top).toContain('1000 files and folders')
    expect(captureFailure('size_limit', 2047 * 1024 * 1024)?.next).toContain('raise PABU_MAX_ARCHIVE_MB above 2047 (up to 2048) or remove large files')
  })
  it('leaves other reasons and unknown codes alone', () => {
    expect(captureFailure('busy', 64 * 1024 * 1024)?.message).toContain('Another VPS operation')
    expect(captureFailure('not-a-reason')).toBeUndefined()
    expect(captureFailure(undefined)).toBeUndefined()
  })
})
