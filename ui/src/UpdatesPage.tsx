import { ManagedUpgrade } from './ManagedUpgrade'
import { PangolinUpdate } from './PangolinUpdate'
import { TaskLinks } from './TaskLinks'
import { Card } from './yads/components/Card'
import { Heading, Text } from './yads/components/Text'

export function UpdatesPage() {
  return (
    <div className="flex flex-col gap-4">
      <Card padding={4} className="gap-3 sm:p-6">
        <Heading level={2} size="xl">Upstream release &amp; selective updates</Heading>
        <Text color="subtle">
          Check the upstream Pangolin version and inspect per-service container observations. Only Pangolin itself can be updated from here, on a supported VPS, after you review the release. Gerbil, Traefik, CrowdSec and other services can be previewed but not updated; apply those changes on the host yourself.
        </Text>
        <TaskLinks label="Update tasks" tasks={[
          { label: 'Set up automatic checks', href: '#settings/updates' },
          { label: 'Compare releases', target: 'pangolin-update-heading' },
          { label: 'Check services', target: 'service-release-observations' },
          { label: 'Update a VPS', target: 'managed-upgrade' },
          { label: 'Go to dry run', target: 'selective-update-preview-heading' },
        ]} />
      </Card>
      <PangolinUpdate />
      <ManagedUpgrade />
      <Card padding={4} className="gap-3 sm:p-6">
        <Heading level={3} size="lg">Verify an upgrade</Heading>
        <Text>Resolve held services and verify a recovery point before an administrator applies a change on the host. Then compare the installed version again, refresh service observations and check that routes still work.</Text>
        <TaskLinks label="Upgrade follow-up" tasks={[
          { label: 'Review backups', href: '#backups' },
          { label: 'Recheck installed version', target: 'pangolin-update-heading' },
          { label: 'Review release notices', href: '#activity' },
        ]} />
      </Card>
    </div>
  )
}

