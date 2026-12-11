// OPAQUE crypto bridge bundled into native clients. The native HTTP layer owns
// begin/finish requests and HttpOnly cookies; this bridge never fetches APIs.
(function (global) {
  function errorWithCode(message, code = 0, status = 0) {
    return Object.assign(new Error(message), { code, status });
  }

  function installOpaqueBridge(target, loadOpaque) {
    let ready;

    const load = () => {
      if (!ready) {
        ready = Promise.resolve(loadOpaque()).catch(error => {
          ready = undefined;
          throw error;
        });
      }
      return ready;
    };

    const call = async (method, argsJSON) => {
      try {
        const opaque = await load();
        const args = JSON.parse(argsJSON || '[]');
        const result = opaque[method](...args);
        if (result?.error) throw new Error(result.error);
        return JSON.stringify({ ok: true, result });
      } catch (error) {
        if (method === 'loginFinish' && error?.message?.startsWith('authentication failed')) {
          error = errorWithCode('Invalid username or password', 40104, 401);
        }
        return JSON.stringify({
          ok: false,
          error: error?.message || String(error),
          code: Number(error?.code) || 0,
          status: Number(error?.status) || 0,
        });
      }
    };

    const invoke = (id, method, argsJSON) => {
      void call(method, argsJSON).then(payload => {
        if (target.AicOpaque?.complete) target.AicOpaque.complete(id, payload);
        else if (target.aicOpaque?.complete) target.aicOpaque.complete(id, payload);
        else target.webkit?.messageHandlers?.aicOpaque?.postMessage({ id, payload });
      });
    };

    target.vbaseOpaqueBridge = { call, invoke };
    return target.vbaseOpaqueBridge;
  }

  global.installOpaqueBridge = installOpaqueBridge;
})(globalThis);
