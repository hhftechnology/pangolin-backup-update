import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { createHash, sign } from 'node:crypto'
import { mkdtemp, readFile, readdir, rm, unlink, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import puppeteer from 'puppeteer-core'
import { signIn } from './sign-in.mjs'

const origin = new URL(process.env.PABU_TEST_ORIGIN ?? '')
assert.equal(origin.protocol, 'http:')
assert.equal(origin.hostname, '127.0.0.1', 'use only an isolated localhost controller')
const token = (await readFile(process.env.PABU_TEST_OPERATOR_FILE, 'utf8')).trim()
const endpoint = new URL('/api/v1/staged-archive', origin)
const auth = 'Basic ' + Buffer.from('operator:' + token).toString('base64')
const client = method => fetch(endpoint, {
  method, headers: { authorization: auth, origin: origin.origin }, signal: AbortSignal.timeout(16000),
})
if (process.env.PABU_CHECK_PERSISTED === '1') {
  const response = await client('GET')
  assert.equal(response.status, 200)
  const { attempt, stageId, history } = await response.json()
  assert.equal(attempt.status, 'sealed')
  assert.match(attempt.ciphertextSHA256, /^[0-9a-f]{64}$/)
  if (process.env.PABU_TEST_PROTECTION === '1') assert.equal(history.find(entry => entry.stageId === stageId)?.protected, true)
  assert.ok(history.some(entry => entry.stageId === stageId && entry.status === 'sealed' && entry.ciphertextSHA256 === attempt.ciphertextSHA256))
  if (process.env.PABU_TEST_RECEIPT_KEY) assert.ok(history.find(entry => entry.stageId === stageId)?.recoveryVerifiedAt)
  assert.equal((await client('POST')).status, 409)
  console.log('PASS: archive ledger survived restart and rejected a duplicate')
} else {
  const browser = await puppeteer.launch({
    executablePath: process.env.CHROME_EXECUTABLE, pipe: true,
    args: process.env.CHROME_NO_SANDBOX === '1' ? ['--no-sandbox'] : [],
  })
  try {
    const page = await browser.newPage()
    const external = []
    const pageErrors = []
    page.on('request', request => {
      if (new URL(request.url()).origin !== origin.origin && !request.url().startsWith('data:')) external.push(request.url())
    })
    page.on('pageerror', err => pageErrors.push(err.message))
    await signIn(page, origin, token)
    await page.emulateMediaFeatures([{ name: 'prefers-reduced-motion', value: 'reduce' }])
    await page.setViewport({ width: 390, height: 844, isMobile: true, hasTouch: true })
    await page.goto(new URL('/#backups', origin).href)
    const status = await client('GET')
    assert.equal(status.status, 200)
    const config = await status.json()
    assert.equal(config.enabled, true)
    assert.equal(config.attempt, null)
    const sqlite = process.env.PABU_TEST_SQLITE_CAPTURE === '1'
    const bundle = process.env.PABU_TEST_STACK_CAPTURE === '1'
    assert.equal(config.source, bundle ? 'pangolin-bundle' : sqlite ? 'pangolin-sqlite' : 'staged')
    const review = bundle ? 'Review recovery bundle' : sqlite ? 'Review database backup' : 'Review stage'
    const reviewTitle = bundle ? 'Review bundle capture' : sqlite ? 'Review database capture' : 'Review archive creation'
    const create = bundle ? 'Capture and encrypt bundle' : sqlite ? 'Capture and encrypt database' : 'Create encrypted archive'
    const vaultFixture = process.env.PABU_TEST_PREFLIGHT_VAULT
    if (vaultFixture) {
      assert.deepEqual(await readdir(vaultFixture), [], 'use an empty disposable vault directory')
      const occupied = join(vaultFixture, config.archiveName)
      await writeFile(occupied, 'keep this', { mode: 0o600, flag: 'wx' })
      await page.locator(`button::-p-text(${review})`).click()
      await page.waitForFunction(() => document.body.innerText.includes('The archive filename already exists in the vault'))
      assert.equal(await readFile(occupied, 'utf8'), 'keep this')
      assert.equal((await (await client('GET')).json()).attempt, null)
      assert.equal(await page.evaluate(label => Array.from(document.querySelectorAll('button')).some(b => b.textContent === label), create), false)
      await page.locator('button::-p-text(Back)').click()
      await unlink(occupied)
    }
    await page.waitForFunction(label => Array.from(document.querySelectorAll('button')).some(b => b.textContent === label && !b.disabled), {}, review)
    await page.locator(`button::-p-text(${review})`).click()
    await page.waitForFunction(title => document.activeElement?.textContent === title, {}, reviewTitle)
    await page.waitForFunction(label => Array.from(document.querySelectorAll('button')).some(b => b.textContent === label && !b.disabled), {}, create)
    await page.waitForFunction(() => document.body.innerText.includes('No backup was started.'))
    assert.equal((await (await client('GET')).json()).attempt, null)
    if (vaultFixture) assert.deepEqual(await readdir(vaultFixture), [])
    if (process.env.PABU_TEST_PREFLIGHT_CAPTURE) {
      await page.evaluate(() => document.querySelector('[aria-label="Read-only backup review"]')?.scrollIntoView({ block: 'center' }))
      await page.screenshot({ path: process.env.PABU_TEST_PREFLIGHT_CAPTURE, type: 'webp', quality: 90 })
    }
    await page.locator(`button::-p-text(${create})`).click()
    await page.waitForFunction(() => document.activeElement?.textContent === 'Archive result')
    await page.waitForFunction(() => document.body.innerText.includes('Sealed, not restore-tested'))
    await page.waitForFunction(() => document.body.innerText.includes('Backup history') && document.body.innerText.includes('Sealed at creation'))
    const sealed = await (await client('GET')).json()
    assert.match(sealed.attempt.ciphertextSHA256, /^[0-9a-f]{64}$/)
    await page.waitForFunction(digest => document.body.innerText.includes(digest), {}, sealed.attempt.ciphertextSHA256)
    if (process.env.PABU_TEST_RESCUE_WORKER === '1') {
      const entry = sealed.history.find(item => item.stageId === config.stageId)
      assert.equal(entry.rescueStageAvailable, true)
      const post = (body, headers = { authorization: auth, origin: origin.origin }) =>
        fetch(new URL(`/api/v1/staged-archives/${config.stageId}/rescue-stage`, origin), {
          method: 'POST', body: JSON.stringify(body), signal: AbortSignal.timeout(8000),
          headers: { ...headers, 'content-type': 'application/json' },
        })
      const request = { action: 'preview', jobId: 'worker-e2e-denied', ciphertextSHA256: entry.ciphertextSHA256 }
      assert.equal((await post(request, { origin: origin.origin })).status, 401)
      assert.equal((await post(request, { authorization: auth, origin: 'https://other.invalid' })).status, 403)
      assert.equal((await post({ ...request, ciphertextSHA256: '0'.repeat(64) })).status, 409)
      assert.equal((await post({ ...request, destination: '/not-an-enrolled-destination' })).status, 400)
      const endpoint = '/rescue-stage'
      await page.locator('summary::-p-text(Stage a recovery copy)').click()
      const [preview] = await Promise.all([
        page.waitForResponse(response => response.url().endsWith(endpoint)),
        page.locator('button::-p-text(Review recovery staging)').click(),
      ])
      assert.equal(preview.status(), 200)
      const review = await preview.json()
      assert.equal(review.ciphertextSHA256, entry.ciphertextSHA256)
      assert.equal(review.destinationId, 'local-enrolled-recovery')
      assert.equal((await post({ action: 'approve', jobId: review.jobId, ciphertextSHA256: review.ciphertextSHA256,
        reviewSha256: '0'.repeat(64) })).status, 409)
      const [approval] = await Promise.all([
        page.waitForResponse(response => response.url().endsWith(endpoint)),
        page.locator('button::-p-text(Approve and stage this backup)').click(),
      ])
      assert.equal(approval.status(), 200)
      const staged = await approval.json()
      assert.equal(staged.state, 'prepared')
      assert.deepEqual(staged.review, review)
      await page.reload()
      await page.locator('summary::-p-text(Stage a recovery copy)').click()
      await page.locator('button::-p-text(Check staging status)').click()
      await page.waitForFunction(() => document.body.innerText.includes('Recovery copy staged. Staging did not start any services.'))
      assert.equal((await post({ action: 'approve', jobId: review.jobId, ciphertextSHA256: review.ciphertextSHA256,
        reviewSha256: review.reviewSha256 })).status, 409)
      if (process.env.PABU_TEST_WORKER_CAPTURE) {
        await page.evaluate(() => [...document.querySelectorAll('summary')].find(el =>
          el.textContent?.includes('Stage a recovery copy'))?.scrollIntoView({ block: 'center' }))
        await page.screenshot({ path: process.env.PABU_TEST_WORKER_CAPTURE, type: 'webp', quality: 90 })
      }
      if (process.env.PABU_TEST_RECEIPT_KEY) {
        const postEvidence = (suffix, body) => fetch(new URL(`/api/v1/staged-archives/${config.stageId}/${suffix}`, origin), {
          method: 'POST', signal: AbortSignal.timeout(10_000), body: JSON.stringify(body),
          headers: { authorization: auth, origin: origin.origin, 'content-type': 'application/json' },
        })
        const body = { ciphertextSHA256: review.ciphertextSHA256, stageJobId: review.jobId, stageReviewSha256: review.reviewSha256 }
        assert.equal((await postEvidence('recovery-challenge', { ...body, stageJobId: 'not-a-prepared-job' })).status, 409)
        const temp = await mkdtemp(join(tmpdir(), 'pabu-worker-evidence-'))
        const cdp = await page.createCDPSession()
        try {
          await cdp.send('Page.setDownloadBehavior', { behavior: 'allow', downloadPath: temp })
          await page.locator('summary::-p-text(Verify isolated services for this job)').click()
          const [issued] = await Promise.all([
            page.waitForResponse(response => response.url().endsWith('/recovery-challenge')),
            page.locator('button[aria-label="Download challenge for this staging job"]').click(),
          ])
          assert.equal(issued.status(), 201)
          const challenge = await issued.json()
          assert.equal(challenge.stageJobId, review.jobId)
          assert.equal(challenge.stageReviewSha256, review.reviewSha256)
          assert.equal((await postEvidence('recovery-challenge', { ciphertextSHA256: review.ciphertextSHA256 })).status, 409)
          const resumed = await postEvidence('recovery-challenge', body)
          assert.equal(resumed.status, 200)
          assert.deepEqual(await resumed.json(), challenge)
          const key = await readFile(process.env.PABU_TEST_RECEIPT_KEY)
          const signFixture = (c, prefix) => {
            const receipt = { challenge: c, profile: c.profile ?? 'pabu-isolated-https-gerbil-newt-crowdsec-v1',
              completedAt: c.issuedAt, signature: '' }
            receipt.signature = sign(null, Buffer.from(prefix + JSON.stringify(receipt)), key).toString('hex')
            return receipt
          }
          const { stageJobId, stageReviewSha256, ...legacy } = challenge
          const v1 = signFixture(legacy, 'pabu:isolated-rescue-receipt:v1\0')
          assert.equal((await postEvidence('recovery-receipt', v1)).status, 409)
          const swapped = signFixture({ ...challenge, stageJobId: 'not-this-job' }, 'pabu:isolated-rescue-stage-receipt:v2\0')
          assert.equal((await postEvidence('recovery-receipt', swapped)).status, 409)
          const bound = signFixture(challenge, 'pabu:isolated-rescue-stage-receipt:v2\0')
          const file = join(temp, 'job-receipt.json')
          await writeFile(file, JSON.stringify({ receipt: bound }), { mode: 0o600 })
          const input = await page.waitForSelector(`#recovery-receipt-${config.stageId}-${review.jobId}`)
          await input.uploadFile(file)
          await page.locator('button::-p-text(Record this job’s rehearsal receipt)').click()
          await page.waitForFunction(() => document.body.innerText.includes('Signed isolated service checks verified for this job'))
          assert.equal((await postEvidence('recovery-receipt', bound)).status, 409)
          const history = (await (await client('GET')).json()).history
          assert.equal(history.find(item => item.stageId === config.stageId)?.recoveryVerifiedStageJob, review.jobId)
          // The browser fixture signs a test receipt; actual isolated services are tested separately in Docker CI.
          if (process.env.PABU_TEST_JOB_RECEIPT_CAPTURE) {
            await page.evaluate(() => [...document.querySelectorAll('summary')].find(el =>
              el.textContent?.includes('Verify isolated services for this job'))?.scrollIntoView({ block: 'center' }))
            await page.screenshot({ path: process.env.PABU_TEST_JOB_RECEIPT_CAPTURE, type: 'webp', quality: 90 })
          }
          console.log('PASS: the real UI/controller recorded the scoped signed test receipt and refused generic or swapped proof')
          if (process.env.PABU_TEST_MIGRATION_REFERENCE === '1') {
            const inventory = async (path, method, input, expected = 200) => {
              const response = await fetch(new URL('/api/v1/' + path, origin), {
                method, signal: AbortSignal.timeout(10000), body: input === undefined ? undefined : JSON.stringify(input),
                headers: { authorization: auth, origin: origin.origin, 'content-type': 'application/json' },
              })
              assert.equal(response.status, expected)
              return response.json()
            }
            const host = n => ({ name: n === 1 ? 'Isolated source' : 'Isolated destination', role: n === 1 ? 'source' : 'destination',
              ip: n === 1 ? '8.8.8.8' : '9.9.9.9', sshPort: 22, sshUser: 'pabu', credentialRef: '',
              hostKeyFingerprint: 'SHA256:' + Buffer.alloc(32, n).toString('base64').replace(/=+$/, '') })
            const source = await inventory('hosts', 'POST', host(1), 201)
            const destination = await inventory('hosts', 'POST', host(2), 201)
            const record = await inventory('domains', 'POST', { name: 'isolated-migration.example.test', provider: 'manual',
              zoneId: '', hostId: source.id, recordType: 'A', expectedIp: '8.8.8.8' }, 201)
            await inventory('rehearsal-draft', 'PUT', { expectedRevision: 0, sourceId: source.id, destinationId: destination.id,
              domainIds: [record.id], destinationIpv4: '8.8.4.4' })
            await page.goto(new URL('/#rehearsal', origin).href)
            await page.locator('button::-p-text(Find a signed staging job)').click()
            const [journal] = await Promise.all([
              page.waitForResponse(response => response.url().endsWith('/recovery-reference') && response.request().method() === 'POST'),
              page.locator('button::-p-text(Attach this recovery reference)').click(),
            ])
            assert.equal(journal.status(), 204)
            await page.reload()
            await page.waitForFunction(() => document.body.innerText.includes('Saved with this revision as a historical reference'))
            const { draft } = await inventory('rehearsal-draft', 'GET')
            assert.equal(draft.recoveryReference.stageJobId, review.jobId)
            assert.equal(draft.recoveryReference.stageReviewSha256, review.reviewSha256)
            assert.equal(draft.recoveryReference.ciphertextSha256, review.ciphertextSHA256)
            assert.ok(draft.blockers.includes('cutover_not_available'))
            assert.ok(draft.blockers.includes('verified_restore_required'))
            if (process.env.PABU_TEST_MIGRATION_CAPTURE) {
              await page.evaluate(() => [...document.querySelectorAll('h3')].find(el =>
                el.textContent === 'Isolated recovery reference')?.scrollIntoView({ block: 'start' }))
              await page.screenshot({ path: process.env.PABU_TEST_MIGRATION_CAPTURE, type: 'webp', quality: 90 })
            }
            console.log('PASS: migration draft retained the exact signed isolated job after reload and kept cutover blocked')
          }

        } finally {
          await cdp.detach()
          await rm(temp, { recursive: true, force: true })
        }
      }
      console.log('PASS: browser review, authorized staging and reconnect used the real private worker; replay refused')
    }
    if (process.env.PABU_TEST_OFFLINE_RESCUE === '1') {
      const name = `${config.stageId}.age`
      const recovery = sealed.history.find(entry => entry.stageId === config.stageId)
      assert.equal(recovery.offlineRescueAvailable, true)
      assert.equal(recovery.encryptedExportAvailable, undefined, 'offline planning does not require browser exports')
      const detail = `[aria-label="Offline Quick Rescue for ${name}"]`
      await page.locator(`${detail} > summary`).click()
      const rendered = await page.$eval(`${detail} code`, el => el.textContent)
      assert.match(rendered, /archive prepare-rescue --dry-run/)
      assert.ok(rendered.includes(sealed.attempt.ciphertextSHA256) && rendered.includes(`./${name}`))
      const temp = await mkdtemp(join(tmpdir(), 'rescue-ui-'))
      try {
        const body = execFileSync(process.env.PABU_TEST_RESCUE_BINARY, ['archive', 'prepare-rescue', '--dry-run',
          '--archive', join(process.env.PABU_TEST_RESCUE_VAULT, name), '--identity-file', process.env.PABU_TEST_RESCUE_IDENTITY,
          '--expected-sha256', sealed.attempt.ciphertextSHA256, '--destination', join(temp, 'restore')])
        const fields = JSON.parse(body)
        assert.equal(fields.destinationPrepared, false)
        assert.deepEqual(await readdir(temp), [])
        const good = join(temp, 'good.json')
        const wrong = join(temp, 'wrong.json')
        await writeFile(good, body)
        await writeFile(wrong, JSON.stringify({ ...fields, ciphertextSHA256: '0'.repeat(64) }))
        const network = []
        page.on('request', request => network.push(request.url()))
        const input = await page.$(`${detail} input`)
        assert.ok(input)
        await input.uploadFile(wrong)
        await page.waitForFunction(() => document.body.innerText.includes('not a matching Quick Rescue dry-run report'))
        await input.uploadFile(good)
        await page.waitForFunction(() => document.body.innerText.includes('It is unsigned and does not verify a restore'))
        await page.locator('summary::-p-text(Prepare the offline destination)').click()
        const prepared = join(temp, 'prepared.json')
        const destination = join(temp, 'restore')
        const inputArgs = ['--archive', join(process.env.PABU_TEST_RESCUE_VAULT, name),
          '--identity-file', process.env.PABU_TEST_RESCUE_IDENTITY,
          '--expected-sha256', sealed.attempt.ciphertextSHA256, '--destination', destination]
        const report = execFileSync(process.env.PABU_TEST_RESCUE_BINARY, ['archive', 'prepare-rescue', '--json', ...inputArgs])
        const outcome = JSON.parse(report)
        assert.deepEqual(outcome, { ...fields, dryRun: false, destinationAbsent: false, destinationPrepared: true })
        assert.ok(!report.includes(destination) && !report.includes('config.yml'))
        assert.ok((await readdir(destination)).includes('config'))
        assert.throws(() => execFileSync(process.env.PABU_TEST_RESCUE_BINARY,
          ['archive', 'prepare-rescue', '--json', ...inputArgs], { stdio: ['ignore', 'pipe', 'pipe'] }),
        err => err.status !== 0 && err.stdout.length === 0, 'occupied destination must not emit success JSON')
        await writeFile(prepared, report, { mode: 0o600 })
        const preparationInput = await page.$(`#offline-rescue-prepared-${config.stageId}`)
        assert.ok(preparationInput)
        await preparationInput.uploadFile(good)
        await page.waitForFunction(() => document.body.innerText.includes('not a matching preparation report'))
        await preparationInput.uploadFile(prepared)
        await page.waitForFunction(() => document.body.innerText.includes('matching bundle was staged'))
        assert.ok(!((await (await client('GET')).json()).history.find(entry => entry.stageId === config.stageId)?.recoveryVerifiedAt),
          'an unsigned staging report must not become recovery evidence')
        await page.$eval(`#offline-rescue-prepared-${config.stageId}`, el => el.scrollIntoView({ block: 'center' }))
        assert.deepEqual(network, [], 'report validation must not make requests')
        if (process.env.PABU_TEST_OFFLINE_CAPTURE) {
          await page.screenshot({ path: process.env.PABU_TEST_OFFLINE_CAPTURE, type: 'webp', quality: 90 })
        }
        console.log('PASS: real offline preview and prepared reports remain distinct and local')
      } finally {
        await rm(temp, { recursive: true, force: true })
      }
    } else if (!bundle) {
      assert.ok(sealed.history.every(entry => entry.offlineRescueAvailable !== true))
    }
    if (process.env.PABU_TEST_ENCRYPTED_DOWNLOAD_DIR) {
      const name = `${config.stageId}.age`
      const downloadDir = process.env.PABU_TEST_ENCRYPTED_DOWNLOAD_DIR
      assert.deepEqual(await readdir(downloadDir), [], 'use a new private browser download directory')
      const cdp = await page.createCDPSession()
      try {
        await cdp.send('Page.setDownloadBehavior', { behavior: 'allow', downloadPath: downloadDir })
        await page.locator(`button[aria-label="Download encrypted copy of ${name}"]`).click()
        await page.waitForFunction(() => document.body.innerText.includes('Fingerprint matched. Encrypted copy sent to browser downloads.'))
        let data
        for (let i = 0; i < 60 && !data; i++) {
          data = await readFile(join(downloadDir, name)).catch(error => {
            if (error.code !== 'ENOENT') throw error
          })
          if (!data) await new Promise(resolve => setTimeout(resolve, 100))
        }
        assert.ok(data, 'Chromium saved the encrypted file')
        assert.equal(createHash('sha256').update(data).digest('hex'), sealed.attempt.ciphertextSHA256)
        if (process.env.PABU_TEST_ENCRYPTED_DOWNLOAD_CAPTURE) {
          await page.evaluate(() => [...document.querySelectorAll('[role="status"]')].find(el =>
            el.textContent?.includes('Fingerprint matched. Encrypted copy'))?.scrollIntoView({ block: 'center' }))
          await page.screenshot({ path: process.env.PABU_TEST_ENCRYPTED_DOWNLOAD_CAPTURE, type: 'webp', quality: 90 })
        }
      } finally {
        await cdp.detach()
      }
    }
    if (process.env.PABU_TEST_RETENTION === '1') {
      await page.waitForFunction(() => document.body.innerText.includes('Retention preview:') && document.body.innerText.includes('Kept: recent backup'))
      const preview = await (await client('GET')).json()
      assert.equal(preview.retentionKeep, 1)
      assert.equal(preview.history.find(entry => entry.stageId === config.stageId)?.retention, 'recent')
    }
    if (process.env.PABU_TEST_PROTECTION === '1') {
      const protect = 'Protect ' + config.stageId + '.age'
      const unprotect = 'Remove protection for ' + config.stageId + '.age'
      await page.locator(`button[aria-label="${protect}"]`).click()
      await page.waitForSelector(`button[aria-label="${unprotect}"]`)
      await page.locator(`button[aria-label="${unprotect}"]`).click()
      await page.waitForSelector(`button[aria-label="${protect}"]`)
      await page.locator(`button[aria-label="${protect}"]`).click()
      await page.waitForSelector(`button[aria-label="${unprotect}"]`)
      const protectedStatus = await (await client('GET')).json()
      assert.equal(protectedStatus.history.find(entry => entry.stageId === config.stageId)?.protected, true)
    }
    if (process.env.PABU_TEST_CHECK_COPY === '1') {
      await page.locator(`button[aria-label="Check stored copy of ${config.stageId}.age"]`).click()
      await page.waitForFunction(() => document.body.innerText.includes('Encrypted bytes match. Restore not tested.'))
    }
    if (process.env.PABU_TEST_RECEIPT_KEY && process.env.PABU_TEST_RESCUE_WORKER !== '1') {
      const post = (suffix, body) => fetch(new URL(`/api/v1/staged-archives/${config.stageId}/${suffix}`, origin), {
        method: 'POST', signal: AbortSignal.timeout(8000), body: JSON.stringify(body),
        headers: { authorization: auth, origin: origin.origin, 'content-type': 'application/json' },
      })
      const temp = await mkdtemp(join(tmpdir(), 'pabu-receipt-ui-'))
      const cdp = await page.createCDPSession()
      let receipt
      try {
        await cdp.send('Page.setDownloadBehavior', { behavior: 'allow', downloadPath: temp })
        await page.locator('summary::-p-text(Recovery evidence)').click()
        const [challengeResponse] = await Promise.all([
          page.waitForResponse(response => response.url().endsWith('/recovery-challenge') && response.request().method() === 'POST'),
          page.locator(`button[aria-label="Download recovery challenge for ${config.stageId}.age"]`).click(),
        ])
        assert.equal(challengeResponse.status(), 201)
        const challenge = await challengeResponse.json()
        const filename = join(temp, config.stageId + '-recovery-challenge.json')
        let downloaded
        for (let attempt = 0; attempt < 30 && downloaded === undefined; attempt++) {
          downloaded = await readFile(filename, 'utf8').catch(err => {
            if (err.code !== 'ENOENT') throw err
          })
          if (downloaded === undefined) await new Promise(resolve => setTimeout(resolve, 100))
        }
        assert.deepEqual(JSON.parse(downloaded), challenge)
        await page.reload()
        await page.locator('summary::-p-text(Recovery evidence)').click()
        const [resumed] = await Promise.all([
          page.waitForResponse(response => response.url().endsWith('/recovery-challenge') && response.request().method() === 'POST'),
          page.locator(`button[aria-label="Download recovery challenge for ${config.stageId}.age"]`).click(),
        ])
        assert.equal(resumed.status(), 200)
        assert.deepEqual(await resumed.json(), challenge)
        await page.waitForFunction(() => document.body.innerText.includes('original expiry'))
        if (process.env.PABU_TEST_RESUMED_CHALLENGE_CAPTURE) {
          await page.evaluate(() => [...document.querySelectorAll('summary')].find(el =>
            el.textContent?.includes('Recovery evidence'))?.scrollIntoView({ block: 'start' }))
          await page.screenshot({ path: process.env.PABU_TEST_RESUMED_CHALLENGE_CAPTURE, type: 'webp', quality: 90 })
        }
        receipt = { challenge, profile: challenge.profile ?? 'pabu-isolated-https-gerbil-newt-crowdsec-v1', completedAt: challenge.issuedAt, signature: '' }
        const key = await readFile(process.env.PABU_TEST_RECEIPT_KEY)
        receipt.signature = sign(null, Buffer.from('pabu:isolated-rescue-receipt:v1\0' + JSON.stringify(receipt)), key).toString('hex')
        const file = join(temp, 'rehearsal-report.json')
        await writeFile(file, JSON.stringify({ receipt }), { mode: 0o600 })
        const input = await page.waitForSelector(`#recovery-receipt-${config.stageId}`)
        await input.uploadFile(file)
        assert.equal((await (await client('GET')).json()).history[0].recoveryVerifiedAt, undefined)
        const [receiptResponse] = await Promise.all([
          page.waitForResponse(response => response.url().endsWith('/recovery-receipt') && response.request().method() === 'POST'),
          page.locator('button::-p-text(Record rehearsal receipt)').click(),
        ])
        assert.equal(receiptResponse.status(), 200)
        await page.waitForFunction(() => document.body.innerText.includes('receipt recorded'))
      } finally {
        await cdp.detach()
        await rm(temp, { recursive: true, force: true })
      }
      assert.equal((await post('recovery-receipt', receipt)).status, 409)
      await page.reload()
      await page.waitForFunction(() => document.body.innerText.includes('Isolated rehearsal verified on') &&
        document.body.innerText.includes('not a current vault or cutover check'))
      assert.ok((await (await client('GET')).json()).history.find(entry => entry.stageId === config.stageId).recoveryVerifiedAt)
      if (process.env.PABU_TEST_TRANSPORT_ONLY === '1') {
        assert.equal(receipt.profile, 'pabu-isolated-https-gerbil-newt-no-crowdsec-v1')
        await page.waitForFunction(() => document.body.innerText.includes('Verified profile: HTTPS, Gerbil and Newt, without CrowdSec'))
        if (process.env.PABU_TEST_TRANSPORT_CAPTURE) {
          await page.evaluate(() => [...document.querySelectorAll('li')].find(el =>
            el.textContent?.includes('Verified profile: HTTPS, Gerbil and Newt, without CrowdSec'))?.scrollIntoView({ block: 'center' }))
          await page.screenshot({ path: process.env.PABU_TEST_TRANSPORT_CAPTURE, type: 'webp', quality: 90 })
        }
      }
      console.log('PASS: the live controller made a stored receipt visible, separately from cutover readiness')
    }
    if (process.env.PABU_TEST_RETENTION_REVIEW === '1') {
      const [preview] = await Promise.all([
        page.waitForResponse(response => response.url().endsWith('/retention-plan') && response.request().method() === 'POST'),
        page.locator('button::-p-text(Check retention plan)').click(),
      ])
      assert.equal(preview.status(), 200)
      const plan = await preview.json()
      assert.equal(plan.status, 'reviewable')
      assert.equal(plan.anchorStageId, config.stageId)
      assert.equal(plan.candidate.stageId, 'older-copy')
      await page.waitForFunction(() => document.body.innerText.includes('Older copy: older-copy.age') &&
        document.body.innerText.includes('No files were moved or deleted.'))
      console.log('PASS: authentic scoped rehearsal and confirmed vault copies produced a read-only retention review')
      if (process.env.PABU_TEST_QUARANTINE === '1') {
        await page.locator('button::-p-text(Review: move to quarantine)').click()
        assert.equal((await (await client('GET')).json()).history.find(entry => entry.stageId === 'older-copy').quarantined, undefined)
        const [move] = await Promise.all([
          page.waitForResponse(response => response.url().endsWith('/older-copy/quarantine') && response.request().method() === 'POST'),
          page.locator('button::-p-text(Move to quarantine)').click(),
        ])
        assert.equal(move.status(), 200)
        await page.waitForFunction(() => document.body.innerText.includes('In quarantine'))
        await page.reload()
        await page.waitForFunction(() => document.body.innerText.includes('In quarantine'))
        const [inspection] = await Promise.all([
          page.waitForResponse(response => response.url().endsWith('/older-copy/quarantine-review') && response.request().method() === 'POST'),
          page.locator('button[aria-label="Review quarantine for older-copy.age"]').click(),
        ])
        assert.equal(inspection.status(), 200)
        const hold = await inspection.json()
        assert.equal(hold.reason, 'quarantine-too-recent')
        assert.equal(hold.canDelete, false)
        assert.ok(hold.bytes > 0 && hold.movedAt)
        await page.waitForFunction(() => document.body.innerText.includes('Keep this copy in quarantine for at least 24 hours'))
        if (process.env.PABU_TEST_QUARANTINE_REVIEW_CAPTURE) {
          await page.evaluate(() => document.querySelector('[aria-label="Quarantine review result"]')?.scrollIntoView({ block: 'center' }))
          await page.screenshot({ path: process.env.PABU_TEST_QUARANTINE_REVIEW_CAPTURE, type: 'webp', quality: 90 })
        }
        await page.locator('button::-p-text(Review: return to vault)').click()
        const [back] = await Promise.all([
          page.waitForResponse(response => response.url().endsWith('/older-copy/return-from-quarantine') && response.request().method() === 'POST'),
          page.locator('button::-p-text(Return to vault)').click(),
        ])
        assert.equal(back.status(), 200)
        await page.waitForFunction(() => document.body.innerText.includes('older-copy.age') && !document.body.innerText.includes('In quarantine'))
        console.log('PASS: older backup moved to quarantine, remained visible after reload, and returned without deletion')
      }

    }
    assert.equal(await page.$eval('html', element => element.scrollWidth <= element.clientWidth), true)
    assert.equal((await client('POST')).status, 409)
    assert.deepEqual(external, [])
    assert.deepEqual(pageErrors, [])
    console.log('PASS: phone review and archive creation used the real authenticated Go controller')
  } finally {
    await browser.close()
  }
}
