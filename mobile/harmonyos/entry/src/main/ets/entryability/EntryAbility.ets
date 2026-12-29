import { AbilityConstant, Configuration, UIAbility, Want } from '@kit.AbilityKit';
import { window } from '@kit.ArkUI';
import { AppSettings } from '../shared/AppSettings';
import { applySystemBars } from '../shared/System';
import { MobileHostForegroundBus } from '../bridge/MobileHostController';

export default class EntryAbility extends UIAbility {
  onCreate(_want: Want, _launchParam: AbilityConstant.LaunchParam): void {
  }

  onWindowStageCreate(windowStage: window.WindowStage): void {
    // 沉浸式：页面背景延伸到状态栏与导航条，内容由 ArkUI 安全区避让。
    windowStage.getMainWindow()
      .then((win: window.Window) => win.setWindowLayoutFullScreen(true))
      .catch((error: Error): void => {
        console.error(`ivec.ai fullscreen failed: ${error.message}`);
      });
    windowStage.loadContent('pages/Index', (error) => {
      if (error.code) {
        console.error(`ivec.ai window load failed: ${error.code}`);
      }
    });
  }

  onForeground(): void {
    MobileHostForegroundBus.setForeground(true);
  }

  onBackground(): void {
    MobileHostForegroundBus.setForeground(false);
  }

  // 系统深浅色切换：跟随系统的主题需要刷新系统栏内容色，强制浅/深的不动。
  onConfigurationUpdate(_newConfig: Configuration): void {
    AppSettings.load(this.context)
      .then((settings) => applySystemBars(this.context, settings.theme))
      .catch((error: Error): void => {
        console.error(`ivec.ai system bars refresh failed: ${error.message}`);
      });
  }
}
