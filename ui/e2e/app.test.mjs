import assert from 'node:assert/strict'
import { once } from 'node:events'
import { mkdir, readFile, readdir } from 'node:fs/promises'
import { createServer } from 'node:http'
import { join } from 'node:path'
import { after, before, test } from 'node:test'
import puppeteer from 'puppeteer-core'

const contentTypes = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.woff': 'font/woff',
  '.woff2': 'font/woff2',
}
const originalOverview = { version: '1.0.0-test', project: 'pangolin-lab', backupDirectory: '/data/backups', projectLocked: false, backupDirectoryLocked: true }
let overview = { ...originalOverview }
let entries = []
let settingsRequests = 0
let settingsMode = 'ok'
let receivedPayload
let receivedOrigin
let server
let browser
let origin
let overviewMode = 'ok'
let unblock

async function capture(page, name) {
  const dir = process.env.PABU_SCREENSHOTS_DIR
  if (!dir) return
  await mkdir(dir, { recursive: true })
  await page.evaluate(async () => {
    await document.fonts.ready
    await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))
    const finite = document.getAnimations().filter(animation => Number.isFinite(animation.effect?.getComputedTiming().endTime))
    await Promise.allSettled(finite.map(animation => animation.finished))
  })
  await page.screenshot({ path: join(dir, name + '.webp'), type: 'webp', quality: 88 })
}

before(async () => {
  const files = new Map()
  files.set('/', ['.html', await readFile(new URL('../dist/index.html', import.meta.url))])
  files.set('/logo.svg', ['.svg', await readFile(new URL('../dist/logo.svg', import.meta.url))])
  for (const name of await readdir(new URL('../dist/assets/', import.meta.url))) {
    files.set('/assets/' + name, [
      name.slice(name.lastIndexOf('.')),
      await readFile(new URL('../dist/assets/' + name, import.meta.url)),
    ])
  }
  server = createServer(async (req, res) => {
    if (req.url === '/api/v1/overview') {
      if (overviewMode === 'hold') await new Promise(resolve => { unblock = resolve })
      if (overviewMode === 'unavailable') {
        res.writeHead(503).end()
        return
      }
      res.writeHead(200, { 'Content-Type': 'application/json' })
      res.end(JSON.stringify(overview))
      return
    }
    if (req.url === '/api/v1/settings' && req.method === 'PUT') {
      settingsRequests += 1
      receivedOrigin = req.headers.origin
      const chunks = []
      for await (const chunk of req) chunks.push(chunk)
      receivedPayload = JSON.parse(Buffer.concat(chunks).toString('utf8'))
      if (settingsMode === 'unavailable') {
        res.writeHead(503).end()
        return
      }
      if (settingsMode === 'hold') await new Promise(resolve => { unblock = resolve })
      overview = { ...overview, ...receivedPayload }
      entries = [{ id: 1, at: '2026-12-17T07:15:00Z', action: 'settings_updated' }]
      res.writeHead(200, { 'Content-Type': 'application/json' })
      res.end(JSON.stringify(overview))
      return
    }
    if (req.url === '/api/v1/activity' && req.method === 'GET') {
      res.writeHead(200, { 'Content-Type': 'application/json' })
      res.end(JSON.stringify({ entries }))
      return
    }
    const asset = files.get(req.url)
    if (!asset) { res.writeHead(404).end(); return }
    res.writeHead(200, { 'Content-Type': contentTypes[asset[0]] ?? 'application/octet-stream' })
    res.end(asset[1])
  })
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  origin = 'http://127.0.0.1:' + server.address().port
  const args = process.env.CHROME_NO_SANDBOX === '1' ? ['--no-sandbox'] : []
  browser = await puppeteer.launch({
    executablePath: process.env.CHROME_EXECUTABLE ?? '/usr/bin/chromium',
    pipe: true,
    args,
  })
})

after(async () => {
  await browser?.close()
  server?.closeAllConnections()
  if (server) await new Promise(resolve => server.close(resolve))
})

async function withPage(run) {
  const context = await browser.createBrowserContext()
  const page = await context.newPage()
  const errors = []
  page.on('pageerror', error => errors.push(error.message))
  try {
    await run(page)
    assert.deepEqual(errors, [])
  } finally {
    await context.close()
    overviewMode = 'ok'
    settingsMode = 'ok'
    overview = { ...originalOverview }
    entries = []
    settingsRequests = 0
    unblock?.()
    unblock = undefined
  }
}

