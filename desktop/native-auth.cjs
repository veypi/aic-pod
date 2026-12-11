'use strict'

const {
  normalizeServer,
  serverURL,
  serverOrigin,
  credentialsFromResponse,
  publicAuthState,
  tokenUID,
  validateHostProfile,
} = require('./auth-cookies.cjs')

class NativeAuthError extends Error {
  constructor(message, { status = 0, code = 'auth_error', serverCode = 0 } = {}) {
    super(message)
    this.name = 'NativeAuthError'
    this.status = status
    this.code = code
    // 平台业务错误码（vigo 的 code，如 40104 凭据错误），登录页据此选本地化文案。
    this.serverCode = serverCode
  }
}

// client_os 原样上报（自由字符串，不做枚举映射）：桌面端就是 process.platform。
function clientOS() {
  return process.platform
}

function createNativeAuth({
  server,
  fetch: fetchImpl = globalThis.fetch,
  store,
  syncCookies = async () => {},
  clearCookies = async () => {},
  device,
  // backend 是 aic 子命令通道（(args, stdinJSON) => Promise<payload>）。
  // 设备凭证由后端统一落盘（core/creds → ~/.aic/config.yaml），壳不再自己存一份。
  backend,
  opaque = require('./opaque.cjs').createOpaque(),
  onChanged = () => {},
  now = () => Date.now(),
}) {
  const base = normalizeServer(server)
  let credentials = null
  let refreshing = null

  function state() {
    return publicAuthState(credentials)
  }

  function emit() {
    const value = state()
    onChanged(value)
    return value
  }

  async function restore() {
    credentials = store.current()
    if (credentials) {
      tokenUID(credentials.accessToken)
      await syncCookies(credentials)
    }
    return state()
  }

  // 桌面端声明自己的登录来源：同一台设备重复登录复用同一凭据（旧的随之失效），
  // 展示名用主机名；device 不可用时不声明，服务端按 User-Agent 推测。
  // client_type / client_os 只是自报（建议取值），服务端不做枚举校验。
  async function clientParams() {
    if (!device || typeof device.uuid !== 'function') return {}
    return {
      client_id: await device.uuid(),
      client_name: device.name || 'desktop',
      client_type: 'app',
      client_os: clientOS(),
    }
  }

  async function request(path, { method = 'GET', body, bearer, cookie, timeout = 20000 } = {}) {
    const headers = {
      Accept: 'application/json',
      Origin: serverOrigin(base),
      // 主进程默认 fetch 只带 "node"，平台无法据此命名设备；显式声明桌面端身份。
      'User-Agent': `aic-pod-desktop (${process.platform})`,
    }
    if (body !== undefined) headers['Content-Type'] = 'application/json'
    if (bearer) headers.Authorization = 'Bearer ' + bearer
    if (cookie) headers.Cookie = cookie
    let response
    try {
      response = await fetchImpl(serverURL(base, path), {
        method,
        headers,
        body: body === undefined ? undefined : JSON.stringify(body),
        redirect: 'error',
        cache: 'no-store',
        signal: AbortSignal.timeout(timeout),
      })
    } catch (error) {
      throw new NativeAuthError('平台请求失败: ' + error.message, { code: 'network_error' })
    }
    const text = await response.text()
    let payload = null
    if (text) {
      try { payload = JSON.parse(text) } catch (_) { payload = null }
    }
    if (!response.ok) {
      const message = payload?.message || payload?.error?.message || (typeof payload?.error === 'string' ? payload.error : '') || `服务返回 ${response.status}`
      const serverCode = Number(payload?.code || payload?.error?.code || 0)
      throw new NativeAuthError(message, {
        status: response.status,
        code: response.status === 401 ? 'authentication_required' : 'http_error',
        serverCode: Number.isFinite(serverCode) ? serverCode : 0,
      })
    }
    return { response, payload }
  }

  async function acceptAuthentication(response, payload) {
    const next = credentialsFromResponse(response, payload, now())
    const uid = tokenUID(next.accessToken)
    if (next.user.id !== uid) throw new NativeAuthError('登录用户身份不一致', { code: 'account_mismatch' })
    await store.saveLogin(next)
    credentials = next
    await syncCookies(credentials)
    return emit()
  }

  async function authenticate(path, body) {
    // 登录是用户主动操作：超时短一些（默认 20s 太长，用户只会觉得「没反应」）。
    const { response, payload } = await request(path, {
      method: 'POST',
      body: { ...body, ...(await clientParams()) },
      timeout: 10000,
    })
    return acceptAuthentication(response, payload)
  }

  async function callOpaque(method, args) {
    try {
      return await opaque.call(method, args)
    } catch (error) {
      throw new NativeAuthError(error.message || 'OPAQUE authentication failed', {
        status: error.status || 0,
        code: error.status === 401 ? 'authentication_required' : 'opaque_error',
        serverCode: error.serverCode || 0,
      })
    }
  }

  async function loginPassword({ username, password, tempToken }) {
    const first = await callOpaque('loginInit', [password])
    const body = { username, message: first.message, ...(await clientParams()) }
    if (tempToken) body.temp_token = tempToken
    const { payload: begin } = await request('/vb/api/auth/password/login/begin', {
      method: 'POST', body, timeout: 10000,
    })
    const final = await callOpaque('loginFinish', [first.id, begin.message])
    const { response, payload } = await request('/vb/api/auth/password/login/finish', {
      method: 'POST',
      body: { ceremony_id: begin.ceremony_id, message: final.message },
      timeout: 10000,
    })
    return acceptAuthentication(response, payload)
  }

  async function register(input) {
    const { password, tempToken, ...registration } = input
    const first = await callOpaque('registrationInit', [password])
    const body = { ...registration, message: first.message, ...(await clientParams()) }
    if (tempToken) body.temp_token = tempToken
    const { payload: begin } = await request('/vb/api/auth/password/register/begin', {
      method: 'POST', body, timeout: 10000,
    })
    const final = await callOpaque('registrationFinalize', [first.id, begin.message])
    const { response, payload } = await request('/vb/api/auth/password/register/finish', {
      method: 'POST',
      body: { ceremony_id: begin.ceremony_id, message: final.message },
      timeout: 10000,
    })
    return acceptAuthentication(response, payload)
  }

  async function refresh() {
    if (!credentials) throw new NativeAuthError('未登录', { status: 401, code: 'authentication_required' })
    if (refreshing) return refreshing
    const previous = credentials
    const uid = tokenUID(previous.accessToken)
    refreshing = (async () => {
      try {
        const { response, payload } = await request('/vb/api/auth/refresh', {
          method: 'POST',
          body: {},
          cookie: `${previous.refreshCookie.name}=${previous.refreshToken}`,
        })
        const next = credentialsFromResponse(response, payload, now())
        if (tokenUID(next.accessToken) !== uid || next.user.id !== uid) {
          throw new NativeAuthError('刷新后账户发生变化，已停止连接', { code: 'account_mismatch' })
        }
        await store.saveCredentials(next)
        credentials = next
        await syncCookies(credentials)
        return emit()
      } catch (error) {
        if (error.status === 401 || error.code === 'account_mismatch') {
          credentials = null
          await store.clearCredentials()
          await clearCookies(previous)
          emit()
        }
        throw error
      } finally {
        refreshing = null
      }
    })()
    return refreshing
  }

  async function accessToken() {
    if (!credentials) throw new NativeAuthError('登录已失效，请重新登录', { status: 401, code: 'authentication_required' })
    if (!credentials.expiresAt || credentials.expiresAt <= now() + 30000) await refresh()
    return credentials.accessToken
  }

  // 接入点自己声明凭证用在哪里（不继承登录来源）：clientType 取 cli / browser / vscode…，
  // clientId 是该接入点的稳定实例标识。同一登录会话下每个接入点一张派生凭证，
  // 同一接入点重复 ensure 复用同一行。
  //
  // 设备凭证的派生与落盘全部在后端（core/creds.Ensure）：它出示 config.yaml 里的现有
  // 凭证，服务端仍有效则幂等 reused（不换代、不换 secret，否则运行中的设备会因
  // K_tool 双端失配而验签失败），否则签发新凭证并写回 config.yaml。壳只保留
  // host_id / uid 元信息，不再自己存一份 credential。
  async function ensureDevice({ clientId, clientType = 'cli' } = {}) {
    if (!credentials) throw new NativeAuthError('未登录', { status: 401, code: 'authentication_required' })
    if (typeof backend !== 'function') throw new Error('缺少后端通道（aic ensure）')
    const uid = tokenUID(credentials.accessToken)
    if (!device || typeof device.uuid !== 'function') throw new Error('设备参考 UUID 不可用')
    const deviceUUID = await device.uuid()
    let payload
    try {
      payload = await backend(['ensure'], JSON.stringify({
        access_token: await accessToken(),
        device_uuid: deviceUUID,
        client_id: clientId || `${deviceUUID}:${clientType}`,
        client_name: device.name || 'desktop',
        client_type: clientType,
        client_os: clientOS(),
      }))
    } catch (error) {
      throw new NativeAuthError(error.message || 'ensure 失败', { status: error.status || 0, code: 'ensure_failed' })
    }
    const profile = { ...validateHostProfile(payload?.host_id, uid), client_type: clientType }
    const existing = store.profile(uid, clientType)
    if (payload?.reused && existing && existing.host_id !== profile.host_id) {
      throw new NativeAuthError('服务端复用的设备凭证与本地档案不一致', { code: 'profile_mismatch' })
    }
    await store.saveProfile(profile)
    return profile
  }

  async function signOut({ remote = false } = {}) {
    const previous = credentials
    if (remote && previous) {
      await request('/vb/api/auth/logout', {
        method: 'POST', body: {}, bearer: await accessToken(),
      })
    }
    credentials = null
    await store.clearCredentials()
    if (previous) await clearCookies(previous)
    return emit()
  }

  async function fetchAuthConfig() {
    const { payload } = await request('/vb/api/config')
    const values = payload?.values?.vb || {}
    const methods = Array.isArray(values['auth.login.methods']) ? values['auth.login.methods'] : ['password']
    const emailEnabled = !!values['email.enabled']
    const smsEnabled = !!values['sms.enabled']
    return {
      passwordLogin: methods.includes('password'),
      emailCodeLogin: methods.includes('email_code') && emailEnabled,
      smsCodeLogin: methods.includes('phone_code') && smsEnabled,
      registration: values['auth.registration.enabled'] !== false,
      requireEmail: !!values['auth.registration.require_email'],
      requirePhone: !!values['auth.registration.require_phone'],
      emailEnabled,
      smsEnabled,
      termsURL: values['auth.legal.terms_url'] || '',
      privacyURL: values['auth.legal.privacy_url'] || '',
      providers: await fetchProviders(),
    }
  }

  // 已启用的三方登录提供商（登录页只展示这些）。
  async function fetchProviders() {
    try {
      const { payload } = await request('/vb/api/oauth/providers/public?client_type=web')
      const items = Array.isArray(payload?.items) ? payload.items : []
      return items
        .map(item => ({ code: String(item.code || ''), name: String(item.name || item.code || ''), icon: String(item.icon || '') }))
        .filter(item => item.code)
    } catch (_) {
      return []
    }
  }

  // 第三方授权地址：跳转后由浏览器/应用内窗口完成授权，回调落在平台侧。
  async function authorizeThirdParty(provider, redirect) {
    const code = String(provider || '').trim()
    if (!code) throw new NativeAuthError('未指定第三方登录提供商', { code: 'invalid_provider' })
    const target = String(redirect || '')
    const identity = await clientParams()
    // 三方登录接口的 client_type 用于定位提供商配置，登录来源因此加 login_ 前缀。
    const identityQuery = Object.entries(identity)
      .map(([key, value]) => `&login_${key}=${encodeURIComponent(value)}`)
      .join('')
    const query = `/vb/api/auth/authorize/thirdparty?provider=${encodeURIComponent(code)}&client_type=web` +
      (target ? `&redirect=${encodeURIComponent(target)}` : '') + identityQuery
    const { payload } = await request(query)
    const url = payload?.auth_url
    if (!url) throw new NativeAuthError('服务端未返回授权地址', { code: 'no_auth_url' })
    return url
  }

  // 接管会话：第三方授权在应用内完成后，会话 cookie 已落在 Electron 会话里。
  async function adopt(next) {
    if (!next) throw new NativeAuthError('未找到可接管的会话', { status: 401, code: 'authentication_required' })
    const uid = tokenUID(next.accessToken)
    if (next.user.id !== uid) throw new NativeAuthError('登录用户身份不一致', { code: 'account_mismatch' })
    await store.saveLogin(next)
    credentials = next
    await syncCookies(credentials)
    return emit()
  }

  return {
    server: base,
    restore,
    state,
    refresh,
    accessToken,
    ensureDevice,
    fetchAuthConfig,
    authorizeThirdParty,
    adopt,
    signOut,
    loginPassword,
    loginCode: ({ type, target, code }) => authenticate('/vb/api/auth/login/code', { type, target, code }),
    register,
    sendCode: ({ type, target, purpose }) => request('/vb/api/verification/send', {
      method: 'POST', body: { type, target, purpose },
    }).then(() => ({ ok: true })),
  }
}

module.exports = { createNativeAuth, NativeAuthError }
