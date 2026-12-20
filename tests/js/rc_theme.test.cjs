const test = require('node:test');
const assert = require('node:assert/strict');
const path = require('node:path');
const { themeAt, posOf, loadTheme, saveTheme, applyTheme } = require(path.join(__dirname, '..', '..', 'rc_theme.js'));

const store = (init = {}) => {
  const m = { ...init };
  return { m, getItem: (k) => (k in m ? m[k] : null), setItem: (k, v) => { m[k] = v; }, removeItem: (k) => { delete m[k]; } };
};
const root = () => ({ a: {}, setAttribute(k, v) { this.a[k] = v; }, removeAttribute(k) { delete this.a[k]; } });

test('the slider runs light, auto, dark and falls back to auto', () => {
  assert.deepEqual([0, 1, 2].map(themeAt), ['light', 'auto', 'dark']);
  assert.equal(themeAt(7), 'auto');
  assert.equal(themeAt(undefined), 'auto');
  assert.deepEqual(['light', 'auto', 'dark', 'sepia'].map(posOf), [0, 1, 2, 1]);
});

test('only light and dark are stored; auto clears the key', () => {
  const s = store();
  saveTheme(s, 'dark');
  assert.equal(s.m.rcTheme, 'dark');
  saveTheme(s, 'auto');
  assert.equal('rcTheme' in s.m, false);
  saveTheme(s, 'sepia'); // an unknown mode is not kept
  assert.equal('rcTheme' in s.m, false);
});

test('a stored value that is not light or dark reads as auto', () => {
  assert.equal(loadTheme(store({ rcTheme: 'light' })), 'light');
  assert.equal(loadTheme(store({ rcTheme: 'dark' })), 'dark');
  assert.equal(loadTheme(store({ rcTheme: 'pink' })), 'auto');
  assert.equal(loadTheme(store()), 'auto');
});

test('blocked storage never throws', () => {
  const bad = { getItem() { throw new Error('denied'); }, setItem() { throw new Error('denied'); }, removeItem() { throw new Error('denied'); } };
  assert.equal(loadTheme(bad), 'auto');
  saveTheme(bad, 'dark');
  saveTheme(bad, 'auto');
});

test('applyTheme sets data-theme for a forced mode and removes it for auto', () => {
  const r = root();
  applyTheme(r, 'light');
  assert.equal(r.a['data-theme'], 'light');
  applyTheme(r, 'dark');
  assert.equal(r.a['data-theme'], 'dark');
  applyTheme(r, 'auto');
  assert.equal('data-theme' in r.a, false);
});
