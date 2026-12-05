import { common } from '@kit.AbilityKit';
import { http } from '@kit.NetworkKit';
import { webview } from '@kit.ArkWeb';
import { ApiClient, ApiResponse } from './ApiClient';
import { AuthStore } from './AuthStore';
import { cookieHeaderCookies, jwtExpiresAt, jwtPayload, jwtType, jwtUID, responseCookies } from './Cookies';
import { AuthError } from './Errors';
import { HuaweiSignInClient } from './HuaweiSignIn';
import {
  AuthConfig,
  AuthCredentials,
  AuthProvider,
  AuthState,
  AuthUser,
  emptyAuthConfig,
  normalizeServer,
  ParsedCookie,
  signedOutState,
  sitePath,
  WORKSPACE_PATH
} from './Models';

export class AuthManager {
  state: AuthState = signedOutState();
  server: string;
  onState: (state: AuthState) => void = (_state: AuthState): void => {};

  private credentials: AuthCredentials | null = null;
  private refreshFlight: Promise<AuthState> | null = null;
  private generation: number = 0;
  // 第三方身份已验证但尚未绑定：暂存 temp_token，随后的登录/注册携带它完成绑定。
  private pendingTempToken: string = '';
  private readonly store: AuthStore;
  private readonly api: ApiClient = new ApiClient();
  private readonly context: common.UIAbilityContext;

  constructor(context: common.UIAbilityContext, server: string) {
    this.context = context;
    this.store = new AuthStore(context);
    this.server = server;
  }

  async restore(): Promise<void> {
    const generation = this.generation;
    const server = this.server;
    const credentials = await this.store.loadCurrent(server);
    this.assertCurrent(generation, server);
    if (credentials === null) {
      this.credentials = null;
      this.publish(signedOutState());
      this.clearCookies();
      return;
    }
    this.syncCookies(credentials, server);
    this.credentials = credentials;
    this.publish(this.stateFor(credentials));
  }

  async switchServer(raw: string): Promise<void> {
    const next = normalizeServer(raw);
    this.generation += 1;
    this.credentials = null;
    this.refreshFlight = null;
    this.server = next;
    this.clearCookies();
    this.publish(signedOutState());
    await this.restore();
  }

  async login(username: string, password: string): Promise<void> {
    await this.authenticate('/vb/api/auth/login', {
      'username': username,
      'password': password
    });
  }

  async loginCode(type: string, target: string, code: string): Promise<void> {
    await this.authenticate('/vb/api/auth/login/code', {
      'type': type,
      'target': target,
      'code': code
    });
  }

  async register(body: Record<string, string>): Promise<void> {
    await this.authenticate('/vb/api/auth/register', body);
  }

  async sendVerificationCode(type: string, target: string, purpose: string): Promise<void> {
    await this.api.post(this.server, '/vb/api/verification/send', {
      'type': type,
      'target': target,
      'purpose': purpose
    });
  }

  async fetchAuthConfig(): Promise<AuthConfig> {
    const response = await this.api.get(this.server, '/vb/api/config');
    const config = emptyAuthConfig();
    try {
      const root = JSON.parse(response.body) as Record<string, Object>;
      const values = root['values'] as Record<string, Object>;
      const vb = values['vb'] as Record<string, Object>;
      const methods = vb['auth.login.methods'] as string[] ?? ['password'];
      config.passwordLoginEnabled = methods.includes('password');
      config.emailEnabled = vb['email.enabled'] === true;
      config.smsEnabled = vb['sms.enabled'] === true;
      config.emailCodeEnabled = methods.includes('email_code') && config.emailEnabled;
      config.smsCodeEnabled = methods.includes('phone_code') && config.smsEnabled;
      config.requireEmail = vb['auth.registration.require_email'] === true;
      config.requirePhone = vb['auth.registration.require_phone'] === true;
      config.termsURL = this.normalizedDocument(vb['auth.legal.terms_url']);
      config.privacyURL = this.normalizedDocument(vb['auth.legal.privacy_url']);
    } catch (_) {
      return emptyAuthConfig();
    }
    return config;
  }

