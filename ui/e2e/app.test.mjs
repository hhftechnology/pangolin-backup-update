import assert from 'node:assert/strict'
import { once } from 'node:events'
import { mkdir, mkdtemp, readFile, readdir, rm, writeFile } from 'node:fs/promises'
import { createServer } from 'node:http'
import { join } from 'node:path'
import { tmpdir } from 'node:os'
import { after, before, test } from 'node:test'
import { AxePuppeteer } from '@axe-core/puppeteer'
import puppeteer from 'puppeteer-core'

const contentTypes = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.woff': 'font/woff',
  '.woff2': 'font/woff2',
}
const originalOverview = { version: '1.0.0-test', project: 'pangolin-lab', backupDirectory: '/data/backups', projectLocked: false, backupDirectoryLocked: true }
let overview = { ...originalOverview }
let entries = []
let settingsRequests = 0
let settingsMode = 'ok'
let receivedPayload
let receivedOrigin
let migrationDraftFixture
let managedDashboard
let gateServiceIps = ['1.1.1.1', '9.9.9.9']
let moveStatusFixture
let stopWaitingRequests = 0
let accessRequest
const verifiedAccess = { path: '/opt/pangolin', sshUser: 'pabu', owner: 'deploy', group: 'ops', uid: 1001, gid: 1002, mode: '0750' }
let migrationGateRequests = []
let inventoryFail = false
let inventoryWrites = []
let workerWrites = []
let hostRequest
let upgradeStatus
const defaultWorkers = () => ({
  revision: 1, backups: { enabled: false, managed: false },
  notifications: { enabled: false, activeRevision: 0 }, updates: { enabled: false, installed: '' },
})
let workers = defaultWorkers()
let inventoryHosts = []
let inventoryDomains = []
let observationRequests = []
let server
let browser
let origin
let updateMode = 'fresh'
let updatePayload
let scheduleMode = 'off'
let schedulePause = { paused: false, revision: 0 }
let schedulePauseRequests = []
let automaticReleaseMode = 'off'
let notificationStatus = { outcome: 'off' }
let notificationTestRequests = 0
let notificationSetup = { mode: 'off', reviewAvailable: false }
let notificationReviews = []
let notificationDraftSaves = []
let notificationDraftConflict = false
let selectivePreviewRequests = []
let selectivePreviewMode = 'review'
let overviewMode = 'ok'
let healthMode = 'ok'
let prerequisiteChecks = []
let unblock
let authMode = 'ok'
let sessionMode = 'signed-in'
let loginRequests = []
const operatorPassword = 'operator-fixture-password-0123456789'
let logoutMode = 'revoked'
let logoutRequests = 0
let activityHold

async function capture(page, name) {
  const dir = process.env.PABU_SCREENSHOTS_DIR
  if (!dir) return
  await mkdir(dir, { recursive: true })
  await page.evaluate(async () => {
    await document.fonts.ready
    await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))
    const finite = document.getAnimations().filter(animation => Number.isFinite(animation.effect?.getComputedTiming().endTime))
    await Promise.allSettled(finite.map(animation => animation.finished))
  })
  await page.screenshot({ path: join(dir, name + '.webp'), type: 'webp', quality: 88 })
}

