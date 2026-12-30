import { useState } from 'react'
import { isRecord, requestJson } from './api'
import { AutomaticReleaseStatus } from './AutomaticReleaseStatus'
import { BackupSchedule } from './BackupSchedule'
import { ConfirmDialog } from './ConfirmDialog'
import { readInventory, type Host } from './hosts-dns-api'
import { useManaged, saveManaged, verifyRecoveryKey, type Managed } from './managed'
import { readHostChecks } from './host-checks'
import { MissingList } from './HostPrerequisites'
import { useResource } from './useResource'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Checkbox } from './yads/components/Checkbox'
import { Field } from './yads/components/Field'
import { FileInput } from './yads/components/FileInput'
import { Input } from './yads/components/Input'
import { Link } from './yads/components/Link'
import { Select } from './yads/components/Select'
import { Heading, Text } from './yads/components/Text'

function useChange(module: 'backups' | 'updates') {
  const resource = useManaged()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [success, setSuccess] = useState('')
  const [action, setAction] = useState<'activate' | 'disable'>()
  async function submit(input: () => Promise<object>, message: string) {
    if (!resource.data || busy || !action) return false
    setBusy(true)
    setSuccess('')
    setError('')
    try {
      const result = await saveManaged(module, { revision: resource.data.revision, action,
        ...(action === 'activate' ? await input() : {}) })
      if (result[module].enabled !== (action === 'activate')) throw new Error('Could not verify the change.')
      resource.setData(result)
      setSuccess(action === 'activate' ? message : 'Disabled. Existing records are preserved.')
      return true
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Unable to verify this change.')
      return false
    } finally {
      setBusy(false)
      setAction(undefined)
    }
  }
  const feedback = <>
    {resource.loading && <Text role="status">Checking settings…</Text>}
    {(resource.error || error) && <Banner type="danger" title={error || 'Settings unavailable'}>
      <Button appearance="secondary" onClick={() => { setError(''); setSuccess(''); resource.refresh() }}>Refresh settings</Button>
    </Banner>}
    {success && <Banner type="success" title={success} />}
  </>
  return { data: resource.data, busy, action, setAction, submit, feedback, setError }
}

async function generateKey(revision: number) {
  const value = await requestJson('/api/v1/managed/recovery-key', { method: 'POST', body: { action: 'generate', revision } })
  if (!isRecord(value) || typeof value.recipient !== 'string' || typeof value.identity !== 'string') throw new Error('Invalid key response.')
  const file = new Blob([value.identity + '\n'], { type: 'application/octet-stream' })
  const url = URL.createObjectURL(file)
  const anchor = document.createElement('a')
  anchor.href = url
  anchor.download = 'pangolin-recovery-' + Date.now() + '.txt'
  anchor.click()
  window.setTimeout(() => URL.revokeObjectURL(url), 30000)
  return value.recipient
}

