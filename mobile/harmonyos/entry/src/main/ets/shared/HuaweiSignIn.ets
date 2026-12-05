import { common } from '@kit.AbilityKit';
import { authentication } from '@kit.AccountKit';
import { util } from '@kit.ArkTS';
import { BusinessError } from '@kit.BasicServicesKit';
import { AuthError } from './Errors';

// Account Kit：用户主动关闭系统授权页。取消不是错误，界面静默忽略。
export const HUAWEI_SIGN_IN_CANCELLED: number = 1001502012;
// Account Kit 只收这个形状的 nonce；不合规时签出的 ID Token 带缺省「default」，服务端一定拒绝，
// 所以不合规直接失败，不发授权请求。
const NONCE_PATTERN: RegExp = /^[0-9a-zA-Z:/.\-_]{1,255}$/;

export function isHuaweiSignInCancelled(error: Object): boolean {
  return error instanceof AuthError && error.businessCode === HUAWEI_SIGN_IN_CANCELLED;
}

// 华为账号登录（Account Kit）：拿带服务端 nonce 的 ID Token，验签/受众/nonce 都在服务端。
// 只要 openid + idtoken：不申请头像昵称、手机号（需 AGC 额外权限），也不要授权码（服务端不换码、无需 Client Secret）。
// 应用 Client ID 必须在 module.json5 的 client_id 元数据里显式配置（与 APP ID 相同也要配，
// 否则授权报 1001502003）；服务端身份源里的 Client ID 必须是同一个值，否则 ID Token 受众对不上。
//
// 错误约定：AuthError 的 businessCode 携带 Account Kit 原生错误码或 9000x 本地业务码，
// 文案由 L10n 的 error.<code> 键翻译（中英双语），这里不写死界面文案。
export class HuaweiSignInClient {
  static async signIn(context: common.UIAbilityContext, nonce: string): Promise<string> {
    if (!NONCE_PATTERN.test(nonce)) {
      throw new AuthError('', 90001);
    }
    const request = new authentication.HuaweiIDProvider().createAuthorizationWithHuaweiIDRequest();
    request.scopes = ['openid'];
    request.permissions = ['idtoken'];
    // 未登录华为账号时先拉起系统登录页；已登录但未授权过本应用时拉起授权页。
    request.forceAuthorization = true;
    request.state = util.generateRandomUUID(false);
    request.nonce = nonce;
    // PS256 是 Account Kit 缺省与推荐值；写明以免依赖缺省。服务端 PS256/RS256 都接受。
    request.idTokenSignAlgorithm = authentication.IdTokenSignAlgorithm.PS256;
    const controller = new authentication.AuthenticationController(context);
    let response: authentication.AuthorizationWithHuaweiIDResponse;
    try {
      response = await controller.executeRequest(request) as authentication.AuthorizationWithHuaweiIDResponse;
    } catch (error) {
      const code = (error as BusinessError).code;
      // 原生码进日志排障（1001502003=Client ID 未配/无效，1001500001=指纹，1001502014=未开通服务）。
      console.error(`ivec.ai huawei sign-in refused: ${code} ${(error as BusinessError).message ?? ''}`);
      // 原始 message 随错误携带：界面在翻译文案后附原始详情，便于定位具体无效参数。
      throw new AuthError((error as BusinessError).message ?? '', code);
    }
    if (response.state !== request.state) {
      throw new AuthError('', 90003);
    }
    const idToken = response.data?.idToken ?? '';
    if (idToken.length === 0) {
      throw new AuthError('', 90004);
    }
    return idToken;
  }
}