before(async () => {
  const files = new Map()
  files.set('/', ['.html', await readFile(new URL('../dist/index.html', import.meta.url))])
  files.set('/logo.svg', ['.svg', await readFile(new URL('../dist/logo.svg', import.meta.url))])
  files.set('/theme-init.js', ['.js', await readFile(new URL('../dist/theme-init.js', import.meta.url))])
  for (const name of await readdir(new URL('../dist/assets/', import.meta.url))) {
    files.set('/assets/' + name, [
      name.slice(name.lastIndexOf('.')),
      await readFile(new URL('../dist/assets/' + name, import.meta.url)),
    ])
  }
  server = createServer(async (req, res) => {
    if (req.url === '/api/v1/login' && req.method === 'POST') {
      const chunks = []
      for await (const chunk of req) chunks.push(chunk)
      const body = JSON.parse(Buffer.concat(chunks).toString('utf8'))
      loginRequests.push({ body, origin: req.headers.origin, type: req.headers['content-type'], client: req.headers['x-requested-with'] })
      if (authMode === 'limited') return res.writeHead(429, { 'Content-Type': 'application/json', 'Retry-After': '3' }).end(JSON.stringify({ error: 'Too many sign-in attempts.' }))
      if (body.password !== operatorPassword) return res.writeHead(401, { 'Content-Type': 'application/json' }).end(JSON.stringify({ error: 'That password is not correct.' }))
      sessionMode = 'signed-in'
      authMode = 'ok'
      return res.writeHead(200, { 'Content-Type': 'application/json', 'Set-Cookie': 'pabu_session=fixture; HttpOnly; SameSite=Strict; Path=/' })
        .end(JSON.stringify({ authenticated: true, expiresAt: '2026-12-24T14:00:00Z' }))
    }
    if (req.url === '/api/v1/logout' && req.method === 'POST') {
      logoutRequests++
      sessionMode = 'signed-out'
      if (logoutMode === 'unconfirmed') { req.socket.destroy(); return }
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify({ signedOut: true, revoked: true }))
      return
    }
    if (authMode === 'forbidden' && req.method === 'PUT' && req.url?.startsWith('/api/')) {
      res.writeHead(403, { 'Content-Type': 'application/json' }).end(JSON.stringify({ error: 'Request origin is not allowed' }))
      return
    }
    if ((authMode === 'expired' || sessionMode === 'signed-out') && req.url?.startsWith('/api/')) {
      res.writeHead(401, { 'Content-Type': 'application/json' }).end(JSON.stringify({ error: 'Operator sign-in required' }))
      return
    }
    if (req.url === '/api/v1/managed' || req.url.startsWith('/api/v1/managed/')) {
      if (req.method === 'POST') {
        const parts = []
        for await (const part of req) parts.push(part)
        const change = JSON.parse(Buffer.concat(parts).toString())
        if (change.revision !== workers.revision || req.headers.origin !== origin) return res.writeHead(409).end()
        const key = req.url.split('/').pop()
        if (key === 'recovery-key' && change.action === 'verify') return res.writeHead(200).end(JSON.stringify({ matches: change.identity === 'synthetic\n' && change.recipient === 'public-fixture' }))
        if (key === 'recovery-key') return res.writeHead(200).end(JSON.stringify({ identity: 'synthetic', recipient: 'public-fixture' }))
        workerWrites.push({ key, ...change })
        const enabled = change.action === 'activate'
        if (key === 'updates') workers.updates = { enabled, installed: change.version ?? '' }
        if (key === 'backups') workers.backups = { managed: true, enabled, stageId: 'vps-test', hostId: change.hostId, time: change.time, recipient: change.recipient }
        if (key === 'notifications') workers.notifications = { enabled, activeRevision: change.draftRevision }
        workers.revision++
      }
      return res.writeHead(200).end(JSON.stringify(workers))
    }
    if (req.method === 'POST' && req.url === '/api/v1/managed-migration/1/preflight') {
      const chunks = []
      for await (const chunk of req) chunks.push(chunk)
      accessRequest = JSON.parse(Buffer.concat(chunks).toString())
      return res.writeHead(200).end(JSON.stringify(verifiedAccess))
    }
    if (req.method === 'POST' && ['/api/v1/updates/apply', '/api/v1/managed-migration/1'].includes(req.url)) {
      const chunks = []
      for await (const chunk of req) chunks.push(chunk)
      hostRequest = JSON.parse(Buffer.concat(chunks).toString())
    }
    if (req.url === '/api/v1/updates/apply' && hostRequest) {
      return res.writeHead(200).end(JSON.stringify({ state: 'updated', host: '1.1.1.1', target: '1.2.4', installed: '1.2.4', at: new Date().toISOString() }))
    }
    if (req.method === 'POST' && req.url === '/api/v1/managed-migration/1/stop-waiting') {
      stopWaitingRequests++
      moveStatusFixture = { revision: 1, running: false, stage: 'Stopped waiting. Finish the DNS change yourself.', outcome: 'check-dns', changed: 0, mode: 'assisted' }
      return res.writeHead(204).end()
    }
    if (req.url === '/api/v1/managed-migration/1' && hostRequest) {
      return res.writeHead(200).end(JSON.stringify(moveStatusFixture ?? { revision: 1, running: false, stage: 'Destination healthy', outcome: 'complete', changed: 1 }))
    }
    if (req.url === '/api/v1/updates/apply' && req.method === 'GET') {
      return res.writeHead(200).end(JSON.stringify(upgradeStatus ?? { state: 'idle', host: '', target: '', at: '' }))
    }
    if (req.url.startsWith('/api/v1/managed-migration/') && req.method === 'GET') {
      if (moveStatusFixture) return res.writeHead(200).end(JSON.stringify(moveStatusFixture))
      return res.writeHead(200).end(JSON.stringify({ revision: Number(req.url.split('/').pop()), stage: 'idle', running: false, changed: 0, outcome: '' }))
    }
    if (req.url === '/api/v1/host-checks' && req.method === 'GET') {
      return res.writeHead(200).end(JSON.stringify({ checks: prerequisiteChecks }))
    }
    if (req.url === '/api/v1/health' && req.method === 'GET') {
      if (healthMode === 'failed') return res.writeHead(503).end()
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify({
        ok: true,
        hostChecks: prerequisiteChecks.map(({ hostId, hostName, current, checkedAt, result }) => ({
          hostId, hostName, current, checkedAt, backupHost: hostId === 1, missing: 1,
          ready: Object.fromEntries(Object.entries(result.features).map(([k, v]) => [k, v.ready])),
        })),
        backupStale: healthMode === 'overdue',
        scheduleEnabled: scheduleMode !== 'off',
        schedulePaused: schedulePause.paused,
        vaultConfigured: true,
        vaultReachable: true,
        rescueWorker: { enrolled: false, healthy: false },
        notifications: notificationStatus,
      }))
      return
    }
    if (req.url === '/api/v1/session' && req.method === 'GET') {
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify({ authenticated: true }))
      return
    }
    if (!migrationDraftFixture && req.url === '/api/v1/rehearsal-draft' && req.method === 'GET') {
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify({ draft: null }))
      return
    }
    if (req.url === '/api/v1/staged-archive' && req.method === 'GET') {
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify({ enabled: false, attempt: null, history: [] }))
      return
    }
    if (req.url === '/api/v1/pangolin-update-check' && req.method === 'POST') {
      const chunks = []
      for await (const chunk of req) chunks.push(chunk)
      updatePayload = JSON.parse(Buffer.concat(chunks).toString('utf8'))
      const result = updateMode === 'malformed' ? { state: 'fresh', report: { status: 'spoofed' } }
        : updatePayload.installed === 'latest' ? { state: 'unknown' }
          : updateMode === 'error' ? { state: 'error' }
            : { state: updateMode, report: { latest: '2.0.0', tag: 'v2.0.0', status: 'update_available' }, checkedAt: '2026-12-17T00:00:00Z' }
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify(result))
      return
    }
    if (req.url === '/api/v1/backup-schedule/pause' && req.method === 'PUT') {
      const chunks = []
      for await (const chunk of req) chunks.push(chunk)
      const change = JSON.parse(Buffer.concat(chunks).toString())
      schedulePauseRequests.push({ ...change, origin: req.headers.origin })
      if (change.revision !== schedulePause.revision) { res.writeHead(412).end(); return }
      schedulePause = { paused: change.paused, revision: schedulePause.revision + 1 }
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify(schedulePause))
      return
    }
    if (req.url === '/api/v1/backup-schedule') {
      if (scheduleMode === 'unavailable') { res.writeHead(503).end(); return }
      const status = scheduleMode === 'off' ? { enabled: false } : {
        enabled: true, atUtc: '02:15', nextUtc: '2026-12-18T02:15:00Z',
        ...(scheduleMode === 'operator' ? { canPause: true, pause: schedulePause,
          nextUtc: schedulePause.paused ? undefined : '2026-12-18T02:15:00Z' } : {}),
        ...(scheduleMode === 'weekly' ? { atLocal: '03:25', timezone: 'America/New_York', weekday: 'Sunday' } : {}),
        ...(scheduleMode === 'selected-days' || scheduleMode === 'bad-days' ? { atLocal: '03:25', timezone: 'Asia/Kolkata',
          weekdays: scheduleMode === 'selected-days' ? ['Monday', 'Wednesday', 'Friday'] : ['Monday', 'Monday'] } : {}),
        ...(scheduleMode === 'replica-verified' || scheduleMode === 'replica-unconfirmed'
          ? { secondaryVault: true, latestReplica: { status: scheduleMode === 'replica-verified' ? 'verified' : 'unconfirmed', checkedAt: '2026-12-17T02:15:10Z' } } : {}),
        latest: { stageId: 'scheduled-pangolin-20261217', status: ['weekly', 'selected-days', 'bad-days', 'operator', 'replica-verified', 'replica-unconfirmed'].includes(scheduleMode) ? 'sealed' : scheduleMode, startedAt: '2026-12-17T02:15:00Z' },
      }
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify(status))
      return
    }
    if (req.url === '/api/v1/pangolin-update-status') {
      const stamp = '2026-12-17T00:00:00Z'
      const result = automaticReleaseMode === 'off' ? { enabled: false } :
        automaticReleaseMode === 'malformed' ? { enabled: true, installed: 'latest' } :
        { enabled: true, installed: '1.0.0', outcome: automaticReleaseMode, lastAttempt: stamp, eligibleAt: stamp,
          comparison: automaticReleaseMode === 'unavailable' ? undefined : {
            verified: stamp, tag: 'v2.0.0', status: 'update_available', stale: automaticReleaseMode === 'rate_limited',
          } }
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify(result))
      return
    }
    if (req.url === '/api/v1/update-plan' && req.method === 'POST') {
      const chunks = []
      for await (const chunk of req) chunks.push(chunk)
      const body = JSON.parse(Buffer.concat(chunks).toString())
      selectivePreviewRequests.push({ body, origin: req.headers.origin })
      if (selectivePreviewMode === 'rejected') {
        res.writeHead(422, { 'Content-Type': 'application/json' }).end(JSON.stringify({ error: 'untrusted text not for UI' }))
        return
      }
      const statuses = ['unchanged', 'review_required', 'held_incomplete_observation', 'held_current_image_changed', 'held_repository_changed']
      const changes = selectivePreviewMode === 'empty' ? [] : body.targets.targets.map((target, index) => ({
        container: target.container, targetImage: target.targetImage,
        sourceImage: body.inventory.services[index].configuredImage,
        sourceImageId: body.inventory.services[index].imageId,
        status: selectivePreviewMode === 'fingerprinted' || selectivePreviewMode === 'bad-fingerprint' ? 'review_required' : statuses[index],
      }))
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify({
        dryRun: true, canApply: selectivePreviewMode === 'unsafe', changes, requiredBeforeApply: ['A verified backup is required.'],
        planSha256: selectivePreviewMode === 'fingerprinted' ? 'a'.repeat(64) :
          selectivePreviewMode === 'bad-fingerprint' ? 'unsafe digest text' : undefined,
      }))
      return
    }
    if (req.url === '/api/v1/controller-release') {
      res.writeHead(200, { 'Content-Type': 'application/json' })
      res.end(JSON.stringify({ installed: '1.0.0', status: 'update_available', latest: '1.1.0', tag: 'v1.1.0' }))
      return
    }
    if (req.url === '/api/v1/overview') {
      if (overviewMode === 'hold') await new Promise(resolve => { unblock = resolve })
      if (overviewMode === 'unavailable') {
        res.writeHead(503).end()
        return
      }
      res.writeHead(200, { 'Content-Type': 'application/json' })
      res.end(JSON.stringify(overview))
      return
    }
    if (req.url === '/api/v1/settings' && req.method === 'PUT') {
      settingsRequests += 1
      receivedOrigin = req.headers.origin
      const chunks = []
      for await (const chunk of req) chunks.push(chunk)
      receivedPayload = JSON.parse(Buffer.concat(chunks).toString('utf8'))
      if (settingsMode === 'unavailable') {
        res.writeHead(503, { 'Content-Type': 'application/json' }).end(JSON.stringify({ error: 'Could not save settings to controller storage' }))
        return
      }
      if (settingsMode === 'hold') await new Promise(resolve => { unblock = resolve })
      const { project, backupDirectory, expected } = receivedPayload
      if (expected?.project !== overview.project || expected?.backupDirectory !== overview.backupDirectory) {
        res.writeHead(412, { 'Content-Type': 'application/json' }).end(JSON.stringify({ error: 'The saved settings changed. Reload them before reapplying your edits' }))
        return
      }
      overview = { ...overview, project, backupDirectory }
      entries = [{ id: 1, at: '2026-12-17T07:15:00Z', action: 'settings_updated' }]
      res.writeHead(200, { 'Content-Type': 'application/json' })
      res.end(JSON.stringify(overview))
      return
    }
    if (req.url === '/api/v1/notification-status' && req.method === 'GET') {
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify(notificationStatus))
      return
    }
    if (req.url === '/api/v1/notification-setup' && req.method === 'GET') {
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify(notificationSetup))
      return
    }
    if (req.url === '/api/v1/notification-setup/review' && req.method === 'POST') {
      const chunks = []
      for await (const chunk of req) chunks.push(chunk)
      const draft = JSON.parse(Buffer.concat(chunks).toString())
      notificationReviews.push(draft)
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify({
        state: 'reviewed', pinnedIPFamily: 'ipv4', preset: draft.preset,
      }))
      return
    }
    if (req.url === '/api/v1/notification-setup/draft' && req.method === 'PUT') {
      const chunks = []
      for await (const chunk of req) chunks.push(chunk)
      const draft = JSON.parse(Buffer.concat(chunks).toString())
      notificationDraftSaves.push(draft)
      if (notificationDraftConflict) {
        res.writeHead(409, { 'Content-Type': 'application/json' }).end(JSON.stringify({ error: 'Draft changed' }))
        return
      }
      const savedDraft = { revision: draft.revision + 1, addressFamily: 'ipv4', preset: draft.preset, signed: true }
      notificationSetup = { ...notificationSetup, savedDraft }
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify(savedDraft))
      return
    }
    if (req.url === '/api/v1/notification-test' && req.method === 'POST') {
      notificationTestRequests++
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify({ outcome: 'unconfirmed' }))
      return
    }
    if (req.url?.startsWith('/api/v1/activity') && req.method === 'GET') {
      if (activityHold) await activityHold.promise
      res.writeHead(200, { 'Content-Type': 'application/json' })
      res.end(JSON.stringify({ entries }))
      return
    }
    if (migrationDraftFixture && req.url === '/api/v1/rehearsal-draft') {
      if (req.method === 'PUT') {
        for await (const chunk of req) { assert.ok(chunk.length) }
        migrationDraftFixture = { ...migrationDraftFixture, revision: migrationDraftFixture.revision + 1 }
      }
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify({ draft: migrationDraftFixture, moveModes: ['automatic', 'assisted', 'manual'] }))
      return
    }
    const gateRoute = /^\/api\/v1\/rehearsal-draft\/migration-gate\/(\d+)$/.exec(req.url)
    if (gateRoute) {
      const revision = Number(gateRoute[1])
      migrationGateRequests.push(revision)
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify({
        revision, planSha256: 'a'.repeat(64), cutoverAllowed: false, managedDashboard,
        recovery: managedDashboard ? 'isolated-only' : 'not-attached',
        archiveSha256: managedDashboard ? 'b'.repeat(64) : undefined,
        blockers: managedDashboard ? ['cutover_not_available'] : ['verified_restore_required', 'cutover_not_available'],
        sourceServiceIpv4: gateServiceIps[0], destinationServiceIpv4: gateServiceIps[1],
        moveMode: migrationDraftFixture?.selection?.moveMode ?? 'automatic',
      }))
      return
    }
    const inventoryRoute = /^\/api\/v1\/(hosts|domains)(?:\/(\d+)(?:\/(check|preflight|provider-check))?)?$/.exec(req.url)
    if (inventoryRoute) {
      const [, resource, idText, observation] = inventoryRoute
      const id = Number(idText)
      const rows = resource === 'hosts' ? inventoryHosts : inventoryDomains
      const respond = (status, value) => res.writeHead(status, { 'Content-Type': 'application/json' }).end(JSON.stringify(value))
      if (req.method === 'GET') {
        if (inventoryFail) { respond(503, { error: 'fixture temporarily unavailable' }); return }
        respond(200, resource === 'hosts' ? { hosts: rows, credentialRefs: ['mounted-gateway'], mountedKeyHosts: rows.filter(row => row.credentialRef === 'mounted-gateway').map(row => row.id), localHost: '172.17.0.1' } : { domains: rows })
        return
      }
      if (req.headers.origin !== origin) { respond(403, { error: 'invalid origin' }); return }
      if (observation && req.method === 'POST') {
        const row = rows.find(row => row.id === id)
        if (!row) { respond(404, { error: 'missing profile' }); return }
        observationRequests.push({ resource, id, observation })
        if (resource === 'hosts') {
          respond(200, { version: 1, observedAt: new Date().toISOString(), project: 'pangolin-lab', freeBytes: 2147483648, ports: [{ protocol: 'udp', port: 51820, busy: true }] })
        } else if (observation === 'provider-check') {
          respond(200, { status: 'match', proxied: true, providerWarning: false, observedAt: new Date().toISOString() })
        } else {
          respond(200, { status: row.recordType === 'AAAA' ? 'not_found' : 'different', expectedIp: row.expectedIp, observedAt: new Date().toISOString(), answers: row.recordType === 'AAAA' ? [] : ['203.0.113.222'] })
        }
        return
      }
      if (req.method === 'POST' || req.method === 'PUT') {
        const buffers = []
        for await (const chunk of req) buffers.push(chunk)
        const values = JSON.parse(Buffer.concat(buffers).toString())
        inventoryWrites.push({ resource, method: req.method, values })
        const row = { ...values, id: id || Math.max(0, ...rows.map(item => item.id)) + 1 }
        if (id) {
          const index = rows.findIndex(item => item.id === id)
          if (index === -1) { respond(404, { error: 'missing profile' }); return }
          rows.splice(index, 1, row)
        } else rows.push(row)
        respond(id ? 200 : 201, row)
        return
      }
      if (req.method === 'DELETE') {
        inventoryWrites.push({ resource, method: 'DELETE', id })
        const index = rows.findIndex(row => row.id === id)
        if (index === -1) { respond(404, { error: 'missing profile' }); return }
        rows.splice(index, 1)
        res.writeHead(204).end()
        return
      }
      respond(405, { error: 'invalid fixture method' })
      return
    }
    const asset = files.get(req.url)
    if (!asset) { res.writeHead(404).end(); return }
    res.writeHead(200, { 'Content-Type': contentTypes[asset[0]] ?? 'application/octet-stream' })
    res.end(asset[1])
  })
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  origin = 'http://127.0.0.1:' + server.address().port
  const args = process.env.CHROME_NO_SANDBOX === '1' ? ['--no-sandbox'] : []
  browser = await puppeteer.launch({
    executablePath: process.env.CHROME_EXECUTABLE ?? '/usr/bin/chromium',
    pipe: true,
    args,
  })
})

after(async () => {
  await browser?.close()
  server?.closeAllConnections()
  if (server) await new Promise(resolve => server.close(resolve))
})

async function withPage(run) {
  const context = await browser.createBrowserContext()
  const page = await context.newPage()
  const errors = []
  page.on('pageerror', error => errors.push(error.message))
  try {
    await run(page)
    assert.deepEqual(errors, [])
  } finally {
    await context.close()
    overviewMode = 'ok'
    healthMode = 'ok'
    prerequisiteChecks = []
    settingsMode = 'ok'
    overview = { ...originalOverview }
    entries = []
    settingsRequests = 0
    inventoryFail = false
    inventoryWrites = []
    inventoryHosts = []
    workers = defaultWorkers()
    workerWrites = []
    hostRequest = undefined
    upgradeStatus = undefined
    inventoryDomains = []
    observationRequests = []
    unblock?.()
    unblock = undefined
    authMode = 'ok'
    sessionMode = 'signed-in'
    loginRequests = []
    logoutMode = 'revoked'
    logoutRequests = 0
    activityHold?.release()
    activityHold = undefined
  }
}

