import { useEffect, useRef, useState } from 'react'
import type { FormEvent } from 'react'
import { Badge } from './yads/components/Badge'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Input } from './yads/components/Input/Input'
import { Heading, Text } from './yads/components/Text'

const inventoryLimit = 16 * 1024
const targetLimit = 8 * 1024
const maxRows = 12
const labels = {
  unchanged: 'Unchanged',
  review_required: 'Review required',
  held_incomplete_observation: 'Held: incomplete observation',
  held_current_image_changed: 'Held: current image changed',
  held_repository_changed: 'Held: repository changed',
} as const

type Row = {
  container: string
  sourceImage?: string
  sourceImageId?: string
  targetImage: string
  status: keyof typeof labels
}
type Preview = { changes: Row[]; requiredBeforeApply: string[]; planSha256?: string }

function object(value: unknown): Record<string, unknown> | undefined {
  return value !== null && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : undefined
}
function hasOnly(value: Record<string, unknown>, keys: string[]) {
  return Object.keys(value).every(key => keys.includes(key))
}
function name(value: unknown): value is string {
  return typeof value === 'string' && /^[A-Za-z0-9][A-Za-z0-9_.-]{0,126}$/.test(value) && !/^[a-fA-F0-9]{1,64}$/.test(value)
}
function image(value: unknown): value is string {
  return typeof value === 'string' && value.length <= 256 && /^[A-Za-z0-9][A-Za-z0-9_./:@-]*$/.test(value) &&
    !value.includes('://') && !value.includes('..')
}
function plainSHA256(value: unknown): value is string {
  return typeof value === 'string' && /^[a-f0-9]{64}$/.test(value)
}
function digest(value: unknown): value is string {
  return typeof value === 'string' && /^sha256:[a-f0-9]{64}$/.test(value)
}

async function readInput(file: File, kind: 'inventory' | 'targets') {
  const top = kind === 'inventory' ? 'services' : 'targets'
  const limit = kind === 'inventory' ? inventoryLimit : targetLimit
  const invalid = new Error(kind === 'inventory'
    ? 'Choose a service-inventory JSON report with only enrolled container observations (16 KiB maximum).'
    : 'Choose a target-plan JSON file with container, expectedImageId, and targetImage (8 KiB maximum).')
  if (file.size === 0 || file.size > limit) throw invalid
  let data: Record<string, unknown> | undefined
  try { data = object(JSON.parse(await file.text())) } catch { throw invalid }
  if (!data || !hasOnly(data, [top])) throw invalid
  const rows: unknown = data[top]
  if (!Array.isArray(rows) || rows.length === 0 || rows.length > maxRows) throw invalid
  const seen = new Set<string>()
  for (const value of rows) {
    const row = object(value)
    if (!row || !name(row.container) || seen.has(row.container)) throw invalid
    seen.add(row.container)
    if (kind === 'inventory') {
      if (!hasOnly(row, ['container', 'containerId', 'state', 'configuredImage', 'imageId', 'detail']) ||
        typeof row.state !== 'string' || !['created', 'restarting', 'running', 'removing', 'paused', 'exited', 'dead', 'unavailable'].includes(row.state) ||
        (row.containerId !== undefined && !plainSHA256(row.containerId)) ||
        (row.configuredImage !== undefined && !image(row.configuredImage)) ||
        (row.imageId !== undefined && !digest(row.imageId)) ||
        (row.detail !== undefined && row.detail !== 'configured_image_reference_unrecognized')) throw invalid
    } else if (!hasOnly(row, ['container', 'expectedImageId', 'targetImage']) ||
      !digest(row.expectedImageId) || !image(row.targetImage)) throw invalid
  }
  return { data, names: seen }
}

