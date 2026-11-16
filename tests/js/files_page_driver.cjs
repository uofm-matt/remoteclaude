// Drives the files page's real inline script (argv[2], extracted by tests/test_files_queue.py)
// under DOM/XHR/fetch stubs and prints one JSON line per scenario for the Python test to
// assert on. Not named *.test.cjs: it needs the rendered page, so node --test can't run it.
const fs = require('fs');
const vm = require('vm');
const src = fs.readFileSync(process.argv[2], 'utf8');

function page(opts = {}) {
  const els = {};
  const el = (id) => els[id] || (els[id] = {
    id, hidden: id === 'q' || id === 'st', disabled: false, textContent: '', value: '',
    style: {}, dataset: {}, handlers: {},
    addEventListener(t, f) { (this.handlers[t] = this.handlers[t] || []).push(f); },
    appendChild() {}, querySelectorAll() { return []; }, remove() {}, click() {},
  });
  const server = { have: {}, puts: {}, active: {}, maxActive: {} };
  const log = { reloads: 0, confirms: 0, deletes: 0 };
  const win = {};  // window-level listeners: the pull-to-refresh overlay's touch handlers
  class XHR {
    constructor() { this.upload = {}; this.h = {}; }
    open(_method, u) { this.u = u; }
    setRequestHeader(k, v) { this.h[k] = v; }
    send(blob) {
      const u = this.u;
      server.puts[u] = (server.puts[u] || 0) + 1;
      server.active[u] = (server.active[u] || 0) + 1;
      server.maxActive[u] = Math.max(server.maxActive[u] || 0, server.active[u]);
      setTimeout(() => {
        server.active[u]--;
        if (opts.failPut && opts.failPut(u)) { this.status = 500; this.onload(); return; }
        server.have[u] = +this.h['X-Rc-Offset'] + blob.size;
        this.status = 200; this.onload();
      }, 20);
    }
  }
  const ctx = {
    console, Promise, JSON, Math, parseInt, clearTimeout, encodeURIComponent,
    // long timers (status auto-clear, retry backoff) never fire, so the run ends promptly
    setTimeout: (f, ms) => (ms >= 1000 ? 0 : setTimeout(f, ms)),
    navigator: { userAgent: 'test' },
    localStorage: { getItem: () => null, setItem() {} },
    location: { reload() { log.reloads++; } },
    confirm: () => { log.confirms++; return !!opts.confirm; },
    addEventListener(t, f) { win[t] = f; },
    XMLHttpRequest: XHR,
    fetch: async (url, o) => {
      if (o && o.method === 'DELETE') {  // held until the scenario releases it
        log.deletes++;
        return new Promise((r) => { log.releaseDelete = (status) => r({ ok: status < 300, status }); });
      }
      return { ok: true, headers: { get: () => String(server.have[url] || 0) } };
    },
    document: {
      getElementById: el, querySelectorAll: () => [], querySelector: () => el('ul'),
      createElement: () => el('x' + Math.random()), scrollingElement: { scrollTop: 0 },
      body: { appendChild() {} },
    },
  };
  ctx.window = ctx;
  vm.createContext(ctx);
  vm.runInContext(src, ctx);
  ctx.sleep = () => Promise.resolve();
  const pick = (list) => els.f.handlers.change.forEach((h) => h({ target: { files: list, value: '' } }));
  const upload = () => els.go.handlers.click[0]();
  const pull = () => {  // a full pull-to-refresh gesture past the threshold
    win.touchstart({ touches: [{ clientY: 0 }] });
    win.touchmove({ touches: [{ clientY: 200 }] });
    win.touchend({});
  };
  const view = () => ({
    queue: els.q.hidden ? null : els.go.textContent, status: els.st.textContent,
    pending: ctx.PEND.map((f) => f.name), picker_locked: els.f.disabled,
    reloads: log.reloads, confirms: log.confirms, deletes: log.deletes, puts: server.puts,
    max_concurrent: Math.max(0, ...Object.values(server.maxActive)),
  });
  const removed = [];
  const row = (name) => ({  // a listing row's <a>, as del() reads it
    querySelector: () => ({ textContent: name }), getAttribute: () => '/files/' + name,
    closest: () => ({ remove() { removed.push(name); } }),
  });
  const del = (name) => ctx.del(row(name));
  return { ctx, pick, upload, pull, view, del, removed, log };
}
const file = (name, size, mtime = 1) => ({
  name, size, lastModified: mtime, slice: (a, b) => ({ size: b - a }),
});
const tick = (ms) => new Promise((r) => setTimeout(r, ms));
const report = (name, v) => console.log(JSON.stringify({ name, ...v }));

