'use strict'

// 桌面安装 = 一个统一安装 bin 目录（默认 ~/.aic/bin）：
// 把随行的可执行文件软链进去，再把该目录加入用户 PATH。
//
//   aic            → resources/cli/aic                 （CLI + 桌面后端同一份）
//   cua-driver     → resources/cua/<plat>/cua-driver    （macOS 指向 CuaDriver.app 内的可执行文件）
//
// 只有**用户直接调用的命令**才进 PATH。agent-browser 与 Chrome for Testing 是 pod
// 拉起的内部运行时（MCP 服务 / 浏览器进程），不是用户命令，继续随包放在 resources
// 里，由 AIC_AGENT_BROWSER_PATH / AIC_BROWSER_PATH 指向，不进 bin 目录。
//
// 全部软链、不复制：Chrome / CuaDriver 体积大，且与 app 永远同版本，更新 app 即更新入口。
// 只在打包好的 app 里执行（dev 不装，避免把统一入口指向工作区构建）。
//
//   - Windows：HKCU\Environment 的用户 Path 追加该目录（reg query/add 保留原值，不用 setx）。
//   - macOS：~/.zprofile（已有 ~/.bash_profile 时一并追加）。
//   - Linux：~/.profile。
//   已配置就不再写；失败只记日志、不阻塞壳启动。

const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { execFileSync } = require('node:child_process')

const MARK = '# ivec cli (added by ivec desktop)'

function defaultRun(file, args) {
  return String(execFileSync(file, args, { encoding: 'utf8' }))
}

function profileFiles(platform, home) {
  if (platform === 'darwin') {
    const files = [path.join(home, '.zprofile')]
    const bash = path.join(home, '.bash_profile')
    if (fs.existsSync(bash)) files.push(bash)
    return files
  }
  return [path.join(home, '.profile')]
}

function appendToProfile(file, dir) {
  let text = ''
  try { text = fs.readFileSync(file, 'utf8') } catch {}
  if (text.includes(dir)) return false
  fs.mkdirSync(path.dirname(file), { recursive: true })
  fs.appendFileSync(file, `\nexport PATH="${dir}:$PATH" ${MARK}\n`)
  return true
}

function appendUserPath(dir, run) {
  let current = ''
  try {
    const out = String(run('reg', ['query', 'HKCU\\Environment', '/v', 'Path']))
    const match = out.match(/Path\s+REG_[A-Z_]+\s+(.*)/)
    current = match ? match[1].trim() : ''
  } catch { current = '' }
  const parts = current.split(';').map(s => s.trim()).filter(Boolean)
  if (parts.some(p => p.toLowerCase() === dir.toLowerCase())) return { ok: true }
  try {
    run('reg', ['add', 'HKCU\\Environment', '/v', 'Path', '/t', 'REG_EXPAND_SZ', '/d', [...parts, dir].join(';'), '/f'])
    return { ok: true }
  } catch (error) {
    return { ok: false, reason: error.message }
  }
}

// cuaExecutable 解析 cua-driver 的可执行文件（macOS 在 .app 内）。
function cuaExecutable(resourcesPath, platform) {
  const root = path.join(resourcesPath, 'cua', platform)
  if (platform === 'darwin') {
    const macos = path.join(root, 'CuaDriver.app', 'Contents', 'MacOS')
    try {
      const first = fs.readdirSync(macos).find(name => !name.startsWith('.'))
      return first ? path.join(macos, first) : null
    } catch { return null }
  }
  return path.join(root, platform === 'win32' ? 'cua-driver.exe' : 'cua-driver')
}

// entries 列出要链接的可执行文件（只保留实际存在的目标）。
function entries(resourcesPath, platform) {
  const exe = platform === 'win32' ? '.exe' : ''
  const list = [
    { name: 'aic' + exe, target: path.join(resourcesPath, 'cli', 'aic' + exe) },
    { name: 'cua-driver' + exe, target: cuaExecutable(resourcesPath, platform) },
  ]
  return list.filter(item => item.target && fs.existsSync(item.target))
}

// ensureInstallBin 建立统一 bin 目录并加入 PATH。
// 返回 { ok, binDir, linked, updated, action, reason? }。
function ensureInstallBin(options) {
  const {
    resourcesPath,
    platform = process.platform,
    home = os.homedir(),
    binDir = path.join(home, '.aic', 'bin'),
    run = defaultRun,
  } = options || {}
  if (!resourcesPath) return { ok: false, action: 'error', reason: '缺少 resourcesPath' }
  const items = entries(resourcesPath, platform)
  if (items.length === 0) {
    return { ok: false, binDir, action: 'error', reason: `随包可执行文件不存在：${resourcesPath}` }
  }

  const linked = []
  const updated = []
  try {
    fs.mkdirSync(binDir, { recursive: true })
    for (const item of items) {
      const dest = path.join(binDir, item.name)
      let current = null
      try { current = fs.readlinkSync(dest) } catch {}
      if (current === item.target) { linked.push(item.name); continue }
      fs.rmSync(dest, { force: true })
      fs.symlinkSync(item.target, dest)
      if (current) updated.push(item.name); else linked.push(item.name)
    }
  } catch (error) {
    return { ok: false, binDir, action: 'error', reason: error.message }
  }

  if (platform === 'win32') {
    const r = appendUserPath(binDir, run)
    if (!r.ok) return { ok: false, binDir, linked, action: 'error', reason: r.reason }
  } else {
    for (const file of profileFiles(platform, home)) appendToProfile(file, binDir)
  }
  return { ok: true, binDir, linked, updated, action: updated.length ? 'updated' : 'installed' }
}

module.exports = { ensureInstallBin, ensureCliOnPath: ensureInstallBin, appendUserPath, appendToProfile, entries, MARK }
