import assert from 'node:assert/strict'
import { chmod, readFile, rename, writeFile } from 'node:fs/promises'
import puppeteer from 'puppeteer-core'
import { signIn } from './sign-in.mjs'

const origin = new URL(process.env.PABU_TEST_ORIGIN ?? '')
assert.equal(origin.protocol, 'http:')
assert.equal(origin.hostname, '127.0.0.1', 'use only a disposable localhost controller')
const snapshot = process.env.PABU_TEST_OBSERVATION_FIXTURE
assert.ok(snapshot, 'provide a disposable test snapshot path, never an operator observation')
const token = (await readFile(process.env.PABU_TEST_OPERATOR_FILE, 'utf8')).trim()
const route = new URL('/api/v1/service-release-observations', origin)
const auth = 'Basic ' + Buffer.from('operator:' + token).toString('base64')
const browser = await puppeteer.launch({
  executablePath: process.env.CHROME_EXECUTABLE, pipe: true,
  args: process.env.CHROME_NO_SANDBOX === '1' ? ['--no-sandbox'] : [],
})
try {
  assert.equal((await fetch(route)).status, 401)
  const page = await browser.newPage()
  await signIn(page, origin, token)
  await page.setViewport({ width: 390, height: 844, isMobile: true, hasTouch: true })
  await page.goto(new URL('/#updates', origin).href)
  await page.waitForFunction(() => document.body.innerText.includes('Waiting for the first host observation'))
  const refresh = () => page.locator('button::-p-text(Refresh observed services)').click()
  const report = {
    schema: 1, observedAt: new Date().toISOString(), services: [
      { name: 'lab-pangolin', component: 'Pangolin', configuredTag: '1.28.2', stableTag: '1.28.3', status: 'update_available',
        localPinState: 'matched', localPinDigest: 'sha256:' + 'a'.repeat(64) },
      { name: 'lab-traefik', component: 'Traefik', configuredTag: '3.8.2', status: 'release_unavailable', localPinState: 'not_pinned' },
    ],
  }
  async function publish(input) {
    await writeFile(snapshot + '.pending', JSON.stringify(input), { mode: 0o600, flag: 'wx' })
    await rename(snapshot + '.pending', snapshot)
  }
  await publish(report)
  await refresh()
  await page.waitForFunction(() => document.body.innerText.includes('Configured tag: 1.28.2') &&
    document.body.innerText.includes('Official release unavailable') &&
    document.body.innerText.includes('Configured digest matches local image metadata') &&
    document.body.innerText.includes('Only a tag was configured'))
  assert.equal(await page.$eval('html', element => element.scrollWidth <= element.clientWidth), true)
  await page.evaluate(() => document.getElementById('service-release-observations')?.scrollIntoView({ block: 'center' }))
  if (process.env.PABU_OBSERVATIONS_CAPTURE) {
    await page.locator('summary::-p-text(Locally observed digest)').click()
    await page.screenshot({ path: process.env.PABU_OBSERVATIONS_CAPTURE, type: 'webp', quality: 90 })
  }
  await publish({ ...report, observedAt: new Date(Date.now() - 3 * 60 * 60 * 1000).toISOString() })
  await refresh()
  await page.waitForFunction(() => document.body.innerText.includes('Observation expired') &&
    !document.body.innerText.includes('Configured tag: 1.28.2'))
  await chmod(snapshot, 0o644)
  const bad = await fetch(route, { headers: { authorization: auth } })
  assert.deepEqual(await bad.json(), { state: 'unavailable' })
  await refresh()
  await page.waitForFunction(() => document.body.innerText.includes('Host observations are unavailable'))
  console.log('PASS: real localhost controller and Chromium distinguished missing, fresh, expired, and rejected host snapshots')
} finally {
  await browser.close()
}
