import { common, ConfigurationConstant } from '@kit.AbilityKit';
import { window } from '@kit.ArkUI';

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
