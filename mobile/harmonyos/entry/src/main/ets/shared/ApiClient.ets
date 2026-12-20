import { http } from '@kit.NetworkKit';
import { AuthError } from './Errors';
import { sitePath } from './Models';

export interface ApiResponse {
  status: number;
  body: string;
  cookies: string;
  header: Object;
}

export class ApiClient {
  async request(server: string, path: string, method: http.RequestMethod,
    body?: Record<string, string>, headers?: Record<string, string>): Promise<ApiResponse> {
    const client = http.createHttp();
    try {
      const requestHeaders: Record<string, string> = {
        'Accept': 'application/json',
        // 平台对带 Cookie 的写操作（refresh）强制同源：Origin 必须与请求目标一致。
        // server 是规范化后的完整 origin，调用方不能覆盖这个头。
        'Origin': server
      };
      if (headers !== undefined) {
        for (const key of Object.keys(headers)) {
          if (key.toLowerCase() !== 'origin') {
            requestHeaders[key] = headers[key];
          }
        }
      }
      if (body !== undefined) {
        requestHeaders['Content-Type'] = 'application/json';
      }
      const response = await client.request(sitePath(server, path), {
        method: method,
        header: requestHeaders,
        extraData: body === undefined ? '' : JSON.stringify(body),
        expectDataType: http.HttpDataType.STRING,
        usingCache: false,
        connectTimeout: 15000,
        readTimeout: 15000
      });
      const text = typeof response.result === 'string' ? response.result : JSON.stringify(response.result);
      if (response.responseCode < 200 || response.responseCode >= 300) {
        let message = '';
        let code = 0;
        try {
          const payload = JSON.parse(text) as Record<string, Object>;
          message = String(payload['message'] ?? '');
          code = Number(payload['code'] ?? 0);
          if (payload['error'] !== undefined) {
            const nested = payload['error'] as Record<string, Object>;
            if (message.length === 0) {
              message = String(nested['message'] ?? '');
            }
            if (code === 0) {
              code = Number(nested['code'] ?? 0);
            }
          }
        } catch (_) {
        }
        throw new AuthError(message.length > 0 ? message : `服务返回 ${response.responseCode}`,
          code, response.responseCode, response.responseCode === 401);
      }
      return {
        status: response.responseCode,
        body: text,
        cookies: response.cookies,
        header: response.header
      };
    } catch (error) {
      if (error instanceof AuthError) {
        throw error;
      }
      const message = error instanceof Error ? error.message : String(error);
      throw new AuthError(`无法连接平台服务器：${message}`);
    } finally {
      client.destroy();
    }
  }

  async get(server: string, path: string): Promise<ApiResponse> {
    return this.request(server, path, http.RequestMethod.GET);
  }

  async post(server: string, path: string, body: Record<string, string>,
    headers?: Record<string, string>): Promise<ApiResponse> {
    return this.request(server, path, http.RequestMethod.POST, body, headers);
  }
}
