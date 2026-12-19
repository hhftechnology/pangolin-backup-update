import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { ControllerReleaseNote, parseControllerRelease, updateCommand } from '../ControllerRelease'

describe('controller release check', () => {
  it('rebuilds the release link from the tag', () => {
    const release = parseControllerRelease({ status: 'update_available', installed: '1.0.0', tag: 'v1.1.0', releaseURL: 'https://evil.example/' })
    expect(release).toEqual({
      status: 'update_available', installed: '1.0.0', tag: 'v1.1.0', latest: '1.1.0',
      releaseURL: 'https://github.com/hhftechnology/pangolin-backup-update/releases/tag/v1.1.0',
    })
  })

  it('rejects replies it cannot trust', () => {
    expect(() => parseControllerRelease(null)).toThrow()
    expect(() => parseControllerRelease({ status: 'surprise', installed: '1.0.0' })).toThrow()
    expect(() => parseControllerRelease({ status: 'update_available', installed: '1.0.0', tag: 'v1.1.0/../x' })).toThrow()
    expect(parseControllerRelease({ status: 'development', installed: 'dev', tag: 'nope' })).toEqual({ status: 'development', installed: 'dev' })
  })

  it('shows the update and how to install it', () => {
    const html = renderToStaticMarkup(<ControllerReleaseNote release={parseControllerRelease({ status: 'update_available', installed: '1.0.0', tag: 'v1.1.0' })} />)
    expect(html).toContain('Update available: 1.1.0')
    expect(html).toContain(updateCommand.replace(/&/g, '&amp;'))
    expect(html).toContain('Release notes')
  })

  it('describes every other state briefly', () => {
    const note = (raw: object) => renderToStaticMarkup(<ControllerReleaseNote release={parseControllerRelease({ installed: '1.0.0', ...raw })} />)
    expect(note({ status: 'current', tag: 'v1.0.0' })).toContain('Up to date')
    expect(note({ status: 'development', tag: 'v1.1.0' })).toContain('The newest stable release is 1.1.0.')
    expect(note({ status: 'development' })).toContain('Development build')
    expect(note({ status: 'installed_ahead', tag: 'v0.9.0' })).toContain('0.9.0')
    expect(note({ status: 'no_release' })).toContain('No stable release')
    expect(note({ status: 'unavailable' })).toContain('tries again later')
    expect(note({ status: 'off' })).toBe('')
    expect(renderToStaticMarkup(<ControllerReleaseNote />)).toBe('')
  })
})
