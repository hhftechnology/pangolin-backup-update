import { Archive, ArrowRight, Bell, Download, History, Server, ShieldAlert, Waypoints } from 'lucide-react'
import { TaskLinks } from './TaskLinks'
import { readHealth } from './api'
import { readInventory, readRehearsal } from './hosts-dns-api'
import { fetchStageArchive } from './stage-archive-api'
import { readReleaseStatus } from './AutomaticReleaseStatus'
import { useResource } from './useResource'
import { Badge } from './yads/components/Badge'
import { Button } from './yads/components/Button'
import { ClickableCard } from './yads/components/Card'
import { Icon } from './yads/components/Icon'
import { Link } from './yads/components/Link'
import { Heading, Text } from './yads/components/Text'

export function ControlPanel({ ready }: { ready: boolean }) {
  const health = useResource(readHealth)
  const backup = useResource(signal => fetchStageArchive('GET', signal))
  const release = useResource(readReleaseStatus)
  const inventory = useResource(readInventory)
  const migration = useResource(readRehearsal)
  const checks = [health, backup, release, inventory, migration]
  const h = health.data
  const tasks = [
    { title: 'Backups & schedule', icon: Archive, href: '#settings/backups', check: backup,
      status: backup.data?.enabled ? 'Capture configured' : 'Set up capture',
      detail: 'Choose a source, encrypt to a vault and set a schedule.' },
    { title: 'Notifications', icon: Bell, href: '#settings/notifications', check: health,
      status: h?.notifications.outcome === 'off' ? 'Not enrolled' : h?.notifications.outcome === 'unconfirmed' ? 'Check delivery' : 'Enrolled',
      detail: 'Review a receiver, manage enrollment and test delivery.' },
    { title: 'Updates', icon: Download, href: '#settings/updates', check: release,
      status: release.data?.enabled ? 'Tracking ' + release.data.installed : 'Manual checks',
      detail: 'Track releases and install a verified Pangolin update.' },
    { title: 'Hosts & DNS', icon: Server, href: '#hosts', check: inventory,
      status: (inventory.data?.hosts.length ?? 0) + ' hosts · ' + (inventory.data?.domains.length ?? 0) + ' domains',
      detail: 'Manage VPS profiles, SSH enrollment and DNS mappings.' },
    { title: 'VPS migration', icon: Waypoints, href: '#rehearsal', check: migration,
      status: migration.data ? migration.data.stale ? 'Draft outdated' : 'Draft ' + migration.data.revision : 'No draft',
      detail: 'Review the move, transfer the stack and switch Cloudflare DNS.' },
    { title: 'Recovery', icon: ShieldAlert, href: '#incident', check: health,
      status: h?.newestVerified ? 'Signed record found' : 'Review evidence',
      detail: 'Compare archives and check offline recovery options.' },
  ]
  return <section aria-labelledby="manage-panel" className="flex flex-col gap-3">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <Heading id="manage-panel" level={2} size="xl">Manage your controller</Heading>
      <div className="flex flex-wrap gap-2">
        <TaskLinks label="General settings" tasks={[{ label: 'Project & storage', target: 'settings-heading', disabled: !ready }]} />
        <Button appearance="secondary" disabled={checks.some(c => c.loading)} onClick={() => checks.forEach(c => c.refresh())}>Refresh status</Button>
      </div>
    </div>
    <div className="grid gap-3 md:grid-cols-2 xl:grid-cols-3">
      {tasks.map(({ title, icon, href, check, status, detail }) => (
        <ClickableCard key={href} href={href} padding={4} className="min-w-0 gap-2">
          <span className="flex items-center gap-2 font-semibold"><Icon icon={icon} />{title}<Icon className="ms-auto" icon={ArrowRight} /></span>
          <Text render={<span />} color="subtle">{detail}</Text>
          <Badge className="mt-auto max-w-full self-start whitespace-normal">{check.loading ? 'Checking…' : check.error ? 'Status unavailable' : status}</Badge>
        </ClickableCard>
      ))}
    </div>
    <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
      <Link href="#activity"><Icon icon={History} /> Review controller activity</Link>
      <Link href="#guide">Safety checklist</Link>
    </div>
  </section>
}
