import { bundleManager, common } from '@kit.AbilityKit';
import { preferences } from '@kit.ArkData';
import { asset } from '@kit.AssetStoreKit';
import { deviceInfo } from '@kit.BasicServicesKit';
import { webview } from '@kit.ArkWeb';
import { util } from '@kit.ArkTS';
import { hilog } from '@kit.PerformanceAnalysisKit';
import { ApiClient, ApiResponse } from '../shared/ApiClient';
import { AuthManager } from '../shared/AuthManager';
import { normalizeServer } from '../shared/Models';
import { MobileFsBridge } from './MobileFsBridge';
import { WorkspaceUI, WorkspaceHostBridge } from './AicHostBridge';
import { MobileNativeMethods } from './MobileNativeMethods';
import {
  DEFAULT_HOST_ISSUE_TTL_SECONDS,
  MobileHostError,
  buildErrorEnvelope,
  buildHostEnsureBody,
  buildHostIssueBody,
  buildReceiveScript,
  buildReplyEnvelope,
  buildStartScript,
  buildStopScript,
  buildTickScript,
  normalizeAgentVersion,
  parseCompositeCredential,
  parseMobileHostMessage,
  shouldReuseLocalComposite
} from './MobileHostProtocol';

const DOMAIN: number = 0xA1C0;
const TAG: string = 'AicMobileHost';
const PROXY_NAME: string = 'aicMobileHostBridge';
const PREFS_NAME: string = 'ivec_ai_mobile_host';
const DEVICE_UUID_KEY: string = 'device_uuid';
const TICK_INTERVAL_MS: number = 15000;
const MAX_RETRY_MS: number = 60000;

/** EntryAbility onForeground/onBackground 通知壳内隐藏 Host 容器。 */
export class MobileHostForegroundBus {
  static listener: ((foreground: boolean) => void) | null = null;

  static setForeground(foreground: boolean): void {
    if (MobileHostForegroundBus.listener !== null) {
      MobileHostForegroundBus.listener(foreground);
    }
  }
}

interface EnsureHostPayload {
  hostId: string;
  hostRef: string;
  uid: string;
}

interface IssueHostPayload {
  hostId: string;
  hostRef: string;
  uid: string;
  keyId: string;
  version: number;
  expiresAt: string;
  credential: string;
}

/** ArkWeb javaScriptProxy 桥对象：对象名 aicMobileHostBridge，方法固定 ["post"]。 */
export class MobileHostProxy {
  private readonly handler: (msg: string) => void;

  constructor(handler: (msg: string) => void) {
    this.handler = handler;
  }

  post(msg: string): void {
    this.handler(msg);
  }
}

/**
 * 隐藏 ArkWeb 内移动端 JS Host 生命周期的唯一原生持有者。
 * 与登录后工作区 WebView 完全独立，只加载本地 $rawfile('mobile_host.html')。
 * 用户 access token 只在原生 HTTP 头里使用，绝不注入或回传给 WebView。
 */
class UiScriptContext {
  userId: string;
  sessionId: string;
  agentId: string;
  constructor(userId: string, sessionId: string, agentId: string) {
    this.userId = userId;
    this.sessionId = sessionId;
    this.agentId = agentId;
  }
}

export class MobileHostController {
  readonly controller: webview.WebviewController = new webview.WebviewController();
  readonly proxyObject: MobileHostProxy;

  private readonly context: common.UIAbilityContext;
  private readonly auth: AuthManager;
  private readonly fsBridge: MobileFsBridge;
  private readonly nativeMethods: MobileNativeMethods;
  private readonly api: ApiClient = new ApiClient();

  private pageLoaded: boolean = false;
  private foreground: boolean = true;
  private running: boolean = false;
  private desiredKey: string = '';
  private desiredServer: string = '';
  private desiredUid: string = '';
  private configJSON: string = '';
  private lastStatusJSON: string = '{}';
  private generation: number = 0;
  private tickTimer: number = -1;
  private retryTimer: number = -1;
  private retryDelayMs: number = 3000;
  private pendingForceIssue: boolean = false;

  onStatusChange: (statusJSON: string) => void = (_statusJSON: string): void => {};

