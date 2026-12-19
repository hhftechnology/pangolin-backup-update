import { ArrowRight, Globe, Server } from 'lucide-react'
import { HostReadinessList } from './HostPrerequisites'
import { readHostChecks } from './host-checks'
import { RecentActivity } from './Activity'
import { readHealth, type HealthSummary } from './api'
import { readInventory, type Inventory } from './hosts-dns-api'
import { ReadinessSummary } from './RecoveryReadiness'
import { useResource } from './useResource'
import { Badge } from './yads/components/Badge'
import { Button } from './yads/components/Button'
import { Card, ClickableCard } from './yads/components/Card'
import { Icon } from './yads/components/Icon'
import { Link } from './yads/components/Link'
import { Skeleton } from './yads/components/Skeleton'
import { Heading, Text } from './yads/components/Text'

function setupStage(inventory: Inventory) {
  const sources = inventory.hosts.filter(source => source.role !== 'destination' &&
    inventory.hosts.some(destination => destination.role !== 'source' && destination.id !== source.id &&
      destination.ip !== source.ip && destination.hostKeyFingerprint !== source.hostKeyFingerprint))
  if (!sources.length) return 'hosts'
  return inventory.domains.some(domain => domain.recordType === 'A' && sources.some(source => source.id === domain.hostId)) ? 'mapped' : 'domains'
}

function recoveryIssue(health: HealthSummary) {
  if (health.vaultConfigured && !health.vaultReachable) {
    return { title: 'Check the backup vault', detail: 'The configured vault is unavailable or lacks the required privacy settings.', href: '#incident', label: 'Open incident triage' }
  }
  const backupHost = health.hostChecks.find(check => check.backupHost && check.current && check.ready.backups === false)
  if (backupHost) {
    return { title: 'Check backup prerequisites on ' + backupHost.hostName, detail: 'The last check found a backup requirement missing. Review the details and check this VPS again.', href: '#hosts/vps', label: 'Fix on Hosts & DNS' }
  }
  if (health.backupStale) {
    return { title: 'Scheduled backup overdue', detail: 'Check the last backup and schedule before starting another run.', href: '#backups', label: 'Review backups' }
  }
  if (!health.ok || (health.rescueWorker.enrolled && !health.rescueWorker.healthy)) {
    return { title: 'Recovery needs attention', detail: 'Review the controller and staging worker checks before proceeding.', href: '#incident', label: 'Open incident triage' }
  }
}

const nextStep = {
  hosts: { title: 'Set up your VPS hosts', detail: 'Register a source and a separate destination to plan a move.', href: '#hosts/vps', label: 'Manage VPS hosts' },
  domains: { title: 'Map your source domains', detail: 'Link the records you plan to move to the source VPS.', href: '#hosts/domains', label: 'Map domains' },
  mapped: { title: 'Monitor your backups', detail: 'Check archive history and recovery evidence before planning a move.', href: '#backups', label: 'Review backups' },
}

function PrerequisiteDetails({ health, inventory }: { health: HealthSummary; inventory: Inventory }) {
  const { data, error } = useResource(readHostChecks)
  const checks = data?.filter(c => c.current && inventory.hosts.some(h => h.id === c.hostId && h.revision === c.revision)
    && health.hostChecks.some(h => h.hostId === c.hostId && h.current && h.missing > 0 && h.checkedAt === c.checkedAt))
  return <Card className="min-w-0 gap-3">
    <Heading level={2} size="lg">Missing VPS prerequisites</Heading>
    {checks?.length ? <>
      <Text>Run the relevant commands as an administrator on the named VPS, then check again.</Text>
      <HostReadinessList checks={checks} hosts={inventory.hosts} backupHostId={health.hostChecks.find(h => h.backupHost)?.hostId} />
    </> : <Text>{error || data ? 'Refresh readiness or check the VPS again for current instructions.' : 'Reading the latest checks…'}</Text>}
    <Link href="#hosts/vps">Check prerequisites on Hosts &amp; DNS</Link>
  </Card>
}

