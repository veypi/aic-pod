// 移动端 JS Host 纯逻辑测试：路径防逃逸清洗 + 桥 envelope/回包/composite 凭证解析。
// 与 preferences.test.mjs 一样复制 .ets 为 .ts 后由 node 直接类型擦除运行真实源码。
import assert from 'node:assert/strict';
import { copyFileSync, mkdtempSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { test } from 'node:test';
import { pathToFileURL } from 'node:url';
import { fileURLToPath } from 'node:url';

const HERE = dirname(fileURLToPath(import.meta.url));
const ETS = resolve(HERE, '../entry/src/main/ets');
const tempDir = mkdtempSync(join(tmpdir(), 'harmony-mh-'));
writeFileSync(join(tempDir, 'package.json'), JSON.stringify({ type: 'module' }));

function loadPure(relPath) {
  const dest = join(tempDir, relPath.replace(/\//g, '_').replace(/\.ets$/, '.ts'));
  copyFileSync(join(ETS, relPath), dest);
  return import(pathToFileURL(dest).href);
}

const FsPath = await loadPure('shared/MobileFsPath.ets');
const Proto = await loadPure('bridge/MobileHostProtocol.ets');

test('逻辑路径规范化：折叠点段与重复斜杠，根保持 /', () => {
  assert.equal(FsPath.normalizeLogicalPath('/'), '/');
  assert.equal(FsPath.normalizeLogicalPath('/a//b/./c.txt'), '/a/b/c.txt');
  assert.equal(FsPath.normalizeLogicalPath('a/b'), '/a/b');
  assert.equal(FsPath.resolveInRoot('/data/files/aic-mobile-fs/', '/'), '/data/files/aic-mobile-fs');
  assert.equal(FsPath.resolveInRoot('/data/files/aic-mobile-fs', '/a/b'), '/data/files/aic-mobile-fs/a/b');
  assert.equal(FsPath.parentLogicalPath('/a/b'), '/a');
  assert.equal(FsPath.parentLogicalPath('/a'), '/');
  assert.equal(FsPath.parentLogicalPath('/'), '/');
});

test('逻辑路径拒绝 .. 逃逸、NUL、反斜杠与空路径', () => {
  for (const bad of ['..', '/..', '/a/../b', '/a/..', '../x', 'a/../../b', '/a\0b', '\\..\\escape', 'C:\\x', '', '   ']) {
    assert.throws(() => FsPath.normalizeLogicalPath(bad), FsPath.MobileFsPathError, `should reject ${bad}`);
  }
  assert.throws(() => FsPath.normalizeRootDir('/'), FsPath.MobileFsPathError);
  assert.equal(FsPath.isSafeEntryName('note.txt'), true);
  for (const bad of ['', '.', '..', 'a/b', 'a\\b', 'x\0']) {
    assert.equal(FsPath.isSafeEntryName(bad), false);
  }
});

test('invoke envelope 兼容对象 params 与 JSON 字符串 params', () => {
  const m1 = Proto.parseMobileHostMessage(JSON.stringify({ type: 'invoke', id: 'c_1', method: 'battery', params: {} }));
  assert.equal(m1.kind, 'invoke');
  assert.equal(m1.id, 'c_1');
  assert.equal(m1.method, 'battery');
  assert.deepEqual(m1.params, {});

  const m2 = Proto.parseMobileHostMessage(JSON.stringify({
    type: 'invoke', id: 'c_2', method: 'fs_read', params: JSON.stringify({ path: '/a.txt', offset: 4 })
  }));
  assert.deepEqual(m2.params, { path: '/a.txt', offset: 4 });

  const m3 = Proto.parseMobileHostMessage(JSON.stringify({ type: 'invoke', id: 'c_3', method: 'device_info' }));
  assert.deepEqual(m3.params, {});

  assert.equal(Proto.parseMobileHostMessage('{"type":"status","status":{"state":"online"}}').kind, 'status');
  assert.equal(Proto.parseMobileHostMessage('{"type":"stop"}').kind, 'stop');
  assert.throws(() => Proto.parseMobileHostMessage('not json'), /valid JSON/);
  assert.throws(() => Proto.parseMobileHostMessage('{"type":"unknown"}'), (err) => err.code === 'invalid_argument');
  assert.throws(() => Proto.parseMobileHostMessage('{"type":"invoke","id":"1","method":"x","params":"{"}'),
    (err) => err.code === 'invalid_argument');
});

test('回包与 start/tick/stop 脚本严格符合契约字符串形式', () => {
  const okScript = Proto.buildReceiveScript(Proto.buildReplyEnvelope('c_1', { level: 0.5 }));
  assert.ok(okScript.startsWith('window.__aicMobileHostReceive('));
  const okJson = okScript.slice('window.__aicMobileHostReceive('.length, -1);
  assert.deepEqual(JSON.parse(okJson), { type: 'reply', id: 'c_1', ok: true, result: { level: 0.5 } });

  const errScript = Proto.buildReceiveScript(Proto.buildErrorEnvelope('c_2', 'permission_denied', 'no access'));
  const errJson = errScript.slice('window.__aicMobileHostReceive('.length, -1);
  assert.deepEqual(JSON.parse(errJson), {
    type: 'reply', id: 'c_2', ok: false, error: { code: 'permission_denied', message: 'no access' }
  });

  // U+2028 行分隔符必须转义，避免打断 JS 脚本执行。
  const sepScript = Proto.buildReceiveScript(Proto.buildReplyEnvelope('c_3', { notes: 'a\u2028b\u2029c' }));
  assert.ok(!sepScript.includes('\u2028') && !sepScript.includes('\u2029'));

  // start 参数是 configJSON 的 JSON 字符串字面量：先解出字符串，再 JSON.parse 得到 config 对象。
  const configJSON = JSON.stringify({ serverOrigin: 'https://ivec-ai.com', version: 'v0.1.0' });
  const startScript = Proto.buildStartScript(configJSON);
  const prefix = 'window.aicMobileHost && window.aicMobileHost.start(';
  assert.ok(startScript.startsWith(prefix) && startScript.endsWith(')'));
  const inner = JSON.parse(startScript.slice(prefix.length, -1));
  assert.equal(typeof inner, 'string');
  assert.deepEqual(JSON.parse(inner), { serverOrigin: 'https://ivec-ai.com', version: 'v0.1.0' });
  assert.equal(Proto.buildTickScript(), 'window.aicMobileHost && window.aicMobileHost.tick()');
});

test('composite 解析出前 3 段 JWT authToken，并校验 host_id 与 4 段 credential', () => {
  const hostId = 'a'.repeat(32) + '1234';
  const composite = `${hostId}.aaa.bbb.ccc.secret44`;
  const parsed = Proto.parseCompositeCredential(composite);
  assert.ok(parsed !== null);
  assert.equal(parsed.hostId, hostId);
  assert.equal(parsed.uid, 'a'.repeat(32));
  assert.equal(parsed.authToken, 'aaa.bbb.ccc');
  assert.equal(parsed.credential, 'aaa.bbb.ccc.secret44');

  assert.equal(Proto.parseCompositeCredential(`${hostId}.aaa.bbb.ccc`), null); // 只有 3 段
  assert.equal(Proto.parseCompositeCredential(`${'a'.repeat(32)}0000.aaa.bbb.ccc.dddd`), null);
  assert.equal(Proto.parseCompositeCredential('short.aaa.bbb.ccc.dddd'), null);

  assert.equal(Proto.normalizeAgentVersion('0.1.0'), 'v0.1.0');
  assert.equal(Proto.normalizeAgentVersion('v1.2.3'), 'v1.2.3');
  assert.equal(Proto.normalizeAgentVersion('bad'), 'v0.1.0');
});

test('原生侧接线与 ArkTS 源码约束（无 eval/new Function、独立隐藏 Web、桥名固定）', () => {
  const indexSrc = readFileSync(join(ETS, 'pages/Index.ets'), 'utf8');
  assert.ok(indexSrc.includes("$rawfile('mobile_host.html')"));
  assert.ok(indexSrc.includes("name: 'aicMobileHostBridge'"));
  assert.ok(indexSrc.includes("methodList: ['post']"));
  assert.ok(indexSrc.includes('.hitTestBehavior(HitTestMode.None)'));
  for (const rel of [
    'bridge/MobileHostController.ets',
    'bridge/MobileFsBridge.ets',
    'bridge/MobileNativeMethods.ets',
    'bridge/MobileHostProtocol.ets',
    'shared/MobileFsPath.ets'
  ]) {
    const src = readFileSync(join(ETS, rel), 'utf8');
    assert.ok(!/\beval\s*\(/.test(src), `${rel} must not use eval`);
    assert.ok(!/\bnew\s+Function\b/.test(src), `${rel} must not use new Function`);
    assert.ok(!/\bany\b/.test(src.replace(/\/\*[\s\S]*?\*\//g, '').replace(/\/\/.*$/gm, '')), `${rel} must not use any type`);
  }
  const moduleJson = readFileSync(resolve(ETS, '../module.json5'), 'utf8');
  assert.ok(moduleJson.includes('ohos.permission.READ_CALENDAR'));
  assert.ok(moduleJson.includes('ohos.permission.WRITE_CALENDAR'));
});
