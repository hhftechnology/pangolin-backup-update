import { useEffect, useState } from 'react'
import { RefreshCw } from 'lucide-react'
import { Banner } from './yads/components/Banner'
import { Link } from './yads/components/Link'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Skeleton } from './yads/components/Skeleton'
import { Heading, Text } from './yads/components/Text'
import { readActivity, type ActivityEntry } from './controller'

const dateTime = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })
const backupNotices: Record<string, string> = {
  backup_sealed: 'Backup sealed',
  backup_unconfirmed: 'Backup not confirmed',
  scheduled_backup_sealed: 'Scheduled backup sealed',
  scheduled_backup_unconfirmed: 'Scheduled backup not confirmed',
}

const labels: Record<string, string> = {
  ...backupNotices,
  release_update_available: 'Pangolin update available',
  release_check_unavailable: 'Automatic Pangolin release check unavailable',
  settings_updated: 'Settings updated',
  host_added: 'VPS added',
  host_updated: 'VPS updated',
  host_deleted: 'VPS removed from inventory',
  domain_added: 'Domain mapping added',
  domain_updated: 'Domain mapping updated',
  domain_deleted: 'Domain mapping removed',
}

export function Activity() {
  const [generation, setGeneration] = useState(0)
  const [state, setState] = useState<{ entries?: ActivityEntry[]; error: boolean; loading: boolean }>({
    error: false, loading: true,
  })
  const { entries, error, loading } = state

  useEffect(() => {
    const controller = new AbortController()
    readActivity(controller.signal).then(
      entries => { if (!controller.signal.aborted) setState({ entries, error: false, loading: false }) },
      () => {
        if (!controller.signal.aborted) {
          setState(previous => ({ ...previous, error: true, loading: false }))
        }
      },
    )
    return () => controller.abort()
  }, [generation])

  function retry() {
    setState(previous => ({ ...previous, loading: true, error: false }))
    setGeneration(value => value + 1)
  }

  return (
    <section className="flex max-w-200 flex-col gap-4" aria-labelledby="activity-heading">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <Heading id="activity-heading" level={2} size="lg">Controller activity</Heading>
          <Text color="subtle">Changes, backup outcomes, and release checks recorded by this controller.</Text>
        </div>
        <Button startIcon={RefreshCw} appearance="secondary" disabled={loading} onClick={retry}>
          {loading ? 'Refreshing…' : error ? 'Retry' : 'Refresh'}
        </Button>
      </div>
      <span className="sr-only" role="status">{loading ? 'Loading controller activity' : ''}</span>
      {error && (
        <Banner type="danger" title="Couldn’t load activity">
          {entries ? 'Showing the last retrieved entries.' : 'Check the connection and retry.'}
        </Banner>
      )}
      {loading && !entries && <Card aria-hidden="true"><Skeleton className="h-5 w-32" /><Skeleton className="h-4 w-48" /></Card>}
      {entries?.length === 0 && (
        <Card>
          <Heading level={3} size="base">No activity yet</Heading>
          <Text color="subtle">Changes recorded by this controller will appear here.</Text>
        </Card>
      )}
      {entries && entries.length > 0 && (
        <ol className="flex flex-col gap-2">
          {entries.map(entry => (
            <li key={entry.id}>
              <Card>
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <Text className="wrap-anywhere">{Object.hasOwn(labels, entry.action) ? labels[entry.action] : entry.action}</Text>
                  <Text color="subtle"><time dateTime={entry.at}>{dateTime.format(new Date(entry.at))}</time></Text>
                </div>
                {Object.hasOwn(backupNotices, entry.action) && (
                  <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                    <Text color="subtle">{entry.action.endsWith('_unconfirmed') ? 'Check the vault before trying again.' : 'Encrypted archive saved. Restore not tested.'}</Text>
                    <Link href="#backups">View Backups</Link>
                  </div>
                )}
                {(entry.action === 'release_update_available' || entry.action === 'release_check_unavailable') && (
                  <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                    <Text color="subtle">{entry.action === 'release_update_available' ?
                      'A newer stable release was detected. No updates were applied.' : 'Open Overview to check the latest result.'}</Text>
                    <Link href="#overview">View Overview</Link>
                  </div>
                )}
              </Card>
            </li>
          ))}
        </ol>
      )}
    </section>
  )
}
