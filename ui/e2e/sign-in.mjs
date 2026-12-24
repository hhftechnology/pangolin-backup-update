// Signs in through the dashboard's own sign-in card, the way an operator does.
// The session cookie then serves every later page in the same browser context.
export async function signIn(page, origin, password) {
  await page.goto(new URL('/', origin).href, { waitUntil: 'domcontentloaded' })
  await page.waitForSelector('input[name="password"]', { visible: true })
  await page.type('input[name="password"]', password)
  await page.keyboard.press('Enter')
  await page.waitForFunction(() => !document.querySelector('input[name="password"]') &&
    !!document.querySelector('[aria-label="Main navigation"], [aria-label="Mobile navigation"]'))
}