test('Overview separates missing move tools from backup readiness and shows the receiving VPS command', () => withPage(async page => {
  const destination = { ...sampleVPS, id: 2, name: 'Next VPS', ip: '9.9.9.9', role: 'destination', hostKeyFingerprint: 'SHA256:' + 'B'.repeat(43) }
  inventoryHosts = [sampleVPS, destination]
  const gap = (label, fix) => ({ ready: false, checks: [{ id: label, label, ok: false, fix }] })
  const ready = { ready: true, checks: [] }
  prerequisiteChecks = inventoryHosts.map(h => ({
    hostId: h.id, hostName: h.name, revision: h.revision, current: true, checkedAt: '2026-12-19T06:00:00Z',
    result: h.id === 1
      ? { os: 'debian 12', features: { backups: ready, upgrades: ready, migrationSource: gap('GNU tar', 'sudo apt-get install -y tar') } }
      : { os: 'ubuntu 24.04', features: { migrationDestination: gap('Python', 'sudo apt-get install -y python3') } },
  }))
  await page.setViewport({ width: 390, height: 850 })
  await page.goto(origin)
  await page.waitForSelector('[aria-label="Copy the command that fixes Python"]', { timeout: 5000 })
  const text = await page.$eval('main', el => el.innerText)
  assert.match(text, /Next VPS · ubuntu 24.04/)
  assert.match(text, /sudo apt-get install -y python3/)
  assert.match(text, /sudo apt-get install -y tar/)
  assert.doesNotMatch(text, /Check backup prerequisites|next backup will fail/)
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false)
  prerequisiteChecks[1].current = false
  await page.reload()
  await page.waitForSelector('[aria-label="Copy the command that fixes GNU tar"]')
  assert.equal(await page.$('[aria-label="Copy the command that fixes Python"]'), null)
}))

test('Overview prioritizes overdue backups and unknown status over incomplete setup', () => withPage(async page => {
  healthMode = 'overdue'
  entries = [{ id: 1, at: '2026-12-17T02:15:00Z', action: 'backup_stale' }]
  await page.setViewport({ width: 1440, height: 930 })
  await page.goto(origin)
  const next = '[aria-labelledby="workspace-heading"]'
  await page.waitForSelector(next + ' a[href="#backups"]', {timeout: 5000})
  await page.waitForSelector('[aria-labelledby="recent-activity-heading"] li')
  await page.waitForSelector('[aria-labelledby="setup-heading"] a[href="#hosts/domains"]')
  await capture(page, 'overdue')
  healthMode = 'failed'
  await page.click('section[aria-labelledby="recovery-readiness-heading"] button')
  await page.waitForSelector(next + ' button')
  assert.equal(await page.$(next + ' a'), null)
  healthMode = 'ok'
  await page.click(next + ' button')
  await page.waitForSelector(next + ' a[href="#hosts/vps"]')
  assert.equal(inventoryWrites.length, 0)
  const edges = await page.$$eval('main section', sections => sections
    .filter(s => ['workspace-heading', 'recovery-readiness-heading', 'controller-status'].includes(s.getAttribute('aria-labelledby')))
    .map(s => s.getBoundingClientRect().right))
  assert.equal(edges.length, 3)
  assert.equal(new Set(edges).size, 1)
}))

test('initial loading, successful overview, refresh failure, and retry', () => withPage(async page => {
  overviewMode = 'hold'
  await page.goto(origin, { waitUntil: 'domcontentloaded' })
  const statusSection = 'section[aria-labelledby="controller-status"]'
  await page.waitForFunction(selector => /Loading controller status/.test(document.querySelector(selector + ' [role="status"]')?.textContent ?? ''), {}, statusSection)
  await page.waitForSelector(statusSection + ' button[disabled]')
  assert.equal(typeof unblock, 'function')
  overviewMode = 'ok'
  unblock()
  await page.waitForFunction(() => document.querySelector('main')?.textContent?.includes('pangolin-lab'))
  await page.waitForSelector(statusSection + ' button:not([disabled])')

  overviewMode = 'unavailable'
  await page.click(statusSection + ' button')
  await page.waitForSelector('[role="alert"]')
  assert.match(await page.$eval('main', el => el.textContent), /Showing the last retrieved values.*pangolin-lab/s)
  overviewMode = 'ok'
  await page.click(statusSection + ' button')
  await page.waitForSelector('[role="alert"]', { hidden: true })
  await page.waitForFunction(selector => document.querySelector(selector + ' [role="status"]')?.textContent === 'Controller status loaded', {}, statusSection)
  await page.waitForFunction(selector => document.querySelector(selector)?.textContent?.includes('Update available: 1.1.0'), {}, statusSection)
  assert.match(await page.$eval(statusSection, el => el.textContent), /docker compose pull && docker compose up -d/)
}))

test('native desktop rail, keyboard navigation, persisted theme, and browser history', () => withPage(async page => {
  await page.setViewport({ width: 1100, height: 800 })
  await page.emulateMediaFeatures([{ name: 'prefers-color-scheme', value: 'light' }])
  await page.goto(origin)
  await page.waitForSelector('[aria-current="page"]')
  await page.waitForFunction(() => document.querySelector('main')?.textContent?.includes('pangolin-lab'))
  await page.waitForFunction(() => {
    const logo = document.querySelector('[aria-label="Main navigation"] img[alt="HHF Technology"]')
    const favicon = document.querySelector('link[rel="icon"]')
    return logo?.naturalWidth > 0 && favicon?.getAttribute('href') === '/logo.svg'
  })
  await capture(page, 'overview-light')
  await page.click('button[aria-label="Collapse"]')
  await page.waitForSelector('button[aria-label="Expand"]')
  await page.click('button[aria-label="Expand"]')
  await page.waitForSelector('button[aria-label="Collapse"]')

  await page.focus('[aria-label="Main navigation"] a[href="#guide"]')
  await page.keyboard.press('Enter')
  await page.waitForFunction(() => location.hash === '#guide' && document.querySelector('main')?.textContent?.includes('disposable destination'))
  assert.equal(await page.$eval('[aria-label="Main navigation"] a[href="#guide"]', el => el.getAttribute('aria-current')), 'page')
  await capture(page, 'guide-light')
  await page.goBack()
  await page.waitForFunction(() => document.querySelector('h1')?.textContent === 'Overview')
  await page.$eval('[aria-label="Main navigation"]', nav => {
    const toggle = [...nav.querySelectorAll('button')].find(button => button.textContent?.includes('Dark mode'))
    toggle?.click()
  })
  await page.waitForFunction(() => document.documentElement.classList.contains('dark'))
  await page.reload()
  assert.equal(await page.$eval('html', el => el.classList.contains('dark')), true)
  await page.waitForFunction(() => document.querySelector('main')?.textContent?.includes('pangolin-lab'))
  await capture(page, 'overview-dark')
}))

test('400 px mobile sheet, selection dismissal, and no horizontal overflow', () => withPage(async page => {
  await page.setViewport({ width: 400, height: 740, isMobile: true, hasTouch: true })
  await page.goto(origin)
  const trigger = '[data-mobile-nav] button[aria-haspopup="dialog"]'
  await page.waitForSelector(trigger, { visible: true })
  await page.waitForFunction(() => {
    const logo = document.querySelector('[data-mobile-nav] img[alt="HHF Technology"]')
    return logo?.naturalWidth > 0 && logo.checkVisibility()
  })
  await page.click(trigger)
  const guide = '[role="dialog"] a[href="#guide"]'
  await page.waitForSelector(guide, { visible: true })
  // Base UI exposes the sheet before its opening transition has brought the
  // row into the viewport. Wait for the actual hit target even without capture.
  await page.waitForFunction(selector => {
    const link = document.querySelector(selector)
    if (!link || link.closest('[data-starting-style]')) return false
    const rect = link.getBoundingClientRect()
    const hit = document.elementFromPoint(rect.x + rect.width / 2, rect.y + rect.height / 2)
    const drawer = link.closest('[role="dialog"]')
    return link.contains(hit) && drawer?.getAnimations().every(animation => animation.playState !== 'running')
  }, {}, guide)
  await capture(page, 'mobile-menu')
  await page.click(guide)
  await page.waitForSelector('[role="dialog"]', { hidden: true })
  await page.waitForFunction(() => document.querySelector('h1')?.textContent === 'Do’s & Don’ts')
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth === window.innerWidth), true)
}))


test('settings lock, failed save and retry, reflected overview, and recorded activity', () => withPage(async page => {
  await page.setViewport({ width: 1100, height: 800 })
  await page.emulateMediaFeatures([{ name: 'prefers-color-scheme', value: 'light' }])
  await page.goto(origin + '/#activity')
  await page.waitForFunction(() => document.querySelector('main')?.innerText.includes('No activity yet'))
  await page.click('[aria-label="Main navigation"] a[href="#settings"]')
  await page.waitForSelector('input[name="project"]', { visible: true })
  assert.equal(await page.$eval('input[name="project"]', input => input.disabled), false)
  assert.equal(await page.$eval('input[name="backupDirectory"]', input => input.disabled), true)

  await page.focus('input[name="project"]')
  await page.keyboard.down('Control')
  await page.keyboard.press('A')
  await page.keyboard.up('Control')
  await page.keyboard.type('pangolin-restore-lab')
  settingsMode = 'unavailable'
  await page.click('form button[type="submit"]')
  await page.waitForFunction(() => document.querySelector('[role="alert"]')?.textContent.includes('Could not save settings to controller storage'))
  assert.equal(await page.$eval('input[name="project"]', input => input.value), 'pangolin-restore-lab')
  assert.equal(settingsRequests, 1)
  assert.equal(entries.length, 0)

  settingsMode = 'hold'
  await page.click('form button[type="submit"]')
  await page.waitForFunction(() => document.querySelector('form button[type="submit"]')?.textContent.includes('Saving'))
  const busy = await page.waitForSelector('form button[type="submit"]:disabled')
  const bounds = await busy.boundingBox()
  assert.ok(bounds)
  await page.mouse.click(bounds.x + bounds.width / 2, bounds.y + bounds.height / 2)
  for (let attempt = 0; !unblock && attempt < 500; attempt += 1) {
    await new Promise(resolve => setTimeout(resolve, 10))
  }
  assert.equal(typeof unblock, 'function')
  assert.equal(settingsRequests, 2)
  assert.equal(receivedOrigin, origin)
  assert.deepEqual(receivedPayload, { project: 'pangolin-restore-lab', backupDirectory: '/data/backups',
    expected: { project: 'pangolin-lab', backupDirectory: '/data/backups' },
  })
  settingsMode = 'ok'
  unblock()
  await page.waitForFunction(() => document.querySelector('main')?.innerText.includes('Settings saved'))
  await capture(page, 'settings-light')

  await page.click('[aria-label="Main navigation"] a[href="#overview"]')
  await page.waitForFunction(() => document.querySelector('main')?.innerText.includes('pangolin-restore-lab'))
  await page.click('[aria-label="Main navigation"] a[href="#activity"]')
  const history = '[aria-labelledby="activity-heading"] ol li'
  await page.waitForFunction(row => document.querySelector(row)?.innerText.includes('Settings updated'), {}, history)
  assert.equal(await page.$eval(history + ' time', time => time.getAttribute('datetime')), entries[0].at)
  await capture(page, 'activity-light')
  await page.$eval('[aria-label="Main navigation"]', nav => {
    const toggle = [...nav.querySelectorAll('button')].find(button => button.textContent?.includes('Dark mode'))
    toggle?.click()
  })
  await page.waitForFunction(() => document.documentElement.classList.contains('dark'))
  await capture(page, 'activity-dark')
  await page.click('[aria-label="Main navigation"] a[href="#settings"]')
  await page.waitForFunction(() => document.querySelector('main')?.innerText.includes('Settings saved'))
  await capture(page, 'settings-dark')
}))

async function inventoryButton(page, name) {
  await page.locator('::-p-aria([name="' + name + '"][role="button"])').click()
}
async function inventoryField(page, name, value) {
  const field = await page.waitForSelector('::-p-aria([name="' + name + '"][role="textbox"])', { visible: true })
  await field.focus()
  await page.keyboard.down('Control')
  await page.keyboard.press('A')
  await page.keyboard.up('Control')
  await page.keyboard.type(value)
  assert.equal(await field.evaluate(input => input.value), value)
}
async function mainText(page, value) {
  await page.waitForFunction(text => document.querySelector('main')?.innerText.includes(text), {}, value)
}

test('Activity shows redacted backup outcomes and links to Backups', () => withPage(async page => {
  const at = '2026-12-17T02:15:00Z'
  entries = [
    { id: 4, at, action: 'scheduled_backup_unconfirmed' },
    { id: 3, at, action: 'scheduled_backup_sealed' },
    { id: 2, at, action: 'backup_unconfirmed' },
    { id: 1, at, action: 'backup_sealed' },
  ]
  await page.goto(origin, { waitUntil: 'domcontentloaded' })
  await page.click('[aria-label="Main navigation"] a[href="#activity"]')
  const selector = 'section[aria-labelledby="activity-heading"]'
  await page.waitForFunction(s => document.querySelectorAll(s + ' ol li').length === 4, {}, selector)
  const notices = await page.$$eval(selector + ' ol li', rows => rows.map(row => ({
    label: row.querySelector('p')?.textContent ?? row.textContent,
    detail: row.textContent,
    href: row.querySelector('a')?.getAttribute('href'),
  })))
  for (const [i, label] of ['Scheduled backup not confirmed', 'Scheduled backup sealed', 'Backup not confirmed', 'Backup sealed'].entries()) {
    assert.ok(notices[i].label.includes(label))
    assert.equal(notices[i].href, '#backups')
    assert.ok(notices[i].detail.includes(i % 2 === 0 ? 'Check the vault before trying again.' : 'Restore not tested.'))
  }
}))

