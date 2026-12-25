import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { isMoveMode, ManualMoveSteps, moveModeText, MoveModePicker } from '../MoveModes'
import type { RehearsalDraft } from '../hosts-dns-api'

const draft: RehearsalDraft = {
  revision: 2, savedAt: '2026-12-25T00:00:00Z', stale: false,
  source: { id: 1, name: 'Old VPS', ip: '10.0.0.1' }, destination: { id: 2, name: 'New VPS', ip: '10.0.0.2' },
  selection: { sourceId: 1, destinationId: 2, domainIds: [1], destinationIpv4: '9.9.9.9', moveMode: 'manual' },
  records: [{ id: 1, name: 'dash.example.net', recordType: 'A', provider: 'manual', sourceIp: '1.1.1.1', destinationIp: '9.9.9.9' }],
  blockers: ['manual_move_selected'],
}

describe('move modes', () => {
  it('knows only the three modes', () => {
    expect(['automatic', 'assisted', 'manual'].every(isMoveMode)).toBe(true)
    expect(isMoveMode('cloud')).toBe(false)
    expect(isMoveMode(undefined)).toBe(false)
  })

  it('explains what each offered mode does and means before the pick', () => {
    const html = renderToStaticMarkup(<MoveModePicker modes={['automatic', 'manual']} value="manual" onChange={() => {}} />)
    expect(html).toContain(moveModeText.automatic.means.replace(/'/g, '&#x27;'))
    expect(html).toContain('Manual (native move off)')
    expect(html).not.toContain('Assisted')
    expect(html).toContain('PABU_MOVE_MODES')
    expect(html).toMatch(/value="manual"[^>]*checked|checked[^>]*value="manual"/)
  })

  it('does not mention the owner limit when every mode is offered', () => {
    const html = renderToStaticMarkup(<MoveModePicker modes={['automatic', 'assisted', 'manual']} value="automatic" onChange={() => {}} />)
    expect(html).not.toContain('PABU_MOVE_MODES')
  })

  it('lists the manual steps with each record and the public IPv4', () => {
    const html = renderToStaticMarkup(<ManualMoveSteps draft={draft} />)
    expect(html).toContain('dash.example.net · 1.1.1.1 → 9.9.9.9')
    expect(html).toContain('Keep Old VPS stopped')
    expect(html).toContain('archive check-stack')
  })
})
