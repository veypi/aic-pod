import { common } from '@kit.AbilityKit';
import { preferences } from '@kit.ArkData';
import { asset } from '@kit.AssetStoreKit';
import { util } from '@kit.ArkTS';
import { AuthCredentials, AuthUser } from './Models';

const PREFERENCES_NAME: string = 'ivec_ai_auth';
/// 安装实例标识的 preferences 键（非机密，只作登录来源标识）。
const INSTALL_ID_KEY: string = 'client.install_id';

/// Asset Store 单条 SECRET 上限 1024 字节，整个凭据 JSON 超限。
/// 因此一个账户档案拆成三条：元数据、access token、refresh token。
const META_SUFFIX: string = '.meta';
const ACCESS_SUFFIX: string = '.access';
const REFRESH_SUFFIX: string = '.refresh';
const SECRET_MAX_BYTES: number = 1024;

interface StoredMeta {
  accessCookieName: string;
  refreshCookieName: string;
  user: AuthUser;
  expiresAt: number;
}

function bytes(text: string): Uint8Array {
  return util.TextEncoder.create('utf-8').encodeInto(text);
}

function text(data: Uint8Array): string {
  return util.TextDecoder.create('utf-8').decodeToString(data);
}

function serverKey(server: string): string {
  return new util.Base64Helper().encodeToStringSync(bytes(server))
    .replace(/\+/g, '-')
    .replace(/\//g, '_')
    .replace(/=/g, '');
}

function alias(server: string, uid: string): string {
  return `ivec.ai.auth.${serverKey(server)}.${uid}`;
}

function currentKey(server: string): string {
  return `current.${serverKey(server)}`;
}

export class AuthStore {
  private context: common.UIAbilityContext;

  constructor(context: common.UIAbilityContext) {
    this.context = context;
  }

  private async store(): Promise<preferences.Preferences> {
    return preferences.getPreferences(this.context, { name: PREFERENCES_NAME });
  }

  private async put(aliasValue: string, secret: string): Promise<void> {
    const data = bytes(secret);
    if (data.length < 1 || data.length > SECRET_MAX_BYTES) {
      throw new Error(`登录凭据超出系统安全存储上限（${data.length} 字节），无法保存登录状态。`);
    }
    const attributes: asset.AssetMap = new Map<asset.Tag, asset.Value>();
    attributes.set(asset.Tag.ALIAS, bytes(aliasValue));
    attributes.set(asset.Tag.SECRET, data);
    attributes.set(asset.Tag.ACCESSIBILITY, asset.Accessibility.DEVICE_FIRST_UNLOCKED);
    attributes.set(asset.Tag.AUTH_TYPE, asset.AuthType.NONE);
    attributes.set(asset.Tag.SYNC_TYPE, asset.SyncType.NEVER);
    attributes.set(asset.Tag.CONFLICT_RESOLUTION, asset.ConflictResolution.OVERWRITE);
    await asset.add(attributes);
  }

  private async get(aliasValue: string): Promise<string | null> {
    const query: asset.AssetMap = new Map<asset.Tag, asset.Value>();
    query.set(asset.Tag.ALIAS, bytes(aliasValue));
    query.set(asset.Tag.RETURN_TYPE, asset.ReturnType.ALL);
    const results = await asset.query(query);
    if (results.length !== 1) {
      return null;
    }
    const secret = results[0].get(asset.Tag.SECRET);
    if (!(secret instanceof Uint8Array)) {
      return null;
    }
    return text(secret);
  }

  private async remove(aliasValue: string): Promise<void> {
    try {
      const query: asset.AssetMap = new Map<asset.Tag, asset.Value>();
      query.set(asset.Tag.ALIAS, bytes(aliasValue));
      await asset.remove(query);
    } catch (_) {
    }
  }

  /**
   * 安装实例标识：每安装实例唯一。
   * 服务端按 (用户, client_id) 复用同一行会话凭据；写死成常量会让一台设备
   * 登录顶掉另一台（旧 access / refresh token 立即失效）。
   */
  async installId(): Promise<string> {
    const store = await this.store();
    const existing = String(await store.get(INSTALL_ID_KEY, ''));
    if (existing.length > 0) {
      return existing;
    }
    const generated = 'harmony:' + util.generateRandomUUID(false);
    await store.put(INSTALL_ID_KEY, generated);
    await store.flush();
    return generated;
  }

  async save(server: string, credentials: AuthCredentials): Promise<void> {
    const base = alias(server, credentials.user.id);
    const meta: StoredMeta = {
      accessCookieName: credentials.accessCookieName,
      refreshCookieName: credentials.refreshCookieName,
      user: credentials.user,
      expiresAt: credentials.expiresAt
    };
    await this.put(base + META_SUFFIX, JSON.stringify(meta));
    await this.put(base + ACCESS_SUFFIX, credentials.accessToken);
    await this.put(base + REFRESH_SUFFIX, credentials.refreshToken);

    const store = await this.store();
    await store.put(currentKey(server), credentials.user.id);
    await store.flush();
  }

  async loadCurrent(server: string): Promise<AuthCredentials | null> {
    const store = await this.store();
    const uid = String(await store.get(currentKey(server), ''));
    if (!/^[0-9a-f]{32}$/.test(uid)) {
      return null;
    }
    return this.load(server, uid);
  }

  async load(server: string, uid: string): Promise<AuthCredentials | null> {
    try {
      const base = alias(server, uid);
      const metaRaw = await this.get(base + META_SUFFIX);
      const accessToken = await this.get(base + ACCESS_SUFFIX);
      const refreshToken = await this.get(base + REFRESH_SUFFIX);
      if (metaRaw === null || accessToken === null || refreshToken === null ||
        accessToken.length === 0 || refreshToken.length === 0) {
        return null;
      }
      const meta = JSON.parse(metaRaw) as StoredMeta;
      if (meta.user.id !== uid) {
        return null;
      }
      const credentials: AuthCredentials = {
        accessToken: accessToken,
        refreshToken: refreshToken,
        accessCookieName: meta.accessCookieName,
        refreshCookieName: meta.refreshCookieName,
        user: meta.user,
        expiresAt: meta.expiresAt
      };
      return credentials;
    } catch (_) {
      return null;
    }
  }

  async clearCurrent(server: string): Promise<void> {
    const store = await this.store();
    const uid = String(await store.get(currentKey(server), ''));
    if (/^[0-9a-f]{32}$/.test(uid)) {
      const base = alias(server, uid);
      await this.remove(base + META_SUFFIX);
      await this.remove(base + ACCESS_SUFFIX);
      await this.remove(base + REFRESH_SUFFIX);
    }
    await store.delete(currentKey(server));
    await store.flush();
  }
}