function hold() {
  let release
  const promise = new Promise(resolve => { release = resolve })
  return { promise, release }
}

const privateActivity = [
  { id: 2, at: '2026-12-17T02:15:00Z', action: 'settings_updated' },
  { id: 1, at: '2026-12-17T02:10:00Z', action: 'backup_sealed' },
]

async function signedOutText(page) {
  await page.waitForFunction(() => /signed out|session ended|Sign in to/.test(document.querySelector('h1')?.textContent ?? ''))
  return page.evaluate(() => ({ text: document.body.innerText, a11y: document.body.textContent ?? '' }))
}

async function assertNoPrivateView(page) {
  const { text, a11y } = await signedOutText(page)
  for (const value of ['Settings updated', 'Backup sealed', 'pangolin-lab', '/data/backups']) {
    assert.equal(text.includes(value), false, value + ' is still visible')
    assert.equal(a11y.includes(value), false, value + ' is still in the document')
  }
  assert.equal(await page.$('[aria-label="Main navigation"]'), null)
  assert.equal(await page.$('[role="dialog"]'), null)
  const focusable = await page.$$eval('a[href], button, input, select, textarea, [tabindex]:not([tabindex="-1"])',
    elements => elements.filter(element => !element.hidden && element.getAttribute('type') !== 'hidden')
      .map(element => element.getAttribute('name') === 'password' ? 'password' : element.textContent?.trim() ?? ''))
  assert.ok(focusable.every(label => label === 'password' || /sign in|try again/i.test(label)), 'only sign-in controls remain: ' + focusable.join(', '))
}

test('Sign out removes Activity and every other private view before the controller answers', () => withPage(async page => {
  entries = privateActivity
  await page.goto(origin + '/#activity', { waitUntil: 'domcontentloaded' })
  await mainText(page, 'Settings updated')
  activityHold = hold()
  await page.$eval('[aria-label="Main navigation"]', nav => {
    [...nav.querySelectorAll('button')].find(button => button.textContent?.includes('Sign out'))?.click()
  })
  await assertNoPrivateView(page)
  assert.equal(await page.evaluate(() => document.activeElement?.tagName), 'H1')
  await page.waitForFunction(() => document.title.startsWith('Signed out'))
  assert.equal(logoutRequests, 1)
  activityHold.release()
  await new Promise(resolve => setTimeout(resolve, 200))
  await assertNoPrivateView(page)
  await capture(page, 'signed-out')
}))

test('Sign out from the phone menu and with an unreachable controller still clears the page honestly', () => withPage(async page => {
  entries = privateActivity
  logoutMode = 'unconfirmed'
  await page.setViewport({ width: 375, height: 760 })
  await page.emulateMediaFeatures([{ name: 'prefers-color-scheme', value: 'dark' }])
  await page.goto(origin + '/#settings', { waitUntil: 'domcontentloaded' })
  await page.waitForSelector('input[name="project"]', { visible: true })
  await page.locator('[aria-label="Mobile navigation"] ::-p-aria([name="Sign out"][role="button"])').click()
  await assertNoPrivateView(page)
  await page.waitForFunction(() => document.body.innerText.includes('Sign-out not confirmed by the controller'))
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), true)
}))

test('a real 401 closes private screens, and late answers from the old session cannot bring them back', () => withPage(async page => {
  entries = privateActivity
  await page.goto(origin + '/#overview', { waitUntil: 'domcontentloaded' })
  await mainText(page, 'pangolin-lab')
  activityHold = hold()
  await page.click('[aria-label="Main navigation"] a[href="#activity"]')
  await page.waitForFunction(() => document.querySelector('h1')?.textContent === 'Activity')
  authMode = 'expired'
  await page.click('[aria-label="Main navigation"] a[href="#overview"]').catch(() => undefined)
  await page.waitForFunction(() => document.querySelector('h1')?.textContent === 'Your session ended')
  activityHold.release()
  await new Promise(resolve => setTimeout(resolve, 200))
  await assertNoPrivateView(page)
  assert.equal(logoutRequests, 0)
}))

test('a 403 or a network failure does not sign the operator out', () => withPage(async page => {
  await page.setViewport({ width: 1100, height: 800 })
  await page.goto(origin + '/#settings', { waitUntil: 'domcontentloaded' })
  await page.waitForSelector('input[name="project"]:enabled', { visible: true })
  await page.locator('input[name="project"]:enabled').fill('pangolin-kept')
  const submit = () => page.$eval('form button[type="submit"]', button => button.click())
  settingsMode = 'unavailable'
  await submit()
  await page.waitForFunction(() => document.querySelector('[role="alert"]')?.textContent.includes('Could not save settings'))
  assert.notEqual(await page.$('[aria-label="Main navigation"]'), null)
  settingsMode = 'ok'
  authMode = 'forbidden'
  await submit()
  await page.waitForFunction(() => document.querySelector('[role="alert"]')?.textContent.includes('Request origin is not allowed'))
  assert.notEqual(await page.$('[aria-label="Main navigation"]'), null)
  assert.ok((await page.$eval('input[name="project"]', input => input.value)).endsWith('pangolin-kept'))
}))

test('signing out in one tab closes the other, and Back does not show the old screens', () => withPage(async page => {
  entries = privateActivity
  const other = await page.browserContext().newPage()
  await other.goto(origin + '/#activity', { waitUntil: 'domcontentloaded' })
  await mainText(other, 'Settings updated')
  // A hidden tab pauses animation frames, so bring each tab forward before waiting on it.
  await page.bringToFront()
  await page.goto(origin + '/#activity', { waitUntil: 'domcontentloaded' })
  await mainText(page, 'Settings updated')
  await page.click('[aria-label="Main navigation"] a[href="#overview"]')
  await page.waitForFunction(() => document.querySelector('h1')?.textContent === 'Overview')
  await page.$eval('[aria-label="Main navigation"]', nav => {
    [...nav.querySelectorAll('button')].find(button => button.textContent?.includes('Sign out'))?.click()
  })
  await assertNoPrivateView(page)
  await other.bringToFront()
  await other.waitForFunction(() => document.querySelector('h1')?.textContent === 'You signed out in another tab', { polling: 100 })
  await assertNoPrivateView(other)
  await page.bringToFront()
  await page.goBack()
  await assertNoPrivateView(page)
  await other.close()
}))

test('a first visit shows the React sign-in card, and only the right password opens the dashboard', () => withPage(async page => {
  sessionMode = 'signed-out'
  entries = privateActivity
  await page.setViewport({ width: 1100, height: 800 })
  await page.emulateMediaFeatures([{ name: 'prefers-color-scheme', value: 'light' }])
  await page.goto(origin + '/#activity', { waitUntil: 'domcontentloaded' })
  await page.waitForFunction(() => document.querySelector('h1')?.textContent === 'Sign in to Pangolin Backup & Move')
  await page.waitForFunction(() => document.activeElement?.getAttribute('name') === 'password')
  assert.equal(await page.evaluate(() => document.title), 'Sign in | Pangolin Backup & Move')
  await assertNoPrivateView(page)
  assert.equal(await page.$eval('input[name="password"]', input => input.type), 'password')
  assert.equal(await page.$eval('input[name="password"]', input => input.autocomplete), 'current-password')
  await capture(page, 'sign-in-light')

  const button = () => page.locator('::-p-aria([name="Sign in"][role="button"])')
  await button().click()
  await page.waitForFunction(() => document.body.innerText.includes('Enter the operator password.'))
  assert.equal(loginRequests.length, 0)

  await page.type('input[name="password"]', 'wrong-password')
  await page.keyboard.press('Enter')
  await page.waitForFunction(() => document.body.innerText.includes('That password is not correct.'))
  assert.equal(await page.$eval('input[name="password"]', input => input.value), '')
  assert.equal(await page.evaluate(() => document.activeElement?.getAttribute('name')), 'password')
  assert.deepEqual(loginRequests.at(-1), { body: { password: 'wrong-password' }, origin, type: 'application/json', client: 'pabu-ui' })
  await assertNoPrivateView(page)

  authMode = 'limited'
  await page.type('input[name="password"]', operatorPassword)
  await page.keyboard.press('Enter')
  await page.waitForFunction(() => document.querySelector('[role="alert"]')?.textContent?.includes('Too many attempts'))
  await assertNoPrivateView(page)

  authMode = 'ok'
  await page.type('input[name="password"]', operatorPassword)
  await button().click()
  await mainText(page, 'Settings updated')
  assert.equal(await page.$('input[name="password"]'), null)
  assert.equal(await page.evaluate(op => document.body.innerHTML.includes(op), operatorPassword), false)
  assert.equal(await page.evaluate(op => JSON.stringify({ ...sessionStorage }).includes(op) || JSON.stringify({ ...localStorage }).includes(op), operatorPassword), false)
}))

test('signing in again after sign out starts a clean dashboard', () => withPage(async page => {
  entries = privateActivity
  await page.setViewport({ width: 1100, height: 800 })
  await page.emulateMediaFeatures([{ name: 'prefers-color-scheme', value: 'dark' }])
  await page.goto(origin + '/#activity', { waitUntil: 'domcontentloaded' })
  await mainText(page, 'Settings updated')
  await page.$eval('[aria-label="Main navigation"]', nav => {
    [...nav.querySelectorAll('button')].find(button => button.textContent?.includes('Sign out'))?.click()
  })
  await assertNoPrivateView(page)
  await capture(page, 'sign-in-dark')
  entries = []
  await page.type('input[name="password"]', operatorPassword)
  await page.keyboard.press('Enter')
  await mainText(page, 'No activity yet')
  assert.equal(await page.evaluate(() => document.body.innerText.includes('Settings updated')), false)
  await page.reload({ waitUntil: 'domcontentloaded' })
  await mainText(page, 'No activity yet')
}))

test('the sign-in card fits a 375 px phone in dark mode', () => withPage(async page => {
  sessionMode = 'signed-out'
  await page.setViewport({ width: 375, height: 760 })
  await page.emulateMediaFeatures([{ name: 'prefers-color-scheme', value: 'dark' }])
  await page.goto(origin, { waitUntil: 'domcontentloaded' })
  await page.waitForSelector('input[name="password"]', { visible: true })
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), true)
  const results = await new AxePuppeteer(page).withTags(['wcag2a', 'wcag2aa']).analyze()
  assert.deepEqual(results.violations.map(violation => violation.id), [])
  await capture(page, 'sign-in-mobile-dark')
}))

test('Activity distinguishes private notification outcomes without showing receiver details', () => withPage(async page => {
  const panel = '[aria-labelledby="notification-delivery"]'
  const see = text => page.waitForFunction((selector, label) =>
    document.querySelector(selector)?.textContent?.includes(label), {}, panel, text)
  try {
    await page.goto(origin + '/#activity')
    await see('Activity stays on this controller.')
    const refresh = () => page.locator('button::-p-text(Refresh)').click()
    notificationStatus = { outcome: 'none' }
    await refresh()
    await see('No deliveries attempted')
    notificationStatus = { outcome: 'unconfirmed', event: 'backup_unconfirmed', eventAt: '2026-12-17T01:00:00Z',
      receiver: 'do-not-display' }
    await refresh()
    await see('Delivery not confirmed')
    await see('It is not retried automatically.')
    assert.equal(await page.$eval(panel, node => node.textContent.includes('do-not-display')), false)
    notificationStatus = { outcome: 'delivered', event: 'backup_sealed', eventAt: '2026-12-17T01:00:00Z' }
    await refresh()
    await see('Receiver acknowledged delivery')
    await see('Acknowledgment does not confirm downstream delivery or processing.')
  } finally {
    notificationStatus = { outcome: 'off' }
  }
}))

