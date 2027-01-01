import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { after, before, test } from 'node:test'
import { createServer } from 'vite'

let vite
let downloadEncryptedBackup

before(async () => {
  // Load the real TypeScript module with the same import resolution as the UI.
  vite = await createServer({
    configFile: false,
    optimizeDeps: { noDiscovery: true, include: [] },
    server: { middlewareMode: true, ws: false },
  })
  const archiveAPI = await vite.ssrLoadModule('/src/stage-archive-api.ts')
  // Private requests only run inside a signed-in session.
  const auth = await vite.ssrLoadModule('/src/auth.ts')
  auth.beginSession()
  downloadEncryptedBackup = archiveAPI.downloadEncryptedBackup
})
after(async () => { await vite?.close() })

function entry(bytes) {
  return {
    stageId: 'backup-1',
    encryptedExportAvailable: true,
    ciphertextSHA256: createHash('sha256').update(bytes).digest('hex'),
  }
}

function response(stream, size) {
  return new Response(stream, { headers: { 'Content-Length': String(size), 'Content-Type': 'application/octet-stream' } })
}

test('validates and downloads an active stream after the preverification deadline', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const bytes = new Uint8Array(32).fill(7)
  let stream
  let fetchSignal
  const body = new ReadableStream({ start: (controller) => { stream = controller } })
  t.mock.method(globalThis, 'fetch', async (_url, init) => {
    fetchSignal = init.signal
    return response(body, bytes.length)
  })
  const link = { click: t.mock.fn(), remove: t.mock.fn() }
  const originalDocument = Object.getOwnPropertyDescriptor(globalThis, 'document')
  t.after(() => {
    if (originalDocument) Object.defineProperty(globalThis, 'document', originalDocument)
    else delete globalThis.document
  })
  Object.defineProperty(globalThis, 'document', {
    configurable: true,
    value: { createElement: () => link, body: { append: t.mock.fn() } },
  })
  const makeURL = t.mock.method(URL, 'createObjectURL', () => 'blob:fake')
  let didProgress
  let nextProgress = new Promise((resolve) => { didProgress = resolve })
  const download = downloadEncryptedBackup(entry(bytes), new AbortController().signal, (progress) => didProgress(progress))
  assert.equal((await nextProgress).receivedBytes, 0)
  for (let i = 0; i < bytes.length; i++) {
    nextProgress = new Promise((resolve) => { didProgress = resolve })
    t.mock.timers.tick(10_000)
    assert.equal(fetchSignal.aborted, false)
    stream.enqueue(bytes.subarray(i, i + 1))
    assert.equal((await nextProgress).receivedBytes, i + 1)
  }
  stream.close()
  await download
  assert.equal(link.click.mock.callCount(), 1)
  assert.equal(link.download, 'backup-1.age')
  const blob = makeURL.mock.calls[0].arguments[0]
  assert.deepEqual(new Uint8Array(await blob.arrayBuffer()), bytes)
  assert.equal(body.locked, false)
})

test('posts the download in cors mode so the browser sends the page origin', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  // On a no-referrer page any other mode makes the browser send Origin: null,
  // which the controller refuses as a cross-site request.
  const bytes = new Uint8Array([3])
  let request
  t.mock.method(globalThis, 'fetch', async (url, init) => {
    request = { url, init }
    return response(bytes, bytes.length)
  })
  const originalDocument = Object.getOwnPropertyDescriptor(globalThis, 'document')
  t.after(() => {
    if (originalDocument) Object.defineProperty(globalThis, 'document', originalDocument)
    else delete globalThis.document
  })
  Object.defineProperty(globalThis, 'document', {
    configurable: true,
    value: { createElement: () => ({ click() {}, remove() {} }), body: { append() {} } },
  })
  t.mock.method(URL, 'createObjectURL', () => 'blob:fake')
  await downloadEncryptedBackup(entry(bytes), new AbortController().signal)
  assert.equal(request.url, '/api/v1/staged-archives/backup-1/export')
  assert.equal(request.init.method, 'POST')
  assert.ok(request.init.mode === undefined || request.init.mode === 'cors', `mode was ${request.init.mode}`)
  assert.equal(request.init.redirect, 'error')
})

test('aborts a controller that never sends response headers', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  t.mock.method(globalThis, 'fetch', async (_url, { signal }) => new Promise((_, reject) => {
    signal.addEventListener('abort', () => reject(signal.reason), { once: true })
  }))
  const download = downloadEncryptedBackup(entry(new Uint8Array(1)), new AbortController().signal)
  const rejection = assert.rejects(download, /Timed out waiting for the controller/)
  t.mock.timers.tick(300_000)
  await rejection
})

test('cancels a stalled body and releases its reader', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const cancel = t.mock.fn()
  const body = new ReadableStream({ cancel })
  t.mock.method(globalThis, 'fetch', async () => response(body, 1))
  let started
  const pending = new Promise((resolve) => { started = resolve })
  const download = downloadEncryptedBackup(entry(new Uint8Array(1)), new AbortController().signal, started)
  const rejection = assert.rejects(download, /stalled without incoming data/)
  await pending
  t.mock.timers.tick(15_000)
  await rejection
  assert.equal(cancel.mock.callCount(), 1)
  assert.equal(body.locked, false)
})

test('rejects mismatched ciphertext before constructing a download', async (t) => {
  const makeURL = t.mock.method(URL, 'createObjectURL')
  t.mock.method(globalThis, 'fetch', async () => response(new Uint8Array([1]), 1))
  await assert.rejects(downloadEncryptedBackup(entry(new Uint8Array([2])), new AbortController().signal), /did not match/)
  assert.equal(makeURL.mock.callCount(), 0)
})
