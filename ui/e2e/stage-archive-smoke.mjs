import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import puppeteer from 'puppeteer-core'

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
  const { attempt } = await response.json()
  assert.equal(attempt.status, 'sealed')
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
    await page.authenticate({ username: 'operator', password: token })
    await page.emulateMediaFeatures([{ name: 'prefers-reduced-motion', value: 'reduce' }])
    await page.setViewport({ width: 390, height: 844, isMobile: true, hasTouch: true })
    await page.goto(new URL('/#backups', origin).href)
    const status = await client('GET')
    assert.equal(status.status, 200)
    const config = await status.json()
    assert.equal(config.enabled, true)
    assert.equal(config.attempt, null)
    await page.waitForFunction(() => Array.from(document.querySelectorAll('button')).some(b => b.textContent === 'Review stage' && !b.disabled))
    await page.locator('button::-p-text(Review stage)').click()
    await page.waitForFunction(() => document.activeElement?.textContent === 'Review archive creation')
    await page.waitForFunction(() => Array.from(document.querySelectorAll('button')).some(b => b.textContent === 'Create encrypted archive' && !b.disabled))
    await page.locator('button::-p-text(Create encrypted archive)').click()
    await page.waitForFunction(() => document.activeElement?.textContent === 'Archive result')
    await page.waitForFunction(() => document.body.innerText.includes('Sealed, not restore-tested'))
    assert.equal(await page.$eval('html', element => element.scrollWidth <= element.clientWidth), true)
    assert.equal((await client('POST')).status, 409)
    assert.deepEqual(external, [])
    assert.deepEqual(pageErrors, [])
    console.log('PASS: phone review and archive creation used the real authenticated Go controller')
  } finally {
    await browser.close()
  }
}
