import { useState, type FormEvent } from 'react'
import { AutomaticReleaseStatus } from './AutomaticReleaseStatus'
import { BackupSchedule } from './BackupSchedule'
import { CopyButton } from './CopyButton'
import { fetchStageArchive } from './stage-archive-api'
import { useResource } from './useResource'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Checkbox } from './yads/components/Checkbox'
import { Field } from './yads/components/Field'
import { Input } from './yads/components/Input'
import { Link } from './yads/components/Link'
import { Select } from './yads/components/Select'
import { Heading, Text } from './yads/components/Text'

function DeploymentReview({ settings, clear, children }: {
  settings: string; clear: () => void; children: React.ReactNode
}) {
  return <Card padding={4} className="gap-3 sm:p-6">
    <Heading level={3} size="lg">2. Review deployment changes</Heading>
    <Text>These values are a local draft. A controller administrator must update the deployment environment, check the mounted paths and restart the controller.</Text>
    <pre className="whitespace-pre-wrap wrap-anywhere rounded-input bg-surface-background-subtle p-3">{settings}</pre>
    <div className="flex flex-wrap items-center gap-3">
      <CopyButton label="Copy settings" value={settings} />
      <Button appearance="secondary" onClick={clear}>Edit draft</Button>
    </div>
    {children}
  </Card>
}

export function BackupSetup({ readOnly }: { readOnly?: boolean }) {
  const archive = useResource(signal => fetchStageArchive('GET', signal))
  const [mode, setMode] = useState('staged')
  const [daily, setDaily] = useState(false)
  const [plannedId, setPlannedId] = useState('')
  const [draft, setDraft] = useState('')
  const [error, setError] = useState('')
  const [editing, setEditing] = useState(false)
  const active = archive.data?.enabled
  const sqlite = mode !== 'staged'

  function prepare(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = new FormData(event.currentTarget)
    const get = (name: string) => String(form.get(name) ?? '').trim()
    const paths = ['stage', 'vault', ...(sqlite ? ['source'] : []), ...(mode === 'bundle' ? ['stack'] : [])]
    const values = paths.map(get)
    if (values.some(path => !/^\/(?:[\w.-]+\/)*[\w.-]+$/.test(path) || path.split('/').some(part => part === '.' || part === '..'))) {
      setError('Use absolute Linux directories without spaces, dot segments or trailing slashes.')
      return
    }
    if (values.some((a, i) => values.some((b, j) => i !== j && (a === b || a.startsWith(b + '/'))))) {
      setError('Use separate directories. None may contain another.')
      return
    }
    if (archive.data?.enabled && get('id') === archive.data.stageId) {
      setError('Choose a fresh stage ID for this configuration.')
      return
    }
    const lines = [
      'PABU_ARCHIVE_STAGE_ID=' + get('id'),
      'PABU_ARCHIVE_STAGE_DIRECTORY=' + get('stage'),
      'PABU_ARCHIVE_VAULT_DIRECTORY=' + get('vault'),
      ...(sqlite ? ['PABU_ARCHIVE_SQLITE_SOURCE_DIRECTORY=' + get('source')] : []),
      ...(mode === 'bundle' ? ['PABU_ARCHIVE_STACK_STAGE_DIRECTORY=' + get('stack')] : []),
      ...(daily && sqlite ? ['PABU_BACKUP_TIME=' + get('time'), 'PABU_BACKUP_TIMEZONE=UTC',
        'PABU_BACKUP_ALLOW_OPERATOR_PAUSE=1', 'PABU_BACKUP_ALLOW_OPERATOR_SCHEDULE=1'] : []),
    ]
    setPlannedId(get('id'))
    setDraft(lines.join('\n'))
    setError('')
  }

  return <>
    <Heading level={2} size="xl">Backups &amp; schedule</Heading>
    <Card padding={4} className="gap-3 sm:p-6">
      <Heading level={3} size="lg">1. Configure capture</Heading>
      <Text role="status">{archive.loading ? 'Checking capture…' : archive.error ? 'Capture status unavailable.' :
        archive.data?.enabled ? 'Configured source: ' + archive.data.source + ' · Stage ' + archive.data.stageId : 'No capture source configured.'}</Text>
      {active && !editing && <div className="flex flex-wrap items-center gap-3">
        <Link href="#backups">Manage archives</Link>
        <Button appearance="secondary" onClick={() => setEditing(true)}>Plan a configuration change</Button>
      </div>}
      {(!active || editing || draft) && archive.data && <form hidden={!!draft} onSubmit={prepare}>
        <div className="flex flex-col gap-3">
          <Field label="Backup source" nativeLabel={false}>
            <Select value={mode} onValueChange={value => { if (typeof value === 'string') setMode(value) }}>
              <Select.Item value="staged">Prepared files</Select.Item>
              <Select.Item value="sqlite">Pangolin SQLite</Select.Item>
              <Select.Item value="bundle">SQLite and prepared stack</Select.Item>
            </Select>
          </Field>
          <div className="grid gap-3 md:grid-cols-2">
            <Field label="New stage ID" description="Lowercase letters, digits, hyphens and underscores.">
              <Input required name="id" pattern="[a-z0-9][a-z0-9_\-]{0,62}" maxLength={63} placeholder="primary-01" />
            </Field>
            <Field label="Encrypted vault" description="Private, writable and persistent.">
              <Input required name="vault" placeholder="/data/vault" />
            </Field>
            <Field label={sqlite ? 'Private scratch directory' : 'Prepared files directory'}
              description={sqlite ? 'Use a writable directory outside the source.' : 'Mount a consistent copy read-only. Never use live data.'}>
              <Input required name="stage" placeholder="/data/stage" />
            </Field>
            {sqlite && <Field label="SQLite source" description="Read-only Pangolin Compose root on Linux.">
              <Input required name="source" placeholder="/source/pangolin" />
            </Field>}
            {mode === 'bundle' && <Field label="Prepared stack directory" description="Use a separate, up-to-date copy of the stack configuration.">
              <Input required name="stack" placeholder="/data/stack" />
            </Field>}
          </div>
          {sqlite && <Checkbox checked={daily} onCheckedChange={checked => setDaily(checked === true)} label="Enable daily backups and operator schedule controls" />}
          {sqlite && daily && <Field label="Daily backup time (UTC)"><Input name="time" type="time" required defaultValue="02:15" /></Field>}
          {error && <Banner type="danger" title={error} />}
          <div><Button type="submit" disabled={archive.loading || !!archive.error}>Review backup settings</Button></div>
        </div>
      </form>}
    </Card>
    {draft && <DeploymentReview settings={draft} clear={() => setDraft('')}>
      <Text>Before restarting, configure the exact trusted PABU_PUBLIC_ORIGIN and PABU_ARCHIVE_PUBLIC_RECIPIENT with a public hybrid age recipient. Keep the private recovery key off the controller. Remove obsolete source and schedule variables, including legacy daily UTC settings.</Text>
      <Text>Use one controller per vault. Check private directory permissions and mounts. The controller validates paths and recipients at startup.</Text>
    </DeploymentReview>}
    <Card padding={4} className="gap-3 sm:p-6">
      <Heading level={3} size="lg">{draft ? '3. ' : ''}Verify capture and review the first run</Heading>
      {draft && <Text role="status">{archive.loading ? 'Checking deployment…' : archive.error ? 'Could not verify the current configuration.'
        : archive.data?.enabled && archive.data.stageId === plannedId &&
          archive.data.source === (mode === 'staged' ? 'staged' : mode === 'sqlite' ? 'pangolin-sqlite' : 'pangolin-bundle')
          ? 'The controller reports the planned stage ID and source type. Verify storage and schedule separately.'
          : 'The controller has not reported this stage ID and source type yet.'}</Text>}
      <Text>After restarting, recheck the source and stage ID above. Open Backups, review the proposed archive and confirm creation. Check its history before retrying an uncertain result. Test recovery separately.</Text>
      <div className="flex flex-wrap items-center gap-3">
        <Button appearance="secondary" disabled={archive.loading} onClick={archive.refresh}>Recheck capture</Button>
        <Link href="#backups">Open Backups</Link>
        <Link href="#incident">Review recovery evidence</Link>
      </div>
    </Card>
    <BackupSchedule readOnly={readOnly} />
  </>
}

