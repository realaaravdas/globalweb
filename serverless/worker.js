// Runs the Go API (WebAssembly) off the main thread and keeps its cache in IndexedDB.
importScripts('/wasm_exec.js');

const idb = (mode, fn) => new Promise((resolve, reject) => {
  const open = indexedDB.open('wikinova', 1);
  open.onupgradeneeded = () => open.result.createObjectStore('kv');
  open.onerror = () => reject(open.error);
  open.onsuccess = () => {
    const tx = open.result.transaction('kv', mode);
    const req = fn(tx.objectStore('kv'));
    tx.oncomplete = () => { open.result.close(); resolve(req.result); };
    tx.onerror = () => reject(tx.error);
  };
});

const ready = new Promise((resolve, reject) => {
  self.wikinovaReady = resolve;
  const go = new Go();
  WebAssembly.instantiateStreaming(fetch('/wikinova.wasm'), go.importObject)
    .then((r) => go.run(r.instance)).catch(reject);
}).then(async () => {
  try {
    const saved = await idb('readonly', (s) => s.get('cache'));
    if (saved) self.wikinovaRestore(saved);
  } catch { /* storage unavailable: start cold */ }
});

// Save at most every 3 s, also while a long crawl is still streaming.
let timer = null;
function saveSoon() {
  if (timer) return;
  timer = setTimeout(async () => {
    timer = null;
    const snap = self.wikinovaSnapshot();
    if (snap) try { await idb('readwrite', (s) => s.put(snap, 'cache')); } catch { /* quota */ }
  }, 3000);
}

const aborts = new Map();
self.onmessage = async ({ data }) => {
  const { id } = data;
  if (data.abort) { aborts.get(id)?.(); return; }
  try {
    await ready;
  } catch (e) {
    postMessage({ id, error: 'Could not start the app engine: ' + e.message });
    return;
  }
  aborts.set(id, self.wikinovaHandle(data.method, data.url, data.body,
    (status, type) => postMessage({ id, status, type }),
    (chunk) => { postMessage({ id, chunk }, [chunk.buffer]); saveSoon(); },
    () => { aborts.delete(id); postMessage({ id, end: true }); saveSoon(); }));
};
