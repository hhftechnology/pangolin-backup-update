import { useEffect, useState, type FormEvent } from 'react'
import { ApiError, isRecord, parseProblem } from './api'
import { readHostChecks, type HostCheck } from './host-checks'
import { HostPrerequisites } from './HostPrerequisites'
import { Banner } from './yads/components/Banner'
import { readInventory, usesMountedKey, type Host, type Inventory } from './hosts-dns-api'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Field } from './yads/components/Field'
import { FileInput } from './yads/components/FileInput'
import { Input } from './yads/components/Input/Input'
import { Link } from './yads/components/Link'
import { Select } from './yads/components/Select'
import { Heading, Text } from './yads/components/Text'
import { apiFetch } from './auth'

const endpoint = '/api/v1/updates/apply'
const messages = {
  idle: 'No saved update result.',
  running: 'Updating Pangolin. Allow up to 15 minutes. Leaving this page does not cancel the update.',
  release_rejected: 'Could not verify the latest same-major upgrade. Check both versions and try again.',
  connection_failed: 'SSH failed. Check the host key, SSH user and selected private key.',
  prerequisites_missing: 'Nothing was changed. The VPS is missing software the update needs. Install it with the commands below, then try again.',
  preflight_failed: 'The stack, running version, SQLite checks or image pull failed before shutdown.',
  backup_failed: 'Preparation failed. The previous image is healthy. Check backup permissions and space.',
  updated: 'Pangolin runs the new image, its container is healthy and its SQLite database opens. Sign-in and public routes were not checked: sign in to Pangolin and open a route before you treat the update as done.',
  rolled_back: 'The new version failed to start, so the previous version and its pre-update files were put back automatically. Pangolin is running the previous version. The failed attempt is kept in the snapshot folder on the VPS.',
  recovery_required: 'The new version failed to start and the automatic rollback could not finish, so Pangolin is stopped. Keep it stopped. The pre-update snapshot and the failed attempt are on the VPS. Restore the snapshot under supervision. Verify the original login and routes before reopening traffic.',
  rollback_failed: 'Service state uncertain. Check the VPS immediately. Stop Pangolin before recovery. Never start the old image on changed data.',
  unknown: 'Outcome unknown. Inspect the VPS and its outcome file before retrying.',
}
type Status = { state: keyof typeof messages; host: string; hostId?: number; target: string; at: string; backup?: string }

async function readStatus(response: Response): Promise<Status> {
  if (!response.ok) throw await parseProblem(response, 'Could not check the update. Inspect the VPS before retrying.')
  const data: unknown = await response.json()
  if (!isRecord(data) || typeof data.state !== 'string' || !Object.hasOwn(messages, data.state) ||
    typeof data.host !== 'string' || typeof data.target !== 'string' || typeof data.at !== 'string' ||
    (data.backup !== undefined && (typeof data.backup !== 'string' || !/^pabu-[A-Z2-7]+$/.test(data.backup)))) {
    throw new Error('Unrecognized update result. Check the host before retrying.')
  }
  return data as Status
}

function tone(state: Status['state']): 'success' | 'info' | 'warning' | 'danger' {
  if (state === 'updated') return 'success'
  if (state === 'running') return 'info'
  if (state === 'recovery_required' || state === 'rollback_failed' || state === 'unknown') return 'danger'
  return 'warning'
}

