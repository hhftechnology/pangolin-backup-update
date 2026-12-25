import { useEffect, useState, type FormEvent } from 'react'
import { ApiError, isRecord, requestJson } from './api'
import { readHostChecks, type HostCheck } from './host-checks'
import { MissingList } from './HostPrerequisites'
import type { RehearsalDraft } from './hosts-dns-api'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Checkbox } from './yads/components/Checkbox'
import { Field } from './yads/components/Field/Field'
import { FileInput } from './yads/components/FileInput'
import { Input } from './yads/components/Input/Input'
import { Heading, Text } from './yads/components/Text'

const outcomes: Record<string, string> = {
  interrupted: 'Controller restarted during the move. Check both hosts and DNS before taking any further action.',
  unchanged: 'Preflight stopped before changing hosts or DNS. Check the reported requirement and review again.',
  restored: 'The source is healthy again. DNS was unchanged. Inspect the retained backup and staging paths before retrying.',
  'check-source': 'DNS was unchanged. Check source services now. Restart the source only after confirming the destination is offline.',
  'check-destination': 'DNS unchanged. Confirm the source remains stopped and inspect destination services. Before restarting the source, stop the destination and reconcile any new writes.',
  'check-writers': 'Source shutdown could not be confirmed. Prevent writes on both hosts immediately. Reconcile data and check every DNS record before resuming service on one host.',
  'check-dns': 'Keep the source stopped. Check each Cloudflare record against the list below, including the last attempted change. Verify destination health and finish routing traffic there.',
  complete: 'Source stopped. Check propagation, routes, Newt connections and protection. Update the inventory and backup target before retiring the old VPS.',
}

const assistedOutcomes: Record<string, string> = {
  complete: 'Public DNS shows the destination for every name, and the source is stopped. Check routes, Newt connections and protection. Update the inventory and backup target before retiring the old VPS.',
  'check-dns': 'The source stays stopped and the destination is running. Change any record still pointing at the old address, check public DNS, and verify the destination before you rely on it.',
}

type Status = { running: boolean; stage: string; outcome: string; changed: number; waiting: boolean }
type Access = { path: string; sshUser: string; owner: string; group: string; uid: number; gid: number; mode: string }

function readAccess(value: unknown): Access {
  if (!isRecord(value) || typeof value.path !== 'string' || !/^\/[A-Za-z0-9._/-]{1,200}$/.test(value.path) || value.path.includes('..') || typeof value.sshUser !== 'string' || !value.sshUser ||
    typeof value.owner !== 'string' || !value.owner || typeof value.group !== 'string' || !value.group ||
    !Number.isSafeInteger(value.uid) || !Number.isSafeInteger(value.gid) ||
    typeof value.mode !== 'string' || !/^07[0-7][0145]$/.test(value.mode)) throw new Error('Invalid destination access review.')
  return value as Access
}
// kept names the root-only copies a move leaves beside the Pangolin folder.
function kept(path: string): string {
  const parent = path.slice(0, path.lastIndexOf('/')) || ''
  return parent + '/.pabu-source and ' + parent + '/.pabu-stage'
}

function parseStatus(value: unknown, revision: number): Status {
  if (!isRecord(value) || value.revision !== revision || typeof value.running !== 'boolean' || typeof value.stage !== 'string' ||
    typeof value.outcome !== 'string' || typeof value.changed !== 'number' || !Number.isSafeInteger(value.changed)) throw new Error()
  return { running: value.running, stage: value.stage, outcome: value.outcome, changed: value.changed, waiting: value.waiting === true }
}