test('notification setup shows enrollment, and delivery tests require confirmation on a dark phone', () => withPage(async page => {
  await page.setViewport({ width: 320, height: 760, isMobile: true, hasTouch: true })
  await page.emulateMediaFeatures([{ name: 'prefers-color-scheme', value: 'dark' }])
  notificationStatus = { outcome: 'delivered', recentAttempts: [
    { eventId: 4, action: 'backup_sealed', occurredAt: '2026-12-17T01:00:00Z', attempts: 2, status: 'delivered' },
  ] }
  try {
    await page.goto(origin + '/#settings/notifications')
    await page.waitForFunction(() => document.querySelector('main')?.innerText.includes('Receiver enrolled'))
    await page.locator('a::-p-text(Open notification delivery in Activity)').click()
    await page.waitForFunction(() => document.querySelector('main')?.innerText.includes('2 attempts'))
    await page.locator('button::-p-text(Send test notification)').click()
    await page.waitForSelector('[role="alertdialog"]')
    assert.equal(notificationTestRequests, 0)
    await page.locator('[role="alertdialog"] button::-p-text(Cancel)').click()
    await page.waitForSelector('[role="alertdialog"]', { hidden: true })
    assert.equal(notificationTestRequests, 0)
    await page.locator('button::-p-text(Send test notification)').click()
    await page.locator('[role="alertdialog"] button::-p-text(Send test)').click()
    await page.waitForFunction(() => document.querySelector('main')?.innerText.includes('could not confirm test delivery'))
    await mainText(page, 'Recorded event delivery')
    assert.equal(notificationTestRequests, 1)
    assert.equal(await page.$eval('html', el => el.scrollWidth > el.clientWidth), false)
  } finally {
    notificationStatus = { outcome: 'off' }
    notificationTestRequests = 0
  }
}))

test('notification receiver setup only reviews an explicit draft without enabling or sending', () => withPage(async page => {
  notificationSetup = { mode: 'off', reviewAvailable: true }
  try {
    await page.goto(origin + '/#settings/notifications')
    await page.waitForSelector('form input[name="endpoint"]')
    await page.type('input[name="endpoint"]', 'https://receiver.example/path')
    await page.type('input[name="pinnedIP"]', '1.1.1.1')
    await page.waitForFunction(() => document.querySelector('main')?.innerText.includes('nslookup receiver.example'))
    assert.deepEqual(notificationReviews, [])
    await page.locator('button::-p-text(Review receiver)').click()
    await page.waitForFunction(() => document.querySelector('main')?.innerText.includes('Nothing was saved or sent'))
    assert.deepEqual(notificationReviews, [{ endpoint: 'https://receiver.example/path', pinnedIP: '1.1.1.1', preset: 'standard' }])
    assert.equal(notificationTestRequests, 0)
    notificationSetup = { mode: 'environment', reviewAvailable: false }
    await page.reload()
    await page.waitForFunction(() => document.querySelector('main')?.innerText.includes('Locked by deployment configuration'))
    assert.equal(await page.$('input[name="endpoint"]'), null)
  } finally {
    notificationSetup = { mode: 'off', reviewAvailable: false }
    notificationReviews = []
  }
}))

test('encrypted notification drafts require a reviewed receiver and explicit save, not activation', () => withPage(async page => {
  await page.setViewport({ width: 390, height: 780, isMobile: true, hasTouch: true })
  notificationSetup = { mode: 'off', reviewAvailable: true, draftAvailable: true }
  const type = async () => {
    await page.waitForSelector('input[name="endpoint"]')
    await page.type('input[name="endpoint"]', 'https://receiver.example/draft')
    await page.type('input[name="pinnedIP"]', '1.1.1.1')
    await page.locator('button::-p-text(Review receiver)').click()
    await page.waitForSelector('input[type="password"][name="notificationSigningSecret"]')
    await page.type('input[name="notificationSigningSecret"]', 'fixture-signing-key-123')
    await page.locator('button::-p-text(Save receiver draft)').click()
    await page.waitForSelector('[role="alertdialog"]')
  }
  try {
    await page.goto(origin + '/#settings/notifications')
    assert.equal(await page.$('input[name="notificationSigningSecret"]'), null)
    await type()
    assert.deepEqual(notificationReviews[0], { endpoint: 'https://receiver.example/draft', pinnedIP: '1.1.1.1', preset: 'standard' })
    assert.deepEqual(notificationDraftSaves, [])
    await page.locator('[role="alertdialog"] button::-p-text(Save draft)').click()
    await page.waitForFunction(() => document.querySelector('main')?.innerText.includes('Receiver draft saved'))
    assert.equal(notificationDraftSaves[0].revision, 0)
    assert.equal(notificationDraftSaves[0].signingSecret, 'fixture-signing-key-123')
    assert.equal(await page.$eval('input[name="endpoint"]', e => e.value), '')
    assert.equal(await page.$('input[name="notificationSigningSecret"]'), null)
    assert.equal(notificationTestRequests, 0)
    assert.equal(await page.$eval('html', el => el.scrollWidth > el.clientWidth), false)

    await page.setViewport({ width: 320, height: 780, isMobile: true, hasTouch: true })
    await page.reload()
    await page.waitForFunction(() => document.querySelector('main')?.innerText.includes('Draft saved · Not enabled'))
    assert.equal(await page.$eval('input[name="endpoint"]', e => e.value), '')
    notificationDraftConflict = true
    await type()
    await page.locator('[role="alertdialog"] button::-p-text(Save draft)').click()
    await page.waitForFunction(() => document.querySelector('main')?.innerText.includes('The stored draft or enrollment changed'))
    assert.equal(notificationDraftSaves[1].revision, 1)
    assert.equal(await page.$('input[name="notificationSigningSecret"]'), null)
    assert.equal(await page.$eval('html', el => el.scrollWidth > el.clientWidth), false)
  } finally {
    notificationSetup = { mode: 'off', reviewAvailable: false }
    notificationReviews = []
    notificationDraftSaves = []
    notificationDraftConflict = false
  }
}))

test('a stale Settings draft cannot overwrite another tab’s save', () => withPage(async page => {
  const previous = overview
  try {
    await page.goto(origin + '/#settings')
    await page.waitForSelector('input[name="project"]:enabled')
    await page.focus('input[name="project"]')
    await page.keyboard.down('Control')
    await page.keyboard.press('A')
    await page.keyboard.up('Control')
    await page.keyboard.type('local-draft')
    overview = { ...overview, project: 'newer-other-tab' }
    await page.focus('form button[type=submit]')
    await page.keyboard.press('Enter')
    await mainText(page, 'Saved settings changed')
    assert.equal(overview.project, 'newer-other-tab')
    assert.equal(await page.$eval('input[name="project"]', input => input.value), 'local-draft')
    await page.locator('button::-p-text(Discard draft and reload)').click()
    await page.waitForFunction(() => document.querySelector('input[name="project"]')?.value === 'newer-other-tab')
  } finally {
    overview = previous
  }
}))

test('real inventory UI reviews VPS and DNS records before writes, then runs only explicit observations', () => withPage(async page => {
  await page.setViewport({ width: 1150, height: 900 })
  inventoryFail = true
  await page.goto(origin + '/#hosts')
  await mainText(page, 'Couldn’t load VPS hosts and domains.')
  inventoryFail = false
  await inventoryButton(page, 'Retry')
  await mainText(page, 'No VPS hosts yet')
  await inventoryButton(page, 'Add VPS')
  await page.waitForFunction(() => document.activeElement?.textContent === 'Add a VPS host')
  await inventoryField(page, 'Host label', 'Gateway lab')
  await inventoryField(page, 'IP address', '10.20.30.40')
  await inventoryField(page, 'SSH username', 'pangolin_ops')
  await inventoryField(page, 'Verified SHA256 host fingerprint', 'SHA256:' + 'A'.repeat(43))
  await page.locator('::-p-xpath(//form//button[@role="radio" and text()="Source"])').click()
  await inventoryButton(page, 'Review details')
  await mainText(page, 'Review VPS host')
  await page.waitForFunction(() => document.activeElement?.textContent === 'Review VPS host')
  assert.equal(inventoryWrites.length, 0)
  await inventoryButton(page, 'Save host')
  await mainText(page, 'Not enrolled')
  assert.equal(inventoryHosts[0].credentialRef, '')
  assert.equal(observationRequests.length, 0)
  await page.waitForSelector('button[aria-label="Run SSH preflight for Gateway lab"]:disabled', { visible: true })
  await inventoryButton(page, 'Edit Gateway lab')
  await page.locator('form [role="combobox"]').click()
  await page.locator('::-p-aria([name="mounted-gateway"][role="option"])').click()
  await inventoryButton(page, 'Review details')
  await inventoryButton(page, 'Save host')
  await mainText(page, 'SSH not checked')
  assert.equal(inventoryHosts[0].credentialRef, 'mounted-gateway')
  assert.equal(observationRequests.length, 0)
  await inventoryButton(page, 'Run SSH preflight for Gateway lab')
  await mainText(page, 'UDP 51820: Busy on host')
  assert.deepEqual(observationRequests, [{ resource: 'hosts', id: 1, observation: 'preflight' }])

  await inventoryButton(page, 'Add domain')
  await inventoryField(page, 'DNS record name', 'GATEWAY.EXAMPLE.TEST.')
  await page.locator('::-p-xpath(//form//button[@role="radio" and text()="Cloudflare"])').click()
  await inventoryField(page, 'Cloudflare zone ID', 'a'.repeat(32))
  await inventoryField(page, 'Expected public IP', '203.0.113.15')
  await page.locator('form [role="combobox"]').click()
  await page.locator('::-p-aria([name="Gateway lab"][role="option"])').click()
  await inventoryButton(page, 'Review details')
  assert.equal(inventoryWrites.length, 2)
  await inventoryButton(page, 'Save domain')
  await mainText(page, 'DNS not checked')
  assert.deepEqual(inventoryDomains[0], {
    id: 1, name: 'gateway.example.test', provider: 'cloudflare', zoneId: 'a'.repeat(32), hostId: 1,
    recordType: 'A', expectedIp: '203.0.113.15',
  })
  assert.equal(observationRequests.length, 1)
  await inventoryButton(page, 'Check DNS for gateway.example.test A')
  await mainText(page, 'DNS answer differs from the expected address')
  await mainText(page, 'Cloudflare proxying can return edge IPs')
  assert.equal(observationRequests.length, 2)
  await inventoryButton(page, 'Check provider record for gateway.example.test A')
  await mainText(page, 'Cloudflare API observation')
  await mainText(page, 'Proxy on')
  await mainText(page, 'DNS answer differs from the expected address')
  assert.equal(observationRequests[2].observation, 'provider-check')
  // Saving inventory invalidates previous checks, so collect a fresh host observation.
  await inventoryButton(page, 'Run SSH preflight for Gateway lab')
  await mainText(page, 'SSH observed')
  await page.evaluate(() => { const previous = Date.now; Date.now = () => previous() + 301000 })
  await mainText(page, 'DNS check not current')
  await mainText(page, 'Provider check not current')
  await mainText(page, 'SSH check not current')


  await inventoryButton(page, 'Add domain')
  await inventoryField(page, 'DNS record name', 'gateway.example.test')
  await page.locator('::-p-xpath(//form//button[@role="radio" and text()="AAAA (IPv6)"])').click()
  await inventoryField(page, 'Expected public IP', '2001:db8::42')
  await page.locator('form [role="combobox"]').click()
  await page.locator('::-p-aria([name="Gateway lab"][role="option"])').click()
  await inventoryButton(page, 'Review details')
  await inventoryButton(page, 'Save domain')
  await mainText(page, '2001:db8::42')
  assert.equal(inventoryDomains.length, 2)
  assert.equal(inventoryDomains[1].recordType, 'AAAA')
  await inventoryButton(page, 'Edit gateway.example.test AAAA')
  await inventoryField(page, 'Expected public IP', '2001:db8::43')
  await inventoryButton(page, 'Review details')
  await mainText(page, 'Review domain')
  await inventoryButton(page, 'Save domain')
  await mainText(page, '2001:db8::43')
  assert.equal(inventoryDomains[1].expectedIp, '2001:db8::43')
  assert.equal(await page.$eval('button[aria-label="Remove Gateway lab"]', element => element.disabled), true)
  await inventoryButton(page, 'Remove gateway.example.test AAAA')
  await page.waitForFunction(() => document.querySelector('[role="alertdialog"]')?.textContent.includes('Remove gateway.example.test AAAA?'))
  assert.equal(inventoryDomains.length, 2)
  await inventoryButton(page, 'Cancel')
  assert.equal(inventoryDomains.length, 2)
  await inventoryButton(page, 'Remove gateway.example.test AAAA')
  await inventoryButton(page, 'Confirm removal')
  await page.waitForFunction(() => !document.querySelector('button[aria-label="Remove gateway.example.test AAAA"]'))
  await inventoryButton(page, 'Remove gateway.example.test A')
  await inventoryButton(page, 'Confirm removal')
  await mainText(page, 'No domain profiles yet')
  await inventoryButton(page, 'Remove Gateway lab')
  await inventoryButton(page, 'Confirm removal')
  await mainText(page, 'No VPS hosts yet')
  assert.equal(inventoryHosts.length, 0)
}))

