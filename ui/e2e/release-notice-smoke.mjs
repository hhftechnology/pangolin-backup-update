import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import puppeteer from 'puppeteer-core'
import { signIn } from './sign-in.mjs'

const origin = new URL(process.env.PABU_TEST_ORIGIN ?? '')
assert.equal(origin.protocol, 'http:')
assert.equal(origin.hostname, '127.0.0.1', 'use only an isolated localhost controller')
const token = (await readFile(process.env.PABU_TEST_OPERATOR_FILE, 'utf8')).trim()
const browser = await puppeteer.launch({
  executablePath: process.env.CHROME_EXECUTABLE, pipe: true,
  args: process.env.CHROME_NO_SANDBOX === '1' ? ['--no-sandbox'] : [],
})
try {
  const page = await browser.newPage()
  await signIn(page, origin, token)
  await page.setViewport({ width: 390, height: 844, isMobile: true, hasTouch: true })
  const address = new URL('/api/v1/activity', origin)
  let notice
  for (let attempt = 0; attempt < 50; attempt++) {
    const response = await fetch(address, { headers: { authorization: 'Basic ' + Buffer.from('operator:' + token).toString('base64') },
      signal: AbortSignal.timeout(3000) })
    assert.equal(response.status, 200)
    const result = await response.json()
    const notices = result.entries.filter(entry => ['release_update_available', 'release_check_unavailable'].includes(entry.action))
    if (notices.length) {
      assert.equal(notices.length, 1)
      assert.deepEqual(Object.keys(notices[0]).sort(), ['action', 'at', 'id'])
      notice = notices[0].action
      break
    }
    await new Promise(resolve => setTimeout(resolve, 300))
  }
  assert.ok(notice, 'automatic release check did not record a notice')
  const label = notice === 'release_update_available' ? 'Pangolin update available' : 'Automatic Pangolin release check unavailable'
  await page.goto(new URL('/#activity', origin).href)
  await page.waitForFunction(expected => document.body.innerText.includes(expected) && document.body.innerText.includes('View Updates'), {}, label)
  assert.equal(await page.$eval('html', element => element.scrollWidth <= element.clientWidth), true)
  if (process.env.PABU_RELEASE_NOTICE_CAPTURE) await page.screenshot({ path: process.env.PABU_RELEASE_NOTICE_CAPTURE, type: 'webp', quality: 90 })
  console.log('PASS: authenticated Activity displayed exactly one redacted automatic release notice:', notice)
} finally {
  await browser.close()
}
