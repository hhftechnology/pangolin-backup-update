import { describe, expect, it } from 'vitest'
import { pickBackupHost } from '../DeploymentSetup'
import type { Host } from '../hosts-dns-api'

const first: Host = { id: 1, name: 'Pangolin', role: 'source', ip: '10.0.0.1', sshPort: 22, sshUser: 'pabu', hostKeyFingerprint: 'SHA256:test', credentialRef: 'quickstart', revision: 1 }
const second = { ...first, id: 2, name: 'Second' }

describe('Quickstart backup source selection', () => {
  it('selects the single enrolled host when a disabled worker reports hostId zero', () => {
    expect(pickBackupHost([first], undefined, 0)).toEqual(first)
    expect(pickBackupHost([first])).toEqual(first)
  })
  it('does not guess among multiple hosts or select an unenrolled host automatically', () => {
    expect(pickBackupHost([first, second], undefined, 0)).toBeUndefined()
    expect(pickBackupHost([{ ...first, credentialRef: '' }], undefined, 0)).toBeUndefined()
  })
  it('keeps an explicit selection or an existing saved source', () => {
    expect(pickBackupHost([first, second], undefined, 2)).toEqual(second)
    expect(pickBackupHost([first, second], 1, 2)).toEqual(first)
    expect(pickBackupHost([first], undefined, 9)).toBeUndefined()
  })
})
