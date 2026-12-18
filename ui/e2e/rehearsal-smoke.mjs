import assert from 'node:assert/strict'
import { mkdir, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises'
import puppeteer from 'puppeteer-core'
import { join } from 'node:path'
import { tmpdir } from 'node:os'

const origin = new URL(process.env.PABU_TEST_ORIGIN ?? '')
assert.equal(origin.protocol, 'http:')
assert.equal(origin.hostname, '127.0.0.1', 'use only an isolated localhost controller')
const token = (await readFile(process.env.PABU_TEST_OPERATOR_FILE, 'utf8')).trim()
const auth = 'Basic ' + Buffer.from('operator:' + token).toString('base64')

async function capture(page, name) {
  const directory = process.env.PABU_SCREENSHOTS_DIR
  if (!directory) return
  await mkdir(directory, { recursive: true })
  await page.evaluate(async () => { await document.fonts.ready })
  await page.screenshot({ path: join(directory, name + '.png'), fullPage: true })
}

async function request(path, expected, body) {
  const response = await fetch(new URL('/api/v1/' + path, origin), {
    method: body === undefined ? 'GET' : 'POST',
    headers: { authorization: auth, origin: origin.origin, 'content-type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
    signal: AbortSignal.timeout(6000),
  })
  assert.equal(response.status, expected, path)
  return response.json()
}

if (process.env.PABU_CHECK_PERSISTED === '1') {
  const { draft } = await request('rehearsal-draft', 200)
  assert.equal(draft.revision, 1)
  assert.equal(draft.stale, false)
  assert.equal(draft.records.length, 1)
  assert.ok(draft.blockers.includes('sibling_address_record_not_selected'))
  console.log('PASS: Go-backed rehearsal draft persists across controller recreation')
} else {
  const fingerprint = value => 'SHA256:' + Buffer.alloc(32, value).toString('base64').replace(/=+$/, '')
  const base = { sshPort: 22, sshUser: 'pabu', credentialRef: '' }
  const src = await request('hosts', 201, { ...base, name: 'Rehearsal source', role: 'source', ip: '8.8.4.4', hostKeyFingerprint: fingerprint(141) })
  const dst = await request('hosts', 201, { ...base, name: 'Rehearsal destination', role: 'destination', ip: '149.112.112.10', hostKeyFingerprint: fingerprint(142) })
  const record = { name: 'rehearsal-ci.example.net', provider: 'manual', zoneId: '', hostId: src.id }
  const aRecord = await request('domains', 201, { ...record, recordType: 'A', expectedIp: src.ip })
  const parityReview = process.env.PABU_TEST_ROUTE_PARITY === '1'
  if (parityReview) {
    for (const name of ['*.fixture.example.net', 'secondary.example.net']) {
      await request('domains', 201, { ...record, name, recordType: 'A', expectedIp: src.ip })
    }
  }
  await request('domains', 201, { ...record, recordType: 'AAAA', expectedIp: '2001:4860:4860::8844' })
  const browser = await puppeteer.launch({
    executablePath: process.env.CHROME_EXECUTABLE, pipe: true,
    args: process.env.CHROME_NO_SANDBOX === '1' ? ['--no-sandbox'] : [],
  })
  try {
    const page = await browser.newPage()
    const external = []
    const errors = []
    page.on('request', req => { if (new URL(req.url()).origin !== origin.origin && !req.url().startsWith('data:')) external.push(req.url()) })
    page.on('pageerror', err => errors.push(err.message))
    await page.authenticate({ username: 'operator', password: token })
    // Stub only this resolver response, so the smoke never sends fixture
    // names to DNS. Inventory, draft revision and persistence remain real.
    await page.evaluateOnNewDocument((id, address) => {
      const fetchOriginal = window.fetch.bind(window)
      window.rehearsalFixtureChecks = 0
      window.fetch = (resource, init) => {
        if (resource === '/api/v1/domains/' + id + '/check' && init?.method === 'POST') {
          window.rehearsalFixtureChecks += 1
          return Promise.resolve(new Response(JSON.stringify({
            status: 'match', expectedIp: address, answers: [address], observedAt: new Date().toISOString(),
          }), { headers: { 'Content-Type': 'application/json' } }))
        }
        return fetchOriginal(resource, init)
      }
    }, aRecord.id, src.ip)
    await page.emulateMediaFeatures([{ name: 'prefers-reduced-motion', value: 'reduce' }])
    await page.setViewport({ width: 1440, height: 1100 })
    await page.goto(new URL('/#overview', origin).href)
    await page.waitForSelector('section[aria-labelledby="workspace-heading"] a[href="#rehearsal"]', { visible: true })
    await capture(page, '01-dashboard-desktop')
    await page.goto(new URL('/#hosts/vps', origin).href)
    await page.waitForFunction(() => document.body.innerText.includes('Rehearsal source'))
    await capture(page, '02-vps-and-dns-setup')
    await page.setViewport({ width: 390, height: 844, isMobile: true, hasTouch: true })
    await page.goto(new URL('/#overview', origin).href)
    await page.waitForSelector('section[aria-labelledby="workspace-heading"] a[href="#rehearsal"]', { visible: true })
    await page.click('section[aria-labelledby="workspace-heading"] a[href="#rehearsal"]')
    await page.waitForSelector('form select', { visible: true })
    await page.select('form select:first-of-type', String(src.id))
    await page.waitForFunction(id => Array.from(document.querySelectorAll('form select')[1]?.options ?? []).some(option => option.value === id), {}, String(dst.id))
    const selects = await page.$$('form select')
    await selects[1].select(String(dst.id))
    const target = 'form[aria-labelledby=rehearsal-selection-title] input[inputmode=decimal]'
    await page.locator(target).fill('208.67.222.222')
    const boxes = await page.$$('form input[type="checkbox"]')
    assert.equal(boxes.length, parityReview ? 3 : 1)
    for (const box of boxes) {
      await box.focus()
      await page.keyboard.press('Space')
    }
    await page.waitForSelector('form button[type=submit]:enabled')
    await page.focus('form button[type=submit]')
    await page.keyboard.press('Enter')
    await page.waitForFunction(() => document.activeElement?.textContent === 'Saved draft')
    assert.ok((await page.$eval('main', el => el.textContent)).includes('Default Pangolin URLs and hostnames stay unchanged'))
    assert.ok((await page.$eval('main', el => el.textContent)).includes('Optional DNS check'))
    const { draft } = await request('rehearsal-draft', 200)
    assert.equal(draft.revision, 1)
    assert.deepEqual(draft.records.map(r => [r.name, r.recordType, r.destinationIp ?? null]).sort(),
      (parityReview ? [record.name, '*.fixture.example.net', 'secondary.example.net'] : [record.name])
        .map(name => [name, 'A', '208.67.222.222']).sort())
    assert.ok(draft.blockers.includes('cutover_not_available'))
    assert.ok(draft.blockers.includes('sibling_address_record_not_selected'))
    const preflight = await page.waitForSelector('::-p-aria(Run host preflight)', { visible: true })
    await preflight.focus()
    await page.keyboard.press('Enter')
    await page.waitForFunction(() => document.body.innerText.includes('This host needs a mounted key'))
    await preflight.dispose()
    await capture(page, '03a-rehearsal-preflight-no-enrollment')
    assert.equal(await page.evaluate(() => window.rehearsalFixtureChecks), 0)
    await page.focus('button[aria-label="Check A record for ' + record.name + '"]')
    await page.keyboard.press('Enter')
    await page.waitForFunction(() => document.body.innerText.includes('Current source IPv4 observed'))
    assert.equal(await page.evaluate(() => window.rehearsalFixtureChecks), 1)
    assert.equal(await page.$eval('html', el => el.scrollWidth <= el.clientWidth), true)
    await page.reload()
    await page.waitForFunction(() => document.body.innerText.includes('Revision 1'))
    await capture(page, '03-rehearsal-draft-mobile')
    if (parityReview) {
      const temp = await mkdtemp(join(tmpdir(), 'pabu-parity-import-'))
      const sent = []
      const track = request => { if (request.url().startsWith(origin.origin + '/api/')) sent.push(request.url()) }
      page.on('request', track)
      try {
        const report = {
          scopeDomain: 'example.net', sourceEndpoint: src.ip + ':443', destinationEndpoint: '208.67.222.222:443',
          rosterSha256: 'd'.repeat(64), completedAt: new Date().toISOString(), canCutOver: false,
          allListedMarkersVerified: false,
          results: [
            { hostname: record.name, path: '/fixture-marker', source: 'verified', destination: 'verified' },
            { hostname: 'one.fixture.example.net', path: '/fixture-marker', source: 'verified', destination: 'not_verified' },
          ],
        }
        const choose = async (name, data) => {
          const file = join(temp, name + '.json')
          await writeFile(file, JSON.stringify(data), { mode: 0o600 })
          const control = await page.waitForSelector('#route-parity-file')
          await control.uploadFile(file)
          await control.dispose()
        }
        const see = phrase => page.waitForFunction(text =>
          document.querySelector('[aria-label="Route parity report review"]')?.textContent?.includes(text), {}, phrase)
        await choose('wrong-destination', { ...report, destinationEndpoint: '149.112.112.10:443' })
        await see('The report destination IPv4 does not match')
        await choose('expired', { ...report, completedAt: new Date(Date.now() - 3 * 60 * 60 * 1000).toISOString() })
        await see('The report is expired')
        await choose('wrong-port', { ...report, destinationEndpoint: '208.67.222.222:8443' })
        await see('did not check HTTPS port 443')
        await choose('valid-fixture', report)
        await see('Report matches this draft’s endpoints')
        await see('Exact records without a listed marker: secondary.example.net.')
        await see('Wildcard coverage remains unproven: *.fixture.example.net.')
        await see('Destination: Not verified.')
        assert.equal(await page.$eval('html', el => el.scrollWidth <= el.clientWidth), true)
        if (process.env.PABU_TEST_ROUTE_PARITY_CAPTURE) {
          await page.evaluate(() => document.querySelector('[aria-label="Route parity report review"]')?.scrollIntoView({ block: 'center' }))
          await page.screenshot({ path: process.env.PABU_TEST_ROUTE_PARITY_CAPTURE, type: 'webp', quality: 90 })
        }
        await page.focus(target)
        await page.keyboard.press('End')
        await page.keyboard.press('Backspace')
        await page.waitForFunction(() => !document.querySelector('#route-parity-file'))
        assert.deepEqual(sent, [], 'local report import and unsaved edits do not contact the controller')
        console.log('PASS: real authenticated UI compared a test report to the saved draft and flagged mismatches and incomplete coverage without any API request')
      } finally {
        page.off('request', track)
        await rm(temp, { recursive: true, force: true })
      }
    }
    await page.setViewport({ width: 1440, height: 1100 })
    await page.emulateMediaFeatures([{ name: 'prefers-reduced-motion', value: 'reduce' }, { name: 'prefers-color-scheme', value: 'dark' }])
    await page.reload()
    await page.waitForFunction(() => document.documentElement.classList.contains('dark') && document.body.innerText.includes('Revision 1'))
    await capture(page, '04-rehearsal-draft-desktop-dark')
    assert.deepEqual(errors, [])
    assert.deepEqual(external, [])
    console.log('PASS: keyboard selection on phone, Go draft save, unchanged AAAA warning, no inferred cutover, reload')
  } finally {
    await browser.close()
  }
}
