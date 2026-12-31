import { useState } from 'react'
import { CheckCircle2, CircleAlert } from 'lucide-react'
import { CopyButton } from './CopyButton'
import { formatDateTime } from './format'
import {
  featureLabels, featuresForRole, missingChecks, noteChecks, runHostCheck,
  type FeatureName, type HostCheck, type PrerequisiteCheck,
} from './host-checks'
import type { Host } from './hosts-dns-api'
import { Badge } from './yads/components/Badge'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Field } from './yads/components/Field'
import { FileInput } from './yads/components/FileInput'
import { Icon } from './yads/components/Icon'
import { Heading, Text } from './yads/components/Text'

function FixCommand({ check }: { check: PrerequisiteCheck }) {
  const command = check.fix ?? ''
  // A fix that starts with a word like "Install" or "Free" is advice, not a command.
  const runnable = /^(sudo (apt-get|dnf|apk|pacman|zypper|systemctl|rc-update|install) |su -c |cd "\$\(mktemp -d\)" && curl -fsSLO https:\/\/github\.com\/hhftechnology\/pangolin-backup-update\/releases\/download\/)/.test(command)
  return <li className="flex min-w-0 flex-col gap-1">
    <Text weight="semibold">{check.label}</Text>
    {check.detail && <Text color="subtle" size="sm">{check.detail}</Text>}
    {command && (runnable ? <div className="flex min-w-0 flex-wrap items-start gap-2">
      <code className="block max-w-full rounded-input bg-surface-background-secondary px-2 py-1 font-mono text-sm wrap-anywhere">{command}</code>
      <CopyButton value={command} label="Copy command" ariaLabel={'Copy the command that fixes ' + check.label} />
    </div> : <Text size="sm">{command}</Text>)}
  </li>
}

/** Feature readiness badges for a host report. */
export function FeatureBadges({ check, features }: { check: HostCheck; features: readonly FeatureName[] }) {
  return <div className="flex flex-wrap gap-2">
    {features.map(name => {
      const feature = check.features[name]
      if (!feature) return null
      return <Badge key={name} color={feature.ready ? 'emerald' : 'amber'} startIcon={feature.ready ? CheckCircle2 : CircleAlert}>
        {featureLabels[name]}: {feature.ready ? 'ready' : 'needs setup'}
      </Badge>
    })}
  </div>
}

