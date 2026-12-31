// Playwright-only MyGo substitute. The test context serves the desktop bundle
// at the disposable API's loopback origin and blocks every other origin.
(() => {
  if (location.protocol !== 'http:' || location.hostname !== '127.0.0.1' || !location.port) return;
  const sessionKey = 'test-desktop-session';
  const decode = data => Uint8Array.from(atob(data), ch => ch.charCodeAt(0));

  // @mygo-plugins/fetch reads one header message, then base64 body chunks.
  function channel() {
    let sender;
    const stream = new ReadableStream({ start(controller) { sender = controller; } });
    return {
      push(part) { sender?.enqueue(part); },
      close() { sender?.close(); sender = null; },
      [Symbol.asyncIterator]() { return stream[Symbol.asyncIterator](); },
    };
  }

  async function fetchFixture(request, parts) {
    try {
      const { pathname, search } = new URL(request.url);
      if (!pathname.startsWith('/api/')) throw new Error('Expected an API request');
      // Keep multipart boundaries, binary payloads, CSRF headers and the
      // browser's real HttpOnly cookies. Never use the production hostname.
      const response = await fetch(location.origin + pathname + search, {
        method: request.method, headers: request.headers,
        body: request.body == null ? null : decode(request.body),
        credentials: 'same-origin', redirect: 'error',
      });
      parts.push({ status: response.status, statusText: response.statusText,
        headers: [...response.headers], url: request.url });
      const bytes = new Uint8Array(await response.arrayBuffer());
      for (let i = 0; i < bytes.length; i += 32768)
        parts.push({ chunk: btoa(String.fromCharCode(...bytes.subarray(i, i + 32768))) });
    } finally {
      parts.close();
    }
  }

  window.mygo = {
    locale: 'zh-CN', dir: 'ltr', preferences: {}, channel,
    on: () => () => {}, once: () => () => {},
    window: { isMaximized: async () => false },
    async call(method, ...args) {
      switch (method) {
        case 'plugin:fetch.Fetch': return fetchFixture(...args);
        case 'shell.Version': return '0.0.0-test';
        case 'shell.CheckUpdateStartup': return null;
        case 'shell.RestoreReviewSession':
          // The context drops review_session on fresh document loads,
          // like desktop/session.go. The API validates review_access.
          return JSON.parse(localStorage.getItem(sessionKey));
        case 'shell.SaveReviewSession':
          localStorage.setItem(sessionKey, JSON.stringify({ adminUsername: args[1] }));
          return;
        case 'shell.ForgetReviewSession':
          if (args[1]) localStorage.setItem(sessionKey, JSON.stringify({ adminUsername: '' }));
          else localStorage.removeItem(sessionKey);
          return;
        case 'shell.NonokaStatus':
          return { nonokaDir: '', slotsDir: '', dirExists: false, hasLiveDb: false,
            active: '', activeLabel: '', previous: '', hasUnsavedEdits: false, glossaryFiles: 0, slots: [] };
        case 'shell.GetLocalConfig':
          return { nonokaDir: '', defaultNonokaDir: '', effectiveNonokaDir: '',
            llm: { provider: 'codex', model: '', baseUrl: '', hasApiKey: false, timeout: 180 } };
        case 'shell.GetMergeRunnerState':
          return { running: false, sessionId: '', provider: '', model: '', currentPath: '',
            completed: 0, repaired: 0, failed: 0, message: '' };
        case 'shell.SaveDownload': {
          // Let both Playwright suites inspect the bytes handed to Go.
          const link = document.createElement('a');
          link.download = args[0];
          link.href = URL.createObjectURL(new Blob([decode(args[1])]));
          link.click();
          setTimeout(() => URL.revokeObjectURL(link.href), 60000);
          return link.download;
        }
        default: throw new Error('Unexpected desktop call: ' + method);
      }
    },
  };
})();
