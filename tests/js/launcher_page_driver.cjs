// Drives the launcher page's real inline script (argv[2], extracted by
// tests/test_launcher_page.py) under DOM/fetch stubs and prints one JSON line per scenario.
const fs = require('fs');
const vm = require('vm');
const src = fs.readFileSync(process.argv[2], 'utf8');

function page({ fetchReply, ua }) {
  const els = {};
  const shown = [];  // every toast, in order
  const rows = [];   // one entry per render() (it writes the #count line each time)
  const makeEl = (key) => {
    const e = {
      key, style: {}, dataset: {}, value: '', checked: false, disabled: false, children: [],
      classList: { add() {}, remove() {}, toggle() {}, contains: () => false },
      addEventListener() {}, setAttribute() {}, append() {}, replaceChildren() {},
      querySelector: () => makeEl('child'), querySelectorAll: () => [],
      appendChild(c) { this.children.push(c); },
      set textContent(v) { if (key === '#toast') shown.push(v); if (key === '#count') rows.push(v); this._t = v; },
      click() { return this.onclick({ preventDefault() {} }); },
      get textContent() { return this._t || ''; },
      set innerHTML(v) { if (key !== 'li') this.children = []; this._h = v; },
      get innerHTML() { return this._h || ''; },
    };
    return e;
  };
  const get = (k) => els[k] || (els[k] = makeEl(k));
  const handlers = {};
  const ctx = {
    console, Promise, JSON, Math, Date, Set, encodeURIComponent, parseInt, clearTimeout,
    setTimeout: () => 0, setInterval: () => 0,
    prompt: () => '', location: { search: '', reload() {} },
    history: { replaceState() {} },
    localStorage: { getItem: () => null, setItem() {} },
    navigator: { userAgent: ua || 'test' },
    addEventListener(t, f) { (handlers[t] = handlers[t] || []).push(f); },
    fetch: fetchReply,
    document: {
      querySelector: get, querySelectorAll: () => [], body: get('body'),
      scrollingElement: { scrollTop: 1 }, documentElement: get('html'),
      createElement: () => makeEl('li'), addEventListener(t, f) { (handlers[t] = handlers[t] || []).push(f); },
    },
  };
  ctx.window = ctx;
  vm.createContext(ctx);
  vm.runInContext(src, ctx);
  return { ctx, shown, rows, handlers, run: (code) => vm.runInContext(code, ctx) };
}

const out = (name, data) => console.log(JSON.stringify({ name, ...data }));
const json = (body) => async () => ({ json: async () => body });
// per-URL replies: the first path segment picks the body
const routed = (bodies) => async (url) => ({ json: async () => bodies[url.split('?')[0]] });

(async () => {
  {  // a 404 "unknown project" reply has no status: it is a failure, not a launch
    const p = page({ fetchReply: json({ error: 'unknown project' }) });
    await p.run("go('ghost')");
    out('launch_no_status', { shown: p.shown, running: p.run("RUNNING.has('ghost')") });
  }
  {
    const p = page({ fetchReply: json({ error: 'unknown project' }) });
    p.run("RUNNING.add('ghost')");
    await p.run("stopSess('ghost')");
    out('stop_no_status', { shown: p.shown, running: p.run("RUNNING.has('ghost')") });
  }
  {  // the same /status twice: the second poll rebuilds nothing
    const status = { projects: ['a'], running: [], states: {}, desk: [], extrc: [], git: {}, login: 'ok' };
    const p = page({ fetchReply: json(status) });
    await p.run('poll()');
    const first = p.rows.length;
    await p.run('poll()');
    const same = p.rows.length - first;
    status.running = ['a'];
    await p.run('poll()');
    out('poll_same', { first, secondPollRows: same, changedPollRows: p.rows.length - first - same });
  }
  {  // a poll that lands while a finger is down must not move the rows under it
    const status = { projects: ['a'], running: [], states: {}, desk: [], extrc: [], git: {}, login: 'ok' };
    const p = page({ fetchReply: json(status) });
    await p.run('poll()');
    const before = p.rows.length;
    status.running = ['a'];
    p.handlers.touchstart.forEach((f) => f({ touches: [{ clientY: 0 }] }));
    await p.run('poll()');
    const during = p.rows.length - before;
    p.handlers.touchend.forEach((f) => f({ touches: [] }));
    await p.run('poll()');
    out('poll_touch', { during, afterRelease: p.rows.length - before - during });
  }
  {  // a launch the server later forgets: the next poll must undo the optimistic row
    const idle = { projects: ['a'], running: [], states: {}, desk: [], extrc: [], git: {}, login: 'ok' };
    const p = page({ fetchReply: routed({ '/status': idle, '/launch': { status: 'launched' } }) });
    await p.run('poll()');
    await p.run("go('a')");
    const optimistic = p.run("RUNNING.has('a')");
    await p.run('poll()');
    out('poll_after_action', { optimistic, afterPoll: p.run("RUNNING.has('a')") });
  }
  {  // two fingers down, one lifts: the page is still being touched
    const status = { projects: ['a'], running: [], states: {}, desk: [], extrc: [], git: {}, login: 'ok' };
    const p = page({ fetchReply: json(status) });
    await p.run('poll()');
    const before = p.rows.length;
    status.running = ['a'];
    p.handlers.touchstart.forEach((f) => f({ touches: [{ clientY: 0 }, { clientY: 0 }] }));
    p.handlers.touchend.forEach((f) => f({ touches: [{ clientY: 0 }] }));
    await p.run('poll()');
    out('poll_two_fingers', { during: p.rows.length - before });
  }
  {  // settings shows which app build and which launcher build are in use
    const reply = routed({ '/version': { version: 'abc123' } });
    const app = page({ fetchReply: reply, ua: 'Mozilla/5.0 (Linux; wv) Chrome/130 rc-launcher-app/35-0b0a070' });
    await app.run("document.querySelector('#settingslink').click()");
    const web = page({ fetchReply: reply });
    await web.run("document.querySelector('#settingslink').click()");
    await new Promise((r) => setTimeout(r, 20));  // the click does not await its fetch
    const text = (p) => p.run("document.querySelector('#ver').textContent");
    out('versions', { app: text(app), web: text(web) });
  }
})();