test('initial loading, successful overview, refresh failure, and retry', () => withPage(async page => {
  overviewMode = 'hold'
  await page.goto(origin, { waitUntil: 'domcontentloaded' })
  await page.waitForFunction(() => /Loading controller status/.test(document.querySelector('[role="status"]')?.textContent ?? ''))
  await page.waitForSelector('main button[disabled]')
  assert.equal(typeof unblock, 'function')
  overviewMode = 'ok'
  unblock()
  await page.waitForFunction(() => document.querySelector('main')?.textContent?.includes('pangolin-lab'))
  await page.waitForSelector('main button:not([disabled])')

  overviewMode = 'unavailable'
  await page.click('main button')
  await page.waitForSelector('[role="alert"]')
  assert.match(await page.$eval('main', el => el.textContent), /Showing the last retrieved values.*pangolin-lab/s)
  overviewMode = 'ok'
  await page.click('main button')
  await page.waitForSelector('[role="alert"]', { hidden: true })
  await page.waitForFunction(() => document.querySelector('[role="status"]')?.textContent === 'Controller status loaded')
}))

test('native desktop rail, keyboard navigation, persisted theme, and browser history', () => withPage(async page => {
  await page.setViewport({ width: 1100, height: 800 })
  await page.emulateMediaFeatures([{ name: 'prefers-color-scheme', value: 'light' }])
  await page.goto(origin)
  await page.waitForSelector('[aria-current="page"]')
  await page.waitForFunction(() => document.querySelector('main')?.textContent?.includes('pangolin-lab'))
  await page.waitForFunction(() => {
    const logo = document.querySelector('[aria-label="Main navigation"] img[alt="HHF Technology"]')
    const favicon = document.querySelector('link[rel="icon"]')
    return logo?.naturalWidth > 0 && favicon?.getAttribute('href') === '/logo.svg'
  })
  await capture(page, 'overview-light')
  await page.click('button[aria-label="Collapse"]')
  await page.waitForSelector('button[aria-label="Expand"]')
  await page.click('button[aria-label="Expand"]')
  await page.waitForSelector('button[aria-label="Collapse"]')

  await page.focus('[aria-label="Main navigation"] a[href="#guide"]')
  await page.keyboard.press('Enter')
  await page.waitForFunction(() => location.hash === '#guide' && document.querySelector('main')?.textContent?.includes('disposable destination'))
  assert.equal(await page.$eval('[aria-label="Main navigation"] a[href="#guide"]', el => el.getAttribute('aria-current')), 'page')
  await capture(page, 'guide-light')
  await page.goBack()
  await page.waitForFunction(() => document.querySelector('h1')?.textContent === 'Overview')
  await page.$eval('[aria-label="Main navigation"]', nav => {
    const toggle = [...nav.querySelectorAll('button')].find(button => button.textContent?.includes('Dark mode'))
    toggle?.click()
  })
  await page.waitForFunction(() => document.documentElement.classList.contains('dark'))
  await page.reload()
  assert.equal(await page.$eval('html', el => el.classList.contains('dark')), true)
  await page.waitForFunction(() => document.querySelector('main')?.textContent?.includes('pangolin-lab'))
  await capture(page, 'overview-dark')
}))

