import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { readFile, readdir } from 'node:fs/promises'
import { relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { test } from 'node:test'

const root = new URL('../src/yads/', import.meta.url)
const read = file => readFile(new URL(file, root), 'utf8')

test('YADS source, license and runtime dependencies match the pinned manifest', async () => {
  const manifest = JSON.parse(await read('YADS-MANIFEST.json'))
  assert.equal((await read('UPSTREAM')).trim(), manifest.commit)
  assert.deepEqual(JSON.parse(await read('../../package.json')).dependencies, manifest.dependencies)
  const files = await readdir(root, { recursive: true, withFileTypes: true })
  const tracked = new Set(Object.keys(manifest.files))
  for (const file of files.filter(entry => entry.isFile())) {
    const path = file.parentPath + '/' + file.name
    const name = relative(fileURLToPath(root), path).replaceAll('\\', '/')
    if (name === 'UPSTREAM' || name === 'YADS-MANIFEST.json') continue
    assert.ok(tracked.delete(name), 'Unlisted YADS file: ' + name)
    const source = (await read(name)).replaceAll('\r\n', '\n')
    assert.equal(createHash('sha256').update(source).digest('hex'), manifest.files[name], name)
  }
  assert.deepEqual([...tracked], [])
})

test('app screens use YADS controls and theme colors', async () => {
  const forbidden = /<(?:button|input|select|textarea|dialog)\b|from ['"](?:@radix-ui\/|@base-ui\/|class-variance-authority|cmdk|sonner)|\bdark:|#[\da-fA-F]{6}\b/
  assert.match('<button type="submit">', forbidden)
  for (const name of await readdir(new URL('../', root))) {
    if (name.endsWith('.tsx')) assert.doesNotMatch(await read('../' + name), forbidden, name)
  }
})
