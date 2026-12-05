'use strict'

const test = require('node:test')
const assert = require('node:assert')
const { EventEmitter } = require('node:events')
const { PassThrough } = require('node:stream')
const { attachHostRPC, safeError } = require('./host-rpc.cjs')

function fakeChild() {
  const child = new EventEmitter()
  child.stdout = new PassThrough()
  child.stdin = new PassThrough()
  child.stdin.destroyed = false
  child.killed = false
  return child
}

function oneFrame(child) {
  return new Promise(resolve => {
    let data = ''
    child.stdin.once('data', chunk => {
      data += chunk.toString()
      resolve(JSON.parse(data))
    })
  })
}

test('stdio RPC 只响应 host_bootstrap，其余方法明确拒绝', async () => {
  const child = fakeChild()
  const rpc = attachHostRPC(child, {
    bootstrap: async () => ({ host_id: 'a'.repeat(32) + '0001', credential: 'a'.repeat(32) + '0001.h.p.s.secret' }),
  })
  let response = oneFrame(child)
  child.stdout.write(JSON.stringify({ id: '1', method: 'host_bootstrap' }) + '\n')
  const result = (await response).result
  assert.equal(result.host_id, 'a'.repeat(32) + '0001')
  assert.match(result.credential, /secret$/)

  response = oneFrame(child)
  child.stdout.write(JSON.stringify({ id: '2', method: 'access_token' }) + '\n')
  assert.match((await response).error, /unsupported/)
  rpc.close()
  child.stdout.end()
})

test('非法 stdout 日志行显式报协议错误，错误回执不泄漏 JWT', async () => {
  const child = fakeChild()
  const errors = []
  const rpc = attachHostRPC(child, {
    bootstrap: async () => { throw new Error('failed eyJhbGciOiJIUzI1NiJ9.eyJ1aWQiOiJ4In0.c2ln') },
    onError: error => errors.push(error),
  })
  child.stdout.write('console log must not mix with rpc\n')
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(errors.length, 1)
  assert.match(errors[0].message, /非法控制帧/)
  const pending = oneFrame(child)
  child.stdout.write(JSON.stringify({ id: 'x', method: 'host_bootstrap' }) + '\n')
  const response = await pending
  assert.doesNotMatch(response.error, /eyJhbGci/)
  assert.match(response.error, /redacted jwt/)
  rpc.close()
  child.stdout.end()
})

test('safeError 清理 JWT', () => {
  const value = safeError(new Error('bad eyJhbGciOiJIUzI1NiJ9.eyJ1aWQiOiJ4In0.c2ln'))
  assert.doesNotMatch(value, /eyJhbGci/)
})
