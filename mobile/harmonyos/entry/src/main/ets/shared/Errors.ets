import { BusinessError } from '@kit.BasicServicesKit';

export class AuthError extends Error {
  readonly businessCode: number;
  readonly status: number;
  readonly requiresRelogin: boolean;

  constructor(message: string, businessCode: number = 0, status: number = 0, requiresRelogin: boolean = false) {
    super(message);
    this.name = 'AuthError';
    this.businessCode = businessCode;
    this.status = status;
    this.requiresRelogin = requiresRelogin;
  }
}

export function errorMessage(error: Object): string {
  if (error instanceof Error && error.message.length > 0) {
    return error.message;
  }
  const business = error as BusinessError;
  if (business.message !== undefined && business.message.length > 0) {
    return business.message;
  }
  return '操作失败，请重试。';
}
