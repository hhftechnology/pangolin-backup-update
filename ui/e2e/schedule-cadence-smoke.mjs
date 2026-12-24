import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import puppeteer from 'puppeteer-core'
import { signIn } from './sign-in.mjs'

const origin = new URL(process.env.PABU_TEST_ORIGIN ?? '')
assert.equal(origin.protocol, 'http:')
assert.equal(origin.hostname, '127.0.0.1', 'use only an isolated localhost controller')
const token = (await readFile(process.env.PABU_TEST_OPERATOR_FILE, 'utf8')).trim()
const auth = 'Basic ' + Buffer.from('operator:' + token).toString('base64')
const fetchAPI = (route, options) => fetch(new URL(route, origin), {
  ...options, headers: { authorization: auth, origin: origin.origin, 'content-type': 'application/json' },
  signal: AbortSignal.timeout(8000),
})
const initialResponse = await fetchAPI('/api/v1/backup-schedule')
assert.equal(initialResponse.status, 200)
const initial = await initialResponse.json()
assert.equal(initial.canEdit, true)
const browser = await puppeteer.launch({
  executablePath: process.env.CHROME_EXECUTABLE, pipe: true,
  args: process.env.CHROME_NO_SANDBOX === '1' ? ['--no-sandbox'] : [],
})
try {
  const page = await browser.newPage()
  await signIn(page, origin, token)
  await page.setViewport({ width: 390, height: 844, isMobile: true, hasTouch: true })
  await page.goto(new URL('/#backups', origin).href)
  if (process.env.PABU_CADENCE_RESTART !== '1') {
    const malformed = await fetchAPI('/api/v1/backup-schedule/cadence', {
      method: 'PUT', body: JSON.stringify({ revision: initial.pause.revision, atLocal: '07:15',
        timezone: 'Local', weekdays: ['Monday'] }),
    })
    assert.equal(malformed.status, 400)
    await page.locator('button::-p-text(Edit backup cadence)').click()
    // Replace the controlled input values as a user would. A DOM-only clear
    // can be undone by React before the next keypress.
    for (const [selector, value] of [['#backup-cadence-time', '06:42'], ['#backup-cadence-zone', 'Asia/Kolkata']]) {
      await page.focus(selector)
      await page.keyboard.down('Control')
      await page.keyboard.press('a')
      await page.keyboard.up('Control')
      await page.keyboard.type(value)
    }
    await page.locator('::-p-aria([name="Friday"][role="checkbox"])').click()
    const [response] = await Promise.all([
      page.waitForResponse(reply => reply.url().endsWith('/backup-schedule/cadence') && reply.request().method() === 'PUT'),
      page.locator('button::-p-text(Save backup cadence)').click(),
    ])
    assert.equal(response.status(), 200)
    const saved = await response.json()
    assert.deepEqual([saved.atLocal, saved.timezone, saved.weekdays], ['06:42', 'Asia/Kolkata', ['Monday', 'Friday']])
    const stale = await fetchAPI('/api/v1/backup-schedule/cadence', {
      method: 'PUT', body: JSON.stringify({ revision: initial.pause.revision, atLocal: '07:15',
        timezone: 'UTC', weekdays: ['Sunday'] }),
    })
    assert.equal(stale.status, 412)
  }
  await page.waitForFunction(() => document.body.innerText.includes('Weekly on Monday, Friday at 06:42 Asia/Kolkata'))
  const { atLocal, timezone, weekdays, latest } = await (await fetchAPI('/api/v1/backup-schedule')).json()
  assert.equal(atLocal, '06:42')
  assert.equal(timezone, 'Asia/Kolkata')
  assert.deepEqual(weekdays, ['Monday', 'Friday'])
  assert.equal(latest, undefined)
  assert.equal(await page.$eval('html', element => element.scrollWidth <= element.clientWidth), true)
  await page.evaluate(() => document.getElementById('backup-schedule-heading')?.scrollIntoView({ block: 'center' }))
  if (process.env.PABU_CADENCE_CAPTURE) await page.screenshot({ path: process.env.PABU_CADENCE_CAPTURE, type: 'webp', quality: 90 })
  console.log('PASS: schedule cadence saved and read from real controller with no backfill')
} finally {
  await browser.close()
}
