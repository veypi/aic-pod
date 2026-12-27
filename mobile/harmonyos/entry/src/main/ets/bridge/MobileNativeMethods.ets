import { abilityAccessCtrl, bundleManager, common, Permissions } from '@kit.AbilityKit';
import { batteryInfo, BusinessError, deviceInfo } from '@kit.BasicServicesKit';
import { calendarManager } from '@kit.CalendarKit';
import { i18n } from '@kit.LocalizationKit';
import { MobileHostError } from './MobileHostProtocol';

const READ_CALENDAR_PERM: Permissions = 'ohos.permission.READ_CALENDAR';
const WRITE_CALENDAR_PERM: Permissions = 'ohos.permission.WRITE_CALENDAR';
const GRANTED: number = abilityAccessCtrl.GrantStatus.PERMISSION_GRANTED;

interface LocatedEvent {
  calendar: calendarManager.Calendar;
  event: calendarManager.Event;
}

export class MobileNativeMethods {
  private readonly context: common.UIAbilityContext;

  constructor(context: common.UIAbilityContext) {
    this.context = context;
  }

  async invoke(method: string, params: Record<string, Object>): Promise<Record<string, Object>> {
    switch (method) {
      case 'device_info':
        return this.deviceInfo();
      case 'battery':
        return this.battery();
      case 'calendar_calendars':
        return this.calendarCalendars();
      case 'calendar_events':
        return this.calendarEvents(params);
      case 'calendar_create':
        return this.calendarCreate(params);
      case 'calendar_update':
        return this.calendarUpdate(params);
      case 'calendar_delete':
        return this.calendarDelete(params);
      default:
        throw new MobileHostError('unsupported', `Unsupported native method: ${method}`);
    }
  }

  private deviceInfo(): Record<string, Object> {
    const osFull = deviceInfo.osFullName || 'HarmonyOS';
    const versionMatch = /([0-9]+\.[0-9]+(?:\.[0-9]+)?)/.exec(osFull);
    const osVersion = versionMatch !== null ? versionMatch[1] : osFull;
    const marketName = deviceInfo.marketName || '';
    const name = marketName.length > 0 ? marketName : '华为手机';
    return {
      'os': 'harmonyos',
      'os_version': osVersion,
      'model': deviceInfo.productModel || marketName || 'HarmonyOS',
      'name': name,
      'app_version': this.versionName(),
      'locale': i18n.getSystemLocale()
    };
  }

  private battery(): Record<string, Object> {
    const soc = batteryInfo.batterySOC;
    const level = soc >= 0 ? Math.min(100, soc) / 100 : -1;
    const status = batteryInfo.chargingStatus;
    let state = 'unknown';
    if (status === batteryInfo.BatteryChargeState.ENABLE) {
      state = 'charging';
    } else if (status === batteryInfo.BatteryChargeState.FULL) {
      state = 'full';
    } else if (status === batteryInfo.BatteryChargeState.DISABLE) {
      state = 'unplugged';
    }
    return {
      'level': level,
      'charging': state === 'charging',
      'state': state
    };
  }

  private versionName(): string {
    try {
      const info = bundleManager.getBundleInfoForSelfSync(0);
      return info.versionName || '0.1.0';
    } catch (_) {
      return '0.1.0';
    }
  }

  private appAccessTokenId(): number {
    return bundleManager.getBundleInfoForSelfSync(0).appInfo.accessTokenId;
  }

  /**
   * 检查并在未决定时请求日历权限；拒绝（或系统不允许再次弹窗）时返回 permission_denied，
   * 绝不静默返回空列表冒充无日程，也不跳系统设置页。
   */
  private async ensureCalendarPermissions(write: boolean): Promise<void> {
    try {
      const perms: Permissions[] = write ? [READ_CALENDAR_PERM, WRITE_CALENDAR_PERM] : [READ_CALENDAR_PERM];
      const tokenId = this.appAccessTokenId();
      const at = abilityAccessCtrl.createAtManager();
      const missing: Permissions[] = [];
      for (const perm of perms) {
        const status = at.checkAccessTokenSync(tokenId, perm);
        if (status !== GRANTED) {
          missing.push(perm);
        }
      }
      if (missing.length === 0) {
        return;
      }
      const result = await at.requestPermissionsFromUser(this.context, missing);
      for (let i = 0; i < missing.length; i++) {
        const auth = result.authResults[i];
        if (auth !== GRANTED) {
          throw new MobileHostError('permission_denied',
            'Calendar permission is not granted. Please grant Calendar access for ivec.ai in system Settings.');
        }
      }
    } catch (error) {
      throw this.mapCalendarError(error as Object);
    }
  }