export function UpdateSetup() {
  const [version, setVersion] = useState('')
  const [review, setReview] = useState(false)
  return <>
    <Heading level={2} size="xl">Update settings</Heading>
    <Card padding={4} className="gap-3 sm:p-6">
      <Heading level={3} size="lg">1. Track a Pangolin release</Heading>
      <Text>Use the exact version installed on your host. The controller checks daily and never installs a release. Change the enrolled version after an upgrade.</Text>
      <form hidden={review} onSubmit={event => { event.preventDefault(); setReview(true) }}>
        <div className="flex flex-wrap items-end gap-3">
          <Field label="Version to track" className="max-w-80">
            <Input value={version} onChange={event => setVersion(event.target.value)} placeholder="1.28.3" maxLength={62}
              pattern="v?(0|[1-9][0-9]*)[.](0|[1-9][0-9]*)[.](0|[1-9][0-9]*)" required />
          </Field>
          <Button type="submit">Review update settings</Button>
        </div>
      </form>
    </Card>
    {review && <DeploymentReview settings={'PABU_AUTO_UPDATE_INSTALLED_VERSION=' + version} clear={() => setReview(false)}>
      <Text>To stop automatic checks, remove this variable and restart. Existing comparison results may be stale.</Text>
    </DeploymentReview>}
    <Card padding={4} className="gap-3 sm:p-6">
      <Heading level={3} size="lg">{review ? '3. ' : ''}Verify enrollment and review changes</Heading>
      <AutomaticReleaseStatus planned={review ? version : undefined} />
      <Text>For per-service observations, mount the inventory snapshot read-only and set PABU_UPDATE_SNAPSHOT to its absolute path. Refresh the snapshot after changes.</Text>
      <div className="flex flex-wrap gap-4"><Link href="#updates">Compare versions and preview changes</Link><Link href="#backups">Check the recovery point</Link></div>
    </Card>
  </>
}
