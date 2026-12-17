import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import puppeteer from 'puppeteer-core'

const origin = new URL(process.env.PABU_TEST_ORIGIN ?? '')
assert.equal(origin.protocol, 'http:')
assert.equal(origin.hostname, '127.0.0.1', 'the credential must stay in the local disposable fixture')
const password = (await readFile(process.env.PABU_TEST_OPERATOR_FILE, 'utf8')).trim()
const chrome = process.env.CHROME_EXECUTABLE
assert.ok(chrome, 'set CHROME_EXECUTABLE')
const args = process.env.CHROME_NO_SANDBOX === '1' ? ['--no-sandbox'] : []

const anonymous = await fetch(origin)
assert.equal(anonymous.status, 401)
const browser = await puppeteer.launch({ executablePath: chrome, pipe: true, args })
try {
  const page = await browser.newPage()
  const errors = []
  page.on('pageerror', error => errors.push(error.message))
  await page.authenticate({ username: 'operator', password })
  const response = await page.goto(origin.href, { waitUntil: 'domcontentloaded' })
  assert.equal(response.status(), 200)
  assert.equal(response.headers()['x-frame-options'], 'DENY')
  await page.waitForFunction(() => document.querySelector('main')?.textContent?.includes('/data/backups'))
  await page.click('[aria-label="Main navigation"] a[href="#settings"]')
  const field = 'input[name="project"]'
  await page.waitForSelector(field + ':enabled', { visible: true })
  await page.locator(field + ':enabled').fill('pangolin-e2e')
  await page.waitForFunction(selector => document.querySelector(selector)?.value === 'pangolin-e2e', {}, field)
  const submit = 'form button[type="submit"]:enabled'
  await page.waitForSelector(submit, { visible: true })
  await page.locator(submit).click()
  await page.waitForFunction(() => document.querySelector('main')?.textContent?.includes('Settings saved'))
  await page.click('[aria-label="Main navigation"] a[href="#activity"]')
  await page.waitForFunction(() => document.querySelector('main')?.textContent?.includes('Settings updated'))
  await page.click('[aria-label="Main navigation"] a[href="#overview"]')
  await page.waitForFunction(() => document.querySelector('main')?.textContent?.includes('pangolin-e2e'))
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
console.log('PASS: Chromium authentication, controller API, settings save, and SQLite activity')
