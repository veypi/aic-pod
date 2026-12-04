'use strict'

const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { randomUUID } = require('node:crypto')

const CHUNK_SIZE = 256 * 1024
const methods = ['stat', 'list', 'mkdir', 'create_file', 'remove', 'read_chunk', 'begin_write', 'write_chunk', 'commit_write', 'abort_write']

function createPageStorage(options = {}) {
  const root = path.resolve(options.root || path.join(os.homedir(), '.aic', 'page_storage'))
  const writes = new Map()
  let canonicalRoot = null

  async function realRoot() {
    if (!canonicalRoot) {
      canonicalRoot = (async () => {
        await fs.promises.mkdir(root, { recursive: true, mode: 0o700 })
        return await fs.promises.realpath(root)
      })()
    }
    return canonicalRoot
  }

  function logicalPath(value) {
    if (typeof value !== 'string' || !value.startsWith('/') || value.includes('\0')) {
      throw new Error('invalid page path')
    }
    const parts = value.split('/').filter(Boolean)
    if (parts.some(part => part === '.' || part === '..')) throw new Error('invalid page path')
    const resolved = path.resolve(root, ...parts)
    if (resolved !== root && !resolved.startsWith(root + path.sep)) throw new Error('page path escapes storage root')
    return resolved
  }

  function assertInside(value) {
    const resolved = path.resolve(value)
    if (resolved !== root && !resolved.startsWith(root + path.sep)) throw new Error('page path escapes storage root')
  }

  async function assertRealInside(value) {
    const base = await realRoot()
    const resolved = path.resolve(value)
    if (resolved !== base && !resolved.startsWith(base + path.sep)) throw new Error('page path escapes storage root')
  }

  async function ensureDirectory(target) {
    assertInside(target)
    await fs.promises.mkdir(root, { recursive: true, mode: 0o700 })
    const relative = path.relative(root, target)
    let current = root
    for (const part of relative.split(path.sep).filter(Boolean)) {
      current = path.join(current, part)
      try {
        const stat = await fs.promises.lstat(current)
        if (stat.isSymbolicLink()) {
          const real = await fs.promises.realpath(current)
          await assertRealInside(real)
          const linked = await fs.promises.stat(current)
          if (!linked.isDirectory()) throw new Error('not a directory')
        } else if (!stat.isDirectory()) {
          throw new Error('not a directory')
        }
      } catch (error) {
        if (error.code !== 'ENOENT') throw error
        await fs.promises.mkdir(current, { mode: 0o700 })
      }
    }
  }

  async function realExisting(target) {
    assertInside(target)
    const real = await fs.promises.realpath(target)
    await assertRealInside(real)
    return real
  }

  async function statOne(target) {
    let stat
    try {
      await realExisting(target)
      stat = await fs.promises.stat(target)
    } catch (error) {
      if (error.code === 'ENOENT') return { kind: 'none' }
      throw error
    }
    if (stat.isDirectory()) return { kind: 'directory', size: 0, mtime: 0 }
    if (!stat.isFile()) return { kind: 'none' }
    return { kind: 'file', size: stat.size, mtime: Math.floor(stat.mtimeMs) }
  }

  const handlers = {
    async stat(args) {
      return statOne(logicalPath(args.path))
    },

    async list(args) {
      const target = logicalPath(args.path)
      await realExisting(target)
      const entries = await fs.promises.readdir(target, { withFileTypes: true })
      const items = []
      for (const entry of entries) {
        const item = await statOne(path.join(target, entry.name))
        if (item.kind === 'file' || item.kind === 'directory') items.push({ name: entry.name, ...item })
      }
      return { items }
    },

    async mkdir(args) {
      await ensureDirectory(logicalPath(args.path))
      return { ok: true }
    },

    async create_file(args) {
      const target = logicalPath(args.path)
      await ensureDirectory(path.dirname(target))
      const current = await statOne(target)
      if (current.kind === 'directory') throw Object.assign(new Error('is a directory'), { code: 'EISDIR' })
      if (current.kind === 'none') {
        const handle = await fs.promises.open(target, 'a', 0o600)
        await handle.close()
      }
      return { ok: true }
    },

    async remove(args) {
      const target = logicalPath(args.path)
      if (target === root) throw new Error('cannot remove page storage root')
      const stat = await fs.promises.lstat(target)
      if (stat.isDirectory() && !stat.isSymbolicLink()) await fs.promises.rmdir(target)
      else await fs.promises.unlink(target)
      return { ok: true }
    },

    async read_chunk(args) {
      const target = logicalPath(args.path)
      await realExisting(target)
      const offset = Math.max(0, Math.floor(Number(args.offset) || 0))
      const length = Math.max(1, Math.min(CHUNK_SIZE, Math.floor(Number(args.length) || CHUNK_SIZE)))
      const handle = await fs.promises.open(target, 'r')
      try {
        const info = await handle.stat()
        if (!info.isFile()) throw Object.assign(new Error('not a file'), { code: 'EISDIR' })
        const buffer = Buffer.alloc(Math.min(length, Math.max(0, info.size - offset)))
        const { bytesRead } = await handle.read(buffer, 0, buffer.length, offset)
        return {
          data: buffer.subarray(0, bytesRead).toString('base64'),
          size: info.size,
          mtime: Math.floor(info.mtimeMs),
        }
      } finally {
        await handle.close()
      }
    },

    async begin_write(args) {
      const target = logicalPath(args.path)
      const parent = path.dirname(target)
      await ensureDirectory(parent)
      const id = randomUUID()
      const temporary = path.join(parent, `.${path.basename(target)}.${id}.tmp`)
      const handle = await fs.promises.open(temporary, 'wx', 0o600)
      writes.set(id, { handle, target, temporary })
      return { id }
    },

    async write_chunk(args) {
      const session = writes.get(String(args.id || ''))
      if (!session) throw new Error('invalid page write session')
      const data = String(args.data || '')
      if (data.length % 4 || !/^[A-Za-z0-9+/]*={0,2}$/.test(data)) throw new Error('invalid page chunk')
      const buffer = Buffer.from(data, 'base64')
      if (buffer.length > CHUNK_SIZE) throw new Error('page chunk too large')
      await session.handle.write(buffer)
      return { ok: true }
    },

    async commit_write(args) {
      const id = String(args.id || '')
      const session = writes.get(id)
      if (!session) throw new Error('invalid page write session')
      await session.handle.sync()
      await session.handle.close()
      await fs.promises.rename(session.temporary, session.target)
      writes.delete(id)
      return { ok: true }
    },

    async abort_write(args) {
      const id = String(args.id || '')
      const session = writes.get(id)
      if (!session) return { ok: true }
      writes.delete(id)
      try { await session.handle.close() } catch (_) { /* already closed */ }
      try { await fs.promises.unlink(session.temporary) } catch (error) { if (error.code !== 'ENOENT') throw error }
      return { ok: true }
    },
  }

  return {
    root,
    methods,
    async call(method, args) {
      const handler = handlers[method]
      if (!handler) throw new Error('unsupported page storage method')
      return handler(args || {})
    },
    async close() {
      for (const id of [...writes.keys()]) await handlers.abort_write({ id })
    },
  }
}

module.exports = { createPageStorage, pageStorageMethods: methods, pageStorageChunkSize: CHUNK_SIZE }