  async fetchProviders(): Promise<AuthProvider[]> {
    const response = await this.api.get(this.server,
      '/vb/api/oauth/providers/public?client_type=app');
    const providers: AuthProvider[] = [];
    try {
      const root = JSON.parse(response.body) as Record<string, Object>;
      const items = root['items'] as Record<string, Object>[];
      for (const item of items) {
        const code = String(item['code'] ?? '');
        const flow = String(item['flow'] ?? '');
        // redirect 走内置授权页；exchange 目前只放行华为（Account Kit 原生换票）。
        const nativeExchange = flow === 'exchange' && code === 'huawei';
        if (code.length === 0 || (flow !== 'redirect' && !nativeExchange)) {
          continue;
        }
        providers.push({
          code: code,
          name: String(item['name'] ?? code),
          icon: String(item['icon'] ?? ''),
          flow: flow
        });
      }
    } catch (_) {
      return [];
    }
    return providers;
  }

  async authorizeThirdParty(provider: string): Promise<string> {
    const code = provider.trim();
    if (code.length === 0) {
      throw new AuthError('未指定第三方登录提供商。');
    }
    const redirect = encodeURIComponent(sitePath(this.server, WORKSPACE_PATH));
    const path = '/vb/api/auth/authorize/thirdparty?provider=' + encodeURIComponent(code) +
      '&client_type=app&redirect=' + redirect;
    const response = await this.api.get(this.server, path);
    const payload = JSON.parse(response.body) as Record<string, Object>;
    const raw = String(payload['auth_url'] ?? '');
    if (!raw.startsWith('https://') && !raw.startsWith('http://')) {
      throw new AuthError('服务端未返回可用的授权地址。');
    }
    return raw;
  }

  async adoptCookies(cookieHeader: string): Promise<void> {
    const generation = this.generation;
    const server = this.server;
    const cookies = cookieHeaderCookies(cookieHeader);
    const next = this.credentialsFrom(cookies, null, false);
    await this.accept(next, generation, server);
  }

  refresh(): Promise<AuthState> {
    if (this.credentials === null) {
      return Promise.reject(new AuthError('未登录，无法执行该操作。', 0, 0, true));
    }
    if (this.refreshFlight !== null) {
      return this.refreshFlight;
    }
    const current = this.credentials;
    this.refreshFlight = this.performRefresh(current).finally((): void => {
      this.refreshFlight = null;
    });
    return this.refreshFlight;
  }

  async accessToken(): Promise<string> {
    if (this.credentials === null) {
      throw new AuthError('未登录，无法执行该操作。', 0, 0, true);
    }
    if (this.credentials.expiresAt <= Date.now() + 30000) {
      await this.refresh();
    }
    if (this.credentials === null) {
      throw new AuthError('登录状态已失效，请重新登录。', 0, 0, true);
    }
    return this.credentials.accessToken;
  }

  async signOut(): Promise<void> {
    const generation = this.generation;
    const server = this.server;
    const current = this.credentials;
    if (current !== null) {
      try {
        await this.api.post(server, '/vb/api/auth/logout', {}, {
          'Authorization': `Bearer ${current.accessToken}`
        });
      } catch (_) {
        // 本地登出不能被断网卡住；服务端短期 access token 会自然过期。
      }
    }
    if (this.isCurrent(generation, server)) {
      await this.clearLocal();
    }
  }

  async deleteAccount(codeType: string = '', code: string = ''): Promise<void> {
    if (this.credentials === null) {
      throw new AuthError('未登录，无法执行该操作。', 0, 0, true);
    }
    const generation = this.generation;
    const server = this.server;
    const current = this.credentials;
    const body: Record<string, string> = {};
    if (codeType.length > 0) {
      body['code_type'] = codeType;
    }
    if (code.length > 0) {
      body['code'] = code;
    }
    await this.api.request(server, '/vb/api/auth/account', http.RequestMethod.DELETE,
      Object.keys(body).length > 0 ? body : undefined, {
        'Authorization': `Bearer ${current.accessToken}`
      });
    this.assertCurrent(generation, server);
    await this.clearLocal();
  }