export function pickBackupHost(hosts: readonly Host[], selected?: number, saved?: number): Host | undefined {
  // The disabled worker reports hostId 0, not undefined. A sole enrolled source
  // can be selected automatically, but never guess among multiple sources.
  const fallback = hosts.length === 1 && hosts[0]?.credentialRef ? hosts[0].id : undefined
  return hosts.find(h => h.id === (selected ?? (saved || fallback)))
}
export function BackupSetup({ readOnly }: { readOnly?: boolean }) {
  const control = useChange('backups')
  const inventory = useResource(readInventory)
  const [selected, select] = useState<number>()
  const [key, setKey] = useState<File>()
  const [recipient, setRecipient] = useState<string>()
  const [generating, setGenerating] = useState(false)
  const [saved, setSaved] = useState(false)
  const [time, setTime] = useState<string>()
  const browserZone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
  const [zone, setZone] = useState<string>()
  const [generated, setGenerated] = useState<string>()
  const [keyCheck, setKeyCheck] = useState<'idle' | 'checking' | 'matched' | 'mismatch'>('idle')
  const checks = useResource(readHostChecks)
  const settings = control.data?.backups
  const hosts = inventory.data?.hosts.filter(h => h.role !== 'destination') ?? []
  const host = pickBackupHost(hosts, selected, settings?.hostId)
  const mountedKey = !!host?.credentialRef && !!inventory.data?.credentialRefs.includes(host.credentialRef)
  const same = settings?.enabled && host && settings.hostId === host.id
  const at = time ?? settings?.time ?? ''
  const timezone = zone ?? settings?.timezone ?? browserZone
  const publicKey = recipient ?? settings?.recipient ?? ''
  // A key generated here must be read back from the saved file before backups can use it.
  const needsProof = !!generated && generated === publicKey.trim() && keyCheck !== 'matched'
  const locked = readOnly || control.busy || !control.data || generating
  async function apply() {
    const ok = await control.submit(async () => ({
      hostId: host?.id, hostRevision: host?.revision, privateKey: key ? await key.text() : '',
      time: at, timezone: at ? timezone : '', recipient: publicKey.trim(),
    }), 'VPS verified and capture enabled. Open Backups to confirm your first archive.')
    if (ok) {
      setKey(undefined); setSaved(false); setRecipient(undefined); setTime(undefined); setZone(undefined); select(undefined)
      setGenerated(undefined); setKeyCheck('idle')
    }
    checks.refresh()
  }
  async function proveKey(file: File | undefined) {
    if (!file || !control.data) return
    setKeyCheck('checking')
    try {
      const matches = await verifyRecoveryKey(control.data.revision, await file.text(), publicKey.trim())
      setKeyCheck(matches ? 'matched' : 'mismatch')
      if (matches) setSaved(true)
    } catch {
      setKeyCheck('idle')
      control.setError('Could not check the key file. Check the private controller connection and retry.')
    }
  }
  const zones = typeof Intl.supportedValuesOf === 'function' ? Intl.supportedValuesOf('timeZone') : [browserZone]
  const safety = settings?.safety
  return <>
    <Heading level={2} size="xl">Backups &amp; schedule</Heading>
    {control.feedback}
    <Card padding={4} className="min-w-0 gap-3 wrap-anywhere sm:p-6">
      <Heading level={3} size="lg">1. Choose where Pangolin runs</Heading>
      <Text>The dashboard signs in over SSH and copies Pangolin’s database and the rest of its folder: docker-compose.yml, .env and the config folder. It encrypts the copy in its own vault. The database can be up to 64 MiB.</Text>
      {settings?.enabled && <Text weight="semibold">{settings.managed ? 'Active stage ' + settings.stageId : 'Using the deployment source'}</Text>}
      <div className="flex flex-wrap items-center gap-3">
        <Link href="#hosts/vps">Add or edit a host</Link>
        <Link href="#backups">Open Backups</Link>
        {settings?.enabled && <Button appearance="secondary" disabled={locked} onClick={() => control.setAction('disable')}>Disable capture</Button>}
      </div>
      {inventory.error && <Button appearance="secondary" onClick={inventory.refresh}>Retry loading hosts</Button>}
      {!hosts.length && !inventory.loading && <Text>Add the server that runs Pangolin on Hosts &amp; DNS first. If Pangolin runs on this same machine, choose This machine there.</Text>}
      {hosts.length > 0 && <Field label="Backup source" nativeLabel={false}>
        <Select disabled={locked} placeholder="Select a host" value={host?.id ?? null}
          onValueChange={v => { select(Number(v)); setKey(undefined); setSaved(false) }}>
          {hosts.map(h => <Select.Item key={h.id} value={h.id}>{h.name} · {h.ip === inventory.data?.localHost ? 'this machine' : h.ip}</Select.Item>)}
        </Select>
      </Field>}
      {host && <>
        <Text className="wrap-anywhere">{host.sshUser}@{host.ip} · {host.hostKeyFingerprint}</Text>
        {mountedKey && <Text color="subtle" size="sm">The SSH key is already provisioned for this host. The controller stores it encrypted for scheduled runs; no upload is needed.</Text>}
        <Field label={mountedKey ? 'SSH private key (optional)' : 'SSH private key'} description={mountedKey
          ? 'Choose a key only to use a different one than the provisioned key.'
          : 'Use a dedicated account with Python 3 and database read access. The controller stores this key encrypted for scheduled runs.' + (same ? ' Leave blank to reuse the saved key for this unchanged host.' : '')}>
          <FileInput disabled={locked} value={key ? [key] : []} maxSize={12000} onValueChange={files => setKey(files[0])}
            onFileReject={() => control.setError('Choose a private key under 12 KB.')} />
        </Field>
      </>}
    </Card>
    <Card padding={4} className="min-w-0 gap-3 wrap-anywhere sm:p-6">
      <Heading level={3} size="lg">2. Secure recovery and choose a schedule</Heading>
      <Text>Enter your public hybrid age recipient or download a new private recovery key. The controller generates the key once and retains only the public recipient. Store the file offline.</Text>
      <Field label="Public age recipient">
        <Input autoComplete="off" disabled={locked} value={publicKey} onChange={event => { setRecipient(event.target.value); setSaved(false) }} />
      </Field>
      <div><Button appearance="secondary" disabled={locked} onClick={async () => {
        if (!control.data) return
        setGenerating(true)
        setSaved(false)
        try {
          const next = await generateKey(control.data.revision)
          setRecipient(next); setGenerated(next); setKeyCheck('idle')
        }
        catch { control.setError('Key generation failed. Check the private controller connection and retry.') }
        finally { setGenerating(false) }
      }} className="h-auto min-h-8 whitespace-normal">Download new recovery key</Button></div>
      {generated && generated === publicKey.trim() && <Card emphasis="subtle" padding={4} className="gap-2">
        <Text weight="semibold">Confirm you saved the key</Text>
        <Text>Choose the file you just downloaded. The controller checks that it unlocks this recipient and does not keep it. If the download did not appear, download a new key.</Text>
        <FileInput disabled={locked || keyCheck === 'checking'} maxSize={16000} onValueChange={files => { void proveKey(files[0]) }} />
        {keyCheck === 'checking' && <Text role="status">Checking the key file…</Text>}
        {keyCheck === 'matched' && <Banner type="success" title="The saved file matches. Keep it somewhere safe and offline." />}
        {keyCheck === 'mismatch' && <Banner type="danger" title="That file does not unlock this recipient. Choose the file you just downloaded." />}
      </Card>}
      <Checkbox disabled={locked || needsProof} checked={saved && !needsProof} onCheckedChange={v => setSaved(v === true)} label="I have the matching private recovery key stored safely" />
      <Checkbox disabled={locked} checked={!!at} onCheckedChange={v => setTime(v ? '02:15' : '')} label="Schedule daily backups" />
      {at && <div className="grid gap-3 sm:grid-cols-2">
        <Field label="Daily backup time" description="24-hour time, such as 02:15."><Input type="time" disabled={locked} value={at} onChange={e => setTime(e.target.value)} /></Field>
        <Field label="Time zone" description={timezone === browserZone ? 'Your browser’s time zone' : 'Browser: ' + browserZone}>
          <Input disabled={locked} value={timezone} list="backup-time-zones" maxLength={64} onChange={e => setZone(e.target.value)} />
          <datalist id="backup-time-zones">{zones.map(z => <option key={z} value={z} />)}</datalist>
        </Field>
      </div>}
      {safety && <Text color="subtle" size="sm">
        From your controller settings: alert after {safety.freshnessHours || 'no'} hours without a backup · {safety.maxRetries} retries ·
        catch-up {safety.catchUp ? 'on' : 'off'} · keep newest {safety.keepRecent || '7'} · {safety.secondaryVault ? 'secondary vault copy on' : 'no secondary vault'} ·
        capture budget {safety.captureTimeout || '5m'}.
      </Text>}
      {host && <MissingList title={host.name} check={checks.data?.find(c => c.hostId === host.id)} features={['backups']} />}
      <div><Button disabled={locked || needsProof || !host?.revision || (!key && !same && !mountedKey) || !publicKey.trim() || !saved}
        onClick={() => control.setAction('activate')}>Review backup settings</Button></div>
    </Card>
    <ConfirmDialog open={!!control.action} busy={control.busy} destructive={control.action === 'disable'}
      onOpenChange={open => { if (!open) control.setAction(undefined) }} onConfirm={() => { void apply() }}
      title={control.action === 'disable' ? 'Disable backup capture?' : 'Verify the VPS and enable capture?'}
      description={control.action === 'disable' ? 'Manual and scheduled capture stop. Archived files stay in the vault. Keep the recovery keys.' :
        'The controller first checks that ' + host?.name + ' has everything backups need, then replaces the current capture configuration' + (at ? ' with a daily backup at ' + at + ' ' + timezone + '.' : ' for manual capture.') + ' Existing pause and cadence overrides may apply. Check the effective schedule below.'}
      confirmLabel={control.action === 'disable' ? 'Disable' : 'Verify and activate'} />
    <BackupSchedule key={control.data?.revision} readOnly={readOnly} />
    <div className="flex flex-wrap gap-4"><Link href="#backups">Manage archives and history</Link><Link href="#incident">Review recovery evidence</Link></div>
  </>
}

