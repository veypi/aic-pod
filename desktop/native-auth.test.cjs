'use strict'

const test = require('node:test')
const assert = require('node:assert')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { createNativeAuth } = require('./native-auth.cjs')
const { createAuthStore } = require('./auth-store.cjs')
const { credentialsFromResponse, credentialsFromCookies, validateHostProfile } = require('./auth-cookies.cjs')

const UID_A = '0123456789abcdef0123456789abcdef'
const UID_B = 'fedcba9876543210fedcba9876543210'

// ensure 返回的设备凭证：<36位host_id>.<四段 vbase credential>。
function deviceCredential(hostID) {
  return `${hostID}.header.payload.signature.client-secret`
}

function jwt(uid, type, exp) {
  const encode = value => Buffer.from(JSON.stringify(value)).toString('base64url')
  return `${encode({ alg: 'HS256', typ: 'JWT' })}.${encode({ uid, sub: uid, type, mod: 'inherit', exp })}.sig`
}

function cookie(name, value, cookiePath) {
  return `${name}=${value}; Path=${cookiePath}; HttpOnly; Secure; SameSite=Strict`
}

function response({ status = 200, body = {}, uid = UID_A, exp = Math.floor(Date.now() / 1000) + 900, cookies = true } = {}) {
  const access = jwt(uid, 'access', exp)
  const refresh = jwt(uid, 'refresh', exp + 86400)
  const lines = cookies
    ? [cookie('vb_access', access, '/'), cookie('vb_refresh', refresh, '/vb/api/auth/refresh')]
    : []
  return {
    ok: status >= 200 && status < 300,
    status,
    headers: { getSetCookie: () => lines },
    text: async () => JSON.stringify(body),
  }
}

function loginResponse(uid = UID_A, exp) {
  return response({
    uid,
    exp,
    body: { expires_in: 900, user: { id: uid, username: 'alice', nickname: 'Alice' } },
  })
}

function fakeStorage() {
  return {
    isEncryptionAvailable: () => true,
    encryptString: value => Buffer.from('encrypted\0' + value),
    decryptString: value => Buffer.from(value.toString('utf8').slice('encrypted\0'.length)),
  }
}

async function setup(fetchImpl, now = () => Date.now()) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'aic-native-auth-'))
  const store = createAuthStore({ safeStorage: fakeStorage(), file: path.join(dir, 'session.json') })
  await store.init()
  const synced = []
  const cleared = []
  // backend mock：模拟 aic-backend ensure —— 生产里它调 /api/nc/ensure 并把凭证写回
  // config.yaml。这里复用同一组 HTTP mock（请求体/ Bearer 断言不变），用 savedCredential
  // 模拟 config.yaml 的落盘与出示，并复刻后端的归属校验（reused 但本地对不上 → 报错）。
  let savedCredential = ''
  const backend = async (args, input) => {
    if (args.join(' ') !== 'ensure') throw new Error('unexpected backend call ' + args)
    const body = JSON.parse(input)
    const resp = await fetchImpl('http://localhost:4000/api/nc/ensure', {
      method: 'POST',
      headers: { Authorization: 'Bearer ' + body.access_token, 'Content-Type': 'application/json' },
      body: JSON.stringify({
        device_uuid: body.device_uuid,
        client_id: body.client_id,
        client_name: body.client_name,
        client_type: body.client_type,
        client_os: body.client_os,
        credential: savedCredential,
      }),
    })
    const payload = JSON.parse(await resp.text())
    if (payload.reused) {
      const localHost = savedCredential ? savedCredential.split('.')[0] : ''
      if (localHost !== payload.host_id) throw new Error('服务端复用的设备凭证与本地配置不一致')
    }
    if (payload.credential) savedCredential = payload.credential
    return { host_id: payload.host_id, reused: !!payload.reused }
  }
  const opaque = {
    call: async (method, args) => {
      if (method === 'loginInit') return { id: 'login-state', message: 'ke1' }
      if (method === 'loginFinish') return { message: 'ke3' }
      if (method === 'registrationInit') return { id: 'registration-state', message: 'request' }
      if (method === 'registrationFinalize') return { message: 'record' }
      throw new Error('unexpected OPAQUE call ' + method)
    },
  }
  const fetch = async (url, options) => {
    if (url.endsWith('/vb/api/auth/password/login/begin') || url.endsWith('/vb/api/auth/password/register/begin')) {
      return response({ body: { ceremony_id: 'ceremony', message: 'server-message' }, cookies: false })
    }
    // 既有用例复用 loginResponse 生成 Cookie；真正的 begin/finish 协议断言在专门用例里。
    if (url.endsWith('/vb/api/auth/password/login/finish') || url.endsWith('/vb/api/auth/password/register/finish')) {
      return fetchImpl(url.includes('/password/login/') ? 'http://localhost:4000/vb/api/auth/login' : url, options)
    }
    return fetchImpl(url, options)
  }
  const auth = createNativeAuth({
    server: 'http://localhost:4000',
    store,
    fetch,
    now,
    backend,
    opaque,
    device: { uuid: async () => '3d0ca0f1-62de-4ed2-9a93-3bfa4970e734', name: 'test-desktop' },
    syncCookies: async value => { synced.push(value) },
    clearCookies: async value => { cleared.push(value) },
  })
  return { auth, store, dir, synced, cleared }
}