test('mobile Hosts & DNS review keeps focus and content within the viewport', () => withPage(async page => {
  await page.setViewport({ width: 400, height: 740, isMobile: true, hasTouch: true })
  await page.goto(origin + '/#hosts')
  await mainText(page, 'No VPS hosts yet')
  await inventoryButton(page, 'Add VPS')
  await inventoryField(page, 'Host label', 'Mobile gateway')
  await inventoryField(page, 'IP address', '2001:db8::42')
  await inventoryField(page, 'SSH username', 'operator')
  await inventoryField(page, 'Verified SHA256 host fingerprint', 'SHA256:' + 'A'.repeat(43))
  await inventoryButton(page, 'Review details')
  await mainText(page, 'Review VPS host')
  await page.waitForFunction(() => document.activeElement?.textContent === 'Review VPS host')
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth === window.innerWidth), true)
  assert.equal(inventoryWrites.length, 0)
  await inventoryButton(page, 'Cancel')
  await page.waitForFunction(() => document.activeElement?.textContent === 'Add VPS')
}))


test('adding this machine fills in Docker’s address and explains localhost', () => withPage(async page => {
  await page.setViewport({ width: 1150, height: 900 })
  await page.goto(origin + '/#hosts')
  await mainText(page, 'No VPS hosts yet')
  const writes = inventoryWrites.length
  await inventoryButton(page, 'Add VPS')
  await inventoryField(page, 'IP address', 'localhost')
  await inventoryButton(page, 'Review details')
  await mainText(page, 'If Pangolin runs here, choose This machine above.')
  await page.locator('::-p-xpath(//form//button[@role="radio" and text()="This machine"])').click()
  await page.waitForFunction(() => document.querySelector('input[placeholder="192.168.1.20"]')?.value === '172.17.0.1')
  await mainText(page, 'Docker reaches this machine at 172.17.0.1')
  assert.equal(await page.$eval('input[placeholder="192.168.1.20"]', input => input.readOnly), true)
  assert.equal(inventoryWrites.length, writes)
  await inventoryButton(page, 'Cancel')
}))

test('dashboard actions deep-link to the VPS and domain sections on a phone', () => withPage(async page => {
  await page.setViewport({ width: 390, height: 844, isMobile: true, hasTouch: true })
  await page.goto(origin)
  await page.waitForFunction(() => {
    const setup = document.querySelector('section[aria-labelledby="setup-heading"]')
    return setup?.textContent?.match(/0 saved/g)?.length === 2
  })
  await capture(page, 'dashboard-phone')
  await page.focus('a[href="#hosts/vps"]')
  await page.keyboard.press('Enter')
  await page.waitForFunction(() => location.hash === '#hosts/vps' && document.activeElement?.id === 'registered-vps')
  await page.goBack()
  await page.waitForSelector('section[aria-labelledby="setup-heading"] a[href="#hosts/domains"]')
  await page.click('section[aria-labelledby="setup-heading"] a[href="#hosts/domains"]')
  await page.waitForFunction(() => location.hash === '#hosts/domains' && document.activeElement?.id === 'registered-domains')
  assert.equal(await page.$eval('html', html => html.scrollWidth <= html.clientWidth), true)
}))

test('Pangolin release checker uses operator input and distinguishes fresh, stale, unknown and error', () => withPage(async page => {
  await page.goto(origin + '/#updates', { waitUntil: 'domcontentloaded' })
  const see = text => page.waitForFunction(value => document.querySelector('main')?.innerText.includes(value), {}, text)
  const check = () => page.locator('::-p-aria([name="Check for update"][role="button"])').click()
  await page.locator('#pangolin-installed-version').fill('latest')
  await check()
  await see('Installed version unknown')
  assert.deepEqual(updatePayload, { installed: 'latest' })
  await page.locator('#pangolin-installed-version').fill('1.0.0')
  await check()
  await see('Update available')
  assert.equal(await page.$eval('a[href*="github.com/fosrl/pangolin/releases/tag/"]', el => el.href),
    'https://github.com/fosrl/pangolin/releases/tag/v2.0.0')
  updateMode = 'stale'
  await check()
  await see('Stale: latest check failed')
  assert.equal(await page.$eval('main', el => el.innerText.includes('Update available')), false)
  updateMode = 'error'
  await check()
  await see('No comparison was verified')
  updateMode = 'malformed'
  await check()
  await see('Could not reach the controller to check for updates.')
  assert.equal(await page.$eval('main', el => el.innerText.includes('Matches latest stable')), false)
}))

test('Backups shows schedule off, sealed, unconfirmed and unavailable without offering a write', () => withPage(async page => {
  await page.goto(origin, { waitUntil: 'domcontentloaded' })
  await page.click('[aria-label="Main navigation"] a[href="#backups"]')
  const see = text => page.waitForFunction(value => document.querySelector('section[aria-labelledby="backup-schedule-heading"]')?.innerText.includes(value), {}, text)
  const refresh = () => page.locator('::-p-aria([name="Refresh schedule"][role="button"])').click()
  await see('Off')
  scheduleMode = 'sealed'
  await refresh()
  await see('Daily at 02:15 UTC')
  await see('Sealed, not restore-tested')
  scheduleMode = 'replica-verified'
  await refresh()
  await see('Secondary encrypted copy verified at')
  scheduleMode = 'replica-unconfirmed'
  await refresh()
  await see('Secondary encrypted copy not confirmed. The primary backup is still sealed.')
  scheduleMode = 'weekly'
  await refresh()
  await see('Weekly on Sunday at 03:25 America/New_York')
  scheduleMode = 'selected-days'
  await refresh()
  await see('Weekly on Monday, Wednesday, Friday at 03:25 Asia/Kolkata')
  scheduleMode = 'bad-days'
  await refresh()
  await see('Could not read the backup schedule.')
  scheduleMode = 'reserved'
  await refresh()
  await see('Not confirmed')
  scheduleMode = 'unavailable'
  await refresh()
  await see('Could not read the backup schedule')
}))

test('enrolled schedule can be paused or resumed, and refreshes after stale revision', () => withPage(async page => {
  scheduleMode = 'operator'
  schedulePause = { paused: false, revision: 0 }
  schedulePauseRequests = []
  try {
    await page.setViewport({ width: 390, height: 844 })
    await page.goto(origin + '/#backups')
    const pause = () => page.locator('::-p-aria([name="Pause scheduled backups"][role="button"])').click()
    const resume = () => page.locator('::-p-aria([name="Resume scheduled backups"][role="button"])').click()
    const see = text => page.waitForFunction(value => document.querySelector('section[aria-labelledby="backup-schedule-heading"]')?.innerText.includes(value), {}, text)
    await see('Next regular slot:')
    assert.equal(schedulePauseRequests.length, 0)
    await pause()
    await see('Scheduled capture is paused. Manual backups are still available.')
    assert.deepEqual(schedulePauseRequests[0], { revision: 0, paused: true, origin })
    await page.reload({ waitUntil: 'domcontentloaded' })
    await see('Scheduled capture is paused.')
    schedulePause = { paused: true, revision: 2 }
    await resume()
    await see('The schedule changed in another session.')
    await see('Scheduled capture is paused.')
    await resume()
    await see('Next regular slot:')
    assert.deepEqual(schedulePauseRequests[2], { revision: 2, paused: false, origin })
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth && document.querySelector('main').scrollWidth <= document.querySelector('main').clientWidth), true)
  } finally {
    scheduleMode = 'off'
    schedulePauseRequests = []
  }
}))

test('automatic release status distinguishes off, enrolled, stale, rate-limited and unavailable', () => withPage(async page => {
  await page.goto(origin + '/#updates', { waitUntil: 'domcontentloaded' })
  const section = 'section[aria-labelledby="automatic-pangolin-releases"]'
  const see = text => page.waitForFunction((selector, value) => document.querySelector(selector)?.textContent?.includes(value), {}, section, text)
  const refresh = () => page.locator('::-p-aria([name="Refresh release status"][role="button"])').click()
  await see('Off.')
  automaticReleaseMode = 'succeeded'
  await refresh()
  await see('not detected from your host')
  await see('Update available')
  automaticReleaseMode = 'rate_limited'
  await refresh()
  await see('rate-limited')
  await see('Stale: last verified comparison')
  assert.equal(await page.$eval(section, element => element.textContent.includes('Update available')), false)
  automaticReleaseMode = 'unavailable'
  await refresh()
  await see('Official release data was unavailable')
  automaticReleaseMode = 'malformed'
  await refresh()
  await see('Could not read automatic release status.')
}))

test('selective update preview submits bounded local JSON only on click and keeps apply disabled', () => withPage(async page => {
  await page.setViewport({ width: 390, height: 844 })
  const fixture = await mkdtemp(join(tmpdir(), 'pabu-preview-json-'))
  try {
    const inventoryFile = join(fixture, 'inventory.json')
    const targetsFile = join(fixture, 'targets.json')
    const oversizeFile = join(fixture, 'oversize.json')
    const badInventory = join(fixture, 'invalid-container.json')
    const id = 'sha256:' + '1'.repeat(64)
    const ref = 'docker.io/fosrl/' + 'longrepositoryname'.repeat(7) + ':1.28.3@sha256:' + '2'.repeat(64)
    const services = ['pangolin', 'newt', 'traefik', 'gerbil', 'worker'].map((container, index) => ({
      container, containerId: String(index + 1).repeat(64), state: 'running', configuredImage: 'docker.io/fosrl/pangolin:1.28.2', imageId: id,
    }))
    const targets = services.map(({ container }) => ({ container, expectedImageId: id, targetImage: ref }))
    await writeFile(inventoryFile, JSON.stringify({ services }))
    await writeFile(targetsFile, JSON.stringify({ targets }))
    await writeFile(badInventory, JSON.stringify({ services: [{ ...services[0], containerId: '123456' }] }))
    await writeFile(oversizeFile, 'x'.repeat(8 * 1024 + 1))
    await page.goto(origin + '/#updates', { waitUntil: 'domcontentloaded' })
    const section = 'section[aria-labelledby="selective-update-preview-heading"]'
    const see = text => page.waitForFunction((selector, value) => document.querySelector(selector)?.textContent?.includes(value), {}, section, text)
    const upload = async (selector, path) => {
      const field = await page.waitForSelector(selector)
      assert.ok(field)
      await field.uploadFile(path)
      await field.dispose()
    }
    const preview = () => page.locator('::-p-aria([name="Preview changes"][role="button"])').click()
    await see('No preview yet.')
    await upload('#preview-inventory-file', inventoryFile)
    await upload('#preview-targets-file', oversizeFile)
    assert.equal(selectivePreviewRequests.length, 0)
    await preview()
    await see('8 KiB maximum')
    assert.equal(selectivePreviewRequests.length, 0)
    await upload('#preview-targets-file', targetsFile)
    await upload('#preview-inventory-file', badInventory)
    await preview()
    await see('Choose a service-inventory JSON report')
    assert.equal(selectivePreviewRequests.length, 0)
    await upload('#preview-inventory-file', inventoryFile)
    await preview()
    for (const label of ['Dry run only', 'Unchanged', 'Review required', 'Held: incomplete observation',
      'Held: current image changed', 'Held: repository changed', 'A verified backup is required.']) await see(label)
    assert.deepEqual(selectivePreviewRequests[0], { body: { inventory: { services }, targets: { targets } }, origin })
    // The only apply control is shown, labelled and permanently disabled.
    const applyButtons = await page.$eval(section, el => [...el.querySelectorAll('button')]
      .filter(button => /^(Apply|Install|Update)/.test(button.textContent ?? ''))
      .map(button => ({ text: button.textContent, disabled: button.disabled, help: document.getElementById(button.getAttribute('aria-describedby') ?? '')?.textContent })))
    assert.deepEqual(applyButtons, [{ text: 'Apply to these services', disabled: true, help: 'Not available yet. Nothing was changed on any server.' }])
    await see('This dashboard cannot update Gerbil, Traefik, CrowdSec or other services yet.')
    const before = selectivePreviewRequests.length
    await page.$eval(section, el => [...el.querySelectorAll('button')].find(button => button.textContent === 'Apply to these services')?.click())
    assert.equal(selectivePreviewRequests.length, before)
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth && document.querySelector('main').scrollWidth <= document.querySelector('main').clientWidth), true)
    assert.equal(await page.$eval(section, el => el.textContent.includes('Plan fingerprint')), false)
    selectivePreviewMode = 'fingerprinted'
    await preview()
    await see('Plan fingerprint')
    await see('a'.repeat(64))
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth && document.querySelector('main').scrollWidth <= document.querySelector('main').clientWidth), true)
    selectivePreviewMode = 'bad-fingerprint'
    await preview()
    await see('Could not verify the dry-run preview.')
    assert.equal(await page.$eval(section, el => el.textContent.includes('unsafe digest text')), false)
    selectivePreviewMode = 'unsafe'
    await preview()
    await see('Could not verify the dry-run preview.')
    assert.equal(await page.$eval(section, el => el.textContent.includes('Review required')), false)
    selectivePreviewMode = 'rejected'
    await preview()
    await see('The controller rejected the inputs.')
    assert.equal(await page.$eval(section, el => el.textContent.includes('untrusted text not for UI')), false)
    selectivePreviewMode = 'empty'
    await preview()
    await see('No changes to preview.')
  } finally {
    selectivePreviewRequests = []
    selectivePreviewMode = 'review'
    await rm(fixture, { recursive: true, force: true })
  }
}))