export function DashboardSetup() {
  const readiness = useResource(readHealth, { pollMs: 60_000 })
  const inventory = useResource(readInventory)
  const stage = inventory.data && setupStage(inventory.data)
  const issue = readiness.data && recoveryIssue(readiness.data)
  const action = issue ?? (stage && nextStep[stage])
  const retry = readiness.error ? { title: 'Recovery status unknown', run: readiness.refresh }
    : !issue && inventory.error ? { title: 'Setup status unknown', run: inventory.refresh } : undefined
  const checking = readiness.loading || (!issue && inventory.loading)
  const steps = [
    { icon: Server, title: 'VPS hosts', href: '#hosts/vps', count: inventory.data?.hosts.length },
    { icon: Globe, title: 'Domains', href: '#hosts/domains', count: inventory.data?.domains.length },
  ]

  return <>
    <section aria-labelledby="workspace-heading">
      {retry ? (
        <Card padding={4} className="flex-row flex-wrap items-center justify-between gap-3">
          <Heading level={2} size="lg" id="workspace-heading">{retry.title}</Heading>
          <Button onClick={retry.run}>Retry</Button>
        </Card>
      ) : checking || !action ? (
        <div role="status">
          <span className="sr-only" id="workspace-heading">Checking recovery and setup…</span>
          <Skeleton className="h-24 w-full" />
        </div>
      ) : (
        <Card padding={4} emphasis={issue ? 'default' : 'subtle'} className="flex-row flex-wrap items-center justify-between gap-3 sm:p-6">
          <div className="flex min-w-0 flex-col items-start gap-1">
            {issue && <Badge color="amber">Needs attention</Badge>}
            <Heading level={2} size="xl" id="workspace-heading">{action.title}</Heading>
            <Text color="subtle">{action.detail}</Text>
          </div>
          <ClickableCard href={action.href} className="w-fit flex-row items-center">
            <Text weight="semibold" render={<span />}>{action.label}</Text>
            <Icon icon={ArrowRight} />
          </ClickableCard>
        </Card>
      )}
    </section>
    <ReadinessSummary {...readiness} />
    {!readiness.error && readiness.data?.hostChecks.some(c => c.current && c.missing > 0) && inventory.data &&
      <PrerequisiteDetails key={readiness.data.hostChecks.map(c => c.checkedAt).join(',')} health={readiness.data} inventory={inventory.data} />}
    <div className="grid items-stretch gap-4 lg:grid-cols-2">
      <RecentActivity />
      <section className="min-w-0" aria-labelledby="setup-heading">
        <Card padding={4} className="h-full gap-3 sm:p-6">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <Heading level={2} size="lg" id="setup-heading">Workspace setup</Heading>
            <Link href="#settings">Manage controller</Link>
          </div>
          {inventory.error && <Text color="subtle">Setup unavailable. Saved counts may be out of date.</Text>}
          <ul className="flex flex-col gap-2">
            {steps.map(step => <li key={step.href}>
              <ClickableCard href={step.href} className="flex-row items-center gap-2">
                <Icon icon={step.icon} />
                <Text weight="semibold" render={<span />}>{step.title}</Text>
                <span className="ms-auto">
                  {step.count !== undefined ? <Badge>{step.count} saved</Badge>
                    : inventory.error ? <Badge>Unavailable</Badge> : <Skeleton className="h-5 w-16" />}
                </span>
                <Icon icon={ArrowRight} />
              </ClickableCard>
            </li>)}
          </ul>
          <div className="flex flex-wrap gap-x-4 gap-y-2">
            <Link href="#settings/backups">Backup setup</Link>
            <Link href="#settings/notifications">Notifications</Link>
            <Link href="#settings/updates">Update settings</Link>
          </div>
          {stage === 'mapped' && !inventory.error && <Link href="#rehearsal">Plan a DNS move</Link>}
          {inventory.error && issue && <Button appearance="secondary" onClick={inventory.refresh}>Retry setup</Button>}
        </Card>
      </section>
    </div>
  </>
}
