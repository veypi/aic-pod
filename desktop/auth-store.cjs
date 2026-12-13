'use strict'

const fs = require('node:fs')
const path = require('node:path')

// 档案版本：3 = 明文 0600 JSON（不再依赖系统 Keychain）。旧加密档案整体作废，
// 桌面端升级后需要重新登录并重新 ensure。
const STORE_VERSION = 3

// 每台服务器一个本地档案：accounts 按 uid 隔离；只有 currentUID 指向的账户持有
// Web token。Host 档案按接入点（cli / browser / vscode…）分别保存——每个接入点
// 一张派生凭证。文件权限固定为 0600；不再使用 safeStorage，避免 macOS Keychain 授权弹窗。
function createAuthStore({ file }) {
  let state = { version: STORE_VERSION, currentUID: '', accounts: {} }
  let queue = Promise.resolve()

  async function init() {
    try {
      const decoded = JSON.parse(await fs.promises.readFile(file, 'utf8'))
      // 旧版本档案直接作废（保留空 state），让用户重新登录并重新 ensure。
      if (decoded?.version !== STORE_VERSION || typeof decoded.accounts !== 'object' || decoded.accounts === null) return
      state = {
        version: STORE_VERSION,
        currentUID: typeof decoded.currentUID === 'string' ? decoded.currentUID : '',
        accounts: decoded.accounts,
      }
      if (state.currentUID && !state.accounts[state.currentUID]?.credentials) state.currentUID = ''
    } catch (error) {
      if (error.code === 'ENOENT') return
      throw new Error('无法读取登录档案: ' + error.message)
    }
  }

  function snapshot() {
    return structuredClone(state)
  }

  function current() {
    const account = state.accounts[state.currentUID]
    return account?.credentials ? structuredClone(account.credentials) : null
  }

  // profile 按接入点取；默认 cli（当前唯一的接入点）。
  function profile(uid = state.currentUID, clientType = 'cli') {
    const value = state.accounts[uid]?.profiles?.[clientType]
    return value ? structuredClone(value) : null
  }

  function commit(mutator) {
    const run = queue.then(async () => {
      const next = structuredClone(state)
      const result = mutator(next)
      const plaintext = JSON.stringify(next)
      await fs.promises.mkdir(path.dirname(file), { recursive: true, mode: 0o700 })
      // mkdir 的 mode 只约束新建目录；已有目录也要收敛到 0700。
      await fs.promises.chmod(path.dirname(file), 0o700)
      const temp = file + '.tmp-' + process.pid + '-' + Math.random().toString(16).slice(2)
      try {
        await fs.promises.writeFile(temp, plaintext, { mode: 0o600 })
        await fs.promises.rename(temp, file)
      } finally {
        await fs.promises.rm(temp, { force: true }).catch(() => {})
      }
      state = next
      return result
    })
    queue = run.then(() => {}, () => {})
    return run
  }

  async function saveLogin(credentials) {
    const uid = credentials?.user?.id
    if (!/^[0-9a-f]{32}$/.test(String(uid || ''))) throw new Error('登录响应缺少有效用户 ID')
    await commit(next => {
      const previousUID = next.currentUID
      if (previousUID && previousUID !== uid && next.accounts[previousUID]) {
        delete next.accounts[previousUID].credentials
      }
      const previous = next.accounts[uid] || {}
      next.accounts[uid] = { ...previous, credentials: structuredClone(credentials) }
      next.currentUID = uid
    })
  }

  async function saveCredentials(credentials) {
    const uid = state.currentUID
    if (!uid || credentials?.user?.id !== uid) throw new Error('不能跨账户更新登录凭证')
    await commit(next => {
      next.accounts[uid].credentials = structuredClone(credentials)
    })
  }

  // saveProfile 按接入点保存 Host 档案（value.client_type 决定键）。
  async function saveProfile(value) {
    const uid = state.currentUID
    if (!uid || value?.uid !== uid) throw new Error('不能跨账户保存 Host 档案')
    const clientType = String(value.client_type || 'cli')
    await commit(next => {
      const account = next.accounts[uid] || {}
      const profiles = { ...(account.profiles || {}), [clientType]: structuredClone(value) }
      next.accounts[uid] = { ...account, profiles }
    })
  }

  async function clearCredentials() {
    const uid = state.currentUID
    if (!uid) return
    await commit(next => {
      if (next.accounts[uid]) delete next.accounts[uid].credentials
      next.currentUID = ''
    })
  }

  return { init, snapshot, current, profile, saveLogin, saveCredentials, saveProfile, clearCredentials }
}

module.exports = { createAuthStore }
