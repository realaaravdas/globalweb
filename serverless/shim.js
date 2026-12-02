// Routes the app's /api/ requests to the in-browser worker instead of a server.
(() => {
  const worker = new Worker('/worker.js');
  const pending = new Map();
  const realFetch = window.fetch.bind(window);
  let next = 0;

  worker.onmessage = ({ data }) => {
    const p = pending.get(data.id);
    if (!p) return;
    if (data.status) p.resolve(new Response(p.stream, { status: data.status, headers: { 'Content-Type': data.type } }));
    else if (data.chunk) p.ctl.enqueue(data.chunk);
    else if (data.error) { p.reject(new Error(data.error)); pending.delete(data.id); }
    else if (data.end) { p.ctl.close(); pending.delete(data.id); }
  };

  window.fetch = (input, opts = {}) => {
    if (typeof input !== 'string' || !input.startsWith('/api/')) return realFetch(input, opts);
    const id = ++next;
    return new Promise((resolve, reject) => {
      const p = { resolve, reject };
      p.stream = new ReadableStream({ start: (c) => { p.ctl = c; } });
      pending.set(id, p);
      const cancel = () => {
        if (!pending.delete(id)) return;
        worker.postMessage({ id, abort: true });
        const err = new DOMException('Aborted', 'AbortError');
        reject(err);
        p.ctl.error(err);
      };
      if (opts.signal?.aborted) return cancel();
      opts.signal?.addEventListener('abort', cancel);
      worker.postMessage({ id, method: opts.method || 'GET', url: input, body: opts.body || '' });
    });
  };
})();