  private mapCalendarError(error: Object): MobileHostError {
    if (error instanceof MobileHostError) {
      return error;
    }
    const message = error instanceof Error ? error.message : String(error);
    const code = (error as BusinessError).code;
    if (code === 201 || (typeof message === 'string' && message.indexOf('Permission denied') >= 0)) {
      return new MobileHostError('permission_denied', 'Calendar permission denied: grant Calendar access in system Settings.');
    }
    if (code === 801) {
      return new MobileHostError('unsupported', 'Calendar capability is not supported on this device.');
    }
    if (code === 23900003) {
      return new MobileHostError('not_found', 'Calendar account was not found.');
    }
    return new MobileHostError('internal', message.length > 0 ? message : 'Calendar operation failed');
  }

  private wrapCalendarError(error: Object): MobileHostError {
    return this.mapCalendarError(error);
  }

  private async allCalendars(): Promise<calendarManager.Calendar[]> {
    try {
      const mgr = calendarManager.getCalendarManager(this.context);
      const list = await mgr.getAllCalendars();
      if (list.length > 0) {
        return list;
      }
      const def = await mgr.getCalendar();
      return [def];
    } catch (error) {
      throw this.wrapCalendarError(error as Object);
    }
  }

  private async findCalendarById(calendarId: string): Promise<calendarManager.Calendar> {
    const list = await this.allCalendars();
    for (const cal of list) {
      if (String(cal.id) === calendarId) {
        return cal;
      }
    }
    throw new MobileHostError('not_found', `Calendar ${calendarId} was not found`);
  }

  private async calendarCalendars(): Promise<Record<string, Object>> {
    await this.ensureCalendarPermissions(false);
    try {
      const list = await this.allCalendars();
      const items: Record<string, Object>[] = [];
      for (const cal of list) {
        const account = cal.getAccount();
        const title = account.displayName && account.displayName.length > 0 ? account.displayName : account.name;
        const item: Record<string, Object> = {
          'id': String(cal.id),
          'title': title,
          'read_only': account.type === calendarManager.CalendarType.BIRTHDAY ||
            account.type === calendarManager.CalendarType.SUBSCRIBED,
          'source': account.name
        };
        try {
          const color = cal.getConfig().color;
          if (color !== undefined) {
            item['color'] = color;
          }
        } catch (_) {
        }
        items.push(item);
      }
      return { 'calendars': items as Object };
    } catch (error) {
      throw this.wrapCalendarError(error as Object);
    }
  }

  private requireTimeRange(params: Record<string, Object>): number[] {
    const startMs = Number(params['startMs']);
    const endMs = Number(params['endMs']);
    if (params['startMs'] === undefined || params['endMs'] === undefined ||
      !Number.isFinite(startMs) || !Number.isFinite(endMs) || endMs < startMs) {
      throw new MobileHostError('invalid_argument', 'startMs and endMs must be valid timestamps with endMs >= startMs');
    }
    return [startMs, endMs];
  }

  private mapEvent(cal: calendarManager.Calendar, ev: calendarManager.Event): Record<string, Object> {
    const item: Record<string, Object> = {
      'id': String(ev.id ?? 0),
      'calendarId': String(cal.id),
      'title': ev.title ?? '',
      'startMs': ev.startTime,
      'endMs': ev.endTime,
      'allDay': ev.isAllDay ?? false
    };
    if (ev.location !== undefined && ev.location.location !== undefined) {
      item['location'] = ev.location.location;
    }
    if (ev.description !== undefined) {
      item['notes'] = ev.description;
    }
    return item;
  }

  private async calendarEvents(params: Record<string, Object>): Promise<Record<string, Object>> {
    await this.ensureCalendarPermissions(false);
    const range = this.requireTimeRange(params);
    let limit = params['limit'] === undefined ? 100 : Number(params['limit']);
    if (!Number.isFinite(limit) || limit <= 0) {
      limit = 100;
    }
    limit = Math.min(Math.floor(limit), 500);

    let calendars: calendarManager.Calendar[] = [];
    const calendarId = params['calendarId'] === undefined ? '' : String(params['calendarId']);
    if (calendarId.length > 0) {
      calendars = [await this.findCalendarById(calendarId)];
    } else {
      calendars = await this.allCalendars();
    }

    const found: Record<string, Object>[] = [];
    let firstError: Object | null = null;
    let succeeded = 0;
    for (const cal of calendars) {
      try {
        const events = await cal.getEvents(calendarManager.EventFilter.filterByTime(range[0], range[1]));
        succeeded++;
        for (const ev of events) {
          found.push(this.mapEvent(cal, ev));
        }
      } catch (error) {
        if (calendarId.length > 0) {
          throw this.wrapCalendarError(error as Object);
        }
        if (firstError === null) {
          firstError = error as Object;
        }
      }
    }
    if (succeeded === 0 && firstError !== null) {
      throw this.wrapCalendarError(firstError);
    }
    found.sort((a: Record<string, Object>, b: Record<string, Object>): number =>
      Number(a['startMs']) - Number(b['startMs']));
    return { 'events': found.slice(0, limit) as Object };
  }

