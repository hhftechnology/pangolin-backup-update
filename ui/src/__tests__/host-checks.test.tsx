import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { featuresForRole, missingChecks, parseHostCheck, validStackPath } from '../host-checks'
import { HostPrerequisites, HostReadinessList, MissingList } from '../HostPrerequisites'
import { operationNotice } from '../OperationBanner'
import type { OperationsSummary } from '../api'

const raw = {
  hostId: 3, hostName: 'Primary', role: 'source', revision: 2, current: true, checkedAt: '2026-12-19T06:00:00Z',
  result: {
    os: 'ubuntu 22.04', family: 'debian',
    features: {
      backups: { ready: false, checks: [
        { id: 'python', label: 'Python 3.8 or newer', ok: false, detail: 'python3 was not found', fix: 'sudo apt-get update && sudo apt-get install -y python3' },
        { id: 'db', label: 'Pangolin database is readable', ok: true },
      ] },
      upgrades: { ready: false, checks: [
        { id: 'python', label: 'Python 3.8 or newer', ok: false, fix: 'sudo apt-get update && sudo apt-get install -y python3' },
        { id: 'disk', label: 'Free space', ok: false, fix: 'Free disk space on the VPS (check with: df -h /opt), or grow the disk.' },
        { id: 'sudo', label: 'Root access for the SSH user through the pabu-host helper', ok: false, fix: "cd \"$(mktemp -d)\" && curl -fsSLO https://github.com/hhftechnology/pangolin-backup-update/releases/download/v1.1.0/pabu-host-linux-amd64 -fsSLO https://github.com/hhftechnology/pangolin-backup-update/releases/download/v1.1.0/SHA256SUMS.txt && grep ' ./pabu-host-linux-amd64$' SHA256SUMS.txt | sha256sum -c - && sudo install -D -o root -g root -m 0755 pabu-host-linux-amd64 /usr/local/libexec/pabu-host && sudo install -d -o root -g root -m 0755 /etc/pabu-host && echo '{\"stacks\":[\"/opt/pangolin\"]}' | sudo tee /etc/pabu-host/root.json >/dev/null && echo 'pabu ALL=(root) NOPASSWD: /usr/local/libexec/pabu-host root *' | sudo EDITOR='tee' visudo -f /etc/sudoers.d/pangolin-backup" },
      ] },
      migrationDestination: { ready: true, checks: [] },
      bogus: { ready: true, checks: [] },
    },
  },
}

describe('host prerequisite checks', () => {
  it('parses a report and keeps only known features', () => {
    const check = parseHostCheck(raw)
    expect(check.os).toBe('ubuntu 22.04')
    expect(Object.keys(check.features).sort()).toEqual(['backups', 'migrationDestination', 'upgrades'])
    expect(() => parseHostCheck({ ...raw, checkedAt: 'never' })).toThrow()
    expect(() => parseHostCheck(null)).toThrow()
  })

  it('lists each missing prerequisite once across features', () => {
    const check = parseHostCheck(raw)
    expect(missingChecks(check, ['backups', 'upgrades']).map(c => c.id)).toEqual(['python', 'disk', 'sudo'])
    expect(missingChecks(check, ['migrationDestination'])).toEqual([])
  })

  it('picks features by host role', () => {
    expect(featuresForRole('destination')).toEqual(['migrationDestination'])
    expect(featuresForRole('source')).toEqual(['backups', 'upgrades', 'migrationSource'])
    expect(featuresForRole('either')).toHaveLength(4)
    const report = parseHostCheck(raw)
    for (const unused of [true, false]) {
      report.features.migrationDestination = { ready: unused, checks: [{ id: 'stack_absent', label: 'Unused', ok: unused }] }
      expect(featuresForRole('either', report)).toEqual(featuresForRole(unused ? 'destination' : 'source'))
    }
  })

  it('shows copyable commands for runnable fixes and plain text for advice', () => {
    const check = parseHostCheck(raw)
    const host = { id: 3, revision: 2, name: 'Primary', role: 'source' as const, ip: '1.1.1.1', sshPort: 22, sshUser: 'pabu', hostKeyFingerprint: 'SHA256:x', credentialRef: '' }
    const html = renderToStaticMarkup(<HostPrerequisites host={host} report={check} onChecked={() => undefined} />)
    expect(html).toContain('sudo apt-get update &amp;&amp; sudo apt-get install -y python3')
    expect(html).toContain('Copy command')
    expect(html).toContain('Free disk space on the VPS')
    expect(html).toContain('visudo -f /etc/sudoers.d/pangolin-backup')
    expect(html).toContain('NOPASSWD: /usr/local/libexec/pabu-host root *')
    expect(html).not.toContain('NOPASSWD:ALL')
    expect(html.match(/Copy command/g)).toHaveLength(2)
    expect(html).toContain('Check again')
    const changed = renderToStaticMarkup(<HostPrerequisites host={{ ...host, revision: 3 }} report={check} onChecked={() => undefined} />)
    expect(changed).toContain('Check this VPS again')
    expect(changed).not.toContain('apt-get')
    const saved = renderToStaticMarkup(<HostPrerequisites host={host} savedKey onChecked={() => undefined} />)
    expect(saved).toContain('Uses the saved backup key')
    expect(saved).toContain('Not checked yet')
    const checkButton = (html: string) => html.match(/<button[^>]*aria-label="Check prerequisites on Primary"[^>]*>/)?.[0]
    const mounted = renderToStaticMarkup(<HostPrerequisites host={{ ...host, credentialRef: 'quickstart' }} mountedKey onChecked={() => undefined} />)
    expect(mounted).toContain('No upload needed')
    expect(mounted).toContain('Optional: choose a key instead of the provisioned key.')
    expect(checkButton(mounted)).not.toMatch(/\sdisabled(?:=|\s|>)/)
    // A credential reference alone is not proof of a configured enrollment.
    const unconfigured = renderToStaticMarkup(<HostPrerequisites host={{ ...host, credentialRef: 'quickstart' }} onChecked={() => undefined} />)
    expect(unconfigured).not.toContain('No upload needed')
    expect(unconfigured).toContain('Used once in memory and not stored.')
    expect(checkButton(unconfigured)).toMatch(/\sdisabled(?:=|\s|>)/)
    const list = renderToStaticMarkup(<HostReadinessList checks={[check]} hosts={[host]} backupHostId={3} />)
    expect(list).toContain('Backup source')
    expect(list).toContain('Backups: needs setup')
    expect(renderToStaticMarkup(<MissingList title="Destination" check={check} features={['migrationDestination']} />)).toContain('everything needed is installed')
    expect(renderToStaticMarkup(<MissingList title="Source" features={['backups']} />)).toContain('not checked yet')
  })
})