test('认证配置按 web 客户端类型获取三方登录列表', async () => {
  const { auth } = await setup(async url => {
    if (url.endsWith('/vb/api/config')) {
      return response({ body: { values: { vb: {} } }, cookies: false })
    }
    if (url.endsWith('/vb/api/oauth/providers/public?client_type=web')) {
      return response({ body: { items: [{ code: 'google', client_type: 'web', name: 'Google', icon: 'google', flow: 'redirect' }] }, cookies: false })
    }
    throw new Error('unexpected request ' + url)
  })
  const config = await auth.fetchAuthConfig()
  assert.equal(config.providers.length, 1)
  assert.equal(config.providers[0].code, 'google')
})

test('三方授权地址由服务端签发，adopt 接管会话并广播登录态', async () => {
  const exp = Math.floor(Date.now() / 1000) + 900
  const calls = []
  const { auth, store, synced } = await setup(async (url, options) => {
    calls.push({ url, options })
    if (url.includes('/vb/api/auth/authorize/thirdparty')) {
      return response({ body: { auth_url: 'https://accounts.google.com/o/oauth2/v2/auth?client_id=x' }, cookies: false })
    }
    throw new Error('unexpected request ' + url)
  })
  const authUrl = await auth.authorizeThirdParty('google', 'http://localhost:4000/u')
  assert.match(authUrl, /^https:\/\/accounts\.google\.com\//)
  const authorize = calls.find(call => call.url.includes('/authorize/thirdparty'))
  assert.match(authorize.url, /provider=google/)
  assert.match(authorize.url, /client_type=web/)
  assert.match(authorize.url, /redirect=http%3A%2F%2Flocalhost%3A4000%2Fu/)
  await assert.rejects(() => auth.authorizeThirdParty(''), /未指定第三方登录提供商/)

  const next = credentialsFromCookies([
    { name: 'vb_access', value: jwt(UID_A, 'access', exp), secure: true, httpOnly: true },
    { name: 'vb_refresh', value: jwt(UID_A, 'refresh', exp + 86400), secure: true, httpOnly: true },
  ], Date.now())
  assert.ok(next)
  const state = await auth.adopt(next)
  assert.equal(state.signedIn, true)
  assert.equal(state.user.id, UID_A)
  assert.equal(synced.length, 1)
  assert.equal(store.current().user.id, UID_A)
})

test('会话 cookie 重建凭据：两个 token 必须同属一个用户', () => {
  const exp = Math.floor(Date.now() / 1000) + 900
  const next = credentialsFromCookies([
    { name: 'vb_access', value: jwt(UID_A, 'access', exp), secure: true, httpOnly: true },
    { name: 'vb_refresh', value: jwt(UID_A, 'refresh', exp + 86400), secure: true, httpOnly: true },
  ], Date.now())
  assert.ok(next)
  assert.equal(next.user.id, UID_A)
  assert.equal(next.accessCookie.name, 'vb_access')
  assert.equal(next.refreshCookie.name, 'vb_refresh')
  const mixed = credentialsFromCookies([
    { name: 'vb_access', value: jwt(UID_A, 'access', exp) },
    { name: 'vb_refresh', value: jwt(UID_B, 'refresh', exp) },
  ], Date.now())
  assert.equal(mixed, null)
  assert.equal(credentialsFromCookies([], Date.now()), null)
})

test('登录只从 Set-Cookie 取 token，ensure 使用原始 Bearer 并保存完整 Host 档案', async () => {
  const calls = []
  const { auth, store, synced } = await setup(async (url, options) => {
    calls.push({ url, options })
    if (url.endsWith('/vb/api/auth/login')) return loginResponse()
    if (url.endsWith('/api/nc/ensure')) {
      return response({
        body: {
          host_id: UID_A + '0007', host_ref: '0007', uid: UID_A,
          credential: deviceCredential(UID_A + '0007'),
        },
        cookies: false,
      })
    }
    throw new Error('unexpected request ' + url)
  })
  const state = await auth.loginPassword({ username: 'alice', password: 'secret' })
  assert.equal(state.signedIn, true)
  assert.equal(Object.hasOwn(state, 'accessToken'), false)
  const profile = await auth.ensureDevice()
  assert.equal(profile.host_id, UID_A + '0007')
  // 设备凭证不落壳（后端写 config.yaml）：返回值与档案都不含 credential。
  assert.equal(profile.credential, undefined)
  const ensure = calls.find(call => call.url.endsWith('/api/nc/ensure'))
  assert.match(ensure.options.headers.Authorization, /^Bearer eyJ/)
  const ensureBody = JSON.parse(ensure.options.body)
  assert.equal(ensureBody.client_name, 'test-desktop')
  assert.equal(ensureBody.client_os, process.platform)
  assert.equal(ensureBody.device_type, undefined)
  // 接入点自己声明凭证用在哪里（不继承登录来源）。
  assert.equal(ensureBody.client_type, 'cli')
  assert.match(ensureBody.client_id, /:cli$/)
  assert.equal(synced.length, 1)
  assert.deepEqual((await auth.ensureDevice()).host_id, UID_A + '0007')
  assert.equal(store.profile(UID_A).host_id, UID_A + '0007')
  assert.equal(store.profile(UID_A).credential, undefined)
})

test('过期 access token 的并发读取共用一次原生刷新，Cookie 同步一次', async () => {
  let now = 1_800_000_000_000
  let refreshCalls = 0
  let release
  const gate = new Promise(resolve => { release = resolve })
  const { auth, synced } = await setup(async url => {
    if (url.endsWith('/vb/api/auth/login')) return loginResponse(UID_A, Math.floor(now / 1000) + 1)
    if (url.endsWith('/vb/api/auth/refresh')) {
      refreshCalls++
      await gate
      return loginResponse(UID_A, Math.floor(now / 1000) + 1800)
    }
    throw new Error('unexpected ' + url)
  }, () => now)
  await auth.loginPassword({ username: 'alice', password: 'secret' })
  now += 2000
  const first = auth.accessToken()
  const second = auth.accessToken()
  await Promise.resolve()
  await Promise.resolve()
  release()
  const tokens = await Promise.all([first, second])
  assert.equal(refreshCalls, 1)
  assert.equal(tokens[0], tokens[1])
  assert.equal(synced.length, 2)
})

test('refresh 失效清除 token 与 Cookie，但保留原账户 Host 档案', async () => {
  let now = 1_800_000_000_000
  const { auth, store, cleared } = await setup(async url => {
    if (url.endsWith('/vb/api/auth/login')) return loginResponse(UID_A, Math.floor(now / 1000) + 1800)
    if (url.endsWith('/api/nc/ensure')) return response({
      body: { host_id: UID_A + '0001', uid: UID_A, credential: deviceCredential(UID_A + '0001') }, cookies: false,
    })
    if (url.endsWith('/vb/api/auth/refresh')) return response({ status: 401, body: { message: 'invalid token' }, cookies: false })
    throw new Error('unexpected ' + url)
  }, () => now)
  await auth.loginPassword({ username: 'alice', password: 'secret' })
  await auth.ensureDevice()
  await assert.rejects(() => auth.refresh(), /invalid token/)
  assert.equal(auth.state().signedIn, false)
  assert.equal(store.current(), null)
  assert.equal(store.profile(UID_A).host_id, UID_A + '0001')
  assert.equal(cleared.length, 1)
})

test('登录失败携带平台业务码（凭据错误 40104）', async () => {
  const { auth } = await setup(async url => {
    if (url.endsWith('/vb/api/auth/login')) {
      return response({ status: 401, body: { code: 40104, message: 'invalid credentials' }, cookies: false })
    }
    throw new Error('unexpected ' + url)
  })
  await assert.rejects(
    () => auth.loginPassword({ username: 'admin', password: 'wrong' }),
    (error) => {
      assert.equal(error.serverCode, 40104)
      assert.equal(error.message, 'invalid credentials')
      assert.equal(error.status, 401)
      return true
    },
  )
})

test('刷新后 uid 变化必须 fail closed，不允许旧 Host 漂移账户', async () => {
  const { auth, store } = await setup(async url => {
    if (url.endsWith('/vb/api/auth/login')) return loginResponse(UID_A)
    if (url.endsWith('/vb/api/auth/refresh')) return loginResponse(UID_B)
    throw new Error('unexpected ' + url)
  })
  await auth.loginPassword({ username: 'alice', password: 'secret' })
  await assert.rejects(() => auth.refresh(), /账户发生变化/)
  assert.equal(auth.state().signedIn, false)
  assert.equal(store.current(), null)
})

test('加密档案落盘不含明文 token/secret，登出后仍可恢复 Host profile', async () => {
  const { auth, store, dir } = await setup(async url => {
    if (url.endsWith('/vb/api/auth/login')) return loginResponse()
    if (url.endsWith('/api/nc/ensure')) return response({
      body: { host_id: UID_A + '0002', uid: UID_A, credential: deviceCredential(UID_A + '0002') }, cookies: false,
    })
    throw new Error('unexpected ' + url)
  })
  await auth.loginPassword({ username: 'alice', password: 'secret' })
  await auth.ensureDevice()
  const raw = fs.readFileSync(path.join(dir, 'session.json'), 'utf8')
  assert.doesNotMatch(raw, /client-secret/)
  assert.doesNotMatch(raw, /eyJhbGci/)
  await auth.signOut()
  assert.equal(store.current(), null)
  assert.equal(store.profile(UID_A).host_id, UID_A + '0002')
})

test('Cookie 解析与 Host 档案拒绝错误账户和短 Host ID', () => {
  const parsed = credentialsFromResponse(loginResponse(), { user: { id: UID_A } })
  assert.equal(parsed.user.id, UID_A)
  assert.equal(parsed.refreshCookie.path, '/vb/api/auth/refresh')
  // 凭证形态校验在后端 core/creds；壳只校验 Host 归属（uid 前缀 + 形态）。
  assert.throws(() => validateHostProfile('0001', UID_A), /Host ID/)
  assert.throws(() => validateHostProfile(UID_B + '0001', UID_A), /Host ID/)
  assert.throws(() => validateHostProfile(UID_A + '0000', UID_A), /Host ID/)
})

// ensure 出示本地凭证；服务端确认仍有效就 reused——不换代、不覆盖本地档案。
test('ensure 出示本地凭证，服务端 reused 时继续用本地那一张', async () => {
  const calls = []
  let issued = false
  const { auth, store } = await setup(async (url, options) => {
    calls.push({ url, options })
    if (url.endsWith('/vb/api/auth/login')) return loginResponse()
    if (url.endsWith('/api/nc/ensure')) {
      if (issued) return response({ body: { host_id: UID_A + '0007', host_ref: '0007', uid: UID_A, reused: true }, cookies: false })
      issued = true
      return response({
        body: { host_id: UID_A + '0007', host_ref: '0007', uid: UID_A, credential: deviceCredential(UID_A + '0007') },
        cookies: false,
      })
    }
    throw new Error('unexpected ' + url)
  })
  await auth.loginPassword({ username: 'alice', password: 'secret' })
  const first = await auth.ensureDevice()
  assert.equal(first.credential, undefined)

  const second = await auth.ensureDevice()
  assert.equal(second.credential, undefined)
  assert.equal(second.host_id, first.host_id)
  assert.equal(second.host_id, UID_A + '0007')
  const ensureBodies = calls.filter(call => call.url.endsWith('/api/nc/ensure')).map(call => JSON.parse(call.options.body))
  assert.equal(ensureBodies[0].credential, '')
  assert.equal(ensureBodies[1].credential, deviceCredential(UID_A + '0007'))
  assert.equal(store.profile(UID_A).credential, undefined)
})

// reused 只能配本地档案：服务端说复用但 host 对不上时 fail closed，不拿旧档案冒充。
test('reused 与本地档案不一致时 fail closed', async () => {
  const { auth } = await setup(async url => {
    if (url.endsWith('/vb/api/auth/login')) return loginResponse()
    if (url.endsWith('/api/nc/ensure')) {
      return response({ body: { host_id: UID_A + '0009', host_ref: '0009', uid: UID_A, reused: true }, cookies: false })
    }
    throw new Error('unexpected ' + url)
  })
  await auth.loginPassword({ username: 'alice', password: 'secret' })
  await assert.rejects(() => auth.ensureDevice(), /不一致/)
})