async function boundedJSON(response: Response): Promise<unknown> {
  const reader = response.body?.getReader()
  if (!reader) throw new Error('No preview response')
  const decoder = new TextDecoder('utf-8', { fatal: true })
  let size = 0
  let raw = ''
  try {
    while (true) {
      const result = await reader.read()
      if (result.done) break
      size += result.value.byteLength
      if (size > 24 * 1024) {
        await reader.cancel().catch(() => undefined)
        throw new Error('Preview response too large')
      }
      raw += decoder.decode(result.value, { stream: true })
    }
    return JSON.parse(raw + decoder.decode())
  } finally {
    reader.releaseLock()
  }
}

function readPreview(input: unknown, enrolled: Set<string>): Preview {
  const result = object(input)
  if (result?.dryRun !== true || result.canApply !== false || !Array.isArray(result.changes) ||
    result.changes.length > maxRows || !Array.isArray(result.requiredBeforeApply) ||
    result.requiredBeforeApply.length > 8) throw new Error('Invalid preview')
  const requiredBeforeApply: string[] = result.requiredBeforeApply.map((value: unknown) => {
    if (typeof value !== 'string' || value.trim().length === 0 || value.length > 240 || /[\u0000-\u001f\u007f]/u.test(value)) {
      throw new Error('Invalid prerequisite')
    }
    return value
  })
  const seen = new Set<string>()
  const changes: Row[] = result.changes.map((value: unknown) => {
    const row = object(value)
    if (!row || !name(row.container) || !enrolled.has(row.container) || seen.has(row.container) ||
      !image(row.targetImage) || (row.sourceImage !== undefined && !image(row.sourceImage)) ||
      (row.sourceImageId !== undefined && !digest(row.sourceImageId)) ||
      typeof row.status !== 'string' || !Object.hasOwn(labels, row.status)) throw new Error('Invalid preview row')
    seen.add(row.container)
    return { container: row.container, targetImage: row.targetImage, sourceImage: row.sourceImage,
      sourceImageId: row.sourceImageId, status: row.status as keyof typeof labels }
  })
  const planSha256 = result.planSha256
  if (planSha256 !== undefined && (!plainSHA256(planSha256) ||
      !changes.some(row => row.status === 'review_required') || changes.some(row => row.status.startsWith('held_')))) {
    throw new Error('Invalid plan fingerprint')
  }
  return { changes, requiredBeforeApply, planSha256 }
}