(async () => {
  {  // while a batch sends: a stray pick, a repeat of an in-flight name, a second tap, a pull
    const p = page();
    p.pick([file('a.bin', 1000), file('b.bin', 1000)]);
    const run = p.upload();
    await tick(5);
    const during = p.view();
    p.pick([file('c.bin', 1000), file('A.bin', 1000, 2)]);  // as if the lock had been bypassed
    const late = p.view();
    p.upload();  // must be ignored: a second loop would run beside the first
    p.pull();  // must not reload the batch away
    const pulled = p.view();
    await run;
    report('overlap', { during, late, pulled, after: p.view() });
  }
  {  // a pull confirmed mid-batch does reload: the page's escape from a hung upload
    const p = page({ confirm: true });
    p.pick([file('a.bin', 1000)]);
    const run = p.upload();
    await tick(5);
    p.pull();
    const pulled = p.view();
    await run;
    report('pull_confirmed', pulled);
  }
  {  // a repeat, a name differing only in case, an empty file
    const p = page();
    p.pick([file('IMG.jpg', 1000), file('IMG.jpg', 1000), file('img.JPG', 2000, 2),
      file('empty.txt', 0)]);
    report('refused', p.view());
  }
  {  // one PUT fails while a stray pick is queued: the failure stays first, then the pick
    const p = page({ failPut: (u) => u.endsWith('/b.bin') });
    p.pick([file('a.bin', 1000), file('b.bin', 1000)]);
    const run = p.upload();
    await tick(5);
    p.pick([file('c.bin', 1000)]);
    await run;
    report('partial', p.view());
  }
  {  // uploadFile throws (a lone surrogate breaks encodeURIComponent): the page recovers
    const p = page();
    p.pick([file('ok.bin', 1000), file('bad\uD800.bin', 1000)]);
    let escaped = null;  // a throw that escapes the page's handler is the wedge itself
    try { await p.upload(); } catch (e) { escaped = String(e); }
    report('thrown', { ...p.view(), escaped });
  }
  {  // the overlay on a page with no rcBusy hook (the launcher page) still just reloads
    const p = page();
    p.ctx.rcBusy = undefined;
    p.pull();
    report('pull_no_hook', p.view());
  }
  {  // delete while a batch sends: refused before asking or calling the server
    const p = page({ confirm: true });
    p.pick([file('a.bin', 1000)]);
    const run = p.upload();
    await tick(5);
    p.del('old.txt');
    report('del_busy', p.view());
    await run;
  }
  {  // a DELETE that resolves after a batch ran and left a failure: drop the row, no reload
    const p = page({ confirm: true, failPut: (u) => u.endsWith('/b.bin') });
    const gone = p.del('old.txt');
    await tick(1);
    p.pick([file('b.bin', 1000)]);
    await p.upload();
    p.log.releaseDelete(200);
    await gone;
    report('del_after_batch', { ...p.view(), removed: p.removed });
  }
  {  // a refused DELETE keeps the row and says so; an idle one reloads the listing
    const p = page({ confirm: true });
    const refused = p.del('keep.txt');
    await tick(1);
    p.log.releaseDelete(403);
    await refused;
    const after403 = { ...p.view(), removed: [...p.removed] };
    const ok = p.del('old.txt');
    await tick(1);
    p.log.releaseDelete(200);
    await ok;
    report('del_status', { after403, afterOk: p.view() });
  }
  {  // everything succeeds and nothing else is queued: the page reloads to show the files
    const p = page();
    p.pick([file('a.bin', 1000)]);
    await p.upload();
    report('success', p.view());
  }
})();