export function UpdateSetup({ readOnly }: { readOnly?: boolean }) {
  const control = useChange('updates')
  const [version, setVersion] = useState<string>()
  const last = useResource(async signal => {
    const status = await requestJson('/api/v1/updates/apply', { signal })
    return isRecord(status) && status.state === 'updated' && typeof status.installed === 'string' ? status.installed : ''
  })
  const active: Managed['updates'] | undefined = control.data?.updates
  const installed = version ?? (last.data || active?.installed || '')
  const locked = control.busy || readOnly || !control.data
  return <>
    <Heading level={2} size="xl">Update settings</Heading>
    {control.feedback}
    <Card padding={4} className="min-w-0 gap-3 wrap-anywhere sm:p-6">
      <Heading level={3} size="lg">Automatic release checks</Heading>
      <Text>{active?.enabled ? 'Tracking Pangolin ' + active.installed + '.' : 'Automatic checks are off.'} Daily checks compare your installed version with upstream releases. Installation requires separate approval on Updates.</Text>
      {last.data && <Text>Last successful VPS upgrade installed {last.data}. Confirm this matches your deployment.</Text>}
      <form className="flex flex-wrap items-end gap-3" onSubmit={e => { e.preventDefault(); control.setAction('activate') }}>
        <Field label="Version to track" className="max-w-80">
          <Input disabled={locked} value={installed} onChange={e => setVersion(e.target.value)} placeholder="1.28.3" maxLength={62}
            pattern="v?(0|[1-9][0-9]*)[.](0|[1-9][0-9]*)[.](0|[1-9][0-9]*)" required />
        </Field>
        <Button disabled={locked} type="submit">Review update settings</Button>
        {active?.enabled && <Button type="button" disabled={locked} appearance="secondary" onClick={() => control.setAction('disable')}>Disable automatic checks</Button>}
      </form>
    </Card>
    <ConfirmDialog open={!!control.action} busy={control.busy} onOpenChange={open => { if (!open) control.setAction(undefined) }}
      title={control.action === 'disable' ? 'Disable daily checks?' : 'Track Pangolin ' + installed + '?'}
      description="This changes release monitoring immediately. Your VPS stays on its current version."
      confirmLabel={control.action === 'disable' ? 'Disable' : 'Activate checks'}
      onConfirm={() => { void control.submit(async () => ({ version: installed }), 'Daily release checks enabled.') }} />
    <AutomaticReleaseStatus key={control.data?.revision} />
    <div className="flex flex-wrap gap-4"><Link href="#updates">Compare versions and update a VPS</Link><Link href="#backups">Check the recovery point</Link></div>
  </>
}
