'use strict'

const test = require('node:test')
const assert = require('node:assert')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { createNativeApp } = require('./native-app.cjs')

const UID_A = '0123456789abcdef0123456789abcdef'
const UID_B = 'fedcba9876543210fedcba9876543210'

function jwt(uid, type) {
  const encode = value => Buffer.from(JSON.stringify(value)).toString('base64url')
  return `${encode({ alg: 'HS256' })}.${encode({ uid, sub: uid, type, mod: 'inherit', exp: Math.floor(Date.now() / 1000) + 1800 })}.sig`
}

function response(body, { uid = UID_A, cookies = false, status = 200 } = {}) {
  const lines = cookies ? [
    `vb_access=${jwt(uid, 'access')}; Path=/; HttpOnly; SameSite=Strict`,
    `vb_refresh=${jwt(uid, 'refresh')}; Path=/vb/api/auth/refresh; HttpOnly; SameSite=Strict`,
  ] : []
  return {
    ok: status >= 200 && status < 300,
    status,
    headers: { getSetCookie: () => lines },
    text: async () => JSON.stringify(body),
  }
}

function storage() {
  return {
    isEncryptionAvailable: () => true,
    encryptString: value => Buffer.from('encrypted\0' + value),
    decryptString: value => Buffer.from(value.toString('utf8').slice('encrypted\0'.length)),
  }
}

async function setup() {
  const userDataPath = fs.mkdtempSync(path.join(os.tmpdir(), 'aic-native-app-'))
  const backend = {
    running: false,
    connected: false,
    starts: 0,
    stops: 0,
    async start() { this.running = true; this.connected = true; this.starts++ },
    async stop() { this.running = false; this.connected = false; this.stops++ },
    async restart() { this.running = true; this.connected = true; this.starts++ },
    alive() { return this.running },
  }
  const workspaces = []
  const logins = []
  const changes = []
  let ensureCalls = 0
  let loginUID = UID_A
  let loginUsername = 'alice'
  const fetch = async (url, options) => {
    if (url.endsWith('/vb/api/auth/password/login/begin')) {
      const request = JSON.parse(options.body)
      loginUID = request.username === 'bob' ? UID_B : UID_A
      loginUsername = request.username
      return response({ ceremony_id: 'ceremony', message: 'server-message' })
    }
    if (url.endsWith('/vb/api/auth/password/login/finish')) {
      return response({ user: { id: loginUID, username: loginUsername } }, { uid: loginUID, cookies: true })
    }
    if (url.endsWith('/api/nc/ensure')) {
      ensureCalls++
      const token = options.headers.Authorization.slice('Bearer '.length)
      const payload = JSON.parse(Buffer.from(token.split('.')[1], 'base64url').toString())
      const uid = payload.uid
      return response({ host_id: uid + '0001', uid, credential: uid + '0001.h.p.s.secret-' + uid })
    }
    if (url.endsWith('/vb/api/auth/logout')) return response({})
    throw new Error('unexpected ' + url)
  }
  const cookieJar = {
    set: async () => {}, remove: async () => {}, flushStore: async () => {},
  }
  // backendCmd mock：模拟 aic-backend ensure（内部复用同一组 HTTP mock）。
  const backendCmd = async (args, input) => {
    if (args.join(' ') !== 'ensure') throw new Error('unexpected backend call ' + args)
    const body = JSON.parse(input)
    const resp = await fetch('http://localhost:4000/api/nc/ensure', {
      method: 'POST',
      headers: { Authorization: 'Bearer ' + body.access_token, 'Content-Type': 'application/json' },
      body: JSON.stringify({
        device_uuid: body.device_uuid,
        client_id: body.client_id,
        client_name: body.client_name,
        client_type: body.client_type,
        client_os: body.client_os,
        credential: '',
      }),
    })
    const payload = JSON.parse(await resp.text())
    return { host_id: payload.host_id, reused: !!payload.reused }
  }
  const opaque = {
    call: async method => {
      if (method === 'loginInit') return { id: 'login-state', message: 'ke1' }
      if (method === 'loginFinish') return { message: 'ke3' }
      throw new Error('unexpected OPAQUE call ' + method)
    },
  }
  const app = createNativeApp({
    server: 'http://localhost:4000',
    opaque,
    safeStorage: storage(),
    electronSession: { defaultSession: { cookies: cookieJar } },
    userDataPath,
    backend,
    backendCmd,
    fetch,
    waitConnected: async () => ({ connected: backend.connected, last_error: 'not connected' }),
    showLogin: error => { logins.push(error) },
    loadWorkspace: async () => { workspaces.push('workspace') },
    onChanged: value => { changes.push(value) },
    hostname: 'test-host',
  })
  await app.init()
  return { app, backend, workspaces, logins, changes, userDataPath, ensureCalls: () => ensureCalls }
}

