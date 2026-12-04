import { common } from '@kit.AbilityKit';
import { preferences } from '@kit.ArkData';
import { asset } from '@kit.AssetStoreKit';
import { util } from '@kit.ArkTS';
import { AuthCredentials } from './Models';

const PREFERENCES_NAME: string = 'ivec_ai_auth';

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

  async save(server: string, credentials: AuthCredentials): Promise<void> {
    const attributes: asset.AssetMap = new Map<asset.Tag, asset.Value>();
    attributes.set(asset.Tag.ALIAS, bytes(alias(server, credentials.user.id)));
    attributes.set(asset.Tag.SECRET, bytes(JSON.stringify(credentials)));
    attributes.set(asset.Tag.ACCESSIBILITY, asset.Accessibility.DEVICE_FIRST_UNLOCKED);
    attributes.set(asset.Tag.AUTH_TYPE, asset.AuthType.NONE);
    attributes.set(asset.Tag.SYNC_TYPE, asset.SyncType.NEVER);
    attributes.set(asset.Tag.CONFLICT_RESOLUTION, asset.ConflictResolution.OVERWRITE);
    await asset.add(attributes);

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
      const query: asset.AssetMap = new Map<asset.Tag, asset.Value>();
      query.set(asset.Tag.ALIAS, bytes(alias(server, uid)));
      query.set(asset.Tag.RETURN_TYPE, asset.ReturnType.ALL);
      const results = await asset.query(query);
      if (results.length !== 1) {
        return null;
      }
      const secret = results[0].get(asset.Tag.SECRET);
      if (!(secret instanceof Uint8Array)) {
        return null;
      }
      const credentials = JSON.parse(text(secret)) as AuthCredentials;
      if (credentials.user.id !== uid || credentials.accessToken.length === 0 ||
        credentials.refreshToken.length === 0) {
        return null;
      }
      return credentials;
    } catch (_) {
      return null;
    }
  }

  async clearCurrent(server: string): Promise<void> {
    const store = await this.store();
    const uid = String(await store.get(currentKey(server), ''));
    if (/^[0-9a-f]{32}$/.test(uid)) {
      try {
        const query: asset.AssetMap = new Map<asset.Tag, asset.Value>();
        query.set(asset.Tag.ALIAS, bytes(alias(server, uid)));
        await asset.remove(query);
      } catch (_) {
      }
    }
    await store.delete(currentKey(server));
    await store.flush();
  }
}
