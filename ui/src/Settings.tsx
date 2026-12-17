import { useRef, useState, type FormEvent } from 'react'
import { LockKeyhole } from 'lucide-react'
import { Banner } from './yads/components/Banner'
import { Badge } from './yads/components/Badge'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Field } from './yads/components/Field/Field'
import { Input } from './yads/components/Input/Input'
import { Heading, Text } from './yads/components/Text'
import { parseOverview, readOverview, saveSettings, type ControllerOverview, type SettingsValues } from './controller'

type Props = {
  snapshot: ControllerOverview
  onSaved: (settings: ControllerOverview) => void
}

type SaveStatus = 'idle' | 'saving' | 'saved' | 'failed' | 'saved-unverified'

export function Settings({ snapshot, onSaved }: Props) {
  const [draft, setDraft] = useState<Partial<SettingsValues>>({})
  const [status, setStatus] = useState<SaveStatus>('idle')
  const [saveError, setSaveError] = useState('')
  const running = useRef(false)

  const locked = snapshot.projectLocked && snapshot.backupDirectoryLocked
  const project = snapshot.projectLocked ? snapshot.project : (draft.project ?? snapshot.project)
  const backupDirectory = snapshot.backupDirectoryLocked
    ? snapshot.backupDirectory : (draft.backupDirectory ?? snapshot.backupDirectory)
  const dirty = project !== snapshot.project || backupDirectory !== snapshot.backupDirectory
  const saving = status === 'saving'

  function update(field: keyof SettingsValues, value: string) {
    setDraft(previous => ({ ...previous, [field]: value }))
    setStatus('idle')
  }

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (running.current || locked || !dirty || status === 'saved-unverified') return
    running.current = true
    setStatus('saving')
    try {
      const response = await saveSettings({ project, backupDirectory })
      try {
        const latest = parseOverview(await response.json())
        onSaved(latest)
        setDraft({})
        setStatus('saved')
      } catch {
        setStatus('saved-unverified')
      }
    } catch (error) {
      setSaveError(error instanceof Error ? error.message : 'The save could not be confirmed.')
      setStatus('failed')
    } finally {
      running.current = false
    }
  }

  async function verify() {
    if (running.current) return
    running.current = true
    setStatus('saving')
    try {
      const latest = await readOverview()
      onSaved(latest)
      setDraft({})
      setStatus('saved')
    } catch {
      setStatus('saved-unverified')
    } finally {
      running.current = false
    }
  }

  return (
    <section className="flex max-w-160 flex-col gap-4" aria-labelledby="settings-heading">
      <div>
        <Heading id="settings-heading" level={2} size="lg">Controller settings</Heading>
        <Text color="subtle">Values set through the environment take precedence over saved settings.</Text>
      </div>
      {status === 'saved' && <Banner type="success" title="Settings saved">The controller is using the updated settings.</Banner>}
      {status === 'failed' && (
        <Banner type="danger" title="Couldn’t save settings">{saveError} Your edits are still here.</Banner>
      )}
      {status === 'saved-unverified' && (
        <Banner type="warning" title="Settings saved, but the current values couldn’t be verified">
          Refresh the settings before making more changes.
        </Banner>
      )}
      <Card padding={4}>
        <form className="flex flex-col gap-4" onSubmit={save}>
          <Field label="Compose project" description={snapshot.projectLocked
            ? <Badge startIcon={LockKeyhole}>Locked by environment</Badge> : 'The Docker Compose project name.'}>
            <Input
              autoComplete="off"
              spellCheck={false}
              value={project}
              name="project"
              disabled={saving || snapshot.projectLocked || status === 'saved-unverified'}
              onChange={event => update('project', event.target.value)}
              required
            />
          </Field>
          <Field label="Backup directory" description={snapshot.backupDirectoryLocked
            ? <Badge startIcon={LockKeyhole}>Locked by environment</Badge> : 'An absolute path on this controller.'}>
            <Input
              autoComplete="off"
              spellCheck={false}
              value={backupDirectory}
              name="backupDirectory"
              disabled={saving || snapshot.backupDirectoryLocked || status === 'saved-unverified'}
              onChange={event => update('backupDirectory', event.target.value)}
              required
            />
          </Field>
          <div>
            {status === 'saved-unverified' ? (
              <Button type="button" onClick={verify}>Refresh settings</Button>
            ) : (
              <Button type="submit" disabled={saving || locked || !dirty}>
                {saving ? 'Saving…' : status === 'failed' ? 'Retry save' : 'Save settings'}
              </Button>
            )}
          </div>
        </form>
      </Card>
    </section>
  )
}
