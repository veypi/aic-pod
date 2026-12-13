'use strict'

const test = require('node:test')
const assert = require('node:assert')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { createAuthStore } = require('./auth-store.cjs')

const UID = '0123456789abcdef0123456789abcdef'

function credentials() {
  return {
    user: { id: UID, username: 'alice' },
    accessToken: 'access-token',
    refreshToken: 'refresh-token',
  }
}

test('登录档案以明文 JSON 落盘，目录 0700、文件 0600，可直接恢复', async t => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'aic-auth-store-'))
  t.after(() => fs.rmSync(root, { recursive: true, force: true }))
  const dir = path.join(root, 'native-auth')
  const file = path.join(dir, 'session.json')
  fs.mkdirSync(dir)
  fs.chmodSync(dir, 0o755)
  const store = createAuthStore({ file })
  await store.init()
  await store.saveLogin(credentials())

  const saved = JSON.parse(await fs.promises.readFile(file, 'utf8'))
  assert.equal(saved.version, 3)
  assert.equal(saved.currentUID, UID)
  assert.equal(saved.accounts[UID].credentials.accessToken, 'access-token')
  assert.equal(saved.accounts[UID].credentials.refreshToken, 'refresh-token')
  assert.equal(fs.statSync(dir).mode & 0o777, 0o700)
  assert.equal(fs.statSync(file).mode & 0o777, 0o600)

  const restored = createAuthStore({ file })
  await restored.init()
  assert.deepEqual(restored.current(), credentials())
})

test('旧 safeStorage 加密档案直接作废，不阻塞启动', async t => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'aic-auth-store-old-'))
  t.after(() => fs.rmSync(root, { recursive: true, force: true }))
  const file = path.join(root, 'session.json')
  await fs.promises.writeFile(file, JSON.stringify({ version: 2, data: 'encrypted' }))

  const store = createAuthStore({ file })
  await store.init()
  assert.equal(store.current(), null)
})
