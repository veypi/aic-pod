'use strict'

// 断网/平台不可达时桌面端的降级行为（2026-11-28 实测）：
//   - 登录窗不能变成没有标签、没有按钮文字的空壳（只剩一条原始英文网络错误）；
//   - 远端登录配置拉不到时，本地降级配置仍要能渲染出表单，并给出可重试入口；
//   - 错误文案走本机码（native.network_error），不直出原始英文。

const test = require('node:test')
const assert = require('node:assert')
const fs = require('node:fs')
const path = require('node:path')
const { createNativeApp, FALLBACK_AUTH_CONFIG } = require('./native-app.cjs')

const LOGIN_HTML = path.join(__dirname, 'settings-ui', 'login.html')

async function setupWithFetch(fetchImpl) {
  const dir = fs.mkdtempSync(path.join(require('node:os').tmpdir(), 'aic-cfg-'))
  const app = createNativeApp({
    server: 'http://localhost:4000',
    electronSession: { defaultSession: { cookies: { set: async () => {}, remove: async () => {}, flushStore: async () => {} } } },
    userDataPath: dir,
    backend: { alive: () => false, stop: async () => {}, start: async () => {}, restart: async () => {} },
    waitConnected: async () => ({ connected: false }),
    showLogin: () => {},
    loadWorkspace: async () => {},
    fetch: fetchImpl,
  })
  await app.init()
  return app
}

test('远端登录配置拉不到时返回降级配置与错误码，不让调用方整包失败', async () => {
  const app = await setupWithFetch(async () => {
    throw new Error('fetch failed')
  })
  const result = await app.fetchAuthConfigSafe()
  assert.equal(result.error.code, 'network_error')
  assert.match(result.error.message, /fetch failed/)
  // 降级配置仍能渲染出密码登录表单。
  assert.equal(result.config.passwordLogin, true)
  assert.equal(result.config.emailCodeLogin, false)
  assert.equal(result.config.smsCodeLogin, false)
  assert.equal(result.config.providers.length, 0)
  assert.equal(result.config.registration, false)
})

test('降级配置是冻结常量，调用方改动不得污染后续请求', async () => {
  const app = await setupWithFetch(async () => { throw new Error('fetch failed') })
  const result = await app.fetchAuthConfigSafe()
  result.config.passwordLogin = false
  result.config.providers.push({ code: 'x' })
  const again = await app.fetchAuthConfigSafe()
  assert.equal(again.config.passwordLogin, true)
  assert.equal(again.config.providers.length, 0)
  assert.equal(FALLBACK_AUTH_CONFIG.passwordLogin, true)
})

test('登录配置可正常拉取时不产生错误', async () => {
  const app = await setupWithFetch(async (url) => {
    if (String(url).includes('/vb/api/config')) {
      return {
        ok: true,
        status: 200,
        headers: { getSetCookie: () => [] },
        text: async () => JSON.stringify({
          values: {
            vb: {
              'auth.login.methods': ['password', 'email_code'],
              'email.enabled': true,
              'auth.registration.enabled': true,
            },
          },
        }),
      }
    }
    return { ok: true, status: 200, headers: { getSetCookie: () => [] }, text: async () => '{}' }
  })
  const result = await app.fetchAuthConfigSafe()
  assert.equal(result.error, null)
  assert.equal(result.config.passwordLogin, true)
  assert.equal(result.config.emailCodeLogin, true)
  assert.equal(result.config.registration, true)
})

test('桌面第三方登录只向 OAuth state 传站内 /u，不回退到 vbase 首页', async () => {
  let authorizeURL = ''
  const app = await setupWithFetch(async (url) => {
    if (String(url).includes('/vb/api/auth/authorize/thirdparty')) {
      authorizeURL = String(url)
      return {
        ok: true, status: 200, headers: { getSetCookie: () => [] },
        text: async () => JSON.stringify({ auth_url: 'https://example.com/oauth' }),
      }
    }
    throw new Error('unexpected request ' + url)
  })
  await app.thirdPartyLogin('wechat')
  const target = new URL(authorizeURL)
  assert.equal(target.searchParams.get('redirect'), '/u')
  assert.equal(target.searchParams.get('provider'), 'wechat')
})

test('登录窗包含本机网络错误文案与重试入口', () => {
  const html = fs.readFileSync(LOGIN_HTML, 'utf8')
  const l10n = JSON.parse(fs.readFileSync(path.join(__dirname, '..', 'client-bridge', 'l10n.json'), 'utf8'))
  for (const locale of ['zh-CN', 'en-US']) {
    assert.ok(l10n[locale]['native.network_error'], locale + ' 缺 native.network_error')
  }
  // 重试按钮存在且默认隐藏（只在配置拉取失败时显示）。
  assert.match(html, /id="retryConfig"/)
  assert.match(html, /hidden/)
  // 错误文案按本机码命名空间查，不与平台业务码混用。
  assert.match(html, /native\./)
})

test('平台恢复后登录窗必须清掉上一次的网络错误（2026-11-28 实测回归）', () => {
  const html = fs.readFileSync(LOGIN_HTML, 'utf8')
  // 错误区既写又清：远端配置已拉到、也没有连接错误时，必须擦掉旧文案——
  // 否则界面上挂着「无法连接平台服务器」，而三方按钮已经渲染出来了。
  assert.match(html, /else\s*\{\s*error\(''\)\s*\}/, '缺少「无错误时清空错误区」分支')
  // 未登录时不展示上一次的连接错误（那是登录态才有的语义）。
  assert.match(html, /state\.signedIn && state\.error/, '未登录时不应显示 state.error')
})

test('登录失败要有即时反馈，且错误提示不被后续刷新擦掉（2026-11-29 实测回归）', () => {
  const html = fs.readFileSync(LOGIN_HTML, 'utf8')
  // 按下后按钮立刻变「正在连接…」并禁用——否则用户只会觉得「点了没反应」。
  assert.match(html, /login\.connecting/, '缺少登录中的即时反馈文案')
  // 登录失败后不得再 bootstrap：重载会擦掉刚显示的错误，断网时还要再等一轮超时。
  assert.doesNotMatch(html, /catch \(e\) \{[^}]*await bootstrap\(\)/, '登录失败后不应再 bootstrap')
})
