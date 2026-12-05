// HarmonyOS 壳偏好（主题 / 语言）纯逻辑测试。
// ArkTS 不能直接跑在 node 上，这里把纯逻辑模块（shared/Preferences.ets、bridge/BridgeScript.ets）
// 原样复制成 .ts 后用 node 的类型擦除加载，测的是仓库里真实的源码，不是副本。
import assert from 'node:assert/strict';
import { mkdtempSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { basename, dirname, join, relative, resolve } from 'node:path';
import { test } from 'node:test';
import { fileURLToPath, pathToFileURL } from 'node:url';
import vm from 'node:vm';

const HERE = dirname(fileURLToPath(import.meta.url));
const ETS = resolve(HERE, '../entry/src/main/ets');

const tempDir = mkdtempSync(join(tmpdir(), 'harmony-prefs-'));
writeFileSync(join(tempDir, 'package.json'), JSON.stringify({ type: 'module' }));

const loaded = new Map();

// node 的类型擦除不区分「只用作类型」的具名导入，这里按依赖源码里的声明把导入拆成 type / value 两段。
function declaredTypes(source) {
  const names = new Set();
  const pattern = /export\s+(?:interface|type)\s+([A-Za-z_$][\w$]*)/g;
  let match = pattern.exec(source);
  while (match !== null) {
    names.add(match[1]);
    match = pattern.exec(source);
  }
  return names;
}

function loadModule(relPath) {
  const target = join(tempDir, basename(relPath, '.ets') + '.ts');
  if (loaded.has(target)) {
    return loaded.get(target);
  }
  loaded.set(target, pathToFileURL(target).href);
  const absolute = join(ETS, relPath);
  const original = readFileSync(absolute, 'utf8');
  const source = original.replace(/import\s+\{([^}]*)\}\s+from\s+'([^']+)'/g, (match, names, specifier) => {
    if (!specifier.startsWith('.')) {
      return match;
    }
    const dependency = relative(ETS, resolve(dirname(absolute), specifier));
    const dependencyPath = dependency.endsWith('.ets') ? dependency : dependency + '.ets';
    const url = loadModule(dependencyPath);
    const types = declaredTypes(readFileSync(join(ETS, dependencyPath), 'utf8'));
    const bindings = names.split(',').map((item) => item.trim()).filter((item) => item.length > 0);
    const typeBindings = bindings.filter((item) => types.has(item));
    const valueBindings = bindings.filter((item) => !types.has(item));
    const parts = [];
    if (valueBindings.length > 0) {
      parts.push(`import { ${valueBindings.join(', ')} } from '${url}';`);
    }
    if (typeBindings.length > 0) {
      parts.push(`import type { ${typeBindings.join(', ')} } from '${url}';`);
    }
    return parts.join(' ');
  });
  writeFileSync(target, source);
  return loaded.get(target);
}

const Preferences = await import(loadModule('shared/Preferences.ets'));
const BridgeScript = await import(loadModule('bridge/BridgeScript.ets'));

function fakeWindow(post) {
  const events = {};
  const window = {
    addEventListener(type, handler) {
      events[type] = events[type] || [];
      events[type].push(handler);
    },
    aicHostNative: { post }
  };
  return { window, events };
}

function runBridge(script, post) {
  const harness = fakeWindow(post);
  const context = vm.createContext({ window: harness.window, console });
  vm.runInContext(script, context);
  harness.context = context;
  return harness;
}

// vm 里的对象来自另一个 realm，只能按值比较。
function sameJSON(actual, expected) {
  return JSON.stringify(actual) === JSON.stringify(expected);
}

test('存储值只接受统一值域，非法主题回退 auto、语言回退 system', () => {
  assert.equal(Preferences.normalizeStoredTheme('system'), 'auto');
  assert.equal(Preferences.normalizeStoredTheme('auto'), 'auto');
  assert.equal(Preferences.normalizeStoredTheme('dark'), 'dark');
  assert.equal(Preferences.normalizeStoredTheme('乱值'), 'auto');
  assert.equal(Preferences.normalizeStoredLocale('system'), 'system');
  assert.equal(Preferences.normalizeStoredLocale('zh-CN'), 'zh-CN');
  assert.equal(Preferences.normalizeStoredLocale('fr-FR'), 'system');
});

