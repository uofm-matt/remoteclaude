// rc_theme.js — the light/dark choice both pages share. The launcher's settings slider writes
// it; both pages read it from the head, before first paint, so a forced theme never flashes
// the other one. 'auto' means no attribute at all, which leaves the OS setting in charge (the
// CSS media query only applies while <html> has no data-theme). Pure helpers so `node --test`
// can pin them.
var RC_THEME_KEY = 'rcTheme';
var RC_THEMES = ['light', 'auto', 'dark']; // slider positions 0..2, auto in the middle

function themeAt(pos) { return RC_THEMES[pos] || 'auto'; }

function posOf(mode) { var i = RC_THEMES.indexOf(mode); return i < 0 ? 1 : i; }

function loadTheme(store) {
  var v;
  try { v = store.getItem(RC_THEME_KEY); } catch (e) { return 'auto'; }
  return v === 'light' || v === 'dark' ? v : 'auto';
}

function saveTheme(store, mode) {
  try {
    if (mode === 'light' || mode === 'dark') store.setItem(RC_THEME_KEY, mode);
    else store.removeItem(RC_THEME_KEY);
  } catch (e) { /* storage blocked: the choice lasts until the page closes */ }
}

function applyTheme(root, mode) {
  if (mode === 'light' || mode === 'dark') root.setAttribute('data-theme', mode);
  else root.removeAttribute('data-theme');
}

if (typeof module !== 'undefined') module.exports = { themeAt, posOf, loadTheme, saveTheme, applyTheme, RC_THEME_KEY };
