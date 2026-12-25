import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { ActivityEvents } from '../Activity'

const entry = { id: 1, at: '2026-12-17T02:15:00Z', action: 'backup_sealed' }

describe('activity entries', () => {
  it('keeps archive creation separate from recovery and skipped or failed operations', () => {
    const actions = ['scheduled_backup_skipped', 'backup_stale', 'rescue_stage_approved', 'rescue_stage_failed', 'archive_quarantined', 'backup_interrupted']
    const entries = actions.map((action, id) => ({ ...entry, id, action }))
    const html = renderToStaticMarkup(<ActivityEvents entries={entries} />)
    expect(html).not.toContain('Encrypted archive saved')
    expect(html).not.toContain('staging completed')
    expect(html).toContain('Backup interrupted')
    expect(html.match(/href="#backups"/g)).toHaveLength(entries.length)
  })

  it('limits the dashboard preview to three redacted, timestamped events with local links', () => {
    const entries = ['backup_sealed', 'release_update_available', 'unknown-action', 'host_deleted']
      .map((action, id) => ({ ...entry, id, action, subject: 'private-subject' }))
    const html = renderToStaticMarkup(<ActivityEvents entries={entries} compact />)
    expect(html.match(/<time /g)).toHaveLength(3)
    expect(html).toContain('href="#backups"')
    expect(html).toContain('href="#updates"')
    expect(html).not.toContain('unknown-action')
    expect(html).not.toContain('private-subject')
    expect(html).not.toContain('VPS removed')
  })

  it('routes release notices directly to the update checker', () => {
    const html = renderToStaticMarkup(<ActivityEvents entries={[{ ...entry, action: 'release_check_unavailable' }]} />)
    expect(html).toContain('href="#updates"')
    expect(html).toContain('View Updates')
  })

  it('explains a failed backup by its recorded reason, and nothing else from the subject', () => {
    const html = renderToStaticMarkup(<ActivityEvents entries={[
      { ...entry, id: 1, action: 'scheduled_backup_unconfirmed', subject: 'stack_files' },
      { ...entry, id: 2, action: 'backup_unconfirmed', subject: 'made-up' },
    ]} />)
    expect(html).toContain('Pangolin folder files')
    expect(html).toContain('config/config.yml')
    expect(html).not.toContain('stack_files')
    expect(html).toContain('Check the vault before trying again.')
  })
})
