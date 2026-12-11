'use strict'

const test = require('node:test')
const assert = require('node:assert')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { createNativeAuth } = require('./native-auth.cjs')
const { createAuthStore } = require('./auth-store.cjs')

const UID = '0123456789abcdef0123456789abcdef'
function jwt(type) {
  const encode = value => Buffer.from(JSON.stringify(value)).toString('base64url')
  return `${encode({ alg: 'HS256' })}.${encode({ uid: UID, sub: UID, type, exp: Math.floor(Date.now() / 1000) + 1800 })}.sig`
}
function finishResponse() {
  const lines = [
    `vb_access=${jwt('access')}; Path=/; HttpOnly; SameSite=Strict`,
    `vb_refresh=${jwt('refresh')}; Path=/vb/api/auth/refresh; HttpOnly; SameSite=Strict`,
  ]
  return {
    ok: true, status: 200,
    headers: { getSetCookie: () => lines },
    text: async () => JSON.stringify({ user: { id: UID, username: 'alice' } }),
  }
}
function storage() {
  return {
    isEncryptionAvailable: () => true,
    encryptString: value => Buffer.from('encrypted\0' + value),
    decryptString: value => Buffer.from(value.toString('utf8').slice('encrypted\0'.length)),
  }
}

async function fixture(t) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'aic-opaque-auth-'))
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }))
  const store = createAuthStore({ safeStorage: storage(), file: path.join(dir, 'session.json') })
  await store.init()
  const requests = []
  const opaqueCalls = []
  const auth = createNativeAuth({
    server: 'http://localhost:4000', store,
    device: { uuid: async () => 'desktop-id', name: 'Desktop' },
    opaque: { call: async (method, args) => {
      opaqueCalls.push({ method, args })
      if (method === 'loginInit') return { id: 'login-state', message: 'ke1' }
      if (method === 'loginFinish') return { message: 'ke3' }
      if (method === 'registrationInit') return { id: 'registration-state', message: 'request' }
      if (method === 'registrationFinalize') return { message: 'record' }
      throw new Error('unexpected OPAQUE method')
    } },
    fetch: async (url, options) => {
      requests.push({ url, body: JSON.parse(options.body) })
      if (url.endsWith('/begin')) {
        return {
          ok: true, status: 200, headers: { getSetCookie: () => [] },
          text: async () => JSON.stringify({ ceremony_id: 'ceremony', message: 'server-message' }),
        }
      }
      if (url.endsWith('/finish')) return finishResponse()
      throw new Error('unexpected request ' + url)
    },
    syncCookies: async () => {},
  })
  return { auth, requests, opaqueCalls }
}

test('desktop password login uses local OPAQUE and native begin/finish requests', async t => {
  const { auth, requests, opaqueCalls } = await fixture(t)
  const state = await auth.loginPassword({ username: 'alice', password: 'secret', tempToken: 'bind' })
  assert.equal(state.signedIn, true)
  assert.deepEqual(opaqueCalls, [
    { method: 'loginInit', args: ['secret'] },
    { method: 'loginFinish', args: ['login-state', 'server-message'] },
  ])
  assert.deepEqual(requests.map(call => call.url), [
    'http://localhost:4000/vb/api/auth/password/login/begin',
    'http://localhost:4000/vb/api/auth/password/login/finish',
  ])
  assert.equal(requests[0].body.username, 'alice')
  assert.equal(requests[0].body.message, 'ke1')
  assert.equal(requests[0].body.temp_token, 'bind')
  assert.equal(requests[0].body.client_id, 'desktop-id')
  assert.equal(requests[0].body.client_type, 'app')
  assert.deepEqual(requests[1].body, { ceremony_id: 'ceremony', message: 'ke3' })
  assert.equal(JSON.stringify(requests).includes('secret'), false)
})

test('desktop registration removes the password before the native HTTP boundary', async t => {
  const { auth, requests, opaqueCalls } = await fixture(t)
  const state = await auth.register({
    username: 'alice', password: 'secret', email: 'a@example.com', email_code: '123456',
  })
  assert.equal(state.signedIn, true)
  assert.deepEqual(opaqueCalls, [
    { method: 'registrationInit', args: ['secret'] },
    { method: 'registrationFinalize', args: ['registration-state', 'server-message'] },
  ])
  assert.deepEqual(requests.map(call => call.url), [
    'http://localhost:4000/vb/api/auth/password/register/begin',
    'http://localhost:4000/vb/api/auth/password/register/finish',
  ])
  assert.equal(requests[0].body.message, 'request')
  assert.equal(requests[0].body.email, 'a@example.com')
  assert.equal(requests[0].body.email_code, '123456')
  assert.deepEqual(requests[1].body, { ceremony_id: 'ceremony', message: 'record' })
  assert.equal(JSON.stringify(requests).includes('secret'), false)
})