// sourceIpv4 and destinationIpv4 are the public service addresses the
// controller checks and points DNS at. They can differ from the SSH addresses
// when a host uses private VPC or tailnet SSH with an enrolled public IPv4.
export function ManagedMigration({ draft, digest, dashboard, sourceIpv4, destinationIpv4, assisted = false }: {
  draft: RehearsalDraft; digest: string; dashboard?: string; sourceIpv4?: string; destinationIpv4?: string
  // assisted moves wait for the operator's DNS change instead of writing
  // Cloudflare records, so they take no token and accept any DNS provider.
  assisted?: boolean
}) {
  const [confirmation, setConfirmation] = useState('')
  const [access, setAccess] = useState<Access>()
  const [accepted, setAccepted] = useState(false)
  const [status, setStatus] = useState<Status>()
  const [busy, setBusy] = useState(false)
  const [problem, setProblem] = useState('')
  const [refresh, setRefresh] = useState(0)
  const [checks, setChecks] = useState<HostCheck[]>()
  async function loadChecks() {
    try { setChecks(await readHostChecks()) } catch { setChecks(undefined) }
  }
  const path = '/api/v1/managed-migration/' + draft.revision
  const target = draft.selection.destinationIpv4 ?? ''
  const phrase = 'MOVE ' + target
  const addressed = !!sourceIpv4 && !!destinationIpv4 && destinationIpv4 === target && sourceIpv4 !== destinationIpv4
  const eligible = dashboard && addressed && draft.records.some(r => r.name === dashboard) && draft.records.every(r =>
    (assisted || r.provider === 'cloudflare') && r.recordType === 'A' && !r.name.startsWith('*.') && r.sourceIp === sourceIpv4 && !!r.destinationIp)
    && !draft.blockers.includes('sibling_address_record_not_selected')
  const via = (ssh: string, service?: string) => service && service !== ssh ? 'SSH ' + ssh + ' · public ' + service : ssh

  useEffect(() => {
    if (busy) return
    const controller = new AbortController()
    let timer: number
    async function poll() {
      try {
        const next = parseStatus(await requestJson(path, { signal: controller.signal }), draft.revision)
        if (controller.signal.aborted) return
        setStatus(next)
        if (next.running) timer = window.setTimeout(poll, 3000)
      } catch {
        if (!controller.signal.aborted) setProblem('Status unavailable. Check both hosts and Cloudflare before attempting another move.')
      }
    }
    void poll()
    return () => { controller.abort(); window.clearTimeout(timer) }
  }, [busy, path, draft.revision, refresh])

  async function stopWaiting() {
    if (busy) return
    setBusy(true)
    try {
      await requestJson(path + '/stop-waiting', { method: 'POST', timeoutMs: 10000, body: {} })
    } catch (error) {
      setProblem(error instanceof ApiError && error.status < 500 ? error.message : 'Could not stop waiting. Check the move status.')
    } finally {
      setBusy(false)
    }
  }

  async function start(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy || status?.running || !eligible || (access && (!accepted || confirmation !== phrase))) return
    const form = event.currentTarget
    const data = new FormData(form)
    const source = data.get('source')
    const destination = data.get('destination')
    if (!(source instanceof File) || !source.size || !(destination instanceof File) || !destination.size || source.size + destination.size > 14000) {
      setProblem('Select two private key files under 14 KB combined.')
      return
    }
    setBusy(true)
    setProblem('')
    try {
      const keys = { dashboard, planSha256: digest,
        sourceKey: await source.text(), destinationKey: await destination.text(),
      }
      if (!access) {
        setAccess(readAccess(await requestJson(path + '/preflight', { method: 'POST', timeoutMs: 60_000, body: keys })))
        setChecks(undefined)
        return
      }
      const result = await requestJson(path, { method: 'POST', timeoutMs: 20000, body: {
        ...keys, confirmation, confirmedAccess: access, ...(assisted ? {} : { token: data.get('token') }),
      } })
      setStatus(parseStatus(result, draft.revision))
    } catch (error) {
      if (!access) void loadChecks()
      setProblem(error instanceof ApiError && error.status < 500 ? error.message
        : !access ? 'Could not verify destination access. No move was requested.'
        : 'Start result unknown. Check status and both hosts before retrying.')
    } finally {
      if (access) { form.reset(); setAccess(undefined); setAccepted(false) }
      setConfirmation('')
      setBusy(false)
    }
  }

  return <div className="flex min-w-0 flex-col gap-3 wrap-anywhere">
    <Heading level={4} size="base">{assisted ? 'Move the live stack, then change DNS yourself' : 'Move the live stack'}</Heading>
    <Text>{assisted
      ? 'This operation stops the source, verifies an offline copy and starts the destination. Once the destination passes its checks, you change each record at your DNS provider and the controller waits until public DNS shows the new address.'
      : 'This operation stops the source, verifies an offline copy and starts the destination. DNS changes require current recovery proof, trusted dashboard HTTPS, matching resource markers, recent Newt handshakes and CrowdSec enforcement when enabled.'}</Text>
    <Text color="subtle">Use a separate controller over HTTPS or localhost. Both hosts need Docker Compose, non-root SSH with root access through the pabu-host helper (Hosts & DNS shows how to set it up), GNU tools and free disk space. Both hosts need Python 3.8 or newer. The source needs a trusted Pangolin project (in /opt/pangolin unless you set another folder in Hosts & DNS) with local bind mounts, no symlinks or external data. The move installs it in the same folder on the destination, which must not exist yet. Mounted rehearsal credentials are optional.</Text>
    <Text color="subtle">{assisted
      ? 'Select every source record. Use individual A names at any provider, one address per name, pointing at the source\'s public IPv4. Include the dashboard. Lower their TTL ahead of time, freeze other changes and keep an independent backup.'
      : 'Select every source record. Use individual Cloudflare DNS-only A names, one address per name, pointing at the source\'s public IPv4. Include the dashboard. Freeze other changes and keep an independent backup.'}</Text>
    <Text color="subtle">Private VPC or tailnet SSH works when the host's SSH enrollment also names its public serviceIPv4. The controller then uses SSH on the private address and checks and points DNS at the public one.</Text>
    {problem && <Banner type="warning" title={problem} />}
    {checks && <div className="flex flex-col gap-3">
      <MissingList title={'Source ' + draft.source.name} check={checks.find(c => c.hostId === draft.source.id)} features={['migrationSource']} />
      <MissingList title={'Destination ' + draft.destination.name} check={checks.find(c => c.hostId === draft.destination.id)} features={['migrationDestination']} />
    </div>}
    {status && status.stage !== 'idle' && <div role="status" className="flex flex-col gap-2">
      <Text weight="semibold">{status.stage} · {status.changed} of {draft.records.length} {assisted ? 'names show the destination in public DNS' : 'DNS changes verified'}</Text>
      {!status.running && <Text>{assisted && Object.hasOwn(assistedOutcomes, status.outcome) ? assistedOutcomes[status.outcome]
        : Object.hasOwn(outcomes, status.outcome) ? outcomes[status.outcome] : 'Check both hosts and DNS before proceeding.'}</Text>}
      {status.waiting && <Text>Change each record below to {target} at your DNS provider now. Your sites stay down until the change is visible. The source stays stopped.</Text>}
      {draft.records.map(r => <Text key={r.id} className="wrap-anywhere">{r.name} · {r.sourceIp} → {r.destinationIp}</Text>)}
      {status.waiting && <div><Button type="button" appearance="secondary" disabled={busy} onClick={() => { void stopWaiting() }}>Stop waiting</Button></div>}
      {status.waiting && <Text size="sm" color="subtle">Stop waiting only ends the wait. The destination keeps running and the source stays stopped, so you finish the DNS change yourself.</Text>}
    </div>}
    {problem && <div><Button type="button" appearance="secondary" onClick={() => { setProblem(''); setRefresh(n => n + 1) }}>Refresh status</Button></div>}
    {!eligible && <Banner type="warning" title={dashboard && !addressed
      ? 'Move blocked. Both hosts need a public IPv4: a public SSH address, or a private SSH address whose enrollment names serviceIPv4. The destination public IPv4 must match the saved draft.'
      : 'Move blocked. Review recovery evidence, configured route checks and the selected DNS records.'} />}
    {eligible && status && !status.running && !problem && ['','unchanged','restored'].includes(status.outcome) &&
      <form className="flex flex-col gap-3" autoComplete="off" onSubmit={start}
        onChange={event => {
          if (event.target instanceof HTMLInputElement && event.target.type === 'file') {
            setAccess(undefined); setAccepted(false); setConfirmation('')
          }
        }}>
        <Text>Reviewed Pangolin dashboard: {dashboard}</Text>
        <Text color="subtle">{assisted ? 'Provide unencrypted private keys for this run only. The controller keeps them in memory. No DNS token is needed.'
          : 'Provide unencrypted private keys and a zone-scoped DNS Edit token for this run only. The controller keeps these credentials in memory.'}</Text>
        <Field label={'Source key · ' + via(draft.source.ip, sourceIpv4)}><FileInput name="source" required disabled={busy} /></Field>
        <Field label={'Destination key · ' + via(draft.destination.ip, destinationIpv4)}><FileInput name="destination" required disabled={busy} /></Field>
        {!access ? <>
          <Text>Check both SSH logins and root access, the unused Pangolin folder and matching owner and group IDs. This check makes no changes.</Text>
          <div><Button type="submit" disabled={busy}>{busy ? 'Checking access…' : 'Check destination access'}</Button></div>
        </> : <>
        <Heading level={5} size="base">Confirm destination access</Heading>
        <Text>{via(draft.destination.ip, destinationIpv4)} · {access.path} · SSH user {access.sshUser} with root access</Text>
        <Text>Owner {access.owner} (UID {access.uid}) · Group {access.group} (GID {access.gid}) · Mode {access.mode}</Text>
        <Checkbox checked={accepted} disabled={busy} onCheckedChange={v => { setAccepted(v === true); setConfirmation('') }}
          label="I confirm this destination folder, SSH user, owner, group and permissions" />
        {!assisted && <Field label="Cloudflare API token"><Input type="password" name="token" autoComplete="new-password" maxLength={512} required disabled={busy} /></Field>}
        <Banner type="warning" title={assisted ? 'Expect downtime until your DNS change is visible' : 'Expect downtime and live DNS changes'}>
          Root-only backups remain in {kept(access.path)}. After destination startup begins the source stays stopped even on failure. Keep the controller running. The last recorded step survives a controller restart.{assisted ? ' The controller waits up to 4 hours for your DNS change, and other host work waits with it.' : ''}
        </Banner>
        <Field label={'Type ' + phrase + ' within 10 minutes of review'}>
          <Input name="moveConfirmation" value={confirmation} onChange={e => setConfirmation(e.target.value)} required disabled={busy} />
        </Field>
        <div><Button type="submit" className="h-auto min-h-8 whitespace-normal" disabled={busy || !accepted || confirmation !== phrase}>{busy ? 'Submitting…' : assisted ? 'Stop source, move stack and wait for my DNS change' : 'Stop source, move stack and switch DNS'}</Button></div>
        </>}
      </form>}
  </div>
}
