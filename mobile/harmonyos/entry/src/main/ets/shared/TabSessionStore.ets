import { common } from '@kit.AbilityKit';
import { preferences } from '@kit.ArkData';
import { buildTabSession, TabSessionRecord } from './TabSession';

const TAB_SESSION_PREFERENCES: string = 'ivec_ai_tab_session';

function preferenceKey(server: string): string {
  return `session.${server}`;
}

// 按服务器串行写入，避免快速路由/布局变化时异步 flush 乱序覆盖新值。
export class TabSessionStore {
  private static queue: Promise<void> = Promise.resolve();

  private static enqueue(action: () => Promise<void>): Promise<void> {
    const task: Promise<void> = TabSessionStore.queue.then(action);
    TabSessionStore.queue = task.catch((): void => {});
    return task;
  }

  private static async open(context: common.UIAbilityContext): Promise<preferences.Preferences> {
    return preferences.getPreferences(context, { name: TAB_SESSION_PREFERENCES });
  }

  static async load(context: common.UIAbilityContext, server: string,
    uid: string): Promise<TabSessionRecord | null> {
    if (server.length === 0 || uid.length === 0) {
      return null;
    }
    try {
      const store = await TabSessionStore.open(context);
      const raw = String(await store.get(preferenceKey(server), ''));
      if (raw.length === 0) {
        return null;
      }
      const parsed = JSON.parse(raw) as Record<string, Object>;
      const record = buildTabSession(server, String(parsed['uid'] ?? ''),
        String(parsed['url'] ?? ''), String(parsed['session'] ?? ''));
      if (record === null || record.uid !== uid) {
        return null;
      }
      return record;
    } catch (error) {
      console.error(`load tab session failed: ${String(error)}`);
      return null;
    }
  }

  static save(context: common.UIAbilityContext, server: string,
    record: TabSessionRecord): Promise<void> {
    return TabSessionStore.enqueue(async (): Promise<void> => {
      const valid = buildTabSession(server, record.uid, record.url, record.session);
      if (valid === null) {
        throw new Error('invalid tab session');
      }
      const store = await TabSessionStore.open(context);
      await store.put(preferenceKey(server), JSON.stringify(valid));
      await store.flush();
    });
  }

  static clear(context: common.UIAbilityContext, server: string): Promise<void> {
    return TabSessionStore.enqueue(async (): Promise<void> => {
      try {
        const store = await TabSessionStore.open(context);
        await store.delete(preferenceKey(server));
        await store.flush();
      } catch (error) {
        console.error(`clear tab session failed: ${String(error)}`);
      }
    });
  }
}