export function SelectiveUpdatePreview() {
  const [inventory, setInventory] = useState<File>()
  const [targets, setTargets] = useState<File>()
  const [preview, setPreview] = useState<Preview>()
  const [problem, setProblem] = useState('')
  const [busy, setBusy] = useState(false)
  const request = useRef<AbortController | undefined>(undefined)
  useEffect(() => () => request.current?.abort(), [])

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (request.current || !inventory || !targets) return
    const controller = new AbortController()
    request.current = controller
    setPreview(undefined)
    setProblem('')
    setBusy(true)
    try {
      let inputs
      try {
        inputs = await Promise.all([readInput(inventory, 'inventory'), readInput(targets, 'targets')])
      } catch (error) {
        if (!controller.signal.aborted) setProblem(error instanceof Error ? error.message : 'Could not read the selected JSON files.')
        return
      }
      if (controller.signal.aborted) return
      const [inventoryInput, targetInput] = inputs
      const response = await fetch('/api/v1/update-plan', {
        method: 'POST', credentials: 'same-origin', mode: 'same-origin', redirect: 'error', cache: 'no-store',
        signal: AbortSignal.any([controller.signal, AbortSignal.timeout(8_000)]),
        headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
        body: JSON.stringify({ inventory: inventoryInput.data, targets: targetInput.data }),
      })
      if (!response.ok) {
        const validation = response.status === 400 || response.status === 413 || response.status === 422
        if (!controller.signal.aborted) setProblem(validation
          ? 'The controller rejected the inputs. Check the inventory and target-plan formats, then retry.'
          : 'Could not create a dry-run preview. Try again.')
        return
      }
      const result = readPreview(await boundedJSON(response), targetInput.names)
      if (!controller.signal.aborted) setPreview(result)
    } catch {
      if (!controller.signal.aborted) setProblem('Could not verify the dry-run preview. Nothing was applied.')
    } finally {
      request.current = undefined
      if (!controller.signal.aborted) setBusy(false)
    }
  }

  return <section aria-labelledby="selective-update-preview-heading" className="flex min-w-0 flex-col gap-3">
    <Heading level={3} size="base" id="selective-update-preview-heading">Selective update dry run</Heading>
    <Text color="subtle">Choose a service-inventory JSON report and a target plan. Preview sends the two inputs only to this controller for comparison. It cannot contact Docker, fetch images, or apply updates.</Text>
    <form onSubmit={submit} className="flex min-w-0 flex-col gap-3">
      <div className="grid min-w-0 gap-3 sm:grid-cols-2">
        <div className="flex min-w-0 flex-col gap-1">
          <label htmlFor="preview-inventory-file">Service inventory JSON</label>
          <Input type="file" id="preview-inventory-file" accept=".json,application/json" aria-describedby="preview-inventory-help"
            disabled={busy} className="w-full min-w-0 overflow-hidden"
            onChange={event => { setInventory(event.target.files?.[0]); setProblem(''); setPreview(undefined) }} />
          <Text id="preview-inventory-help" color="subtle">Use the output of service-inventory. Maximum 16 KiB.</Text>
        </div>
        <div className="flex min-w-0 flex-col gap-1">
          <label htmlFor="preview-targets-file">Target plan JSON</label>
          <Input type="file" id="preview-targets-file" accept=".json,application/json" aria-describedby="preview-targets-help"
            disabled={busy} className="w-full min-w-0 overflow-hidden"
            onChange={event => { setTargets(event.target.files?.[0]); setProblem(''); setPreview(undefined) }} />
          <Text id="preview-targets-help" color="subtle">Use a targets array with container, expectedImageId, and targetImage. Maximum 8 KiB.</Text>
        </div>
      </div>
      <div><Button type="submit" disabled={busy || !inventory || !targets}>{busy ? 'Preparing preview…' : 'Preview changes'}</Button></div>
    </form>
    {problem && <Banner type="danger" title={problem} />}
    <div role="status" aria-label="Selective update preview status" aria-busy={busy} className="flex min-w-0 flex-col gap-3">
      {busy ? <Text>Checking the supplied files…</Text> : preview ? <>
        <Badge>Dry run only</Badge>
        {preview.changes.length === 0 ? <Text>No changes to preview.</Text> :
          <ol className="flex min-w-0 flex-col gap-2">
            {preview.changes.map(row => <li key={row.container} className="min-w-0">
              <Card padding={3} emphasis="subtle" className="min-w-0 gap-2">
                <div className="flex min-w-0 flex-wrap items-start gap-2">
                  <Heading level={4} size="base" className="wrap-anywhere">{row.container}</Heading>
                  <Badge>{labels[row.status]}</Badge>
                </div>
                <div className="flex min-w-0 flex-col gap-1">
                  <Text className="wrap-anywhere">Current reference: {row.sourceImage ?? 'Not observed'}</Text>
                  <Text className="wrap-anywhere">Current image ID: {row.sourceImageId ?? 'Not observed'}</Text>
                  <Text className="wrap-anywhere">Target reference: {row.targetImage}</Text>
                </div>
              </Card>
            </li>)}
          </ol>}
        {preview.planSha256 && <div className="flex min-w-0 flex-col gap-1">
          <Heading level={4} size="base">Plan fingerprint</Heading>
          <Text render={<code />} className="wrap-anywhere font-mono">{preview.planSha256}</Text>
          <Text color="subtle">Use this SHA-256 for the operator’s live recheck. It is not approval to apply.</Text>
        </div>}
        {preview.requiredBeforeApply.length > 0 && <>
          <Heading level={4} size="base">Requirements for a future update</Heading>
          <ul className="list-disc space-y-1 ps-5">
            {preview.requiredBeforeApply.map((item, i) => <li key={i}><Text className="wrap-anywhere">{item}</Text></li>)}
          </ul>
        </>}
      </> : !problem ? <Text color="subtle">No preview yet.</Text> : null}
    </div>
  </section>
}
