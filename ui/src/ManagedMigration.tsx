import { useEffect, useState, type FormEvent } from 'react'
import { ApiError, isRecord, requestJson } from './api'
import type { RehearsalDraft } from './hosts-dns-api'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Field } from './yads/components/Field/Field'
import { FileInput } from './yads/components/FileInput'
import { Input } from './yads/components/Input/Input'
import { Select } from './yads/components/Select'
import { Heading, Text } from './yads/components/Text'

const outcomes: Record<string, string> = {
  interrupted: 'Controller restarted during the move. Check both hosts and DNS before taking any further action.',
  unchanged: 'Preflight stopped before changing hosts or DNS. Check the reported requirement and review again.',
  restored: 'The source is healthy again. DNS was unchanged. Inspect the retained backup and staging paths before retrying.',
  'check-source': 'DNS was unchanged. Check source services now. Restart the source only after confirming the destination is offline.',
  'check-destination': 'Source stopped. DNS unchanged. Inspect destination services. Before restarting the source, stop the destination and reconcile any new writes.',
  'check-dns': 'Keep the source stopped. Check each Cloudflare record against the list below, including the last attempted change. Verify destination health and finish routing traffic there.',
  complete: 'Source stopped. Check propagation, routes, Newt connections and protection. Update the inventory and backup target before retiring the old VPS.',
}

type Status = { running: boolean; stage: string; outcome: string; changed: number }
function parseStatus(value: unknown, revision: number): Status {
  if (!isRecord(value) || value.revision !== revision || typeof value.running !== 'boolean' || typeof value.stage !== 'string' ||
    typeof value.outcome !== 'string' || typeof value.changed !== 'number' || !Number.isSafeInteger(value.changed)) throw new Error()
  return { running: value.running, stage: value.stage, outcome: value.outcome, changed: value.changed }
}

export function ManagedMigration({ draft, digest }: { draft: RehearsalDraft; digest: string }) {
  const [dashboard, setDashboard] = useState(draft.records[0]?.name ?? '')
  const [confirmation, setConfirmation] = useState('')
  const [status, setStatus] = useState<Status>()
  const [busy, setBusy] = useState(false)
  const [problem, setProblem] = useState('')
  const [refresh, setRefresh] = useState(0)
  const path = '/api/v1/managed-migration/' + draft.revision
  const phrase = 'MOVE ' + draft.destination.ip
  const eligible = draft.destination.ip === draft.selection.destinationIpv4 && draft.records.every(r =>
    r.provider === 'cloudflare' && r.recordType === 'A' && !r.name.startsWith('*.') && r.sourceIp === draft.source.ip && !!r.destinationIp)
    && !draft.blockers.includes('sibling_address_record_not_selected')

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

  async function start(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy || confirmation !== phrase || status?.running || !eligible) return
    const form = event.currentTarget
    const data = new FormData(form)
    const source = data.get('source')
    const destination = data.get('destination')
    if (!(source instanceof File) || !(destination instanceof File) || source.size + destination.size > 14000) {
      setProblem('Select two private key files under 14 KB combined.')
      return
    }
    setBusy(true)
    setProblem('')
    try {
      const result = await requestJson(path, { method: 'POST', timeoutMs: 20000, body: {
        dashboard, confirmation, planSha256: digest, token: data.get('token'),
        sourceKey: await source.text(), destinationKey: await destination.text(),
      } })
      setStatus(parseStatus(result, draft.revision))
    } catch (error) {
      setProblem(error instanceof ApiError && error.status < 500
        ? 'Request rejected. Check credentials, selected names and active operations, then review the saved migration again.'
        : 'Start result unknown. Check status and both hosts before retrying.')
    } finally {
      form.reset()
      setConfirmation('')
      setBusy(false)
    }
  }

  return <div className="flex min-w-0 flex-col gap-3 wrap-anywhere">
    <Heading level={4} size="base">Move the live stack</Heading>
    <Text>This separate operation stops the source, copies an offline backup, checks its SHA-256 and extracted files, then starts the destination. Cloudflare changes only after the dashboard passes trusted HTTPS and setup checks.</Text>
    <Text color="subtle">Use a separate controller over HTTPS or localhost. Both hosts need Docker Compose, non-root SSH with passwordless sudo, GNU tools and free disk space. The source needs Python 3 and a trusted /opt/pangolin project named pangolin with local bind mounts, no symlinks or external data. The destination must be empty. Mounted rehearsal credentials are optional.</Text>
    <Text color="subtle">Select every source record. Use individual Cloudflare DNS-only A names, one address per name, matching the public SSH IPv4 addresses. Include the dashboard. Freeze other changes and keep an independent backup.</Text>
    {problem && <Banner type="warning" title={problem} />}
    {status && status.stage !== 'idle' && <div role="status" className="flex flex-col gap-2">
      <Text weight="semibold">{status.stage} · {status.changed} of {draft.records.length} DNS changes verified</Text>
      {!status.running && <Text>{Object.hasOwn(outcomes, status.outcome) ? outcomes[status.outcome] : 'Check both hosts and DNS before proceeding.'}</Text>}
      {draft.records.map(r => <Text key={r.id} className="wrap-anywhere">{r.name} · {r.sourceIp} → {r.destinationIp}</Text>)}
    </div>}
    {problem && <div><Button type="button" appearance="secondary" onClick={() => { setProblem(''); setRefresh(n => n + 1) }}>Refresh status</Button></div>}
    {!eligible && <Banner type="warning" title="This selection does not meet the live move requirements." />}
    {eligible && status && !status.running && !problem && ['','unchanged','restored'].includes(status.outcome) &&
      <form className="flex flex-col gap-3" autoComplete="off" onSubmit={start}>
        <Field label="Pangolin dashboard hostname" nativeLabel={false}>
          <Select value={dashboard} disabled={busy} onValueChange={v => setDashboard(String(v))}>
            {draft.records.map(r => <Select.Item key={r.id} value={r.name}>{r.name}</Select.Item>)}
          </Select>
        </Field>
        <Text color="subtle">Provide unencrypted private keys and a zone-scoped DNS Edit token for this run only. The controller keeps these credentials in memory.</Text>
        <Field label={'Source key · ' + draft.source.ip}><FileInput name="source" required disabled={busy} /></Field>
        <Field label={'Destination key · ' + draft.destination.ip}><FileInput name="destination" required disabled={busy} /></Field>
        <Field label="Cloudflare API token"><Input type="password" name="token" autoComplete="new-password" maxLength={512} required disabled={busy} /></Field>
        <Banner type="warning" title="Expect downtime and live DNS changes">
          Root-only backups remain in /opt/.pabu-source and /opt/.pabu-stage. After destination startup begins the source stays stopped even on failure. Keep the controller running. The last recorded step survives a controller restart.
        </Banner>
        <Field label={'Type ' + phrase + ' within 10 minutes of review'}>
          <Input name="moveConfirmation" value={confirmation} onChange={e => setConfirmation(e.target.value)} required disabled={busy} />
        </Field>
        <div><Button type="submit" className="h-auto min-h-8 whitespace-normal" disabled={busy || confirmation !== phrase}>{busy ? 'Submitting…' : 'Stop source, move stack and switch DNS'}</Button></div>
      </form>}
  </div>
}
