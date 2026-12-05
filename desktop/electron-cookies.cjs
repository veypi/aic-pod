'use strict'

const { serverURL } = require('./auth-cookies.cjs')

function toElectronCookie(server, cookie, now = Date.now()) {
  const result = {
    url: serverURL(server, cookie.path || '/'),
    name: cookie.name,
    value: cookie.value,
    path: cookie.path || '/',
    secure: !!cookie.secure,
    // 到期提示 cookie（vb_expires）必须保持非 HttpOnly：页面要读它判断有没有会话。
    httpOnly: !!cookie.httpOnly,
    sameSite: cookie.sameSite || 'strict',
  }
  if (cookie.expires > 0) result.expirationDate = cookie.expires / 1000
  else if (Number.isFinite(cookie.maxAge)) result.expirationDate = (now + cookie.maxAge * 1000) / 1000
  return result
}

function createElectronCookies({ server, session }) {
  const jar = session.defaultSession.cookies
  // 会话到期提示 cookie：随登录/刷新响应一起写进会话，页面据此判断有没有会话。
  const expiryCookies = credentials => (credentials.cookies || []).filter(cookie => cookie.name === 'vb_expires')
  async function sync(credentials) {
    for (const cookie of [credentials.accessCookie, credentials.refreshCookie, ...expiryCookies(credentials)]) {
      if (!cookie) continue
      await jar.set(toElectronCookie(server, cookie))
    }
    await jar.flushStore()
  }
  async function clear(credentials) {
    for (const cookie of [credentials.accessCookie, credentials.refreshCookie]) {
      if (!cookie) continue
      const item = toElectronCookie(server, cookie)
      await jar.remove(item.url, item.name)
    }
    await jar.remove(serverURL(server, '/'), 'vb_expires')
    await jar.flushStore()
  }
  // 读回当前站点的会话 cookie（第三方授权在应用内完成后据此接管会话）。
  async function pull() {
    const items = await jar.get({ url: serverURL(server, '/') })
    return items.map(item => ({
      name: item.name,
      value: item.value,
      path: item.path || '/',
      secure: !!item.secure,
      httpOnly: !!item.httpOnly,
      sameSite: item.sameSite || 'strict',
    }))
  }
  return { sync, clear, pull }
}

module.exports = { createElectronCookies, toElectronCookie }
