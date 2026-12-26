import { isRecord, isValidDateStamp, requestJson } from './api'
import type { HostRole } from './hosts-dns-api'

export type FeatureName = 'backups' | 'upgrades' | 'migrationSource' | 'migrationDestination'
export type PrerequisiteCheck = { id: string; label: string; ok: boolean; detail?: string; fix?: string }
export type HostFeature = { ready: boolean; checks: PrerequisiteCheck[] }
export type HostCheck = {
  hostId: number
  hostName: string
  revision: number
  current: boolean
  checkedAt: string
  os: string
  family: string
  features: Partial<Record<FeatureName, HostFeature>>
  /** Where a running Pangolin was found, when that is not the saved folder. */
  foundStack?: string
}

/** Same rule as the controller: an absolute folder of plain path segments. */
export function validStackPath(value: string): boolean {
  if (value.length < 3 || value.length > 200 || !/^(\/[A-Za-z0-9._-]+)+$/.test(value) || value.split('/').length < 3) return false
  return value.slice(1).split('/').every(part => part !== '.' && part !== '..' && !part.startsWith('-'))
}

export const featureNames: readonly FeatureName[] = ['backups', 'upgrades', 'migrationSource', 'migrationDestination']

export const featureLabels: Record<FeatureName, string> = {
  backups: 'Backups',
  upgrades: 'Pangolin updates',
  migrationSource: 'Move from this VPS',
  migrationDestination: 'Move to this VPS',
}

/** Features that matter for a host in this role, so a destination never shows backup gaps. */
export function featuresForRole(role: HostRole | undefined, report?: HostCheck): FeatureName[] {
  if (role === 'either' && report) {
    const unused = report.features.migrationDestination?.checks.find(c => c.id === 'stack_absent')
    if (unused) return featuresForRole(unused.ok ? 'destination' : 'source')
  }
  if (role === 'destination') return ['migrationDestination']
  if (role === 'source') return ['backups', 'upgrades', 'migrationSource']
  return [...featureNames]
}

function text(value: unknown, max: number): string | undefined {
  return typeof value === 'string' && value.length <= max ? value : undefined
}

function parseCheck(value: unknown): PrerequisiteCheck | undefined {
  if (!isRecord(value) || typeof value.ok !== 'boolean') return undefined
  const id = text(value.id, 64)
  const label = text(value.label, 120)
  if (!id || !label) return undefined
  return { id, label, ok: value.ok, detail: text(value.detail, 240), fix: text(value.fix, 1000) }
}

export function parseHostCheck(value: unknown): HostCheck {
  if (!isRecord(value) || !Number.isSafeInteger(value.hostId) || !Number.isSafeInteger(value.revision) ||
    typeof value.hostName !== 'string' || typeof value.current !== 'boolean' || !isValidDateStamp(value.checkedAt) ||
    !isRecord(value.result) || !isRecord(value.result.features)) {
    throw new Error('Unrecognized host check result.')
  }
  const features: HostCheck['features'] = {}
  for (const name of featureNames) {
    const raw = value.result.features[name]
    if (!isRecord(raw) || typeof raw.ready !== 'boolean' || !Array.isArray(raw.checks)) continue
    features[name] = {
      ready: raw.ready,
      checks: raw.checks.slice(0, 20).map(parseCheck).filter((c): c is PrerequisiteCheck => c !== undefined),
    }
  }
  return {
    hostId: value.hostId as number,
    hostName: value.hostName,
    revision: value.revision as number,
    current: value.current,
    checkedAt: value.checkedAt,
    os: text(value.result.os, 80) ?? 'unknown Linux',
    family: text(value.result.family, 16) ?? 'unknown',
    features,
    ...(typeof value.foundStack === 'string' && validStackPath(value.foundStack) ? { foundStack: value.foundStack } : {}),
  }
}

export async function readHostChecks(signal?: AbortSignal): Promise<HostCheck[]> {
  const raw = await requestJson('/api/v1/host-checks', { signal, fallbackError: 'Could not read VPS prerequisite checks.' })
  if (!isRecord(raw) || !Array.isArray(raw.checks)) throw new Error('Unrecognized host check list.')
  return raw.checks.slice(0, 64).map(parseHostCheck)
}

export async function runHostCheck(hostId: number, revision: number, privateKey: string): Promise<HostCheck> {
  return parseHostCheck(await requestJson('/api/v1/hosts/' + hostId + '/prerequisites', {
    method: 'POST', timeoutMs: 40_000, body: { revision, privateKey },
    fallbackError: 'The prerequisite check did not finish. Check the SSH user, key and host fingerprint.',
  }))
}

/** The failed checks of the features that matter, without repeating a shared check. */
export function missingChecks(check: HostCheck, features: readonly FeatureName[]): PrerequisiteCheck[] {
  const seen = new Set<string>()
  const out: PrerequisiteCheck[] = []
  for (const name of features) {
    for (const c of check.features[name]?.checks ?? []) {
      if (c.ok || seen.has(c.id + c.label)) continue
      seen.add(c.id + c.label)
      out.push(c)
    }
  }
  return out
}

const noteIDs = new Set(['stack_mounts', 'stack_links', 'config_links'])

/** Checks that pass but carry a note the operator should read, such as data
 * a backup leaves out or CrowdSec links a move keeps. */
export function noteChecks(check: HostCheck, features: readonly FeatureName[]): PrerequisiteCheck[] {
  const seen = new Set<string>()
  const out: PrerequisiteCheck[] = []
  for (const name of features) {
    for (const c of check.features[name]?.checks ?? []) {
      if (!c.ok || !noteIDs.has(c.id) || !c.detail || seen.has(c.detail)) continue
      seen.add(c.detail)
      out.push(c)
    }
  }
  return out
}