describe('operation banner', () => {
  const idle: OperationsSummary = { running: false, upgrade: { state: 'idle' }, migration: { revision: 0, running: false, stage: 'idle', outcome: '', changed: 0 } }
  it('stays quiet when nothing needs attention', () => {
    expect(operationNotice(undefined)).toBeUndefined()
    expect(operationNotice(idle)).toBeUndefined()
    expect(operationNotice({ ...idle, upgrade: { state: 'updated' } })).toBeUndefined()
  })
  it('warns while an upgrade or move runs and after one fails', () => {
    expect(operationNotice({ ...idle, upgrade: { state: 'running' } })?.type).toBe('info')
    expect(operationNotice({ ...idle, migration: { ...idle.migration, running: true, stage: 'Copying' } })?.title).toContain('Copying')
    expect(operationNotice({ ...idle, upgrade: { state: 'recovery_required', at: '2026-12-19T00:00:00Z' } })?.type).toBe('danger')
    expect(operationNotice({ ...idle, migration: { ...idle.migration, outcome: 'check-dns', changed: 2 } })?.text).toContain('2 DNS record')
    expect(operationNotice({ ...idle, migration: { ...idle.migration, outcome: 'interrupted' } })?.text).toContain('Check both servers')
  })
})

describe('session origin', async () => {
  const { originMismatch } = await import('../SessionOrigin')
  it('flags only a different configured origin', () => {
    expect(originMismatch(undefined, 'https://a')).toBe(false)
    expect(originMismatch({ authenticated: true, readOnly: false }, 'https://a')).toBe(false)
    expect(originMismatch({ authenticated: true, readOnly: false, origin: 'https://a' }, 'https://a')).toBe(false)
    expect(originMismatch({ authenticated: true, readOnly: false, origin: 'https://a' }, 'http://b')).toBe(true)
  })

  it('offers the folder where Pangolin is running', () => {
    expect(validStackPath('/srv/pangolin')).toBe(true)
    for (const bad of ['', '/pangolin', 'srv/pangolin', '/srv/../etc', '/srv/pan golin', "/srv/x'y", '/srv/-rf', '/srv/pangolin/']) {
      expect(validStackPath(bad)).toBe(false)
    }
    expect(parseHostCheck({ ...raw, foundStack: '/srv/x y' }).foundStack).toBeUndefined()
    const check = parseHostCheck({ ...raw, foundStack: '/srv/pangolin' })
    expect(check.foundStack).toBe('/srv/pangolin')
    const host = { id: 3, revision: 2, name: 'Primary', role: 'source' as const, ip: '1.1.1.1', sshPort: 22, sshUser: 'pabu', hostKeyFingerprint: 'SHA256:x', credentialRef: '' }
    const html = renderToStaticMarkup(<HostPrerequisites host={host} report={check} onChecked={() => undefined} onUseFolder={() => undefined} />)
    expect(html).toContain('Pangolin is running from /srv/pangolin')
    expect(html).toContain('This VPS is set to use /opt/pangolin')
    expect(html).toContain('Use this folder')
    expect(renderToStaticMarkup(<HostPrerequisites host={host} report={check} onChecked={() => undefined} />)).not.toContain('Use this folder')
  })
})

describe('prerequisite notes', () => {
  it('shows a passing check that carries a note, once across features', async () => {
    const { noteChecks } = await import('../host-checks')
    const note = { id: 'stack_mounts', label: 'Stack data only in /opt/pangolin', ok: true, detail: 'The stack mounts 1 path(s) outside the folder. Backups don’t include that data, so back it up separately.' }
    const check = {
      os: 'ubuntu 24.04', family: 'debian', checkedAt: '2026-12-24T00:00:00Z',
      features: {
        backups: { ready: true, checks: [note, { id: 'python', label: 'Python', ok: true, detail: 'Found Python 3.12' }] },
        migrationSource: { ready: false, checks: [{ ...note, ok: false }] },
      },
    } as unknown as Parameters<typeof noteChecks>[0]
    expect(noteChecks(check, ['backups', 'migrationSource'])).toEqual([note])
  })

  it('says a move keeps CrowdSec’s own links', async () => {
    const { noteChecks } = await import('../host-checks')
    const note = { id: 'stack_links', label: 'Only CrowdSec’s own links in /opt/pangolin', ok: true, detail: 'CrowdSec’s own hub and data links are kept as they are' }
    const check = {
      os: 'ubuntu 24.04', family: 'debian', checkedAt: '2026-12-26T00:00:00Z',
      features: { migrationSource: { ready: true, checks: [note, { id: 'tar', label: 'GNU tar', ok: true, detail: 'Found' }] } },
    } as unknown as Parameters<typeof noteChecks>[0]
    expect(noteChecks(check, ['migrationSource'])).toEqual([note])
  })
})
