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
const Models = await import(loadModule('shared/Models.ets'));
const TabSession = await import(loadModule('shared/TabSession.ets'));

function fakeWindow(post, withTabSession = false) {
  const events = {};
  const window = {
    addEventListener(type, handler) {
      events[type] = events[type] || [];
      events[type].push(handler);
    },
    aicHostNative: { post }
  };
  const sandbox = { window, console };
  const harness = { window, events, context: null };
  if (withTabSession) {
    function Storage() {}
    Storage.prototype.values = new Map();
    Storage.prototype.getItem = function (k) { return this.values.has(String(k)) ? this.values.get(String(k)) : null; };
    Storage.prototype.setItem = function (k, v) { this.values.set(String(k), String(v)); };
    Storage.prototype.removeItem = function (k) { this.values.delete(String(k)); };
    const sessionStorage = new Storage();
    const location = { pathname: '/', search: '', hash: '' };
    const applyURL = (u) => {
      const match = /^([^?#]*)(?:\?([^#]*))?(?:#(.*))?$/.exec(u);
      location.pathname = match[1];
      location.search = match[2] ? '?' + match[2] : '';
      location.hash = match[3] ? '#' + match[3] : '';
    };
    const history = {
      pushState: (_s, _t, u) => { if (u) applyURL(u); },
      replaceState: (_s, _t, u) => { if (u) applyURL(u); }
    };
    let timer = null;
    window.top = window;
    sandbox.location = location;
    sandbox.sessionStorage = sessionStorage;
    sandbox.history = history;
    sandbox.Storage = Storage;
    sandbox.setTimeout = (fn) => { timer = fn; return 1; };
    sandbox.clearTimeout = () => { timer = null; };
    harness.sessionStorage = sessionStorage;
    harness.flushTimer = () => { const fn = timer; timer = null; if (fn) fn(); };
  }
  const context = vm.createContext(sandbox);
  harness.context = context;
  return harness;
}

function runBridge(script, post, withTabSession = false) {
  const harness = fakeWindow(post, withTabSession);
  vm.runInContext(script, harness.context);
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
  assert.equal(host.capabilities.screenshot, true);
  assert.ok(sameJSON(host.preferences, { theme: 'dark', locale: 'zh-CN' }));
});

test('aicHost.call 走原生代理并解析返回值', async () => {
  const calls = [];
  let harness;
  harness = runBridge(BridgeScript.bridgeScript({ theme: 'auto', locale: 'system' }), (raw) => {
    const request = JSON.parse(raw);
    calls.push(request);
    // ArkWeb 代理的返回值不是 Promise 回执；原生处理完后必须回调 __aicHostResolve。
    setImmediate(() => harness.window.__aicHostResolve(request.id, { value: 'dark' }));
    return '';
  });
  const result = await harness.window.aicHost.call('theme_set', { value: 'dark' });
  assert.equal(result.value, 'dark');
  assert.equal(calls.length, 1);
  assert.equal(typeof calls[0].id, 'string');
  assert.equal(calls[0].method, 'theme_set');
  assert.ok(sameJSON(calls[0].params, { value: 'dark' }));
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

test('历史服务器规范 origin、去重并把切回项放最前', () => {
  const a = 'http://localhost:4000';
  const b = 'http://localhost:4002';
  let history = Models.rememberServer(a, []);
  history = Models.rememberServer(b, history);
  history = Models.rememberServer(a, history);
  assert.deepEqual(history, [a, b]);
  assert.deepEqual(Models.normalizeServerHistory(['https://Example.com:443/', 'bad'], 'https://example.com'),
    ['https://example.com']);
  const many = Array.from({ length: 12 }, (_, index) => `http://localhost:${4010 + index}`);
  assert.equal(Models.rememberServer(a, many).length, Models.SERVER_HISTORY_LIMIT);
});

test('恢复门禁要求过期和临期 access 先刷新', () => {
  const now = Date.now();
  const credentials = {
    accessToken: 'a', refreshToken: 'r', accessCookieName: 'access', refreshCookieName: 'refresh',
    user: { id: 'a'.repeat(32), username: '', nickname: '' }, expiresAt: now + 120000
  };
  assert.equal(Models.credentialsNeedRefresh(credentials, now), false);
  assert.equal(Models.credentialsNeedRefresh(credentials, now + 100000), true);
  assert.equal(Models.credentialsNeedRefresh(credentials, now + 121000), true);
});

test('原生截图走 ArkWeb surface 并释放图像资源', () => {
  const source = readFileSync(join(ETS, 'bridge/AicHostBridge.ets'), 'utf8');
  assert.ok(source.includes('this.controller.getSurfaceId()'));
  assert.ok(source.includes('image.createPixelMapFromSurface(surfaceId)'));
  assert.ok(source.includes("format: 'image/png'"));
  assert.ok(source.includes('await packer.release()'));
  assert.ok(source.includes('await pixelMap.release()'));
  assert.ok(!source.includes('navigator.mediaDevices'));
});

test('切服后的 refresh flight 按认证代次隔离，常规刷新不清空全部 Cookie', () => {
  const source = readFileSync(join(ETS, 'shared/AuthManager.ets'), 'utf8');
  assert.ok(source.includes('this.refreshFlightGeneration === generation'));
  assert.ok(source.includes('if (this.refreshFlightGeneration === generation)'));
  assert.ok(source.includes('private syncCookies(credentials: AuthCredentials, server: string, replaceAll: boolean = false)'));
  assert.ok(source.includes('if (replaceAll)'));
  assert.ok(source.includes('if (credentialsNeedRefresh(credentials))'));
});

test('标签会话校验只放行同 origin 的工作区相对路径与 v1 Profile session', () => {
  const server = 'https://ivec-ai.com';
  assert.equal(TabSession.relativeTabURL('https://ivec-ai.com/skills?x=1#p', server), '/skills?x=1#p');
  assert.equal(TabSession.relativeTabURL('/agents/aic/sessions/s1', server), '/agents/aic/sessions/s1');
  for (const bad of ['', '//evil.com/x', 'https://evil.com/x', '/login?redirect=%2Fskills', '/logout', '/vb/api/auth/refresh', '/a b']) {
    assert.equal(TabSession.relativeTabURL(bad, server), '', `should reject ${bad}`);
  }
  const session = JSON.stringify({ v: 1, sel: 'default', work: null });
  const record = TabSession.buildTabSession(server, 'uid-a', '/skills', session);
  assert.ok(record !== null);
  assert.equal(TabSession.buildTabSession(server, 'uid-a', '/skills', '{"v":2}'), null);
  const boot = JSON.parse(TabSession.tabSessionBootstrapJSON(record));
  assert.deepEqual(boot, { url: '/skills', session });
  assert.equal(Object.hasOwn(boot, 'uid'), false, 'uid 不注入网页桥脚本');
});

test('注入脚本冷启动还原本标签 sessionStorage，并监听地址与布局变化上报', () => {
  const session = JSON.stringify({ v: 1, sel: 'default', work: null });
  const nextSession = JSON.stringify({ v: 1, sel: 'default', work: { base: 'default' } });
  const record = TabSession.buildTabSession('https://ivec-ai.com', 'uid-a',
    '/agents/aic/sessions/s1?q=1#top', session);
  const sent = [];
  const script = BridgeScript.bridgeScript({ theme: 'auto', locale: 'system' },
    TabSession.tabSessionBootstrapJSON(record));
  const harness = runBridge(script, (raw) => { sent.push(JSON.parse(raw)); return ''; }, true);
  // harness 初始 URL 设为存档 URL 时重跑一份，模拟真实首次目标文档。
  const harness2 = fakeWindow((raw) => { sent.push(JSON.parse(raw)); return ''; }, true);
  harness2.context.location.pathname = '/agents/aic/sessions/s1';
  harness2.context.location.search = '?q=1';
  harness2.context.location.hash = '#top';
  vm.runInContext(script, harness2.context);
  assert.equal(harness2.sessionStorage.getItem('aic.profile.session'), session);
  assert.equal(sent.length, 0, '首次恢复只排一次防抖上报，不立即同步回环');
  harness2.flushTimer();
  assert.equal(sent.length, 1, '首文档防抖后落一次当前地址');
  sent.length = 0;

  harness2.context.history.pushState({}, '', '/skills?tab=mine');
  harness2.sessionStorage.setItem('aic.profile.session', nextSession);
  harness2.flushTimer();
  assert.equal(sent.length, 1);
  assert.equal(sent[0].method, 'tab_session_save');
  assert.deepEqual(sent[0].params, { url: '/skills?tab=mine', session: nextSession });

  // 已存在本标签 sessionStorage 时不被旧快照覆盖。
  const fresh = fakeWindow(() => '', true);
  fresh.context.location.pathname = '/agents/aic/sessions/s1';
  fresh.context.location.search = '?q=1';
  fresh.context.location.hash = '#top';
  fresh.sessionStorage.setItem('aic.profile.session', nextSession);
  vm.runInContext(script, fresh.context);
  assert.equal(fresh.sessionStorage.getItem('aic.profile.session'), nextSession);
});

test('移动工作区已打开后，前台恢复失败只叠提示而不切换 ready 门控拆 WebView', () => {
  const indexSource = readFileSync(join(ETS, 'pages/Index.ets'), 'utf8');
  assert.ok(indexSource.includes('this.retryForegroundSession()'));
  assert.ok(indexSource.includes('this.startupError.length > 0 && !this.workspaceOpened'));
  const workspaceSource = readFileSync(join(ETS, 'features/WorkspaceView.ets'), 'utf8');
  assert.ok(workspaceSource.includes('src: this.targetURL()'));
  assert.ok(workspaceSource.includes('this.controller.loadUrl(target)'));
});

test('原生请求声明与服务器一致的 Origin，refresh 不被同源校验拒绝', () => {
  const source = readFileSync(join(ETS, 'shared/ApiClient.ets'), 'utf8');
  assert.ok(source.includes("'Origin': server"));
  assert.ok(source.includes("key.toLowerCase() !== 'origin'"));
});
