'use strict'

const crypto = require('node:crypto')
const path = require('node:path')
const { createAuthStore } = require('./auth-store.cjs')
const { createNativeAuth } = require('./native-auth.cjs')
const { createElectronCookies } = require('./electron-cookies.cjs')
const { createDeviceIdentity } = require('./device-identity.cjs')
const { normalizeServer, credentialsFromCookies } = require('./auth-cookies.cjs')

// 远端登录配置拉不到时的降级形态：至少保留密码登录，其余登录方式与三方
// 一律按「未开启」处理。登录窗靠它把表单渲染出来（否则断网时整页空壳）。
// providers 必须是新数组：常量冻结，但数组内容仍可被调用方改写。
const FALLBACK_AUTH_CONFIG = Object.freeze({
  passwordLogin: true,
  emailCodeLogin: false,
  smsCodeLogin: false,
  registration: false,
  requireEmail: false,
  requirePhone: false,
  emailEnabled: false,
  smsEnabled: false,
  termsURL: '',
  privacyURL: '',
  providers: Object.freeze([]),
})

function createNativeApp({
  server,
  safeStorage,
  electronSession,
  userDataPath,
  backend,
  // backendCmd 是 aic-backend 子命令通道（(args, stdinJSON) => Promise<payload>）：
  // 设备凭证的派生与落盘在后端完成（core/creds），壳不直接调 /api/nc/ensure。
  backendCmd,
  waitConnected,
  showLogin,
  loadWorkspace,
  onChanged = () => {},
  fetch: fetchImpl,
  opaque,
  hostname = 'desktop',
}) {
  const base = normalizeServer(server)
  const serverKey = crypto.createHash('sha256').update(base).digest('hex').slice(0, 32)
  const store = createAuthStore({
    safeStorage,
    file: path.join(userDataPath, 'native-auth', serverKey + '.json'),
  })
  const cookies = createElectronCookies({ server: base, session: electronSession })
  const device = createDeviceIdentity({ file: path.join(userDataPath, 'device.uuid'), name: hostname })
  let active = false
  let activating = null
  let lastError = ''
  let lastErrorCode = ''
  let booted = false
  let authConfig = null
  // 平台可达性（与登录态是两件事）：登录窗的「已连接」必须同时满足
  // 「登录态有效」与「平台可达」——否则服务一关，窗口还写着「已连接」，
  // 用户以为一切正常（2026-11-28 实测：4002 已停，登录窗仍显示已连接）。
  // null = 尚未探测，不据此下结论（未探测时按登录态展示，不误报不可达）。
  let reachable = null
  // 本机设备（Session Host）连接状态：由主进程从 state.json 读出后告知
  // （native-app 是纯模块，不自己读盘）。null = 尚未探测。
  let deviceState = null

  const auth = createNativeAuth({
    server: base,
    fetch: fetchImpl,
    store,
    syncCookies: cookies.sync,
    clearCookies: cookies.clear,
    device,
    backend: backendCmd,
    opaque,
    onChanged: value => {
      onChanged(value)
      if (!value.signedIn) {
        active = false
        Promise.resolve(backend.stop()).catch(() => {}).then(() => showLogin(''))
      }
    },
  })

  function currentProfile() {
    return store.profile()
  }

  // 登录配置按需拉取并缓存；失败清缓存，下次重试重新拉（不缓存失败结果）。
  const fetchAuthConfig = () => {
    if (!authConfig) {
      authConfig = auth.fetchAuthConfig().catch(error => {
        authConfig = null
        throw error
      })
    }
    return authConfig
  }

  function state() {
    return {
      ...auth.state(),
      active,
      error: lastError,
      errorCode: lastErrorCode,
      host_id: currentProfile()?.host_id || '',
      server: base,
      reachable,
      device: deviceState,
    }
  }

  async function activate({ openWorkspace = true } = {}) {
    if (activating) return activating
    activating = (async () => {
      lastError = ''
      lastErrorCode = ''
      try {
        await auth.ensureDevice()
        if (!backend.alive()) {
          await backend.start()
        } else {
          const current = await waitConnected(0)
          if (!current?.connected) await backend.restart()
        }
        const status = await waitConnected(15000)
        if (!status?.connected) {
          await backend.stop()
          throw new Error(status?.last_error || 'Host 尚未连接，请检查网络与登录状态')
        }
        active = true
        if (openWorkspace) await loadWorkspace()
        return state()
      } catch (error) {
        active = false
        lastError = error.message || String(error)
        lastErrorCode = (error && error.code) || ''
        await backend.stop().catch(() => {})
        showLogin(lastError)
        throw error
      } finally {
        activating = null
      }
    })()
    return activating
  }

  async function init() {
    await store.init()
  }

  async function boot() {
    booted = true
    const current = await auth.restore()
    if (!current.signedIn) {
      showLogin('')
      return state()
    }
    try {
      return await activate()
    } catch (error) {
      // 不能把 ensure 的失败吞成一句「未连接」——必须留下真实原因。
      // 2026-12-10：ensure 子命令的 stdout 被配置告警污染 → JSON.parse 失败 →
      // 凭证写不进 config.yaml，后端一直 key is empty，界面却只显示「断连重连」。
      lastError = error?.message || String(error)
      lastErrorCode = error?.code || ''
      console.error('activate failed:', error)
      return state()
    }
  }

  async function login(method, input) {
    if (backend.alive()) await backend.stop()
    active = false
    if (auth.state().signedIn) await auth.signOut()
    if (!['loginPassword', 'loginCode', 'register'].includes(method)) throw new Error('非法登录方法')
    await auth[method](input)
    return activate()
  }

  async function switchAccount() {
    active = false
    lastError = ''
    lastErrorCode = ''
    await backend.stop()
    await auth.signOut()
    showLogin('')
    return state()
  }

  async function signOut({ remote = false } = {}) {
    lastError = ''
    lastErrorCode = ''
    await auth.signOut({ remote })
    active = false
    await backend.stop()
    showLogin('')
    return { ok: true }
  }

  async function openLogin() {
    active = false
    await backend.stop()
    showLogin('')
    return { ok: true }
  }

  // 三方登录：拿到授权地址，由主进程开窗口跳过去（应用内窗口完成后接管会话）。
  async function thirdPartyLogin(provider) {
    const redirect = `${base}/u`
    const authUrl = await auth.authorizeThirdParty(provider, redirect)
    return { auth_url: authUrl }
  }

  // 接管会话：三方授权完成后，会话 cookie 已落在 Electron 会话里。
  async function adoptSession() {
    const cookies = await cookies.pull()
    const next = credentialsFromCookies(cookies, Date.now())
    if (!next) return null
    await auth.adopt(next)
    return activate()
  }

  async function stop() {
    active = false
    await backend.stop()
    return state()
  }

  async function refresh() {
    return auth.refresh()
  }

  async function restart() {
    if (!auth.state().signedIn) {
      await backend.stop()
      return state()
    }
    await auth.ensureDevice()
    if (backend.alive()) await backend.restart()
    else return activate({ openWorkspace: false })
    const status = await waitConnected(20000)
    if (!status?.connected) throw new Error(status?.last_error || 'Host 重连失败')
    active = true
    return state()
  }

  function handleBackendFatal(error) {
    active = false
    lastError = error?.message || String(error)
    lastErrorCode = (error && error.code) || ''
    showLogin(lastError)
  }

  return {
    server: base,
    init,
    boot,
    state,
    currentProfile,
    activate,
    restart,
    refresh,
    signOut,
    openLogin,
    thirdPartyLogin,
    adoptSession,
    stop,
    switchAccount,
    loginPassword: input => login('loginPassword', input),
    loginCode: input => login('loginCode', input),
    register: input => login('register', input),
    sendCode: input => auth.sendCode(input),
    fetchAuthConfig: () => fetchAuthConfig(),
    // 拉不到远端配置时（断网/平台不可达）不整包失败：登录窗仍要拿到本地文案与
    // 状态，失败原因单独带回。整包失败会让登录窗退化成没有标签、没有按钮文字的
    // 空表单，只剩一条原始英文网络错误（2026-11-28 断网实测）。
    fetchAuthConfigSafe: async () => {
      try {
        return { config: await fetchAuthConfig(), error: null }
      } catch (error) {
        return {
          config: { ...FALLBACK_AUTH_CONFIG, providers: [] },
          error: {
            message: (error && error.message) || String(error),
            code: (error && error.code) || '',
          },
        }
      }
    },
    handleBackendFatal,
    // 平台可达性由主进程探测后告知（主进程有 probeRoot 与巡检循环，
    // native-app 自己不再发探测请求——避免两套探测口径不一致）。
    setReachable: value => {
      reachable = value === null || value === undefined ? null : !!value
    },
    // 设备状态由主进程告知（它才有 state.json 的读法）。
    setDeviceState: value => {
      deviceState = value ? { ...value } : null
    },
    get booted() { return booted },
  }
}

module.exports = { createNativeApp, FALLBACK_AUTH_CONFIG }
