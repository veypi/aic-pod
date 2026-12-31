import { abilityAccessCtrl, bundleManager, common, ConfigurationConstant, Permissions } from '@kit.AbilityKit';
import { window } from '@kit.ArkUI';

export const MIC_PERMISSION: Permissions = 'ohos.permission.MICROPHONE';
export const CALENDAR_READ_PERMISSION: Permissions = 'ohos.permission.READ_CALENDAR';
export const CALENDAR_WRITE_PERMISSION: Permissions = 'ohos.permission.WRITE_CALENDAR';

export async function openExternal(context: common.UIAbilityContext, url: string): Promise<void> {
  if (!url.startsWith('https://') && !url.startsWith('http://') && !url.startsWith('mailto:')) {
    throw new Error('不支持打开该地址。');
  }
  await context.startAbility({
    action: 'ohos.want.action.viewData',
    uri: url,
    entities: ['entity.system.browsable']
  });
}

export function hasAppPermissions(perms: Permissions[]): boolean {
  const at = abilityAccessCtrl.createAtManager();
  const tokenId = bundleManager.getBundleInfoForSelfSync(0).appInfo.accessTokenId;
  const granted = abilityAccessCtrl.GrantStatus.PERMISSION_GRANTED;
  for (const perm of perms) {
    if (at.checkAccessTokenSync(tokenId, perm) !== granted) {
      return false;
    }
  }
  return true;
}

/// 只向系统请求当前未授予的权限；用户拒绝或系统拒绝再次弹窗时返回当前实际授权结果，不抛错打断界面。
export async function requestAppPermissions(context: common.UIAbilityContext, perms: Permissions[]): Promise<boolean> {
  if (hasAppPermissions(perms)) {
    return true;
  }
  try {
    const at = abilityAccessCtrl.createAtManager();
    await at.requestPermissionsFromUser(context, perms);
  } catch (_) {
    // 已拒绝过/系统限制重复弹窗时静默回落到实际状态，由界面提供「去设置」出口。
  }
  return hasAppPermissions(perms);
}

/// 打开系统设置里本应用的详情页（权限开关页）。
export async function openAppPermissionSettings(context: common.UIAbilityContext): Promise<void> {
  const bundleName = bundleManager.getBundleInfoForSelfSync(0).name;
  await context.startAbility({
    bundleName: 'com.huawei.hmos.settings',
    abilityName: 'com.huawei.hmos.settings.MainAbility',
    uri: 'application_info_entry',
    parameters: {
      pushParams: bundleName
    }
  });
}

/// 沉浸式系统栏：布局全屏、栏背景透明，品牌背景由页面 expandSafeArea 延伸。
/// 栏内图标文字色跟随壳主题；auto 时读系统当前深浅色。
export async function applySystemBars(context: common.UIAbilityContext, theme: string): Promise<void> {
  let dark = theme === 'dark';
  if (theme !== 'dark' && theme !== 'light') {
    dark = context.config.colorMode === ConfigurationConstant.ColorMode.COLOR_MODE_DARK;
  }
  const content = dark ? '#FFFFFFFF' : '#FF000000';
  const win = await window.getLastWindow(context);
  await win.setWindowLayoutFullScreen(true);
  await win.setWindowSystemBarProperties({
    statusBarColor: '#00000000',
    navigationBarColor: '#00000000',
    statusBarContentColor: content,
    navigationBarContentColor: content
  });
}