test('RecoveryReadiness, Updates, Incident routes and axe-core WCAG AA checks pass at 320px', () => withPage(async page => {
  await page.emulateMediaFeatures([{ name: 'prefers-reduced-motion', value: 'reduce' }])
  await page.setViewport({ width: 320, height: 720, isMobile: true, hasTouch: true })
  for (const hash of ['', '#backups', '#updates', '#incident', '#hosts', '#activity', '#settings', '#settings/backups', '#settings/updates', '#settings/notifications', '#rehearsal', '#guide']) {
    await page.goto(origin + (hash ? '/' + hash : ''), { waitUntil: 'networkidle0' })
    if (hash === '') {
      await page.waitForFunction(() => document.body.innerText.includes('Recovery readiness'))
    } else if (hash === '#updates') {
      await page.waitForFunction(() => document.body.innerText.includes('Upstream release & selective updates'))
    } else if (hash === '#rehearsal') {
      await page.waitForSelector('form[aria-labelledby="rehearsal-selection-title"]', { visible: true })
    } else if (hash === '#incident') {
      await page.waitForFunction(() => document.body.innerText.includes('Incident recovery triage'))
    }
    const noOverflow = await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth && document.querySelector('main').scrollWidth <= document.querySelector('main').clientWidth)
    assert.equal(noOverflow, true, `unexpected horizontal overflow at 320px on ${hash || '#overview'}`)
    const results = await new AxePuppeteer(page).withTags(['wcag2a', 'wcag2aa']).analyze()
    assert.deepEqual(results.violations, [], `axe WCAG AA violations on ${hash || '#overview'}: ${JSON.stringify(results.violations)}`)
  }
}))

test('migration gates are checked explicitly and cleared when the draft revision changes', () => withPage(async page => {
  const source = { id: 1, name: 'Source VPS', ip: '1.1.1.1', role: 'source', sshPort: 22, sshUser: 'pabu',
    credentialRef: 'mounted-gateway', hostKeyFingerprint: 'SHA256:' + 'A'.repeat(43) }
  const destination = { ...source, id: 2, name: 'Destination VPS', ip: '9.9.9.9', role: 'destination',
    hostKeyFingerprint: 'SHA256:' + 'B'.repeat(43) }
  const record = { id: 1, name: 'existing.example.net', recordType: 'A', provider: 'manual', hostId: 1, expectedIp: '1.1.1.1', zoneId: '' }
  inventoryHosts = [source, destination]
  inventoryDomains = [record]
  migrationDraftFixture = { revision: 1, savedAt: '2026-12-17T00:00:00Z', stale: false, source, destination,
    selection: { sourceId: 1, destinationId: 2, destinationIpv4: '9.9.9.9', domainIds: [1] },
    records: [{ ...record, sourceIp: '1.1.1.1', destinationIp: '9.9.9.9' }], blockers: ['cutover_not_available'] }
  try {
    await page.goto(origin, { waitUntil: 'domcontentloaded' })
    await page.click('[aria-label="Main navigation"] a[href="#rehearsal"]')
    await page.waitForSelector('::-p-aria(Review saved migration)')
    assert.deepEqual(migrationGateRequests, [])
    await page.locator('::-p-aria([name="Review saved migration"][role="button"])').click()
    await page.waitForFunction(() => document.querySelector('[aria-label="Migration gate result"]')?.textContent.includes('No recovery evidence attached'))
    assert.match(await page.$eval('[aria-label="Migration gate result"]', el => el.textContent), /rehearsal itself leaves traffic unchanged/)
    assert.deepEqual(migrationGateRequests, [1])

    await page.locator('::-p-aria([name="Save rehearsal draft"][role="button"])').click()
    await page.waitForFunction(() => document.body.innerText.includes('Explicitly check saved revision 2'))
    assert.equal(await page.$eval('[aria-label="Migration gate result"]', el => el.textContent), '')
    assert.deepEqual(migrationGateRequests, [1])
    await page.locator('::-p-aria([name="Review saved migration"][role="button"])').click()
    await page.waitForFunction(() => document.querySelector('[aria-label="Migration gate result"]')?.textContent.includes('No recovery evidence attached'))
    assert.deepEqual(migrationGateRequests, [1, 2])
  } finally {
    migrationDraftFixture = undefined
    migrationGateRequests = []
  }
}))

test('Settings verifies and activates scheduled VPS backup only after confirmation', () => withPage(async page => {
  inventoryHosts = [{ id: 1, revision: 1, name: 'Primary VPS', role: 'source', ip: '1.1.1.1', sshPort: 22,
    sshUser: 'pabu', hostKeyFingerprint: 'SHA256:' + 'A'.repeat(43), credentialRef: '' }]
  await page.setViewport({ width: 390, height: 844, isMobile: true, hasTouch: true })
  await page.goto(origin + '/#settings')
  await page.waitForSelector('[role="alertdialog"]', { hidden: true })
  await page.locator('main a[href="#settings/backups"]').click()
  await page.locator('main [role="combobox"]').click()
  await page.locator('[role="option"]').click()
  await page.waitForSelector('main input[type="file"]')
  await page.$eval('main input[type="file"]', input => {
    const dt = new DataTransfer()
    dt.items.add(new File(['fixture-key'], 'id_test'))
    input.files = dt.files
    input.dispatchEvent(new Event('change', { bubbles: true }))
  })
  await page.locator('button::-p-text(Download new recovery key)').click()
  await page.waitForFunction(() => [...document.querySelectorAll('main input')].some(el => el.value === 'public-fixture'))
  await page.waitForFunction(() => document.querySelectorAll('main input[type="file"]').length === 2)
  await page.$$eval('main input[type="file"]', inputs => {
    const dt = new DataTransfer()
    dt.items.add(new File(['synthetic\n'], 'pangolin-recovery.txt'))
    inputs[1].files = dt.files
    inputs[1].dispatchEvent(new Event('change', { bubbles: true }))
  })
  await mainText(page, 'The saved file matches')
  for (const checkbox of await page.$$('main [role="checkbox"]:not([data-checked])')) await checkbox.click()
  await page.locator('button::-p-text(Review backup settings)').click()
  await page.waitForSelector('[role="alertdialog"]')
  assert.equal(workerWrites.length, 0)
  await page.locator('[role="alertdialog"] button::-p-text(Verify and activate)').click()
  await mainText(page, 'Active stage vps-test')
  assert.equal(typeof workerWrites[0]?.timezone, 'string')
  delete workerWrites[0].timezone
  assert.deepEqual(workerWrites, [{ key: 'backups', revision: 1, action: 'activate', hostId: 1, hostRevision: 1, time: '02:15', privateKey: 'fixture-key', recipient: 'public-fixture' }])
  assert.deepEqual(inventoryWrites, [])
  await page.waitForSelector('[role="alertdialog"]', { hidden: true })
  await page.locator('main a[href="#backups"]').click()
  await page.locator('button::-p-text(Manage schedule)').click()
  await page.waitForFunction(() => document.activeElement.id === 'backup-schedule-heading')
  await page.locator('button::-p-text(History & recovery)').click()
  await page.waitForFunction(() => document.activeElement.id === 'backup-history')
}))

test('Settings separates planned update enrollment from current status and preview', () => withPage(async page => {
  automaticReleaseMode = 'off'
  selectivePreviewRequests = []
  await page.goto(origin + '/#settings')
  await page.waitForSelector('[role="alertdialog"]', { hidden: true })
  await page.locator('main a[href="#settings/updates"]').click()
  await page.locator('input[placeholder="1.28.3"]').fill('1.28.3')
  await page.locator('button::-p-text(Review update settings)').click()
  await page.waitForSelector('[role="alertdialog"]')
  assert.equal(workerWrites.length, 0)
  await page.locator('[role="alertdialog"] button::-p-text(Activate checks)').click()
  await mainText(page, 'Daily release checks enabled')
  assert.equal(workerWrites[0].version, '1.28.3')
  await page.locator('button::-p-text(Disable automatic checks)').click()
  await page.locator('[role="alertdialog"] button::-p-text(Disable)').click()
  await mainText(page, 'Existing records are preserved')
  assert.equal(workerWrites[1].action, 'disable')
  assert.equal(settingsRequests, 0)
  await page.waitForSelector('[role="alertdialog"]', { hidden: true })
  await page.locator('main a[href="#updates"]').click()
  await page.locator('button::-p-text(Go to dry run)').click()
  await page.waitForFunction(() => document.activeElement.id === 'selective-update-preview-heading')
  assert.equal(selectivePreviewRequests.length, 0)
}))

test('Receiver activation and disable are separate from saving and sending a test', () => withPage(async page => {
  notificationSetup = { mode: 'off', reviewAvailable: true, draftAvailable: true,
    savedDraft: { revision: 2, addressFamily: 'ipv4', preset: 'standard', signed: true } }
  try {
    await page.goto(origin + '/#settings/notifications')
    await page.locator('button::-p-text(Activate revision 2)').click()
    await page.waitForSelector('[role="alertdialog"]')
    assert.equal(workerWrites.length, 0)
    await page.locator('[role="alertdialog"] button::-p-text(Activate receiver)').click()
    await mainText(page, 'Delivery is enabled for revision 2')
    await page.locator('button::-p-text(Disable delivery)').click()
    await page.locator('[role="alertdialog"] button::-p-text(Disable delivery)').click()
    await mainText(page, 'Delivery is disabled')
    assert.deepEqual(workerWrites.map(c => c.draftRevision), [2, 0])
    assert.equal(notificationTestRequests, 0)
  } finally {
    notificationSetup = { mode: 'off', reviewAvailable: false }
  }
}))

const sampleVPS = { id: 1, revision: 1, name: 'Primary VPS', ip: '1.1.1.1', role: 'source', sshPort: 22,
  sshUser: 'pabu', credentialRef: '', hostKeyFingerprint: 'SHA256:' + 'A'.repeat(43) }
async function supplyKey(page, selector) {
  await page.waitForSelector(selector)
  await page.$eval(selector, input => {
    const dt = new DataTransfer()
    dt.items.add(new File(['fake-key'], 'id_fixture'))
    input.files = dt.files
    input.dispatchEvent(new Event('change', { bubbles: true }))
  })
}