  constructor(context: common.UIAbilityContext, auth: AuthManager) {
    this.context = context;
    this.auth = auth;
    this.fsBridge = new MobileFsBridge(context);
    this.nativeMethods = new MobileNativeMethods(context);
    this.proxyObject = new MobileHostProxy((msg: string): void => this.handleBridgeMessage(msg));
    WorkspaceHostBridge.invokeHost = (script: string): void => {
      this.controller.runJavaScript(script).catch((): void => {});
    };
    try {
      this.fsBridge.ensureRoot();
    } catch (error) {
      hilog.error(DOMAIN, TAG, 'managed root init failed: %{public}s', error instanceof Error ? error.message : String(error));
    }
  }

  proxyName(): string {
    return PROXY_NAME;
  }

  statusJSON(): string {
    return this.lastStatusJSON;
  }

  onPageEnd(): void {
    this.pageLoaded = true;
    if (this.running && this.configJSON.length > 0) {
      this.dispatchStartToWeb();
    }
  }

  /** Index 在 ready/signedIn/auth.onState/switchServer 后调用；按 server+uid 幂等去重。 */
  syncAuthState(ready: boolean, signedIn: boolean, server: string, uid: string): void {
    if (!ready || !signedIn || server.length === 0 || uid.length === 0) {
      if (this.running || this.desiredKey.length > 0) {
        this.stop();
      }
      return;
    }
    const key = server + '|' + uid;
    if (key === this.desiredKey) {
      return;
    }
    this.desiredKey = key;
    this.desiredServer = server.replace(/\/+$/, '');
    this.desiredUid = uid;
    this.pendingForceIssue = false;
    this.retryDelayMs = 3000;
    this.beginEnsure();
  }

  setForeground(isForeground: boolean): void {
    if (this.foreground === isForeground) {
      return;
    }
    this.foreground = isForeground;
    if (isForeground) {
      if (this.running && this.pageLoaded) {
        this.startTickTimer(true);
      }
    } else {
      this.stopTickTimer();
    }
  }

  stop(): void {
    this.desiredKey = '';
    this.desiredServer = '';
    this.desiredUid = '';
    this.running = false;
    WorkspaceHostBridge.failAll('mobile host stopped');
    this.configJSON = '';
    this.generation += 1;
    this.retryDelayMs = 3000;
    this.pendingForceIssue = false;
    this.stopTickTimer();
    this.clearRetryTimer();
    WorkspaceUI.updateHostID('');
    if (this.pageLoaded) {
      this.controller.runJavaScript(buildStopScript()).catch((): void => {});
      // 同时发送可选控制 envelope，兼容只监听桥的宿主脚本实现。
      this.sendEnvelope({ 'type': 'stop' });
    }
    hilog.info(DOMAIN, TAG, 'mobile js host stopped');
  }

  private beginEnsure(forceIssue: boolean = false): void {
    this.pendingForceIssue = this.pendingForceIssue || forceIssue;
    this.generation += 1;
    this.running = false;
    this.configJSON = '';
    this.retryDelayMs = 3000;
    this.stopTickTimer();
    this.clearRetryTimer();
    if (this.pageLoaded) {
      this.controller.runJavaScript(buildStopScript()).catch((): void => {});
    }
    this.runEnsure(this.generation, this.pendingForceIssue);
  }

  private scheduleCredentialRecovery(): void {
    if (this.pendingForceIssue || this.desiredKey.length === 0) {
      return;
    }
    this.pendingForceIssue = true;
    this.generation += 1;
    this.running = false;
    this.configJSON = '';
    this.stopTickTimer();
    this.clearRetryTimer();
    if (this.pageLoaded) {
      this.controller.runJavaScript(buildStopScript()).catch((): void => {});
    }
    const gen = this.generation;
    const delay = this.retryDelayMs;
    this.retryDelayMs = Math.min(this.retryDelayMs * 2, MAX_RETRY_MS);
    this.retryTimer = setTimeout((): void => {
      this.retryTimer = -1;
      this.runEnsure(gen, true);
    }, delay);
  }