  private async authenticate(path: string, body: Record<string, string>): Promise<void> {
    if (this.pendingTempToken.length > 0 && body['temp_token'] === undefined) {
      body['temp_token'] = this.pendingTempToken;
    }
    const generation = this.generation;
    const server = this.server;
    const response = await this.api.post(server, path, body);
    this.assertCurrent(generation, server);
    const next = this.credentialsFromResponse(response);
    await this.accept(next, generation, server);
    this.pendingTempToken = '';
  }

  // 原生华为账号登录（Account Kit，exchange 流程）。
  // 返回 true 表示华为身份已验证、但还需登录或注册来绑定（pendingTempToken 已暂存）。
  async signInWithHuawei(): Promise<boolean> {
    this.pendingTempToken = '';
    const nonceResponse = await this.api.post(this.server, '/vb/api/auth/thirdparty/nonce', {
      'provider': 'huawei',
      'client_type': 'app'
    });
    const noncePayload = JSON.parse(nonceResponse.body) as Record<string, Object>;
    const nonce = String(noncePayload['nonce'] ?? '');
    if (nonce.length === 0) {
      throw new AuthError('', 90005);
    }
    const idToken = await HuaweiSignInClient.signIn(this.context, nonce);
    const generation = this.generation;
    const server = this.server;
    const response = await this.api.post(server, '/vb/api/auth/thirdparty/exchange', {
      'provider': 'huawei',
      'client_type': 'app',
      'credential': idToken,
      'nonce': nonce,
      'redirect': WORKSPACE_PATH
    });
    this.assertCurrent(generation, server);
    const payload = JSON.parse(response.body) as Record<string, Object>;
    if (payload['need_bind'] === true) {
      const tempToken = String(payload['temp_token'] ?? '');
      if (tempToken.length === 0) {
        throw new AuthError('', 90006);
      }
      this.pendingTempToken = tempToken;
      return true;
    }
    const next = this.credentialsFromResponse(response);
    await this.accept(next, generation, server);
    return false;
  }

  // 取消首次第三方登录的绑定流程，避免后续普通登录误消费暂存票据。
  cancelThirdPartyBinding(): void {
    this.pendingTempToken = '';
  }

  private async performRefresh(current: AuthCredentials): Promise<AuthState> {
    const generation = this.generation;
    const server = this.server;
    try {
      const response = await this.api.post(server, '/vb/api/auth/refresh', {}, {
        'Cookie': `${current.refreshCookieName}=${current.refreshToken}`
      });
      this.assertCurrent(generation, server);
      const next = this.credentialsFromResponse(response);
      if (next.user.id !== current.user.id) {
        throw new AuthError('刷新后的登录用户发生变化，请重新登录。', 0, 0, true);
      }
      await this.accept(next, generation, server);
      return this.state;
    } catch (error) {
      if (error instanceof AuthError && error.requiresRelogin && this.isCurrent(generation, server)) {
        await this.clearLocal();
      }
      if (error instanceof Error) {
        throw error;
      }
      throw new AuthError(String(error));
    }
  }

  private async accept(next: AuthCredentials, generation: number, server: string): Promise<void> {
    this.assertCurrent(generation, server);
    try {
      this.syncCookies(next, server);
      await this.store.save(server, next);
      this.assertCurrent(generation, server);
    } catch (error) {
      if (this.isCurrent(generation, server)) {
        this.clearCookies();
      }
      if (error instanceof Error) {
        throw error;
      }
      throw new AuthError(String(error));
    }
    this.credentials = next;
    this.publish(this.stateFor(next));
  }

  private async clearLocal(): Promise<void> {
    const server = this.server;
    this.generation += 1;
    this.credentials = null;
    this.refreshFlight = null;
    this.clearCookies();
    this.publish(signedOutState());
    await this.store.clearCurrent(server);
  }

  private credentialsFromResponse(response: ApiResponse): AuthCredentials {
    let body: Record<string, Object> | null = null;
    try {
      body = JSON.parse(response.body) as Record<string, Object>;
    } catch (_) {
    }
    return this.credentialsFrom(responseCookies(response.cookies, response.header), body, true);
  }

