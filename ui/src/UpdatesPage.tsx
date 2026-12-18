import { PangolinUpdate } from './PangolinUpdate'
import { Card } from './yads/components/Card'
import { Heading, Text } from './yads/components/Text'

export function UpdatesPage() {
  return (
    <div className="flex max-w-240 flex-col gap-4">
      <Card padding={4} className="gap-2 sm:p-6">
        <Heading level={2} size="xl">Upstream release &amp; selective updates</Heading>
        <Text color="subtle">
          Check the upstream Pangolin version and inspect per-service container observations. Updating containers or applying image digests runs outside this browser UI.
        </Text>
      </Card>
      <PangolinUpdate />
    </div>
  )
}
