import assert from 'node:assert/strict'
import { mkdir, readFile } from 'node:fs/promises'
import puppeteer from 'puppeteer-core'
import { join } from 'node:path'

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
  assert.equal(draft.records.length, 2)
  assert.ok(draft.blockers.includes('destination_address_family_missing'))
  console.log('PASS: Go-backed rehearsal draft persists across controller recreation')
} else {
  const fingerprint = value => 'SHA256:' + Buffer.alloc(32, value).toString('base64').replace(/=+$/, '')
  const base = { sshPort: 22, sshUser: 'pabu', credentialRef: '' }
  const src = await request('hosts', 201, { ...base, name: 'Rehearsal source', role: 'source', ip: '8.8.4.4', hostKeyFingerprint: fingerprint(141) })
  const dst = await request('hosts', 201, { ...base, name: 'Rehearsal destination', role: 'destination', ip: '208.67.222.222', hostKeyFingerprint: fingerprint(142) })
  const record = { name: 'rehearsal-ci.example.net', provider: 'manual', zoneId: '', hostId: src.id }
  await request('domains', 201, { ...record, recordType: 'A', expectedIp: src.ip })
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
    const boxes = await page.$$('form input[type="checkbox"]')
    assert.equal(boxes.length, 2)
    await boxes[0].focus()
    await page.keyboard.press('Space')
    await boxes[1].focus()
    await page.keyboard.press('Space')
    await page.waitForSelector('form button[type=submit]:enabled')
    await page.focus('form button[type=submit]')
    await page.keyboard.press('Enter')
    await page.waitForFunction(() => document.activeElement?.textContent === 'Saved draft')
    const { draft } = await request('rehearsal-draft', 200)
    assert.equal(draft.revision, 1)
    assert.deepEqual(draft.records.map(r => [r.recordType, r.destinationIp ?? null]), [['A', dst.ip], ['AAAA', null]])
    assert.ok(draft.blockers.includes('cutover_not_available'))
    assert.ok(draft.blockers.includes('destination_address_family_missing'))
    assert.equal(await page.$eval('html', el => el.scrollWidth <= el.clientWidth), true)
    await page.reload()
    await page.waitForFunction(() => document.body.innerText.includes('Revision 1'))
    await capture(page, '03-rehearsal-draft-mobile')
    await page.setViewport({ width: 1440, height: 1100 })
    await page.emulateMediaFeatures([{ name: 'prefers-reduced-motion', value: 'reduce' }, { name: 'prefers-color-scheme', value: 'dark' }])
    await page.reload()
    await page.waitForFunction(() => document.documentElement.classList.contains('dark') && document.body.innerText.includes('Revision 1'))
    await capture(page, '04-rehearsal-draft-desktop-dark')
    assert.deepEqual(errors, [])
    assert.deepEqual(external, [])
    console.log('PASS: keyboard selection on phone, Go draft save, explicit IPv6 blocker, no inferred cutover, reload')
  } finally {
    await browser.close()
  }
}
