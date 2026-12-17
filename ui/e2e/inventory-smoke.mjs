import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'

const origin = new URL(process.env.PABU_TEST_ORIGIN ?? '')
assert.equal(origin.protocol, 'http:')
assert.equal(origin.hostname, '127.0.0.1', 'use only the disposable localhost controller')
const token = (await readFile(process.env.PABU_TEST_OPERATOR_FILE, 'utf8')).trim()
const authorization = 'Basic ' + Buffer.from('operator:' + token).toString('base64')
const endpoint = path => new URL('/api/v1/' + path, origin)
async function request(path, method = 'GET', body, expected = 200, headers = {}) {
  const response = await fetch(endpoint(path), {
    method, headers: {
      authorization, origin: origin.origin, ...(body !== undefined ? {'content-type':'application/json'} : {}), ...headers,
    },
    body: body === undefined ? undefined : JSON.stringify(body),
    signal: AbortSignal.timeout(6000),
  })
  assert.equal(response.status, expected, path + ' ' + method)
  return expected === 204 ? null : response.json()
}

const name = 'inventory-ci.example.net'
const before = await request('hosts')
assert.ok(Array.isArray(before.credentialRefs))
if (process.env.PABU_CHECK_PERSISTED === '1') {
  assert.ok(before.hosts.some(host => host.name === 'Inventory CI host' && host.ip === '1.1.1.1'))
  const { domains } = await request('domains')
  assert.equal(domains.filter(row => row.name === name).length, 2, 'both address families survived restart')
  assert.ok(domains.some(row => row.name === name && row.recordType === 'A' && row.expectedIp === '9.9.9.9'))
  assert.ok(domains.some(row => row.name === name && row.recordType === 'AAAA' && row.expectedIp === '2620:fe::fe'))
  console.log('PASS: SQLite saved host and independent A/AAAA mappings survived restart')
} else {
  const anonymous = await fetch(endpoint('hosts'))
  assert.equal(anonymous.status, 401)
  const fingerprint = 'SHA256:' + Buffer.alloc(32, 73).toString('base64').replace(/=+$/, '')
  const fields = {name:'Inventory CI host',role:'destination',ip:'1.1.1.1',sshPort:22,sshUser:'pabu',hostKeyFingerprint:fingerprint,credentialRef:''}
  await request('hosts','POST',fields,403,{origin:'https://other.example'})
  await request('hosts','POST',{...fields,privateKey:'must-not-be-accepted'},400)
  const host = await request('hosts','POST',fields,201)
  assert.equal(host.credentialRef, '')
  const a = {name,provider:'manual',zoneId:'',hostId:host.id,recordType:'A',expectedIp:'9.9.9.9'}
  const v6 = {...a,recordType:'AAAA',expectedIp:'2620:fe::fe'}
  const first = await request('domains','POST',a,201)
  const second = await request('domains','POST',v6,201)
  assert.notEqual(first.id, second.id)
  assert.equal(first.expectedIp, a.expectedIp)
  assert.equal(second.expectedIp, v6.expectedIp)
  await request('domains','POST',a,409)
  await request('domains','POST',{...v6,hostId:999999,name:'other.inventory-ci.example.net'},409)
  await request('hosts/'+host.id,'DELETE',undefined,409)
  console.log('PASS: authenticated inventory API, exact origin, no key input, separate SSH/public IPs, dual stack, duplicates, protected host deletion')
}