test('网页入参只接受规范取值，非法值抛错', () => {
  assert.equal(Preferences.requireTheme('auto'), 'auto');
  assert.equal(Preferences.requireTheme('light'), 'light');
  assert.equal(Preferences.requireTheme('dark'), 'dark');
  assert.throws(() => Preferences.requireTheme('system'), /主题值无效/);
  assert.throws(() => Preferences.requireTheme(''), /主题值无效/);
  assert.equal(Preferences.requireLocale('system'), 'system');
  assert.equal(Preferences.requireLocale('zh-CN'), 'zh-CN');
  assert.equal(Preferences.requireLocale('en-US'), 'en-US');
  assert.throws(() => Preferences.requireLocale('fr-FR'), /语言值无效/);
});

test('同值不算变化，变化只落在对应维度', () => {
  const current = { theme: 'dark', locale: 'zh-CN' };
  assert.equal(Preferences.preferenceChanged(current, 'theme', 'dark'), false);
  assert.equal(Preferences.preferenceChanged(current, 'theme', 'light'), true);
  assert.equal(Preferences.preferenceChanged(current, 'locale', 'zh-CN'), false);
  assert.equal(Preferences.preferenceChanged(current, 'locale', 'en-US'), true);
  assert.deepEqual(Preferences.nextPreferences(current, 'theme', 'light'), { theme: 'light', locale: 'zh-CN' });
  assert.deepEqual(Preferences.nextPreferences(current, 'locale', 'en-US'), { theme: 'dark', locale: 'en-US' });
  assert.throws(() => Preferences.preferenceChanged(current, 'font', 'x'), /未知的偏好类型/);
});

test('注入脚本带当前偏好快照并声明主题语言能力', () => {
  const script = BridgeScript.bridgeScript({ theme: 'dark', locale: 'zh-CN' });
  assert.match(script, /"theme":"dark"/);
  assert.match(script, /"locale":"zh-CN"/);
  assert.match(script, /theme: true/);
  assert.match(script, /locale: true/);
});

test('注入脚本定义 aicHost，首帧即可读到偏好', () => {
  const harness = runBridge(BridgeScript.bridgeScript({ theme: 'dark', locale: 'zh-CN' }), () => Promise.resolve('{}'));
  const host = harness.window.aicHost;
  assert.equal(host.version, 1);
  assert.equal(host.platform, 'harmonyos');
  assert.equal(host.capabilities.theme, true);
  assert.equal(host.capabilities.locale, true);
  assert.ok(sameJSON(host.preferences, { theme: 'dark', locale: 'zh-CN' }));
});

test('aicHost.call 走原生代理并解析返回值', async () => {
  const calls = [];
  const harness = runBridge(BridgeScript.bridgeScript({ theme: 'auto', locale: 'system' }), (raw) => {
    calls.push(JSON.parse(raw));
    return Promise.resolve(JSON.stringify({ value: 'dark' }));
  });
  const result = await harness.window.aicHost.call('theme_set', { value: 'dark' });
  assert.equal(result.value, 'dark');
  assert.ok(sameJSON(calls, [{ method: 'theme_set', params: { value: 'dark' } }]));
});

test('原生推送新快照后页面里的偏好立即更新', () => {
  const harness = runBridge(BridgeScript.bridgeScript({ theme: 'auto', locale: 'system' }), () => Promise.resolve('{}'));
  vm.runInContext(BridgeScript.applyPreferencesScript({ theme: 'light', locale: 'en-US' }), harness.context);
  assert.ok(sameJSON(harness.window.aicHost.preferences, { theme: 'light', locale: 'en-US' }));
});

test('事件订阅与退订可用，重复注入不重复挂监听', () => {
  const harness = runBridge(BridgeScript.bridgeScript({ theme: 'auto', locale: 'system' }), () => Promise.resolve('{}'));
  const seen = [];
  const handler = (payload) => seen.push(payload);
  const off = harness.window.aicHost.on('theme.changed', handler);
  harness.window.__aicHostEmit('theme.changed', { value: 'dark' });
  off();
  harness.window.__aicHostEmit('theme.changed', { value: 'light' });
  assert.ok(sameJSON(seen, [{ value: 'dark' }]));

  vm.runInContext(BridgeScript.bridgeScript({ theme: 'auto', locale: 'system' }), harness.context);
  assert.equal(harness.events.error.length, 1);
  assert.equal(harness.events.unhandledrejection.length, 1);
  assert.ok(sameJSON(harness.window.aicHost.preferences, { theme: 'auto', locale: 'system' }));
});

test('文档开始注入只匹配受信任平台 origin，不使用全域规则', () => {
  const source = readFileSync(join(ETS, 'features/WorkspaceView.ets'), 'utf8');
  assert.ok(source.includes("scriptRules: [sitePath(this.server, '*')]"));
  assert.ok(!source.includes("scriptRules: ['*']"));
});