export function ManagedUpgrade() {
  const [hosts, setHosts] = useState<Host[]>([])
  const [selected, setSelected] = useState(0)
  const [installed, setInstalled] = useState('')
  const [target, setTarget] = useState('')
  const [confirmation, setConfirmation] = useState('')
  const [file, setFile] = useState<File>()
  const [status, setStatus] = useState<Status>()
  const [sending, setSending] = useState(false)
  const [error, setError] = useState('')
  const [refresh, setRefresh] = useState(0)
  const [checks, setChecks] = useState<HostCheck[]>([])
  const [mounted, setMounted] = useState<Pick<Inventory, 'mountedKeyHosts'>>()
  const busy = sending || status?.state === 'running'
  const host = hosts.find(h => h.id === selected)
  const phrase = host && target ? 'UPDATE ' + host.ip + ' TO ' + target : ''

  useEffect(() => {
    const controller = new AbortController()
    readInventory(controller.signal).then(data => {
      if (controller.signal.aborted) return
      setHosts(data.hosts.filter(h => h.role !== 'destination' && h.revision))
      setMounted(data)
    }).catch(() => { if (!controller.signal.aborted) setError('Could not load saved hosts.') })
    readHostChecks(controller.signal).then(list => { if (!controller.signal.aborted) setChecks(list) }, () => undefined)
    return () => controller.abort()
  }, [refresh])

  useEffect(() => {
    if (sending) return
    const controller = new AbortController()
    let timer: number | undefined
    async function poll() {
      try {
        const next = await readStatus(await apiFetch(endpoint, {
          cache: 'no-store', signal: AbortSignal.any([controller.signal, AbortSignal.timeout(8000)]),
        }))
        if (controller.signal.aborted) return
        setStatus(next)
        if (next.state === 'running') timer = window.setTimeout(poll, 3000)
      } catch {
        if (!controller.signal.aborted) setError('Status unavailable. Check the VPS before retrying.')
      }
    }
    void poll()
    return () => { controller.abort(); window.clearTimeout(timer) }
  }, [sending, refresh])

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy || !host || !file || !phrase || confirmation !== phrase) return
    if (file.size > 12000) { setError('Select a private key smaller than 12 KB.'); return }
    setSending(true)
    setFile(undefined)
    setConfirmation('')
    setError('')
    try {
      setStatus(await readStatus(await apiFetch(endpoint, {
        method: 'POST', redirect: 'error', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ hostId: host.id, revision: host.revision, fingerprint: host.hostKeyFingerprint,
          installed, target, confirmation, privateKey: await file.text() }),
        signal: AbortSignal.timeout(15000),
      })))
    } catch (err) {
      setError(err instanceof ApiError && err.status < 500 ? err.message
        : 'The controller did not confirm whether the update started. Refresh the status below before you try again.')
      setRefresh(v => v + 1)
    } finally { setSending(false) }
  }

  return <Card padding={4} className="min-w-0 gap-4 wrap-anywhere sm:p-6">
    <Heading level={2} size="lg" id="managed-upgrade" tabIndex={-1}>Update Pangolin on a VPS</Heading>
    <Text>Use a private controller connection and a saved source VPS running Pangolin with SQLite in /opt/pangolin. The controller checks Python, Docker, Compose, disk space and permissions before it changes anything, and shows how to install what is missing. Confirm the release notes and schedule downtime.</Text>
    <Text color="subtle">The controller pulls the latest same-major image, stops Pangolin, verifies a private local copy of config and Compose files, then writes docker-compose.override.yml. If startup fails, it attempts to stop Pangolin for supervised recovery. Keep an off-host backup.</Text>
    <div role="status" className="flex flex-col gap-2 wrap-anywhere">
      {status && status.state !== 'idle' && <Banner type={tone(status.state)} title={messages[status.state]}>
        {status.host && status.host + ' → ' + status.target + ' · ' + new Date(status.at).toLocaleString()}
      </Banner>}
      {status?.state === 'idle' && <Text color="subtle">{messages.idle}</Text>}
      {status?.backup && <Text>Check {(hosts.find(h => h.id === status.hostId)?.stackPath || '/opt/pangolin')}/.pabu/{status.backup}/ on the VPS for the manifest and outcome.</Text>}
      {status?.state === 'updated' && <Link href="#settings/updates">Track this installed version</Link>}
      {error && <Text>{error}</Text>}
    </div>
    <div><Button appearance="secondary" disabled={sending} onClick={() => {
      setError(''); setRefresh(v => v + 1); setConfirmation(''); setFile(undefined)
    }}>Refresh hosts and status</Button></div>
    {hosts.length === 0 ? <Text>Save a source VPS with a verified SSH host fingerprint to enable updates. <Link href="#hosts/vps">Set up a host</Link></Text> :
      <form data-upgrade="" onSubmit={submit} className="flex flex-col gap-4">
        <Field label="VPS to update" nativeLabel={false} disabled={busy}>
          <Select placeholder="Choose a source VPS" value={selected || null} onValueChange={value => {
            setSelected(Number(value)); setFile(undefined); setConfirmation('')
          }}>
            {hosts.map(h => <Select.Item key={h.id} value={h.id}>{h.name} · {h.ip}</Select.Item>)}
          </Select>
        </Field>
        {host && <>
          <Text className="wrap-anywhere">Verify {host.sshUser}@{host.ip} on port {host.sshPort} with fingerprint {host.hostKeyFingerprint}</Text>
          <HostPrerequisites host={host} features={['upgrades']} disabled={busy}
            mountedKey={usesMountedKey(mounted, host)} report={checks.find(c => c.hostId === host.id)}
            onChecked={next => setChecks(list => [...list.filter(c => c.hostId !== next.hostId), next])} />
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label="Current Pangolin version" description="Type the version running now. The update stops before any change if the running container does not match."><Input required disabled={busy} name="currentVersion" value={installed} maxLength={63}
              onChange={e => { setInstalled(e.target.value); setConfirmation('') }} /></Field>
            <Field label="Latest stable target version"><Input required disabled={busy} name="targetVersion" value={target} maxLength={63}
              onChange={e => { setTarget(e.target.value); setConfirmation('') }} /></Field>
          </div>
          <Field label="One-time SSH private key" description="Choose an unencrypted key with Docker and stack directory access. The controller uses it in memory for this operation only.">
            <FileInput id="upgrade-key" disabled={busy} value={file ? [file] : []} onValueChange={files => setFile(files[0])} />
          </Field>
          {phrase && <Field label={'To confirm downtime and the update, type ' + phrase}>
            <Input disabled={busy} autoComplete="off" name="updateConfirmation" value={confirmation} onChange={e => setConfirmation(e.target.value)} />
          </Field>}
          <div><Button type="submit" className="h-auto min-h-8 whitespace-normal" disabled={busy || !status || !file || !installed || !phrase || phrase !== confirmation}>Back up and update Pangolin</Button></div>
        </>}
      </form>}
  </Card>
}
