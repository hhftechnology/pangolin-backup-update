import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import puppeteer from 'puppeteer-core'
import { signIn } from './sign-in.mjs'

const origin = new URL(process.env.PABU_TEST_ORIGIN ?? '')
assert.equal(origin.protocol, 'http:')
assert.equal(origin.hostname, '127.0.0.1', 'use only an isolated localhost controller')
const token = (await readFile(process.env.PABU_TEST_OPERATOR_FILE, 'utf8')).trim()
const auth = 'Basic ' + Buffer.from('operator:' + token).toString('base64')
async function api(endpoint) {
  const response = await fetch(new URL(endpoint, origin), {
    headers: { authorization: auth }, signal: AbortSignal.timeout(4000),
  })
  assert.equal(response.status, 200)
  return response.json()
}
let observed
for (let attempt = 0; attempt < 40; attempt++) {
  const status = await api('/api/v1/staged-archive')
  if (status.history.some(item => item.quarantined)) {
    observed = status
    break
  }
  await new Promise(resolve => setTimeout(resolve, 300))
}
assert.ok(observed)
assert.deepEqual(observed.history.filter(item => item.quarantined).map(item => item.stageId), ['older-copy'])
assert.ok(observed.history.some(item => item.stageId === 'keeper' && item.recoveryVerifiedAt && !item.quarantined))
assert.ok(observed.history.some(item => item.stageId === 'other-older-copy' && !item.quarantined))
const schedule = await api('/api/v1/backup-schedule')
assert.equal(schedule.autoQuarantine, true)
assert.equal(schedule.latest.status, 'sealed')

const browser = await puppeteer.launch({
  executablePath: process.env.CHROME_EXECUTABLE, pipe: true,
  args: process.env.CHROME_NO_SANDBOX === '1' ? ['--no-sandbox'] : [],
})
try {
  const page = await browser.newPage()
  await signIn(page, origin, token)
  await page.setViewport({ width: 560, height: 920 })
  await page.goto(new URL('/#backups', origin).href)
  await page.waitForFunction(() => document.body.innerText.includes('Automatic quarantine on') &&
    document.body.innerText.includes('In quarantine'))
  await page.evaluate(() => [...document.querySelectorAll('li')].find(node => node.textContent.includes('In quarantine'))?.scrollIntoView({ block: 'start' }))
  if (process.env.PABU_AUTOMATIC_RETENTION_CAPTURE) {
    await page.screenshot({ path: process.env.PABU_AUTOMATIC_RETENTION_CAPTURE, type: 'webp', quality: 90 })
  }
  console.log('PASS: scheduled capture moved exactly one older archive and preserved the verified keeper')
} finally {
  await browser.close()
}
