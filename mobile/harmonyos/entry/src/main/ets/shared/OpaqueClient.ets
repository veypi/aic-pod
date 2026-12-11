import { common } from '@kit.AbilityKit';
import { util } from '@kit.ArkTS';
import { webview } from '@kit.ArkWeb';
import { AuthError } from './Errors';

export interface OpaqueMessage {
  id: string;
  message: string;
}

interface PendingOpaqueCall {
  resolve: (message: OpaqueMessage) => void;
  reject: (error: AuthError) => void;
}

export class OpaqueProxy {
  private readonly owner: OpaqueClient;

  constructor(owner: OpaqueClient) {
    this.owner = owner;
  }

  complete(id: string, payload: string): void {
    this.owner.complete(id, payload);
  }
}

/** 鸿蒙安装包内的 OPAQUE WASM；ArkWeb 只做本地计算，不请求认证 API。 */
export class OpaqueClient {
  readonly proxy: OpaqueProxy;
  private readonly context: common.UIAbilityContext;
  private controller: webview.WebviewController | null = null;
  private prepareFlight: Promise<void> | null = null;
  private loaded: boolean = false;
  private readonly loadWaiters: Array<() => void> = [];
  private readonly pending: Map<string, PendingOpaqueCall> = new Map();

  constructor(context: common.UIAbilityContext) {
    this.context = context;
    this.proxy = new OpaqueProxy(this);
  }

  attach(controller: webview.WebviewController): void {
    this.controller = controller;
  }

  markLoaded(): void {
    this.loaded = true;
    for (const done of this.loadWaiters) {
      done();
    }
    this.loadWaiters.length = 0;
  }

  async call(method: string, args: string[]): Promise<OpaqueMessage> {
    await this.prepare();
    const controller = this.controller;
    if (controller === null) {
      throw new AuthError('OPAQUE 客户端尚未就绪。');
    }
    const id = util.generateRandomUUID(true);
    const argsJSON = JSON.stringify(args);
    const result = new Promise<OpaqueMessage>((resolve, reject) => {
      this.pending.set(id, { resolve, reject });
    });
    const script = `globalThis.vbaseOpaqueBridge.invoke(${JSON.stringify(id)}, ${JSON.stringify(method)}, ${JSON.stringify(argsJSON)})`;
    try {
      await controller.runJavaScript(script);
    } catch (error) {
      this.pending.delete(id);
      throw new AuthError(error instanceof Error ? error.message : String(error));
    }
    return result;
  }

  complete(id: string, payload: string): void {
    const call = this.pending.get(id);
    if (call === undefined) {
      return;
    }
    this.pending.delete(id);
    try {
      const root = JSON.parse(payload) as Record<string, Object>;
      if (root['ok'] === true) {
        const result = root['result'] as Record<string, Object>;
        call.resolve({
          id: String(result['id'] ?? ''),
          message: String(result['message'] ?? '')
        });
        return;
      }
      call.reject(new AuthError(
        String(root['error'] ?? 'OPAQUE authentication failed'),
        Number(root['code'] ?? 0),
        Number(root['status'] ?? 0)
      ));
    } catch (error) {
      call.reject(new AuthError(error instanceof Error ? error.message : String(error)));
    }
  }

  private async prepare(): Promise<void> {
    if (this.prepareFlight === null) {
      this.prepareFlight = this.load();
    }
    try {
      await this.prepareFlight;
    } catch (error) {
      this.prepareFlight = null;
      throw new AuthError(error instanceof Error ? error.message : String(error));
    }
  }

  private async load(): Promise<void> {
    const controller = this.controller;
    if (controller === null) {
      throw new AuthError('OPAQUE 客户端尚未就绪。');
    }
    if (!this.loaded) {
      await new Promise<void>((resolve) => {
        this.loadWaiters.push(resolve);
      });
    }
    const bytes = await this.context.resourceManager.getRawFileContent('opaque/opaque.wasm');
    const base64 = new util.Base64Helper().encodeToStringSync(bytes);
    await controller.runJavaScript(`globalThis.vbaseOpaquePrepare(${JSON.stringify(base64)})`);
  }
}
