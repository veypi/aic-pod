'use strict'

const test = require('node:test')
const assert = require('node:assert/strict')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { createPageStorage } = require('./page-storage.cjs')

async function fixture(t) {
  const parent = await fs.promises.mkdtemp(path.join(os.tmpdir(), 'ivec-page-storage-'))
  const storage = createPageStorage({ root: path.join(parent, 'page_storage') })
  t.after(async () => {
    await storage.close()
    await fs.promises.rm(parent, { recursive: true, force: true })
  })
  return storage
}

async function write(storage, logical, bytes) {
  const { id } = await storage.call('begin_write', { path: logical })
  const data = Buffer.from(bytes)
  for (let offset = 0; offset < data.length; offset += 256 * 1024) {
    await storage.call('write_chunk', { id, data: data.subarray(offset, offset + 256 * 1024).toString('base64') })
  }
  await storage.call('commit_write', { id })
}

async function read(storage, logical) {
  const info = await storage.call('stat', { path: logical })
  const out = Buffer.alloc(info.size)
  let offset = 0
  while (offset < info.size) {
    const result = await storage.call('read_chunk', { path: logical, offset, length: Math.min(256 * 1024, info.size - offset) })
    const chunk = Buffer.from(result.data, 'base64')
    chunk.copy(out, offset)
    offset += chunk.length
  }
  return out
}

test('page storage persists chunked binary in one device root', async t => {
  const storage = await fixture(t)
  const bytes = Buffer.alloc(300 * 1024 + 17)
  for (let i = 0; i < bytes.length; i++) bytes[i] = i % 251
  await write(storage, '/attachments/a/data.bin', bytes)
  assert.deepEqual(await read(storage, '/attachments/a/data.bin'), bytes)
  assert.equal((await storage.call('stat', { path: '/attachments' })).kind, 'directory')
  const listing = await storage.call('list', { path: '/attachments/a' })
  assert.deepEqual(listing.items.map(item => item.name), ['data.bin'])
  assert.equal(await fs.promises.readFile(path.join(storage.root, 'attachments', 'a', 'data.bin')).then(b => b.length), bytes.length)
  assert.equal(storage.root.endsWith(path.join('page_storage')), true)
})

test('abort preserves the previous file and empty commit truncates', async t => {
  const storage = await fixture(t)
  await write(storage, '/note.txt', 'before')
  const { id } = await storage.call('begin_write', { path: '/note.txt' })
  await storage.call('write_chunk', { id, data: Buffer.from('broken').toString('base64') })
  await storage.call('abort_write', { id })
  assert.equal((await read(storage, '/note.txt')).toString(), 'before')
  await write(storage, '/note.txt', '')
  assert.equal((await storage.call('stat', { path: '/note.txt' })).size, 0)
})

test('page paths cannot escape the dedicated root', async t => {
  const storage = await fixture(t)
  await assert.rejects(storage.call('mkdir', { path: '/../outside' }), /invalid page path/)
  await storage.call('mkdir', { path: '/tmp/absolute' })
  assert.equal((await storage.call('stat', { path: '/tmp/absolute' })).kind, 'directory')
  assert.equal((await fs.promises.stat(path.join(storage.root, 'tmp', 'absolute'))).isDirectory(), true)
  await assert.rejects(storage.call('stat', { path: '/a\0b' }), /invalid page path/)
})

test('create/list/remove follow PageFS primitives', async t => {
  const storage = await fixture(t)
  await storage.call('create_file', { path: '/empty.txt' })
  assert.equal((await storage.call('stat', { path: '/empty.txt' })).size, 0)
  await storage.call('mkdir', { path: '/dir/child' })
  await storage.call('remove', { path: '/dir/child' })
  await storage.call('remove', { path: '/dir' })
  await storage.call('remove', { path: '/empty.txt' })
  assert.equal((await storage.call('stat', { path: '/empty.txt' })).kind, 'none')
})