test('VPS migration requires a saved review and explicit typed cutover before sending credentials', () => withPage(async page => {
  const destination = { ...sampleVPS, id: 2, name: 'Next VPS', ip: '9.9.9.9', role: 'destination', hostKeyFingerprint: 'SHA256:' + 'B'.repeat(43) }
  const record = { id: 1, name: 'dashboard.example.net', recordType: 'A', provider: 'cloudflare', hostId: 1, expectedIp: '1.1.1.1', zoneId: 'a'.repeat(32) }
  inventoryHosts = [sampleVPS, destination]
  inventoryDomains = [record]
  migrationDraftFixture = { revision: 1, savedAt: '2026-12-17T00:00:00Z', stale: false, source: sampleVPS, destination,
    selection: { sourceId: 1, destinationId: 2, destinationIpv4: '9.9.9.9', domainIds: [1] },
    records: [{ ...record, sourceIp: '1.1.1.1', destinationIp: '9.9.9.9' }], blockers: ['cutover_not_available'] }
  try {
    await page.setViewport({ width: 320, height: 820, isMobile: true, hasTouch: true })
    await page.goto(origin + '/#rehearsal')
    await page.locator('button::-p-text(Review saved migration)').click()
    await mainText(page, 'Move blocked.')
    assert.equal(await page.$('input[name="source"]'), null)
    assert.equal(hostRequest, undefined)
    managedDashboard = record.name
    await page.locator('button::-p-text(Review saved migration)').click()
    await supplyKey(page, 'input[name="source"]')
    await supplyKey(page, 'input[name="destination"]')
    assert.equal(await page.$('input[name="token"]'), null)
    await page.locator('button::-p-text(Check destination access)').click()
    await mainText(page, 'Owner deploy (UID 1001)')
    await mainText(page, 'Group ops (GID 1002)')
    await mainText(page, 'Mode 0750')
    assert.deepEqual(accessRequest, { dashboard: record.name, planSha256: 'a'.repeat(64), sourceKey: 'fake-key', destinationKey: 'fake-key' })
    await page.type('input[name="token"]', 'synthetic')
    assert.equal(hostRequest, undefined)
    assert.equal(await page.$eval('main', el => el.scrollWidth <= el.clientWidth), true)
    await page.type('input[name="moveConfirmation"]', 'MOVE 9.9.9.9')
    assert.equal(await page.$eval('input[name="moveConfirmation"]', input => input.form.querySelector('button[type="submit"]').disabled), true)
    await page.locator('label::-p-text(I confirm this destination folder)').click()
    await page.type('input[name="moveConfirmation"]', 'MOVE 9.9.9.9')
    await page.locator('button::-p-text(Stop source, move stack and switch DNS)').click()
    await mainText(page, '1 of 1 DNS changes verified')
    assert.deepEqual(hostRequest, { ...accessRequest, confirmedAccess: verifiedAccess, confirmation: 'MOVE 9.9.9.9', token: 'synthetic' })
  } finally { managedDashboard = undefined; migrationDraftFixture = undefined; migrationGateRequests = [] }
}))

test('VPS migration over private SSH shows both addresses and confirms the public IPv4', () => withPage(async page => {
  const source = { ...sampleVPS, ip: '10.0.0.1', credentialRef: 'mounted-gateway' }
  const destination = { ...sampleVPS, id: 2, name: 'Next VPS', ip: '10.0.0.2', role: 'destination', credentialRef: 'mounted-gateway', hostKeyFingerprint: 'SHA256:' + 'B'.repeat(43) }
  const record = { id: 1, name: 'dashboard.example.net', recordType: 'A', provider: 'cloudflare', hostId: 1, expectedIp: '1.1.1.1', zoneId: 'a'.repeat(32) }
  inventoryHosts = [source, destination]
  inventoryDomains = [record]
  migrationDraftFixture = { revision: 1, savedAt: '2026-12-17T00:00:00Z', stale: false, source, destination,
    selection: { sourceId: 1, destinationId: 2, destinationIpv4: '9.9.9.9', domainIds: [1] },
    records: [{ ...record, sourceIp: '1.1.1.1', destinationIp: '9.9.9.9' }], blockers: ['cutover_not_available'] }
  managedDashboard = record.name
  try {
    gateServiceIps = [undefined, undefined]
    await page.goto(origin + '/#rehearsal')
    await page.locator('button::-p-text(Review saved migration)').click()
    await mainText(page, 'Both hosts need a public IPv4')
    assert.equal(await page.$('input[name="source"]'), null)
    gateServiceIps = ['1.1.1.1', '9.9.9.9']
    await page.locator('button::-p-text(Review saved migration)').click()
    await mainText(page, 'Source key · SSH 10.0.0.1 · public 1.1.1.1')
    await mainText(page, 'Destination key · SSH 10.0.0.2 · public 9.9.9.9')
    await supplyKey(page, 'input[name="source"]')
    await supplyKey(page, 'input[name="destination"]')
    await page.locator('button::-p-text(Check destination access)').click()
    await page.locator('label::-p-text(I confirm this destination folder)').click()
    await page.type('input[name="token"]', 'synthetic')
    await page.type('input[name="moveConfirmation"]', 'MOVE 9.9.9.9')
    await page.locator('button::-p-text(Stop source, move stack and switch DNS)').click()
    await mainText(page, '1 of 1 DNS changes verified')
    assert.equal(hostRequest.confirmation, 'MOVE 9.9.9.9')
  } finally { managedDashboard = undefined; migrationDraftFixture = undefined; migrationGateRequests = []; gateServiceIps = ['1.1.1.1', '9.9.9.9'] }
}))

test('An assisted move asks for no DNS token, shows the records to change and can stop waiting', () => withPage(async page => {
  const destination = { ...sampleVPS, id: 2, name: 'Next VPS', ip: '9.9.9.9', role: 'destination', hostKeyFingerprint: 'SHA256:' + 'B'.repeat(43) }
  const record = { id: 1, name: 'dashboard.example.net', recordType: 'A', provider: 'porkbun', hostId: 1, expectedIp: '1.1.1.1', zoneId: '' }
  inventoryHosts = [sampleVPS, destination]
  inventoryDomains = [record]
  migrationDraftFixture = { revision: 1, savedAt: '2026-12-17T00:00:00Z', stale: false, source: sampleVPS, destination,
    selection: { sourceId: 1, destinationId: 2, destinationIpv4: '9.9.9.9', domainIds: [1], moveMode: 'assisted' },
    records: [{ ...record, sourceIp: '1.1.1.1', destinationIp: '9.9.9.9' }], blockers: ['cutover_not_available', 'manual_dns_record'] }
  managedDashboard = record.name
  try {
    await page.goto(origin + '/#rehearsal')
    await page.waitForSelector('[data-mode="assisted"][data-selected="true"]')
    await page.locator('button::-p-text(Review saved migration)').click()
    await mainText(page, 'Move the live stack, then change DNS yourself')
    await supplyKey(page, 'input[name="source"]')
    await supplyKey(page, 'input[name="destination"]')
    await page.locator('button::-p-text(Check destination access)').click()
    await page.locator('label::-p-text(I confirm this destination folder)').click()
    assert.equal(await page.$('input[name="token"]'), null)
    await page.type('input[name="moveConfirmation"]', 'MOVE 9.9.9.9')
    moveStatusFixture = { revision: 1, running: true, waiting: true, mode: 'assisted', stage: 'Change each record to 9.9.9.9 at your DNS provider. The source stays stopped.', outcome: '', changed: 0 }
    await page.locator('button::-p-text(Stop source, move stack and wait for my DNS change)').click()
    await mainText(page, '0 of 1 names show the destination in public DNS')
    await mainText(page, 'dashboard.example.net · 1.1.1.1 → 9.9.9.9')
    assert.equal(hostRequest.token, undefined)
    await page.locator('button::-p-text(Stop waiting)').click()
    await mainText(page, 'Change any record still pointing at the old address')
    assert.equal(stopWaitingRequests, 1)
    assert.equal((await page.$eval('main', el => el.textContent)).includes('Could not stop waiting'), false)
  } finally { managedDashboard = undefined; migrationDraftFixture = undefined; migrationGateRequests = []; moveStatusFixture = undefined }
}))

test('A manual move shows the steps to do by hand and asks for no keys', () => withPage(async page => {
  const destination = { ...sampleVPS, id: 2, name: 'Next VPS', ip: '9.9.9.9', role: 'destination', hostKeyFingerprint: 'SHA256:' + 'B'.repeat(43) }
  const record = { id: 1, name: 'dashboard.example.net', recordType: 'A', provider: 'manual', hostId: 1, expectedIp: '1.1.1.1', zoneId: '' }
  inventoryHosts = [sampleVPS, destination]
  inventoryDomains = [record]
  migrationDraftFixture = { revision: 1, savedAt: '2026-12-17T00:00:00Z', stale: false, source: sampleVPS, destination,
    selection: { sourceId: 1, destinationId: 2, destinationIpv4: '9.9.9.9', domainIds: [1], moveMode: 'manual' },
    records: [{ ...record, sourceIp: '1.1.1.1', destinationIp: '9.9.9.9' }], blockers: ['cutover_not_available', 'manual_move_selected'] }
  try {
    await page.goto(origin + '/#rehearsal')
    await mainText(page, 'How should the move run?')
    assert.equal(await page.$eval('[data-mode="manual"]', el => el.dataset.selected), 'true')
    await mainText(page, 'Manual move')
    await page.locator('button::-p-text(Review saved migration)').click()
    await mainText(page, 'Move it yourself')
    await mainText(page, 'dashboard.example.net · 1.1.1.1 → 9.9.9.9')
    assert.equal(await page.$('input[name="source"]'), null)
    assert.equal(hostRequest, undefined)
  } finally { migrationDraftFixture = undefined; migrationGateRequests = [] }
}))

test('Failed candidate startup shows supervised recovery and the retained job directory', () => withPage(async page => {
  upgradeStatus = { state: 'recovery_required', host: sampleVPS.ip, target: '1.2.4', at: new Date().toISOString(), backup: 'pabu-EXAMPLE' }
  await page.goto(origin + '/#updates')
  await mainText(page, 'Keep it stopped.')
  await mainText(page, '/opt/pangolin/.pabu/pabu-EXAMPLE/')
  await mainText(page, 'Verify the original login and routes')
  assert.equal(hostRequest, undefined)
}))

test('Pangolin upgrade requires an exact target and confirmation and shows the verified result', () => withPage(async page => {
  inventoryHosts = [sampleVPS]
  await page.goto(origin + '/#updates')
  await page.locator('main [data-upgrade] [role="combobox"]').click()
  await page.locator('[role="option"]').click()
  await supplyKey(page, '#upgrade-key')
  await page.type('[name="currentVersion"]', '1.2.3')
  await page.type('[name="targetVersion"]', '1.2.4')
  assert.equal(hostRequest, undefined)
  await page.type('[name="updateConfirmation"]', 'UPDATE 1.1.1.1 TO 1.2.4')
  await page.locator('button::-p-text(Back up and update Pangolin)').click()
  await mainText(page, 'Pangolin runs the new image')
  await mainText(page, 'Sign-in and public routes were not checked')
  assert.equal(hostRequest.target, '1.2.4')
  assert.equal(hostRequest.fingerprint, sampleVPS.hostKeyFingerprint)
  assert.equal(hostRequest.privateKey, 'fake-key')
}))

// F09: on a phone every control is at least 44 x 44 CSS px, in both themes,
// while a desktop with a mouse keeps the compact sizes.
test('phone controls meet the 44 px touch target on every route and theme', () => withPage(async page => {
  inventoryHosts = [sampleVPS]
  const measure = () => page.evaluate(() => {
    const selector = 'button, select, summary, [role="button"], [role="tab"], [role="radio"], [role="combobox"], [role="menuitem"], nav a[href], input:not([type="checkbox"]):not([type="radio"]):not([type="hidden"])'
    const small = []
    for (const el of document.querySelectorAll(selector)) {
      if (!el.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true })) continue
      const rect = el.getBoundingClientRect()
      if (rect.width === 0 || rect.height === 0) continue
      const wide = !el.matches('select, nav a[href], input')
      if (rect.height < 43.5 || (wide && rect.width < 43.5)) {
        small.push(`${el.getAttribute('aria-label') || el.textContent?.trim().slice(0, 40) || el.tagName} ${Math.round(rect.width)}x${Math.round(rect.height)}`)
      }
    }
    return small
  })
  await page.setViewport({ width: 390, height: 844, isMobile: true, hasTouch: true })
  for (const scheme of ['light', 'dark']) {
    await page.emulateMediaFeatures([{ name: 'prefers-color-scheme', value: scheme }])
    // The app reads the colour scheme once per document, and the routes below
    // differ only in the fragment, so load a fresh document for each scheme.
    await page.goto('about:blank')
    for (const route of ['#overview', '#hosts', '#backups', '#rehearsal', '#updates', '#activity', '#settings', '#settings/notifications']) {
      await page.goto(origin + '/' + route)
      await page.waitForFunction(() => document.querySelector('h1')?.checkVisibility() && !document.querySelector('[aria-busy="true"]'), { timeout: 10000 })
      assert.equal(await page.evaluate(() => document.documentElement.classList.contains('dark')), scheme === 'dark', `${route} is in ${scheme} mode`)
      await new Promise(resolve => setTimeout(resolve, 250))
      assert.deepEqual(await measure(), [], `${route} in ${scheme} mode`)
    }
  }
  await page.setViewport({ width: 1440, height: 900 })
  await page.goto(origin + '/#settings')
  await page.waitForFunction(() => document.querySelector('h1')?.checkVisibility())
  const desktop = await page.$$eval('main button', buttons => buttons.filter(b => b.checkVisibility()).map(b => b.getBoundingClientRect().height))
  assert.ok(desktop.some(height => height < 40), 'desktop buttons keep their compact size')
}))
