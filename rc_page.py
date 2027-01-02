"""The launcher page: the project list, the live dots, the search box and the launch/stop
taps. Data only — rc_sessions.page() fills the __PLACEHOLDER__s per request."""

from rc_templates import shared

PAGE = shared("""<!doctype html>
<html><head>
<meta charset=utf-8>
<meta name=viewport content="width=device-width,initial-scale=1,viewport-fit=cover">
<meta name="color-scheme" content="dark light">
<title>RC Launcher</title>
<script id=themejs>__THEMEJS__</script>
<style>
__THEME__
__BASE__
header{position:sticky;top:0;background:var(--bg);padding:14px 16px 8px;
border-bottom:1px solid var(--bd);z-index:2}
.htop{display:flex;align-items:baseline;justify-content:space-between;margin:0 0 10px}
h1{margin:0;font-size:13px;letter-spacing:.4px;color:var(--mut);
font-weight:600;text-transform:uppercase}
.auth{font-size:11px;letter-spacing:.3px;white-space:nowrap}
/* the padding is the 48px tap target; the equal negative margin keeps the layout as it was */
.hdr{display:flex;align-items:baseline;gap:14px}
.fileslink{color:var(--blue);font-size:11px;text-decoration:none;letter-spacing:.3px;
white-space:nowrap;padding:18px 7px;margin:-18px -7px}
.auth.ok{color:var(--accent)}
.auth.warn{color:var(--mut)}
.auth.bad{color:#fecaca}
.authbar{display:none;margin:0 0 10px;padding:9px 12px;border-radius:9px;
background:var(--red);color:#fff;font-size:12px;line-height:1.35}
.authbar.show{display:block}
.ver{margin-top:8px;font:11px ui-monospace,monospace;color:var(--mut)}
.setpanel{margin:0 0 10px;padding:10px 12px;border-radius:9px;background:var(--panel);
border:1px solid var(--bd);font-size:12px;line-height:1.5}
.setpanel label{display:flex;align-items:center;gap:9px;color:var(--fg);cursor:pointer}
.setpanel input{width:16px;height:16px;accent-color:var(--blue);flex:0 0 auto}
.qrow{display:flex;gap:8px;align-items:stretch}
#q{width:100%;flex:1;padding:13px 14px;border-radius:10px;border:1px solid var(--bd);
background:var(--panel);color:var(--fg);font:inherit;outline:none}
#q:focus{border-color:var(--blue)}
.newbtn{flex:0 0 auto;width:48px;border:1px solid var(--bd);border-radius:10px;
background:var(--panel);color:var(--accent);font:inherit;font-size:24px;line-height:1;
cursor:pointer;-webkit-tap-highlight-color:transparent}
.newbtn:active{background:var(--row2)}
.count{color:var(--mut);font-size:12px;margin:8px 2px 0}
.hint{color:var(--mut);font-size:11px;margin:5px 2px 0;opacity:.7}
.model{color:var(--mut);font-size:10px;margin:4px 2px 0;opacity:.6;letter-spacing:.2px}
.model select{font:inherit;font-size:10px;color:var(--fg);background:var(--panel);
border:1px solid var(--bd);border-radius:6px;padding:1px 4px;margin-left:4px}
.sect{color:var(--mut);font-size:11px;letter-spacing:.6px;text-transform:uppercase;
margin:14px 16px 4px;cursor:pointer;user-select:none;-webkit-user-select:none}
.sect::before{content:'\\25be';display:inline-block;width:13px;color:var(--mut);font-size:9px}
.band.collapsed .sect::before{content:'\\25b8'}
.band.collapsed ul{display:none}
li{display:flex;align-items:center;gap:12px;padding:14px;margin:6px 0;
border-radius:11px;background:var(--row);cursor:pointer;
-webkit-tap-highlight-color:transparent}
li:active{background:var(--row2)}
li.starting{opacity:.65}
.dot{width:9px;height:9px;border-radius:50%;background:transparent;
border:1.5px solid var(--bd);flex:0 0 auto}
.dot.on{background:var(--accent);border-color:var(--accent);
box-shadow:0 0 8px var(--accent)}
.dot.spin{border-color:var(--blue);border-top-color:transparent;box-shadow:none;
background:transparent;animation:sp .7s linear infinite}
@keyframes sp{to{transform:rotate(360deg)}}
.dot.work{animation:pulse 1.1s ease-in-out infinite}
@keyframes pulse{0%,100%{box-shadow:0 0 3px var(--accent)}50%{box-shadow:0 0 12px var(--accent)}}
.dot.wait{background:#f59e0b;border-color:#f59e0b;box-shadow:0 0 8px #f59e0b}
.tag.tagwait{color:#f59e0b}
.dot.desk{background:var(--blue);border-color:var(--blue);box-shadow:0 0 8px var(--blue)}
.tag.tagdesk{color:var(--blue)}
.dot.ext{background:#a78bfa;border-color:#a78bfa;box-shadow:0 0 8px #a78bfa}
.tag.tagext{color:#a78bfa}
.nm{flex:1;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;color:var(--name)}
.git{color:var(--mut);font-size:10px;max-width:34vw;overflow:hidden;text-overflow:ellipsis;
white-space:nowrap;flex:0 0 auto;letter-spacing:.2px}
.git.dirty{color:#f59e0b}
.tag{color:var(--accent);font-size:12px}
.tag.tagdesk{font-size:13px}
.x{appearance:none;border:none;background:transparent;color:var(--mut);
font:inherit;font-size:18px;line-height:1;padding:15px 24px 15px 13px;
margin:-9px -14px -9px -3px;border-radius:8px;
flex:0 0 auto;cursor:pointer;-webkit-tap-highlight-color:transparent}
.x:active{background:#2a1620;color:#f87171}
.empty{color:var(--mut);text-align:center;padding:30px}
li.create{background:transparent;border:1px dashed var(--bd)}
li.create:active{background:var(--row)}
.plus{flex:0 0 auto;width:9px;text-align:center;color:var(--blue);font-size:20px;line-height:1}
#toast{position:fixed;left:50%;bottom:24px;transform:translateX(-50%);
background:var(--blue);color:#fff;padding:12px 18px;border-radius:10px;opacity:0;
transition:opacity .2s;pointer-events:none;font-size:14px;max-width:84vw;
text-align:center}
#toast.show{opacity:1}
@media (prefers-color-scheme:light){:root:not([data-theme]) .auth.bad{color:#dc2626}:root:not([data-theme]) .x:active{background:#f6dede;color:#dc2626}}
:root[data-theme=light] .auth.bad{color:#dc2626}:root[data-theme=light] .x:active{background:#f6dede;color:#dc2626}
.setpanel .themerow{justify-content:space-between}.setpanel input[type=range]{width:96px;height:auto}
</style></head>
<body>
<header>
<div class=htop><h1>Remote Control &middot; __HOST__</h1><span class=hdr><a class=fileslink id=settingslink href="#">settings</a><a class=fileslink id=addroot href="#">+ root</a><a class=fileslink href="/files">files</a><span id=auth class=auth></span></span></div>
<div id=settingsPanel class=setpanel style=display:none>
<label><input type=checkbox id=tgFork> Fork the conversation on resume (branch, not continue)</label>
<label><input type=checkbox id=tgWorktree> Isolate each session in its own git worktree</label>
<label class=themerow>Theme <span><input type=range id=theme min=0 max=2 step=1 value=1> <span id=themeName>auto</span></span></label>
<div class=ver id=ver></div>
</div>
<div id=authbar class=authbar></div>
<div class=qrow><input id=q placeholder="filter projects&hellip;" autocomplete=off
 autocapitalize=off autocorrect=off spellcheck=false autofocus><button id=newbtn
 class=newbtn title="new project" aria-label="new project">+</button></div>
<div class=count id=count></div>
<div class=hint id=hint style=display:none>long-press a project to pin it</div>
<div class=model title="default model for a launch (pin: __MODEL__)">launch on
 <select id=modelsel><option value="" selected>Sonnet 5.6</option><option value=sonnet55>Sonnet 5.5</option><option value=opus>Opus 5.6</option><option value=opus55>Opus 5.5</option><option value=haiku>Haiku 5.5</option><option value=fable>Fable 5.2</option></select></div>
</header>
<div id=pinnedWrap class=band style=display:none><div class=sect data-sec=pinned>Pinned</div><ul id=pinned></ul></div>
<div id=liveWrap class=band style=display:none><div class=sect data-sec=live>Live</div><ul id=live></ul></div>
<div id=recentWrap class=band style=display:none><div class=sect data-sec=recent>Recent</div><ul id=recent></ul></div>
<div id=allWrap class=band><div class=sect data-sec=all>All projects</div><ul id=list></ul></div>
<div id=toast></div>
<script>
const PROJECTS=__PROJECTS__, RUNNING=new Set(__RUNNING__), STARTING=new Set();
let GITSTATES=__GITSTATES__;
const NAME_RE=/^[A-Za-z0-9][A-Za-z0-9_-]*$/;
let LOGIN=__LOGIN__, STATES=__STATES__, DESK=new Set(__DESK__), EXT=new Set(__EXT__), SETTINGS=__SETTINGS__, noTap=0;
const $=s=>document.querySelector(s), RK='rc_recent', PK='rc_pinned', CK='rc_collapsed';
const getCollapsed=()=>{try{return new Set(JSON.parse(localStorage.getItem(CK))||[])}catch(e){return new Set()}};
function applyCollapse(f){const c=getCollapsed();
  ['pinned','live','recent'].forEach(k=>$('#'+k+'Wrap').classList.toggle('collapsed',c.has(k)));
  // All never collapses while filtering, or a search would hide its own results
  $('#allWrap').classList.toggle('collapsed',!f&&c.has('all'));}
const esc=s=>s.replace(/[&<>]/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;'}[c]));
const getRecent=()=>{try{return JSON.parse(localStorage.getItem(RK))||[]}catch(e){return[]}};
const pushRecent=n=>{let r=getRecent().filter(x=>x!==n);r.unshift(n);
  localStorage.setItem(RK,JSON.stringify(r.slice(0,6)));};
const getPinned=()=>{try{return JSON.parse(localStorage.getItem(PK))||[]}catch(e){return[]}};
const togglePin=n=>{const p=getPinned(),on=!p.includes(n);
  localStorage.setItem(PK,JSON.stringify(on?[...p,n].slice(0,20):p.filter(x=>x!==n)));
  noTap=Date.now()+600;render();toast(on?'\\u2605 pinned '+n:'unpinned '+n);};
function row(n){
  const li=document.createElement('li');li.dataset.n=n;
  const live=RUNNING.has(n), starting=STARTING.has(n), st=live?STATES[n]:'', g=GITSTATES[n], pin=getPinned().includes(n);
  const desk=!live&&!starting&&DESK.has(n);  // live at the desk — a tap returns "already (desk)"
  const ext=!live&&!starting&&!desk&&EXT.has(n);  // remote-control started outside the launcher
  if(starting)li.className='starting';
  const dot=starting?'spin':st==='working'?'on work':st==='waiting'?'wait':live?'on':ext?'ext':desk?'desk':'';
  // where the session lives: 📱 = launcher/tmux (phone), 🖥 = plain desk claude, 📡 = external RC
  const tag=starting?'starting&hellip;':st==='working'?'\\uD83D\\uDCF1 working':st==='waiting'?'\\uD83D\\uDCF1 waiting':live?'\\uD83D\\uDCF1':ext?'\\uD83D\\uDCE1':desk?'\\uD83D\\uDDA5\\uFE0F':'';
  const git=g?'<span class="git'+(g.d?' dirty':'')+'" title="git branch">'+esc(g.b)+(g.d?' \\u25cf':'')+'</span>':'';
  const kind=desk?'desk':ext?'ext':'';
  li.innerHTML='<span class="dot'+(dot?' '+dot:'')+'"></span>'+
    '<span class=nm>'+(pin?'\\u2605 ':'')+n+'</span>'+git+
    '<span class="tag'+(st==='waiting'?' tagwait':desk?' tagdesk':ext?' tagext':'')+'"'+(ext?' title="remote control started outside the launcher"':desk?' title="live at the desk \\u2014 tapping takes it over"':'')+'>'+tag+'</span>'+
    ((live||desk||ext)&&!starting?'<button class=x title="'+(kind==='desk'?'close desk session':kind==='ext'?'close external session':'close session')+'" aria-label="close '+n+'">&#10005;</button>':'');
  li.onclick=()=>go(n);
  if((live||desk||ext)&&!starting)li.querySelector('.x').onclick=e=>{e.stopPropagation();stopSess(n,kind);};
  // long-press (touch or mouse) toggles the pin; togglePin sets noTap so the trailing
  // synthetic click that lands on the re-rendered row doesn't also launch the project.
  let t;const s0=()=>{t=setTimeout(()=>togglePin(n),550);},c0=()=>clearTimeout(t);
  li.addEventListener('touchstart',s0,{passive:true});li.addEventListener('touchend',c0);
  li.addEventListener('touchmove',c0,{passive:true});li.addEventListener('touchcancel',c0);
  li.addEventListener('mousedown',s0);li.addEventListener('mouseup',c0);li.addEventListener('mouseleave',c0);
  li.addEventListener('contextmenu',e=>e.preventDefault());
  return li;
}
function createRow(n){
  const li=document.createElement('li');li.className='create';
  li.innerHTML='<span class=plus>+</span><span class=nm>create &amp; start \\u201c'+n+'\\u201d</span>';
  li.onclick=()=>createProj(n);
  return li;
}
function render(){
  const raw=$('#q').value.trim(), f=raw.toLowerCase();
  const hits=PROJECTS.filter(n=>n.toLowerCase().includes(f));
  const list=$('#list');list.innerHTML='';
  hits.forEach(n=>list.appendChild(row(n)));
  const canCreate=raw&&NAME_RE.test(raw)&&!PROJECTS.includes(raw);
  if(canCreate)list.appendChild(createRow(raw));
  if(!hits.length&&!canCreate)list.innerHTML='<div class=empty>no match</div>';
  $('#count').textContent=hits.length+' / '+PROJECTS.length;
  band('#pinnedWrap','#pinned',getPinned().filter(n=>PROJECTS.includes(n)),f);
  // Live = every session /status reports live, however it was launched (tmux, external RC or
  // desk), ordered working > waiting > plain-live — not the localStorage launch history below
  // A launcher session is listed even when its project's folder is gone: only its \u2715 ends it.
  const liveSet=new Set([...RUNNING,...[...EXT,...DESK].filter(n=>PROJECTS.includes(n))]);
  const rank=n=>STATES[n]==='working'?0:STATES[n]==='waiting'?1:2;
  band('#liveWrap','#live',[...liveSet].sort((a,b)=>rank(a)-rank(b)||a.localeCompare(b)),f);
  // Recent is launch history minus what's live now, so a live project isn't double-listed
  band('#recentWrap','#recent',getRecent().filter(n=>PROJECTS.includes(n)&&!liveSet.has(n)),f);
  $('#hint').style.display=(!getPinned().length&&!f&&PROJECTS.length>8)?'':'none';
  applyCollapse(f);
}
function band(wrap,ul,names,f){
  const w=$(wrap),u=$(ul);u.innerHTML='';
  if(names.length&&!f){w.style.display='';names.forEach(n=>u.appendChild(row(n)));}
  else w.style.display='none';
}
function authBar(){
  const a=$('#auth'),b=$('#authbar');
  if(LOGIN==='ok'){a.className='auth ok';a.textContent='\\u25cf login ok';b.classList.remove('show');}
  else if(LOGIN==='loggedout'){a.className='auth bad';a.textContent='\\u2717 logged out';
    b.textContent='Claude is logged out on the Mac \\u2014 new sessions will fail. Run claude /login there.';b.classList.add('show');}
  else{a.className='auth warn';a.textContent='\\u2026 login ?';b.classList.remove('show');}
}
// the server takes an action from the cookie only with this header
const act=u=>fetch(u,{headers:{'X-RC-Page':'1'}});
async function go(n){
  LASTPOLL='';
  if(Date.now()<noTap||STARTING.has(n))return;
  // shown as running or as external RC = already live; a desk-badged row (desk beats ext)
  // still calls /launch, which returns "already (desk)" and guides to stop-first below
  if(RUNNING.has(n)||(EXT.has(n)&&!DESK.has(n))){toast(n+' already live');return;}
  STARTING.add(n);render();
  try{
    const mv=$('#modelsel').value;  // "" = the pinned default (Sonnet 5.6)
    const r=await act('/launch?json=1&proj='+encodeURIComponent(n)+(mv?'&model='+mv:''));
    const j=await r.json();
    STARTING.delete(n);
    if(j.status==='failed'||!j.status){render();toast('\\u2717 '+n+': '+(j.reason||j.error||'failed to start'));return;}
    // idempotent launch: an existing session (tmux/extrc/desk) is kept, not replaced.
    // Record the kind so the row shows its \\u2715 immediately (else the toast points at a
    // stop control that wouldn't appear until the next 5s poll populates the set).
    if(j.status==='already'){
      const k=j.kind;
      if(k==='tmux')RUNNING.add(n);else if(k==='extrc')EXT.add(n);else if(k==='desk')DESK.add(n);
      // j.note (set when a model was requested) says the live session's model is unchanged
      render();toast(n+' already live ('+(k||'?')+') \\u2014 \\u2715 to stop it first'+(j.note?'; '+j.note:''));return;}
    RUNNING.add(n);pushRecent(n);render();
    toast('\\u2713 launched '+n+(mv?' on '+mv:''));
  }catch(e){STARTING.delete(n);render();toast('failed: '+n);}finally{LASTPOLL='';}
}
async function stopSess(n,kind){
  LASTPOLL='';
  toast('closing '+n+'\\u2026');
  try{
    const q=kind==='desk'?'&desk=1':'';  // ext folds into plain /stop; only desk is explicit
    const r=await act('/stop?json=1&proj='+encodeURIComponent(n)+q);
    const j=await r.json();
    if(j.status==='failed'||!j.status){render();toast('\\u2717 '+n+': '+(j.reason||j.error||'still running'));return;}
    if(kind==='desk')DESK.delete(n);else if(kind==='ext')EXT.delete(n);else RUNNING.delete(n);
    render();
    toast(j.status==='idle'?n+' was already closed':'\\u2715 closed '+n);
  }catch(e){toast('failed to close '+n);}finally{LASTPOLL='';}
}
async function createProj(n){
  LASTPOLL='';
  if(STARTING.has(n))return;
  STARTING.add(n);if(!PROJECTS.includes(n))PROJECTS.push(n);
  $('#q').value=n;render();
  const drop=()=>{const i=PROJECTS.indexOf(n);if(i>=0)PROJECTS.splice(i,1);};
  try{
    const mv=$('#modelsel').value;  // the same picker /launch uses; "" = the pin
    const r=await act('/create?proj='+encodeURIComponent(n)+(mv?'&model='+encodeURIComponent(mv):''));
    const j=await r.json();
    STARTING.delete(n);
    if(j.status!=='created'&&j.status!=='exists'){
      drop();render();toast('\\u2717 '+n+': '+(j.reason||j.status||'create failed'));return;}
    if(j.launch==='launched')RUNNING.add(n);  // a just-created project is never "already"
    pushRecent(n);PROJECTS.sort();$('#q').value='';render();
    if(j.status==='exists')toast(n+' already exists');
    else if(j.launch&&j.launch!=='launched')
      toast('created '+n+', start failed: '+(j.launch_reason||j.launch));
    else toast('\\u2713 created & started '+n+(mv?' on '+mv:''));
  }catch(e){STARTING.delete(n);drop();render();toast('failed: '+n);}finally{LASTPOLL='';}
}
// a poll that lands mid-touch, or says what the last one did, rebuilds nothing: render()
// re-sorts, and rows that move under a finger send the tap to another project
// A user action rewrites the local state before the server confirms it, so it clears LASTPOLL,
// at its start and again at its end (a poll may have landed between), and the next poll
// always reconciles. TOUCHED goes stale after 8 s in case a touchend never
// arrives (a native dialog opened mid-press).
let TOUCHED=0,LASTPOLL='';
addEventListener('touchstart',()=>{TOUCHED=Date.now();},{passive:true});
['touchend','touchcancel'].forEach(t=>addEventListener(t,e=>{TOUCHED=e.touches.length?Date.now():0;},{passive:true}));
async function poll(){
  try{
    const r=await fetch('/status');const j=await r.json();
    const sig=JSON.stringify(j);if((TOUCHED&&Date.now()-TOUCHED<8000)||sig===LASTPOLL)return;LASTPOLL=sig;
    RUNNING.clear();j.running.forEach(n=>RUNNING.add(n));
    STATES=j.states||{};DESK=new Set(j.desk||[]);EXT=new Set(j.extrc||[]);GITSTATES=j.git||GITSTATES;
    LOGIN=j.login;if(j.settings){SETTINGS=j.settings;syncSettings();}authBar();render();
  }catch(e){}
}
function syncSettings(){$('#tgFork').checked=!!SETTINGS.fork;$('#tgWorktree').checked=!!SETTINGS.worktree;
  $('#tgFork').disabled=!!SETTINGS.worktree;}  // worktree launches fresh, so fork can't apply
// Which builds are talking: the Android app names its own in the user agent (a build from
// before 2026-12-16 says "1"), and /version is the launcher's source stamp.
const APPVER=(navigator.userAgent.match(/rc-launcher-app\\/([\\w.-]+)/)||[])[1];
async function showVersions(){
  let v='?';try{v=(await (await fetch('/version')).json()).version;}catch(e){}
  $('#ver').textContent=(APPVER?'app '+APPVER+' \\u00b7 ':'')+'launcher '+v;}
$('#settingslink').onclick=e=>{e.preventDefault();
  const p=$('#settingsPanel');p.style.display=p.style.display==='none'?'block':'none';showVersions();};
async function setToggle(name,on){
  LASTPOLL='';
  try{const r=await act('/settings?name='+name+'&on='+(on?1:0));const j=await r.json();
    if(j.status!=='set'){toast('\\u2717 '+(j.reason||j.status||'failed'));syncSettings();return;}
    SETTINGS[name]=on;toast('\\u2713 '+name+' '+(on?'on':'off'));
  }catch(e){toast('failed');syncSettings();}finally{LASTPOLL='';}
}
const showTheme=()=>{$('#themeName').textContent=themeAt(+$('#theme').value);};
$('#theme').value=posOf(loadTheme(localStorage));showTheme();
$('#theme').oninput=e=>{const m=themeAt(+e.target.value);applyTheme(document.documentElement,m);saveTheme(localStorage,m);showTheme();};
$('#tgFork').onchange=e=>setToggle('fork',e.target.checked);
$('#tgWorktree').onchange=e=>setToggle('worktree',e.target.checked);
syncSettings();
let tt;function toast(m){const t=$('#toast');t.textContent=m;t.classList.add('show');
  clearTimeout(tt);tt=setTimeout(()=>t.classList.remove('show'),2600);}
$('#q').addEventListener('input',render);
$('#q').addEventListener('keydown',e=>{if(e.key!=='Enter')return;
  const first=$('#list li[data-n]');if(first){go(first.dataset.n);return;}
  const raw=$('#q').value.trim();
  if(raw&&NAME_RE.test(raw)&&!PROJECTS.includes(raw))createProj(raw);});
$('#newbtn').onclick=()=>{
  const n=(prompt('New project name',$('#q').value.trim())||'').trim();
  if(!n)return;
  if(!NAME_RE.test(n)){toast('\\u2717 bad name: start with a letter or digit');return;}
  if(PROJECTS.includes(n)){toast(n+' already exists \\u2014 tap it to start');return;}
  createProj(n);};
$('#addroot').onclick=async function(e){e.preventDefault();
  var p=(prompt('Add a project root (absolute path):')||'').trim();if(!p)return;toast('adding\\u2026');
  try{var r=await act('/addroot?path='+encodeURIComponent(p));var j=await r.json();
    if(j.status!=='added'&&j.status!=='exists'){toast('\\u2717 '+(j.reason||j.status||'add failed'));return;}
    toast(j.status==='exists'?'already a root':'\\u2713 added, reloading\\u2026');setTimeout(function(){location.reload();},500);
  }catch(err){toast('add failed');}};
document.querySelectorAll('.sect').forEach(s=>s.onclick=()=>{
  const k=s.dataset.sec;
  // All is force-expanded while filtering (so results always show); toggling it then would
  // only flip the stored pref against the visible chevron, so ignore the click during a filter
  if(k==='all'&&$('#q').value.trim())return;
  const c=getCollapsed();c.has(k)?c.delete(k):c.add(k);
  localStorage.setItem(CK,JSON.stringify([...c]));render();});
authBar();render();setInterval(poll,5000);
if(location.search)history.replaceState({},'',location.pathname);
__PTR__
</script>
</body></html>""")
