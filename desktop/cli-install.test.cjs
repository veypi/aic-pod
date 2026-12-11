'use strict'

const test = require('node:test')
const assert = require('node:assert')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { ensureInstallBin, appendUserPath, appendToProfile, entries } = require('./cli-install.cjs')

// fixture 搭一个假 resources 目录（cli/aic、cua-driver）与独立 home。
// agent-browser 已不随包分发（browser 包用预装的 bin/browser），也不进 PATH。
function fixture(platform = 'linux') {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'aic-install-bin-'))
  const resourcesPath = path.join(root, 'resources')
  const home = path.join(root, 'home')
  const binDir = path.join(home, '.aic', 'bin')
  const exe = platform === 'win32' ? '.exe' : ''
  const write = (rel) => {
    const file = path.join(resourcesPath, rel)
    fs.mkdirSync(path.dirname(file), { recursive: true })
    fs.writeFileSync(file, '#!/bin/sh\n')
  }
  write(`cli/aic${exe}`)
  if (platform === 'darwin') write('cua/darwin/CuaDriver.app/Contents/MacOS/CuaDriver')
  else write(`cua/${platform}/cua-driver${exe}`)
  return { root, resourcesPath, home, binDir, exe }
}

test('统一 bin 目录：只放用户命令（aic / cua-driver），并写入 PATH 配置', () => {
  const f = fixture('linux')
  const res = ensureInstallBin({ resourcesPath: f.resourcesPath, platform: 'linux', home: f.home })
  assert.equal(res.ok, true)
  for (const name of ['aic', 'cua-driver']) {
    const dest = path.join(f.binDir, name)
    assert.equal(fs.lstatSync(dest).isSymbolicLink(), true, `${name} 应是软链`)
  }
  // 只安装用户命令：bin 目录里恰好两个链接
  assert.deepEqual(fs.readdirSync(f.binDir).sort(), ['aic', 'cua-driver'])
  // aic 指向随包二进制（不复制、不另起名字）
  assert.equal(fs.readlinkSync(path.join(f.binDir, 'aic')), path.join(f.resourcesPath, 'cli', 'aic'))
  // PATH 配置包含统一 bin 目录
  const profile = fs.readFileSync(path.join(f.home, '.profile'), 'utf8')
  assert.ok(profile.includes(f.binDir))
})

test('macOS：cua-driver 指向 CuaDriver.app 内的可执行文件，写 ~/.zprofile', () => {
  const f = fixture('darwin')
  const res = ensureInstallBin({ resourcesPath: f.resourcesPath, platform: 'darwin', home: f.home })
  assert.equal(res.ok, true)
  // 软链目标是 path.join 拼的，Windows 上是反斜杠 → 断言前归一为正斜杠，
  // 否则该用例只在 mac/linux 过（2026-12-12 CI windows job 挂了）。
  const link = fs.readlinkSync(path.join(f.binDir, 'cua-driver')).replace(/\\/g, '/')
  assert.match(link, /CuaDriver\.app\/Contents\/MacOS\/CuaDriver$/)
  assert.ok(fs.readFileSync(path.join(f.home, '.zprofile'), 'utf8').includes(f.binDir))
})

test('幂等：重跑不重建链接；目标变化才更新', () => {
  const f = fixture('linux')
  const opts = { resourcesPath: f.resourcesPath, platform: 'linux', home: f.home }
  ensureInstallBin(opts)
  const dest = path.join(f.binDir, 'aic')
  const first = fs.lstatSync(dest).mtimeMs
  const again = ensureInstallBin(opts)
  assert.deepEqual(again.updated, [])
  assert.equal(fs.lstatSync(dest).mtimeMs, first)

  // 换一份 resources（模拟 app 更新）→ 链接必须跟随更新
  const next = fixture('linux')
  const moved = ensureInstallBin({ ...opts, resourcesPath: next.resourcesPath })
  assert.ok(moved.updated.includes('aic'))
  assert.equal(fs.readlinkSync(dest), path.join(next.resourcesPath, 'cli', 'aic'))
})

test('没有任何随包可执行文件 → error', () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'aic-install-empty-'))
  const res = ensureInstallBin({ resourcesPath: root, platform: 'linux', home: root })
  assert.equal(res.ok, false)
  assert.equal(res.action, 'error')
})

test('Windows：统一 bin 目录加入用户 PATH（保留原值，不重复追加）', () => {
  const f = fixture('win32')
  const calls = []
  const run = (file, args) => {
    calls.push([file, ...args].join(' '))
    if (file === 'reg' && args[0] === 'query') return '    Path    REG_EXPAND_SZ    C:\\Windows\\system32'
    return ''
  }
  const res = ensureInstallBin({ resourcesPath: f.resourcesPath, platform: 'win32', home: f.home, run })
  assert.equal(res.ok, true)
  assert.ok(fs.existsSync(path.join(f.binDir, 'aic.exe')))
  const add = calls.find(c => c.startsWith('reg add'))
  assert.ok(add.includes('C:\\Windows\\system32'))
  assert.ok(add.includes(f.binDir))
})

test('appendUserPath / appendToProfile 幂等', () => {
  const runExisting = (file, args) => {
    if (args[0] === 'query') return '    Path    REG_SZ    C:\\ivec\\bin;C:\\other'
    throw new Error('不该再写注册表')
  }
  assert.equal(appendUserPath('C:\\ivec\\bin', runExisting).ok, true)

  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'aic-profile-'))
  const file = path.join(dir, '.profile')
  assert.equal(appendToProfile(file, '/opt/ivec/bin'), true)
  assert.equal(appendToProfile(file, '/opt/ivec/bin'), false)
  assert.equal(fs.readFileSync(file, 'utf8').match(/opt\/ivec\/bin/g).length, 1)
})

test('entries 只保留实际存在的目标', () => {
  const f = fixture('linux')
  const names = entries(f.resourcesPath, 'linux').map(e => e.name)
  assert.deepEqual(names.sort(), ['aic', 'cua-driver'])
})