test('登录自动 ensure 并等 Host 连接后进入工作区，切回账户重新 ensure（不复用旧凭证）', async () => {
  const ctx = await setup()
  const first = await ctx.app.loginPassword({ username: 'alice', password: 'secret' })
  assert.equal(first.active, true)
  assert.equal(first.host_id, UID_A + '0001')
  assert.equal(ctx.backend.starts, 1)
  assert.equal(ctx.workspaces.length, 1)
  assert.equal(ctx.ensureCalls(), 1)

  await ctx.app.switchAccount()
  assert.equal(ctx.app.state().signedIn, false)
  assert.equal(ctx.backend.running, false)

  const second = await ctx.app.loginPassword({ username: 'bob', password: 'secret' })
  assert.equal(second.host_id, UID_B + '0001')
  assert.notEqual(second.host_id, first.host_id)
  // 首次 activate(1) + bob activate(1)。
  assert.equal(ctx.ensureCalls(), 2)

  await ctx.app.switchAccount()
  await ctx.app.loginPassword({ username: 'alice', password: 'new-secret' })
  assert.equal(ctx.app.state().host_id, UID_A + '0001')
  // 每次启动都重新 ensure：档案里的凭证可能已随父会话失效，不能凭档案短路。
  assert.equal(ctx.ensureCalls(), 3, '切回 A 也应重新 ensure')
  assert.equal(ctx.workspaces.length, 3)
})

test('连接失败不进入工作区，登出完整停止 Pod 并回原生登录页', async () => {
  const ctx = await setup()
  ctx.backend.start = async () => { ctx.backend.running = true; ctx.backend.connected = false; ctx.backend.starts++ }
  await assert.rejects(() => ctx.app.loginPassword({ username: 'alice', password: 'secret' }), /not connected/)
  assert.equal(ctx.workspaces.length, 0)
  assert.equal(ctx.app.state().active, false)
  assert.ok(ctx.logins.length > 0)

  ctx.backend.start = async () => { ctx.backend.running = true; ctx.backend.connected = true; ctx.backend.starts++ }
  await ctx.app.loginPassword({ username: 'alice', password: 'secret' })
  const beforeStop = ctx.backend.stops
  await ctx.app.signOut({ remote: true })
  assert.equal(ctx.app.state().signedIn, false)
  assert.equal(ctx.backend.running, false)
  assert.ok(ctx.backend.stops > beforeStop)
})

test('平台可达性独立于登录态：未探测为 null，探测后随状态带出', async () => {
  const ctx = await setup()
  assert.equal(ctx.app.state().reachable, null)
  ctx.app.setReachable(false)
  assert.equal(ctx.app.state().reachable, false)
  ctx.app.setReachable(true)
  assert.equal(ctx.app.state().reachable, true)
  ctx.app.setReachable(null)
  assert.equal(ctx.app.state().reachable, null)
})

test('已登录但平台不可达：两个维度都如实带出（不再混成一句「已连接」）', async () => {
  const ctx = await setup()
  await ctx.app.loginPassword({ username: 'alice', password: 'secret' })
  ctx.app.setReachable(false)
  const state = ctx.app.state()
  assert.equal(state.signedIn, true)
  assert.equal(state.reachable, false)
})

test('设备状态独立于登录态与平台可达性（连接页据此显示「设备未连接」）', async () => {
  const ctx = await setup()
  assert.equal(ctx.app.state().device, null)
  ctx.app.setDeviceState({ connected: false, running: true, retrying: true, last_error: '平台不可达' })
  const state = ctx.app.state()
  assert.equal(state.device.connected, false)
  assert.equal(state.device.last_error, '平台不可达')
  // 平台可达 ≠ 设备已连接：两个维度必须分开。
  ctx.app.setReachable(true)
  assert.equal(ctx.app.state().reachable, true)
  assert.equal(ctx.app.state().device.connected, false)
})