  private async runEnsure(gen: number, forceIssue: boolean = false): Promise<void> {
    if (gen !== this.generation || this.desiredKey.length === 0) {
      return;
    }
    const server = this.desiredServer;
    const uid = this.desiredUid;
    try {
      const accessToken = await this.auth.accessToken();
      const deviceUUID = await this.deviceUUID();
      const aliasName = this.credentialAlias(server, uid);
      const localComposite = await this.loadCredential(aliasName);

      const ensured = await this.postEnsure(server, accessToken, deviceUUID);
      if (ensured.hostId.length === 0 || ensured.uid.length === 0 || ensured.uid !== uid) {
        throw new Error('ensure returned an invalid host identity');
      }
      WorkspaceUI.updateHostID(ensured.hostId);

      let chosenComposite = '';
      if (!forceIssue && shouldReuseLocalComposite(localComposite, uid, ensured.hostId)) {
        chosenComposite = localComposite as string; // 日常本地已有 Credential 不重复 Issue
      } else {
        const issued = await this.postIssue(server, accessToken, ensured.hostId,
          DEFAULT_HOST_ISSUE_TTL_SECONDS);
        const freshParsed = parseCompositeCredential(issued.credential);
        if (freshParsed === null) {
          throw new Error('issue response missing valid composite credential');
        }
        if (freshParsed.hostId !== ensured.hostId || (issued.hostId.length > 0 && issued.hostId !== ensured.hostId)) {
          throw new Error('issue credential host_id mismatch');
        }
        if (freshParsed.uid !== uid || (issued.uid.length > 0 && issued.uid !== uid)) {
          throw new Error('issue credential owner uid mismatch');
        }
        const composite = freshParsed.hostId + '.' + freshParsed.credential;
        await this.saveCredential(aliasName, composite);
        chosenComposite = composite;
      }

      if (gen !== this.generation || this.desiredKey !== server + '|' + uid) {
        return; // 已切服/换号/登出，丢弃旧结果。
      }
      this.configJSON = JSON.stringify(this.buildConfig(server, chosenComposite));
      this.running = true;
      this.retryDelayMs = 3000;
      this.pendingForceIssue = false;
      hilog.info(DOMAIN, TAG, 'mobile host credential ready, pageLoaded=%{public}s', String(this.pageLoaded));
      if (this.pageLoaded) {
        this.dispatchStartToWeb();
      }
    } catch (error) {
      // 非 2xx/401/网络失败只记状态并退避重试；绝不清用户登录态、不跳登录页。
      const message = error instanceof Error ? error.message : String(error);
      this.lastStatusJSON = JSON.stringify({ 'state': 'ensure_failed', 'error': message });
      hilog.warn(DOMAIN, TAG, 'ensure failed: %{public}s', message);
      if (gen !== this.generation || this.desiredKey.length === 0) {
        return;
      }
      this.clearRetryTimer();
      const delay = this.retryDelayMs;
      const retryForceIssue = forceIssue || this.pendingForceIssue;
      this.retryDelayMs = Math.min(this.retryDelayMs * 2, MAX_RETRY_MS);
      this.retryTimer = setTimeout((): void => {
        this.retryTimer = -1;
        this.runEnsure(gen, retryForceIssue);
      }, delay);
    }
  }

  private buildConfig(serverOrigin: string, composite: string): Record<string, Object> {
    const marketName = deviceInfo.marketName || '';
    const deviceName = marketName.length > 0 ? marketName : '华为手机';
    return {
      'serverOrigin': serverOrigin,
      'credential': composite,
      'deviceType': 'harmonyos',
      'deviceName': deviceName,
      'hostname': deviceName,
      'version': normalizeAgentVersion(this.appVersionName()),
      'numCpu': 8,
      'arch': 'arm64'
    };
  }

  private appVersionName(): string {
    try {
      return bundleManager.getBundleInfoForSelfSync(0).versionName || '0.1.0';
    } catch (_) {
      return '0.1.0';
    }
  }

  private async postEnsure(server: string, accessToken: string,
    deviceUUID: string): Promise<EnsureHostPayload> {
    const body = buildHostEnsureBody(deviceUUID, deviceInfo.marketName || '华为手机',
      'app', 'harmonyos', '');
    const response: ApiResponse = await this.api.post(server, '/api/link/ensure', body, {
      'Authorization': 'Bearer ' + accessToken,
      'Origin': server
    });
    const root = JSON.parse(response.body) as Record<string, Object>;
    return {
      hostId: String(root['host_id'] ?? ''),
      hostRef: String(root['host_ref'] ?? ''),
      uid: String(root['uid'] ?? '')
    };
  }

