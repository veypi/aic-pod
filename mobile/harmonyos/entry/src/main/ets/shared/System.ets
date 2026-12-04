import { common } from '@kit.AbilityKit';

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