  private credentialsFrom(cookies: ParsedCookie[], body: Record<string, Object> | null,
    requireHttpOnly: boolean): AuthCredentials {
    let access: ParsedCookie | null = null;
    let refresh: ParsedCookie | null = null;
    for (const cookie of cookies) {
      if (access === null && (cookie.name.toLowerCase().endsWith('access') || jwtType(cookie.value) === 'access')) {
        access = cookie;
      }
      if (refresh === null && (cookie.name.toLowerCase().endsWith('refresh') || jwtType(cookie.value) === 'refresh')) {
        refresh = cookie;
      }
    }
    if (access === null || refresh === null) {
      throw new AuthError('登录响应缺少 HttpOnly 会话凭证。');
    }
    if (requireHttpOnly && (!access.httpOnly || !refresh.httpOnly)) {
      throw new AuthError('登录响应的会话 Cookie 不是 HttpOnly。');
    }
    if (access.value.length === 0 || refresh.value.length === 0) {
      throw new AuthError('登录响应的会话 Cookie 为空。');
    }
    const payload = jwtPayload(access.value);
    if (payload === null || payload['type'] !== 'access' || payload['mod'] !== 'inherit') {
      throw new AuthError('登录响应不是动态 Web access token。');
    }
    const uid = jwtUID(access.value);
    if (uid.length === 0) {
      throw new AuthError('登录响应缺少有效用户身份。');
    }
    if (jwtType(refresh.value) !== 'refresh' || jwtUID(refresh.value) !== uid) {
      throw new AuthError('登录用户与刷新凭证不一致。');
    }
    let username = '';
    let nickname = '';
    let expiresIn = 900;
    if (body !== null) {
      if (body['user'] !== undefined) {
        const info = body['user'] as Record<string, Object>;
        const bodyID = String(info['id'] ?? '');
        if (bodyID.length > 0 && bodyID !== uid) {
          throw new AuthError('响应用户与访问凭证不一致。');
        }
        username = String(info['username'] ?? '');
        nickname = String(info['nickname'] ?? '');
      }
      expiresIn = Number(body['expires_in'] ?? 900);
    }
    const user: AuthUser = {
      id: uid,
      username: username,
      nickname: nickname
    };
    return {
      accessToken: access.value,
      refreshToken: refresh.value,
      accessCookieName: access.name,
      refreshCookieName: refresh.name,
      user: user,
      expiresAt: jwtExpiresAt(access.value, Date.now() + expiresIn * 1000)
    };
  }

  private isCurrent(generation: number, server: string): boolean {
    return this.generation === generation && this.server === server;
  }

  private assertCurrent(generation: number, server: string): void {
    if (!this.isCurrent(generation, server)) {
      throw new AuthError('登录流程已因登出或切换服务器而取消。');
    }
  }

  private stateFor(credentials: AuthCredentials): AuthState {
    return {
      signedIn: true,
      user: credentials.user,
      expiresAt: credentials.expiresAt
    };
  }

  private publish(state: AuthState): void {
    this.state = state;
    this.onState(state);
  }

  private syncCookies(credentials: AuthCredentials, server: string): void {
    this.clearCookies();
    const secure = server.startsWith('https://') ? '; Secure' : '';
    const access = `${credentials.accessCookieName}=${credentials.accessToken}; Path=/; HttpOnly${secure}`;
    const refresh = `${credentials.refreshCookieName}=${credentials.refreshToken}; Path=/; HttpOnly${secure}`;
    webview.WebCookieManager.configCookieSync(server, access, false, true);
    webview.WebCookieManager.configCookieSync(server, refresh, false, true);
  }

  private clearCookies(): void {
    webview.WebCookieManager.clearAllCookiesSync();
  }

  private normalizedDocument(value: Object | undefined): string {
    if (value === undefined) {
      return '';
    }
    const raw = String(value).trim();
    if (raw.startsWith('/') || raw.startsWith('https://') || raw.startsWith('http://')) {
      return raw;
    }
    return '';
  }
}