test('400 px mobile sheet, selection dismissal, and no horizontal overflow', () => withPage(async page => {
  await page.setViewport({ width: 400, height: 740, isMobile: true, hasTouch: true })
  await page.goto(origin)
  const trigger = '[data-mobile-nav] button[aria-haspopup="dialog"]'
  await page.waitForSelector(trigger, { visible: true })
  await page.waitForFunction(() => {
    const logo = document.querySelector('[data-mobile-nav] img[alt="HHF Technology"]')
    return logo?.naturalWidth > 0 && logo.checkVisibility()
  })
  await page.click(trigger)
  const guide = '[role="dialog"] a[href="#guide"]'
  await page.waitForSelector(guide, { visible: true })
  // Base UI exposes the sheet before its opening transition has brought the
  // row into the viewport. Wait for the actual hit target even without capture.
  await page.waitForFunction(selector => {
    const link = document.querySelector(selector)
    if (!link || link.closest('[data-starting-style]')) return false
    const rect = link.getBoundingClientRect()
    const hit = document.elementFromPoint(rect.x + rect.width / 2, rect.y + rect.height / 2)
    const drawer = link.closest('[role="dialog"]')
    return link.contains(hit) && drawer?.getAnimations().every(animation => animation.playState !== 'running')
  }, {}, guide)
  await capture(page, 'mobile-menu')
  await page.click(guide)
  await page.waitForSelector('[role="dialog"]', { hidden: true })
  await page.waitForFunction(() => document.querySelector('h1')?.textContent === 'Do’s & Don’ts')
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth === window.innerWidth), true)
}))


test('settings lock, failed save and retry, reflected overview, and recorded activity', () => withPage(async page => {
  await page.setViewport({ width: 1100, height: 800 })
  await page.emulateMediaFeatures([{ name: 'prefers-color-scheme', value: 'light' }])
  await page.goto(origin + '/#activity')
  await page.waitForFunction(() => document.querySelector('main')?.innerText.includes('No activity yet'))
  await page.click('[aria-label="Main navigation"] a[href="#settings"]')
  await page.waitForSelector('input[name="project"]', { visible: true })
  assert.equal(await page.$eval('input[name="project"]', input => input.disabled), false)
  assert.equal(await page.$eval('input[name="backupDirectory"]', input => input.disabled), true)

  await page.focus('input[name="project"]')
  await page.keyboard.down('Control')
  await page.keyboard.press('A')
  await page.keyboard.up('Control')
  await page.keyboard.type('pangolin-restore-lab')
  settingsMode = 'unavailable'
  await page.click('form button[type="submit"]')
  await page.waitForFunction(() => document.querySelector('[role="alert"]')?.textContent.includes('Couldn’t save settings'))
  assert.equal(await page.$eval('input[name="project"]', input => input.value), 'pangolin-restore-lab')
  assert.equal(settingsRequests, 1)
  assert.equal(entries.length, 0)

  settingsMode = 'hold'
  await page.click('form button[type="submit"]')
  await page.waitForFunction(() => document.querySelector('form button[type="submit"]')?.textContent.includes('Saving'))
  const busy = await page.waitForSelector('form button[type="submit"]:disabled')
  const bounds = await busy.boundingBox()
  assert.ok(bounds)
  await page.mouse.click(bounds.x + bounds.width / 2, bounds.y + bounds.height / 2)
  for (let attempt = 0; !unblock && attempt < 500; attempt += 1) {
    await new Promise(resolve => setTimeout(resolve, 10))
  }
  assert.equal(typeof unblock, 'function')
  assert.equal(settingsRequests, 2)
  assert.equal(receivedOrigin, origin)
  assert.deepEqual(receivedPayload, { project: 'pangolin-restore-lab', backupDirectory: '/data/backups' })
  settingsMode = 'ok'
  unblock()
  await page.waitForFunction(() => document.querySelector('main')?.innerText.includes('Settings saved'))
  await capture(page, 'settings-light')

  await page.click('[aria-label="Main navigation"] a[href="#overview"]')
  await page.waitForFunction(() => document.querySelector('main')?.innerText.includes('pangolin-restore-lab'))
  await page.click('[aria-label="Main navigation"] a[href="#activity"]')
  await page.waitForFunction(() => document.querySelector('main')?.innerText.includes('Settings updated'))
  assert.equal(await page.$eval('time', time => time.getAttribute('datetime')), entries[0].at)
  await capture(page, 'activity-light')
  await page.$eval('[aria-label="Main navigation"]', nav => {
    const toggle = [...nav.querySelectorAll('button')].find(button => button.textContent?.includes('Dark mode'))
    toggle?.click()
  })
  await page.waitForFunction(() => document.documentElement.classList.contains('dark'))
  await capture(page, 'activity-dark')
  await page.click('[aria-label="Main navigation"] a[href="#settings"]')
  await page.waitForFunction(() => document.querySelector('main')?.innerText.includes('Settings saved'))
  await capture(page, 'settings-dark')
}))