  private buildEventFields(params: Record<string, Object>, isCreate: boolean, existing?: calendarManager.Event): calendarManager.Event {
    const type = existing !== undefined ? existing.type : calendarManager.EventType.NORMAL;
    const startTime = params['startMs'] !== undefined ? Number(params['startMs']) :
      (existing !== undefined ? existing.startTime : 0);
    const endTime = params['endMs'] !== undefined ? Number(params['endMs']) :
      (existing !== undefined ? existing.endTime : 0);
    if (!Number.isFinite(startTime) || !Number.isFinite(endTime) || endTime < startTime ||
      (isCreate && (params['startMs'] === undefined || params['endMs'] === undefined))) {
      throw new MobileHostError('invalid_argument', 'Valid startMs and endMs are required');
    }
    const title = params['title'] !== undefined ? String(params['title']) :
      (existing !== undefined ? (existing.title ?? '') : '');
    if (isCreate && title.trim().length === 0) {
      throw new MobileHostError('invalid_argument', 'title must not be empty');
    }
    const ev: calendarManager.Event = {
      'type': type,
      'title': title,
      'startTime': startTime,
      'endTime': endTime,
      'isAllDay': params['allDay'] !== undefined ? params['allDay'] === true : (existing?.isAllDay ?? false)
    };
    // location/notes：未传不改；显式空串清空（不写 location / description 字段）。
    const locParam = params['location'] !== undefined ? String(params['location']) : undefined;
    if (locParam !== undefined) {
      // 显式空串清空 location（显式传空 location 对象确保覆盖旧值）。
      ev.location = { 'location': locParam };
    } else if (existing !== undefined && existing.location !== undefined) {
      ev.location = existing.location;
    }

    const notesParam = params['notes'] !== undefined ? String(params['notes']) : undefined;
    if (notesParam !== undefined) {
      if (notesParam.length > 0) {
        ev.description = notesParam;
      } else {
        ev.description = '';
      }
    } else if (existing !== undefined && existing.description !== undefined) {
      ev.description = existing.description;
    }
    return ev;
  }

  private async calendarCreate(params: Record<string, Object>): Promise<Record<string, Object>> {
    await this.ensureCalendarPermissions(true);
    try {
      let cal: calendarManager.Calendar;
      const calendarId = params['calendarId'] === undefined ? '' : String(params['calendarId']);
      if (calendarId.length > 0) {
        cal = await this.findCalendarById(calendarId);
      } else {
        cal = await calendarManager.getCalendarManager(this.context).getCalendar();
      }
      const ev = this.buildEventFields(params, true);
      const id = await cal.addEvent(ev);
      if (id <= 0) {
        throw new MobileHostError('internal', 'Calendar event creation failed');
      }
      return { 'id': String(id) };
    } catch (error) {
      throw this.wrapCalendarError(error as Object);
    }
  }

  private async locateEvent(numId: number): Promise<LocatedEvent> {
    const calendars = await this.allCalendars();
    const filter = calendarManager.EventFilter.filterById([numId]);
    for (const cal of calendars) {
      try {
        const list = await cal.getEvents(filter);
        if (list.length > 0 && list[0].id !== undefined) {
          return { calendar: cal, event: list[0] };
        }
      } catch (_) {
      }
    }
    throw new MobileHostError('not_found', `Calendar event ${numId} was not found`);
  }

  private async calendarUpdate(params: Record<string, Object>): Promise<Record<string, Object>> {
    await this.ensureCalendarPermissions(true);
    const rawId = params['id'] === undefined ? '' : String(params['id']);
    const numId = Number(rawId);
    if (rawId.length === 0 || !Number.isInteger(numId) || numId <= 0) {
      throw new MobileHostError('invalid_argument', 'id must be a positive event id string');
    }
    try {
      const located = await this.locateEvent(numId);
      const next = this.buildEventFields(params, false, located.event);
      next.id = numId;
      await located.calendar.updateEvent(next);
      return { 'ok': true };
    } catch (error) {
      throw this.wrapCalendarError(error as Object);
    }
  }

  private async calendarDelete(params: Record<string, Object>): Promise<Record<string, Object>> {
    await this.ensureCalendarPermissions(true);
    const rawId = params['id'] === undefined ? '' : String(params['id']);
    const numId = Number(rawId);
    if (rawId.length === 0 || !Number.isInteger(numId) || numId <= 0) {
      throw new MobileHostError('invalid_argument', 'id must be a positive event id string');
    }
    try {
      const located = await this.locateEvent(numId);
      await located.calendar.deleteEvent(numId);
      return { 'ok': true };
    } catch (error) {
      throw this.wrapCalendarError(error as Object);
    }
  }
}