  private async postIssue(server: string, accessToken: string, hostId: string,
    ttlSeconds: number): Promise<IssueHostPayload> {
    const body = buildHostIssueBody(hostId, ttlSeconds);
    const response: ApiResponse = await this.api.post(server, '/api/link/issue', body, {
      'Authorization': 'Bearer ' + accessToken,
      'Origin': server
    });
    const root = JSON.parse(response.body) as Record<string, Object>;
    return {
      hostId: String(root['host_id'] ?? ''),
      hostRef: String(root['host_ref'] ?? ''),
      uid: String(root['uid'] ?? ''),
      keyId: String(root['key_id'] ?? ''),
      version: Number(root['version'] ?? 0),
      expiresAt: String(root['expires_at'] ?? ''),
      credential: String(root['credential'] ?? '')
    };
  }

  private async deviceUUID(): Promise<string> {
    const store = await preferences.getPreferences(this.context, { name: PREFS_NAME });
    const existing = String(await store.get(DEVICE_UUID_KEY, ''));
    if (/^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$/.test(existing)) {
      return existing;
    }
    const generated = util.generateRandomUUID(true);
    await store.put(DEVICE_UUID_KEY, generated);
    await store.flush();
    return generated;
  }

  private credentialAlias(server: string, uid: string): string {
    const encoded = new util.Base64Helper().encodeToStringSync(
      util.TextEncoder.create('utf-8').encodeInto(server))
      .replace(/\+/g, '-').replace(/\//g, '_').replace(/=/g, '');
    return `ivec.ai.mobilehost.${encoded}.${uid}`;
  }

  private async saveCredential(aliasName: string, secret: string): Promise<void> {
    const data = util.TextEncoder.create('utf-8').encodeInto(secret);
    const attributes: asset.AssetMap = new Map<asset.Tag, asset.Value>();
    attributes.set(asset.Tag.ALIAS, util.TextEncoder.create('utf-8').encodeInto(aliasName));
    attributes.set(asset.Tag.SECRET, data);
    attributes.set(asset.Tag.ACCESSIBILITY, asset.Accessibility.DEVICE_FIRST_UNLOCKED);
    attributes.set(asset.Tag.AUTH_TYPE, asset.AuthType.NONE);
    attributes.set(asset.Tag.SYNC_TYPE, asset.SyncType.NEVER);
    attributes.set(asset.Tag.CONFLICT_RESOLUTION, asset.ConflictResolution.OVERWRITE);
    await asset.add(attributes);
  }

  private async loadCredential(aliasName: string): Promise<string | null> {
    try {
      const query: asset.AssetMap = new Map<asset.Tag, asset.Value>();
      query.set(asset.Tag.ALIAS, util.TextEncoder.create('utf-8').encodeInto(aliasName));
      query.set(asset.Tag.RETURN_TYPE, asset.ReturnType.ALL);
      const results = await asset.query(query);
      if (results.length !== 1) {
        return null;
      }
      const secret = results[0].get(asset.Tag.SECRET);
      if (!(secret instanceof Uint8Array)) {
        return null;
      }
      return util.TextDecoder.create('utf-8').decodeToString(secret);
    } catch (_) {
      return null;
    }
  }

  private handleBridgeMessage(raw: string): void {
    try {
      const message = parseMobileHostMessage(raw);
      if (message.kind === 'invoke') {
        this.invokeNative(message.method, message.params)
          .then((result: Record<string, Object>): void => {
            this.sendEnvelope(buildReplyEnvelope(message.id, result));
          })
          .catch((error: Object): void => {
            const code = error instanceof MobileHostError ? error.code : 'internal';
            const text = error instanceof Error ? error.message : String(error);
            this.sendEnvelope(buildErrorEnvelope(message.id, code, text));
          });
      } else if (message.kind === 'status') {
        this.lastStatusJSON = JSON.stringify(message.status === null ? {} : message.status);
        hilog.info(DOMAIN, TAG, 'js host status: %{public}s', this.lastStatusJSON);
        this.onStatusChange(this.lastStatusJSON);
        const status = (message.status ?? {}) as Record<string, Object>;
        const state = String(status['state'] ?? '');
        const credentialFailure = status['credential_invalid'] === true;
        if (state === 'error' && credentialFailure && this.desiredKey.length > 0) {
          this.scheduleCredentialRecovery();
        }
      } else if (message.kind === 'stop') {
        this.stop();
      }
    } catch (error) {
      // envelope 解析失败时尽力提取 id 回 invalid_argument，避免 JS 侧调用永远悬挂。
      const idMatch = /"id"\s*:\s*"([^"]+)"/.exec(raw);
      if (idMatch !== null) {
        this.sendEnvelope(buildErrorEnvelope(idMatch[1], 'invalid_argument',
          error instanceof Error ? error.message : 'Invalid bridge envelope'));
      } else {
        hilog.warn(DOMAIN, TAG, 'invalid bridge message: %{public}s',
          error instanceof Error ? error.message : String(error));
      }
    }
  }

  private async invokeNative(method: string, params: Record<string, Object>): Promise<Record<string, Object>> {
    if (method === 'server_time') {
      if (this.desiredServer.length === 0) {
        throw new MobileHostError('unavailable', 'Server origin not ready for clock sync');
      }
      const resp: ApiResponse = await this.api.get(this.desiredServer, '/api/time');
      const body = JSON.parse(resp.body) as Record<string, Object>;
      const nowMs = Number(body['now']);
      if (resp.status !== 200 || !Number.isFinite(nowMs) || nowMs <= 0) {
        throw new MobileHostError('unavailable', 'Time endpoint returned invalid response');
      }
      return { 'server_ms': nowMs };
    }
    if (method === 'ui_tabs') {
      const tabId = Number(params['tab_id'] ?? 0);
      const valueJSON = await WorkspaceUI.invoke(tabId, null);
      return { 'value_json': valueJSON };
    }
    if (method === 'ui_script') {
      const tabId = Number(params['tab_id'] ?? 0);
      const script = String(params['script'] ?? '');
      if (script.trim().length === 0) {
        throw new MobileHostError('invalid_argument', 'ui_script requires non-empty script');
      }
      const ctx = new UiScriptContext(
        String(params['user_id'] ?? ''),
        String(params['session_id'] ?? ''),
        String(params['agent_id'] ?? '')
      );
      const valueJSON = await WorkspaceUI.invoke(tabId, script, ctx);
      return { 'value_json': valueJSON };
    }
    if (method === 'host_bridge_result') {
      WorkspaceHostBridge.complete(params);
      return { 'ok': true };
    }
    if (method === 'host_bridge_event') {
      WorkspaceHostBridge.pushEvent(params);
      return { 'ok': true };
    }
    if (method.startsWith('fs_')) {
      return this.fsBridge.invoke(method, params);
    }
    return this.nativeMethods.invoke(method, params);
  }

  private sendEnvelope(envelope: Record<string, Object>): void {
    if (!this.pageLoaded) {
      return;
    }
    this.controller.runJavaScript(buildReceiveScript(envelope)).catch((): void => {});
  }

  private dispatchStartToWeb(): void {
    if (!this.running || this.configJSON.length === 0 || !this.pageLoaded) {
      return;
    }
    const script = buildStartScript(this.configJSON);
    this.controller.runJavaScript(script)
      .then((): void => {
        if (this.running && this.pageLoaded) {
          this.startTickTimer(true);
        }
      })
      .catch((error: Object): void => {
        hilog.warn(DOMAIN, TAG, 'start script failed: %{public}s',
          error instanceof Error ? error.message : String(error));
      });
  }

  private startTickTimer(immediate: boolean): void {
    this.stopTickTimer();
    if (!this.running || !this.pageLoaded || !this.foreground) {
      return;
    }
    this.tickTimer = setInterval((): void => this.tick(), TICK_INTERVAL_MS);
    if (immediate) {
      this.tick();
    }
  }

  private tick(): void {
    if (!this.running || !this.pageLoaded || !this.foreground) {
      return;
    }
    this.controller.runJavaScript(buildTickScript()).catch((): void => {});
  }

  private stopTickTimer(): void {
    if (this.tickTimer !== -1) {
      clearInterval(this.tickTimer);
      this.tickTimer = -1;
    }
  }

  private clearRetryTimer(): void {
    if (this.retryTimer !== -1) {
      clearTimeout(this.retryTimer);
      this.retryTimer = -1;
    }
  }

  static normalizeServerOrigin(raw: string): string {
    return normalizeServer(raw).replace(/\/+$/, '');
  }
}