/** Shows what a VPS is missing, with install commands, and runs a new check. */
export function HostPrerequisites({ host, report, savedKey = false, mountedKey = false, onChecked, onUseFolder, disabled = false, features }: {
  host: Host
  report?: HostCheck
  savedKey?: boolean
  /** The host's credential reference is a configured enrollment, so the controller can sign in with its mounted key. */
  mountedKey?: boolean
  onChecked: (check: HostCheck) => void
  /** Saves the folder where Pangolin was found as this VPS's Pangolin folder. */
  onUseFolder?: (folder: string) => void
  disabled?: boolean
  features?: readonly FeatureName[]
}) {
  const [key, setKey] = useState<File>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const current = report?.current && host.revision === report.revision && !error
  const shown = features ?? featuresForRole(host.role, report)
  const missing = report && current ? missingChecks(report, shown) : []
  const notes = report && current ? noteChecks(report, shown) : []

  async function check() {
    if (busy || disabled || !host.revision) return
    setBusy(true)
    setError('')
    try {
      const privateKey = key ? await key.text() : ''
      onChecked(await runHostCheck(host.id, host.revision, privateKey))
      setKey(undefined)
    } catch (err) {
      setError(err instanceof Error ? err.message : 'The prerequisite check did not finish.')
    } finally {
      setBusy(false)
    }
  }

  return <Card emphasis="subtle" padding={4} className="min-w-0 gap-3">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <Heading level={5} size="base">Prerequisites</Heading>
      {report && <Text color="subtle" size="sm">{report.os} · checked {formatDateTime(report.checkedAt)}</Text>}
    </div>
    {!report && <Text color="subtle">Not checked yet. The controller signs in over SSH and only reads what is installed.</Text>}
    {report && !current && <Banner type="warning" title="The previous report may be out of date. Check this VPS again." />}
    {report && current && report.foundStack && <Banner type="info" title={'Pangolin is running from ' + report.foundStack}>
      <div className="flex flex-col gap-2">
        <Text>This VPS is set to use {host.stackPath || '/opt/pangolin'}. Use the folder where Pangolin is running, then check again.</Text>
        {onUseFolder && <div><Button type="button" appearance="secondary" disabled={disabled || busy}
          onClick={() => { if (report.foundStack) onUseFolder(report.foundStack) }}>Use this folder</Button></div>}
      </div>
    </Banner>}
    {report && current && <FeatureBadges check={report} features={shown} />}
    {report && current && shown.every(name => report.features[name]?.ready) && missing.length === 0 && <Text>Everything these features need is installed.</Text>}
    {report && current && notes.map(c => <Banner key={c.id + c.detail} type="info" title={c.label}>{c.detail}</Banner>)}
    {missing.length > 0 && <>
      <Text>Run these on the VPS as an administrator, then check again.</Text>
      <ul className="flex flex-col gap-3">{missing.map(c => <FixCommand key={c.id + c.label} check={c} />)}</ul>
    </>}
    {error && <Banner type="danger" title={error} />}
    <div className="flex flex-col gap-2">
      {!savedKey && <Field label="SSH private key for this check" description={mountedKey ? "Optional: choose a key instead of the provisioned key." : "Used once in memory and not stored."}>
        <FileInput disabled={disabled || busy} value={key ? [key] : []} maxSize={12000} onValueChange={files => setKey(files[0])}
          onFileReject={() => setError('Choose a private key under 12 KB.')} />
      </Field>}
      {savedKey && <Text color="subtle" size="sm">Uses the saved backup key for this VPS.</Text>}
      {!savedKey && mountedKey && <Text color="subtle" size="sm">Uses the SSH key provisioned for this host. No upload needed.</Text>}
      <div><Button type="button" appearance="secondary" disabled={disabled || busy || !host.revision || (!savedKey && !mountedKey && !key)}
        aria-label={'Check prerequisites on ' + host.name} onClick={() => { void check() }}>
        {busy ? 'Checking…' : report ? 'Check again' : 'Check prerequisites'}
      </Button></div>
    </div>
  </Card>
}

/** One line per checked host, for Overview. */
export function HostReadinessList({ checks, hosts, backupHostId }: { checks: HostCheck[]; hosts?: Host[]; backupHostId?: number }) {
  return <ul className="flex flex-col gap-2">
    {checks.map(check => <li key={check.hostId} className="flex min-w-0 flex-col gap-1">
      <div className="flex flex-wrap items-center gap-2">
        <Icon icon={check.current && featureListFor(check, hosts).every(name => check.features[name]?.ready) ? CheckCircle2 : CircleAlert} />
        <Text weight="semibold">{check.hostName} · {check.os}</Text>
        {check.hostId === backupHostId && <Badge color="blue">Backup source</Badge>}
        {!check.current && <Badge color="amber">Changed since check</Badge>}
      </div>
      {check.current && <>
        <FeatureBadges check={check} features={featureListFor(check, hosts)} />
        <MissingList title={check.hostName} check={check} features={featureListFor(check, hosts)} />
      </>}
    </li>)}
  </ul>
}

function featureListFor(check: HostCheck, hosts?: Host[]): FeatureName[] {
  return featuresForRole(hosts?.find(h => h.id === check.hostId)?.role, check)
}

/** Read-only list of what one host is missing for the given features. */
export function MissingList({ title, check, features }: { title: string; check?: HostCheck; features: readonly FeatureName[] }) {
  if (!check) return <Text color="subtle">{title}: not checked yet.</Text>
  if (!check.current || features.some(name => !check.features[name])) return <Text color="subtle">{title}: check this VPS again.</Text>
  const missing = missingChecks(check, features)
  if (!missing.length) return <Text>{title}: {features.every(name => check.features[name]?.ready) ? 'everything needed is installed.' : 'check this VPS again.'}</Text>
  return <div className="flex min-w-0 flex-col gap-2">
    <Text weight="semibold">{title} is missing:</Text>
    <ul className="flex flex-col gap-3">{missing.map(c => <FixCommand key={c.id + c.label} check={c} />)}</ul>
  </div>
}
