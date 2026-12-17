import assert from 'node:assert/strict'
import { readFile, writeFile } from 'node:fs/promises'
import puppeteer from 'puppeteer-core'

const origin = new URL(process.env.PABU_TEST_ORIGIN ?? '')
assert.equal(origin.protocol, 'http:')
assert.equal(origin.hostname, '127.0.0.1', 'use only a disposable localhost controller')
const fixture = process.env.PABU_TEST_PICKER_FIXTURE
assert.ok(fixture, 'provide a disposable inventory path')
const token = (await readFile(process.env.PABU_TEST_OPERATOR_FILE, 'utf8')).trim()
const sha = digit => digit.repeat(64)
const inventory = [
  { container: 'lab-crowdsec', containerId: sha('1'), imageId: 'sha256:' + sha('a'), state: 'running', configuredImage: 'crowdsecurity/crowdsec:v1.8.2' },
  { container: 'lab-pangolin', containerId: sha('2'), imageId: 'sha256:' + sha('b'), state: 'running', configuredImage: 'fosrl/pangolin:1.28.2' },
  { container: 'lab-gerbil', containerId: sha('3'), imageId: 'sha256:' + sha('c'), state: 'running', configuredImage: 'fosrl/gerbil:1.6.0' },
  { container: 'lab-off', containerId: sha('4'), imageId: 'sha256:' + sha('d'), state: 'exited', configuredImage: 'traefik:3.8.2' },
]
await writeFile(fixture, JSON.stringify({ services: inventory }), { mode: 0o600, flag: 'wx' })
const browser = await puppeteer.launch({
  executablePath: process.env.CHROME_EXECUTABLE, pipe: true,
  args: process.env.CHROME_NO_SANDBOX === '1' ? ['--no-sandbox'] : [],
})
try {
  const page = await browser.newPage()
  await page.authenticate({ username: 'operator', password: token })
  await page.setViewport({ width: 390, height: 844, isMobile: true, hasTouch: true })
  const requests = []
  page.on('request', r => { if (r.url().endsWith('/api/v1/update-plan')) requests.push(r) })
  await page.goto(origin.href)
  const upload = await page.waitForSelector('#preview-inventory-file')
  assert.ok(upload)
  await upload.uploadFile(fixture)
  await upload.dispose()
  await page.locator('button::-p-text(Select services instead)').click()
  const boxes = 'fieldset[disabled] input[type=checkbox], fieldset:not([disabled]) input[type=checkbox]'
  await page.waitForFunction(selector => document.querySelectorAll(selector).length === 4, {}, boxes)
  assert.equal(await page.$$eval(boxes, nodes => nodes[3].disabled), true)
  const first = await page.$('fieldset input[type=checkbox]')
  assert.ok(first)
  await first.focus()
  await page.keyboard.down('Shift')
  await page.keyboard.press('Tab')
  await page.keyboard.up('Shift')
  await page.keyboard.press('Tab')
  assert.equal(await first.evaluate(el => el === document.activeElement && el.matches(':focus-visible')), true)
  await page.keyboard.press('Space')
  await first.dispose()
  assert.equal(requests.length, 0)
  const preview = () => page.locator('button::-p-text(Preview changes)').click()
  await page.locator('#selected-update-target-0').fill('fosrl/pangolin:1.28.3@sha256:' + sha('e'))
  await preview()
  await page.waitForFunction(() => document.body.innerText.includes('same repository for lab-crowdsec'))
  assert.equal(requests.length, 0)
  const target = 'crowdsecurity/crowdsec:v1.8.3@sha256:' + sha('e')
  await page.focus('#selected-update-target-0')
  await page.keyboard.down('Control')
  await page.keyboard.press('KeyA')
  await page.keyboard.up('Control')
  await page.keyboard.type(target)
  async function submit() {
    const [response] = await Promise.all([page.waitForResponse(r => r.url().endsWith('/api/v1/update-plan')), preview()])
    assert.equal(response.status(), 200)
    const result = await response.json()
    assert.equal(result.dryRun, true)
    assert.equal(result.canApply, false)
    assert.match(result.planSha256, /^[a-f0-9]{64}$/)
    return result.changes.map(row => row.container)
  }
  assert.deepEqual(await submit(), ['lab-crowdsec'])
  await page.waitForFunction(() => document.body.innerText.includes('Plan fingerprint'))
  const crowdsecRequest = JSON.parse(await requests[0].fetchPostData())
  assert.deepEqual(crowdsecRequest, { inventory: { services: [inventory[0]] },
    targets: { targets: [{ container: inventory[0].container, expectedImageId: inventory[0].imageId, targetImage: target }] } })
  assert.equal(await page.$eval('html', element => element.scrollWidth <= element.clientWidth), true)
  await page.evaluate(() => document.querySelector('[aria-label="Selective update preview status"]')?.scrollIntoView({ block: 'center' }))
  if (process.env.PABU_PICKER_CAPTURE) await page.screenshot({ path: process.env.PABU_PICKER_CAPTURE, type: 'webp', quality: 90 })
  const toggles = await page.$$('fieldset input[type=checkbox]')
  for (const item of toggles.slice(0, 3)) await item.click()
  await Promise.all(toggles.map(item => item.dispose()))
  await page.locator('#selected-update-target-1').fill('fosrl/pangolin:1.28.3@sha256:' + sha('f'))
  await page.locator('#selected-update-target-2').fill('fosrl/gerbil:1.6.1@sha256:' + sha('6'))
  assert.deepEqual(await submit(), ['lab-pangolin', 'lab-gerbil'])
  await page.waitForFunction(() => document.body.innerText.includes('Plan fingerprint') && document.body.innerText.includes('Dry run only'))
  const pair = JSON.parse(await requests[1].fetchPostData())
  assert.deepEqual(pair.inventory.services, inventory.slice(1, 3))
  assert.deepEqual(pair.targets.targets.map(row => row.container), ['lab-pangolin', 'lab-gerbil'])
  console.log('PASS: real controller previewed CrowdSec-only and Pangolin + Gerbil without changing or sending other services')
} finally {
  await browser.close()
}
