import { ManagedMigration } from './ManagedMigration'
import { isMoveMode, ManualMoveSteps, type MoveMode } from './MoveModes'
import type { RehearsalDraft } from './hosts-dns-api'
import { useEffect, useRef, useState } from 'react'
import { ApiError, isRecord, isValidSha256, requestJson } from './api'
import { Badge } from './yads/components/Badge'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Link } from './yads/components/Link'
import { Card } from './yads/components/Card'
import { Heading, Text } from './yads/components/Text'

const blockers: Record<string, string> = {
  source_and_destination_preflight_required: 'Verify SSH identity, capacity, and port ownership on both VPS hosts.',
  authoritative_dns_required: 'Verify authoritative DNS and the current A records.',
  destination_service_verification_required: 'Verify the destination services and unchanged hostname before moving traffic.',
  verified_restore_required: 'Attach current, verified isolated recovery evidence.',
  managed_route_checks_required: 'Ask the controller operator to configure PABU_MOVE_CHECKS for these names, Newt peers and recovery profile.',
  cutover_not_available: 'The rehearsal itself leaves traffic unchanged.',
  manual_dns_record: 'This DNS provider is check-only. The controller will not change its records; an assisted or manual move works with it.',
  record_already_points_to_candidate: 'At least one selected A record already points to the candidate address.',
  sibling_address_record_not_selected: 'Check other A or AAAA records at the same name. Unselected records will stay unchanged.',
  manual_move_selected: 'This move is set to Manual. The controller runs no move for it.',
  move_mode_not_offered: 'This controller no longer offers the saved move mode. Save the draft again with another mode.',
}
const recovery = {
  'not-attached': 'No recovery evidence attached',
  'not-current': 'Recovery evidence not current',
  'isolated-only': 'Verified isolated recovery only',
} as const

type Gate = { planSha256: string; recovery: keyof typeof recovery; archiveSha256?: string; blockers: string[]; managedDashboard?: string; sourceIpv4?: string; destinationIpv4?: string; moveMode: MoveMode }

function serviceAddress(value: unknown): string | undefined {
  return typeof value === 'string' && /^(?:(?:25[0-5]|2[0-4]\d|1?\d?\d)\.){3}(?:25[0-5]|2[0-4]\d|1?\d?\d)$/.test(value) ? value : undefined
}

function readGate(raw: unknown, revision: number): Gate {
  if (!isRecord(raw) || raw.revision !== revision || raw.cutoverAllowed !== false || !isValidSha256(raw.planSha256) ||
    (raw.recovery !== 'not-attached' && raw.recovery !== 'not-current' && raw.recovery !== 'isolated-only') ||
    (raw.recovery === 'isolated-only' ? !isValidSha256(raw.archiveSha256) : raw.archiveSha256 !== undefined) ||
    !Array.isArray(raw.blockers) || raw.blockers.length === 0 || raw.blockers.length > 24 ||
    !raw.blockers.every((item: unknown) => typeof item === 'string' && /^[a-z_]{1,80}$/.test(item))) {
    throw new Error('Invalid migration gate')
  }
  const managedDashboard = raw.recovery === 'isolated-only' && !raw.blockers.includes('verified_restore_required') &&
    typeof raw.managedDashboard === 'string' ? raw.managedDashboard : undefined
  return { planSha256: raw.planSha256, recovery: raw.recovery, archiveSha256: raw.archiveSha256 as string | undefined, managedDashboard,
    blockers: [...new Set<string>(raw.blockers)],
    sourceIpv4: serviceAddress(raw.sourceServiceIpv4), destinationIpv4: serviceAddress(raw.destinationServiceIpv4),
    moveMode: isMoveMode(raw.moveMode) ? raw.moveMode : 'automatic' }
}

export function MigrationGateReview({ draft }: { draft: RehearsalDraft }) {
  const { revision } = draft
  const request = useRef<AbortController | null>(null)
  const [busy, setBusy] = useState(false)
  const [problem, setProblem] = useState('')
  const [gate, setGate] = useState<Gate>()
  useEffect(() => () => request.current?.abort(), [])

  async function check() {
    if (request.current) return
    const controller = new AbortController()
    request.current = controller
    setBusy(true)
    setProblem('')
    setGate(undefined)
    try {
      const value = await requestJson('/api/v1/rehearsal-draft/migration-gate/' + revision, { signal: controller.signal, timeoutMs: 20_000 })
      const result = readGate(value, revision)
      if (!controller.signal.aborted) setGate(result)
    } catch (error) {
      if (!controller.signal.aborted) setProblem(error instanceof ApiError && (error.status === 409 || error.status === 404)
        ? 'The saved revision or its recovery evidence could not be reviewed. Reload the draft or retry when the vault is available.'
        : 'Could not verify the migration review. No changes were made.')
    } finally {
      request.current = null
      if (!controller.signal.aborted) setBusy(false)
    }
  }

  return <Card padding={4} className="gap-3 sm:p-6">
    <Heading id="migration-outcome" tabIndex={-1} className="scroll-mt-4" level={3} size="lg">Migration outcome</Heading>
    <Text color="subtle">Explicitly check saved revision {revision} and its attached recovery evidence. This review does not deploy, change DNS, or authorize cutover.</Text>
    <div><Button type="button" appearance="secondary" disabled={busy} onClick={() => { void check() }}>
      {busy ? 'Reviewing…' : 'Review saved migration'}
    </Button></div>
    {problem && <Banner type="warning" title={problem} />}
    <div role="status" aria-label="Migration gate result" className="flex min-w-0 flex-col items-start gap-2">
      {gate && <>
        <Badge color="amber" className="max-w-full whitespace-normal">Review only · DNS unchanged</Badge>
        <Badge className="max-w-full whitespace-normal">{recovery[gate.recovery]}</Badge>
        <Text>{gate.recovery === 'isolated-only' ? 'Verify destination services and public DNS independently. Keep the original host available.' : 'Rehearse a restore in isolation and attach the current recovery record before reviewing again.'}</Text>
        <div className="flex flex-wrap gap-3">
          <Link href="#backups">Review recovery records</Link>
          <Link href="#hosts/domains">Check current DNS</Link>
          <Link href="#activity">Review migration history</Link>
        </div>
        <Text className="wrap-anywhere">Review fingerprint: {gate.planSha256}</Text>
        {gate.archiveSha256 && <Text className="wrap-anywhere">Verified isolated archive: {gate.archiveSha256}</Text>}
        <Heading level={4} size="base">Rehearsal checks</Heading>
        <ul className="list-disc ps-5">
          {gate.blockers.map(code => <li key={code}>{Object.hasOwn(blockers, code) ? blockers[code] : 'An additional check remains unverified.'}</li>)}
        </ul>
      </>}
    </div>
    {gate && gate.moveMode === 'manual' && <ManualMoveSteps draft={draft} />}
    {gate && gate.moveMode !== 'manual' && <ManagedMigration draft={draft} digest={gate.planSha256} dashboard={gate.managedDashboard} sourceIpv4={gate.sourceIpv4} destinationIpv4={gate.destinationIpv4} assisted={gate.moveMode === 'assisted'} />}
  </Card>
}

