"""The /files browser page: breadcrumb, sortable listing, upload widget, long-press
delete. Data only — rc_share.share_page() fills the __PLACEHOLDER__s per request."""

from rc_templates import shared

FILES_PAGE = shared("""<!doctype html>
<html><head>
<meta charset=utf-8>
<meta name=viewport content="width=device-width,initial-scale=1,viewport-fit=cover">
<meta name="color-scheme" content="dark light">
<title>rc-share</title>
<script id=themejs>__THEMEJS__</script>
<style>
__THEME__
__BASE__
header{position:sticky;top:0;background:var(--bg);padding:14px 16px 10px;
border-bottom:1px solid var(--bd);z-index:2}
h1{margin:0 0 8px;font-size:13px;letter-spacing:.4px;color:var(--mut);
font-weight:600;text-transform:uppercase}
.crumb{font-size:13px;word-break:break-all;line-height:1.6}
.crumb a{color:var(--blue);text-decoration:none}
.crumb .sep{color:var(--mut);margin:0 6px}
.up{display:inline-block;margin-top:10px;font-size:12px;color:var(--blue);
border:1px solid var(--bd);border-radius:8px;padding:6px 12px;cursor:pointer;
-webkit-tap-highlight-color:transparent}
.up:active{background:var(--row2)}
button.up{font:inherit;font-size:12px;background:none;margin-left:6px}
.sortbar{display:flex;gap:6px;align-items:center;margin-top:10px;flex-wrap:wrap}
.sortlbl{color:var(--mut);font-size:11px;letter-spacing:.3px;text-transform:uppercase}
.sortbtn{border:1px solid var(--bd);border-radius:8px;padding:5px 11px;font:inherit;
font-size:12px;color:var(--mut);background:var(--row);cursor:pointer;
-webkit-tap-highlight-color:transparent}
.sortbtn:active{background:var(--row2)}
.sortbtn.on{color:var(--fg);border-color:var(--blue)}
li{border-radius:11px;background:var(--row);margin:6px 0}
li a{display:flex;align-items:center;gap:12px;padding:14px;color:var(--fg);
text-decoration:none;-webkit-tap-highlight-color:transparent}
li a:active{background:var(--row2)}
.nm{flex:1;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
li.dir .nm{color:var(--accent)}
.meta{color:var(--mut);font-size:11px;white-space:nowrap;flex:0 0 auto}
li.empty{background:none;color:var(--mut);text-align:center;padding:30px}
.st{color:var(--mut);font-size:12px;margin:6px 0 0;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
</style></head>
<body>
<header>
<h1>rc-share &middot; __HOST__</h1>
<div class=crumb>__CRUMB__</div>
<label class=up id=up><span id=ut>+ add files</span><input id=f type=file multiple hidden></label>
<span id=q hidden><button class=up id=go></button><button class=up id=clr>clear</button></span>
<div class=st id=st hidden></div>
<div class=sortbar><span class=sortlbl>sort</span><button class=sortbtn data-k=n>name</button><button class=sortbtn data-k=s>size</button><button class=sortbtn data-k=t>date</button></div>
</header>
<ul>__ROWS__</ul>
<script>
var REL=__REL__,ut=document.getElementById('ut'),st=document.getElementById('st');
// The Android wrapper tags its UA; there the WebView's DownloadManager saves the file and
// the app calls rcDownloadDone() when it finishes. Elsewhere the page fetches the bytes
// itself so it can show progress and confirm, then hands them to a download link.
// the first load may carry ?token=; the cookie is set now, so keep it out of history
if(/[?&]token=/.test(location.search))history.replaceState({},'',location.pathname);
var IS_APP=/rc-launcher-app/.test(navigator.userAgent),BUSY=false;
// An app build older than that tag: its downloader takes http URLs only and dies on the
// blob: link below, so a bare WebView is left to navigate.
var OLD_APP=!IS_APP&&/; wv\\)/.test(navigator.userAgent);
// The server serves files inline, so in a browser a tap on something the browser renders
// (a PDF, an image, text, video) opens it as it always did; only files a browser would
// save anyway take the fetch-and-confirm path. In the app every tap is a download.
var VIEWABLE=/\\.(pdf|txt|md|log|csv|json|html?|png|jpe?g|gif|webp|svg|mp4|m4a|mp3|webm)$/i;
__DOWNLOAD__
function status(m){st.hidden=!m;st.textContent=m||'';}
function statusLater(m){status(m);setTimeout(function(){status('');},4000);}
window.rcDownloadDone=function(name,ok){statusLater(ok?'\\u2713 saved '+name+' to Downloads':'\\u2717 '+name+' failed');};
async function download(a){
var name=a.querySelector('.nm').textContent,url=a.getAttribute('href');
status('\\u2b07 '+name+'\\u2026');
if(IS_APP)return;
BUSY=true;
try{var r=await fetch(url);if(!r.ok)throw new Error(r.status);
var total=+r.headers.get('Content-Length')||0;
if(!total||downloadMode(total)==='native'){await r.body.cancel();var n=document.createElement('a');n.href=url;n.download=name;document.body.appendChild(n);n.click();n.remove();
statusLater('\\u2b07 '+name+' ('+hum(total)+') handed to the browser');return;}  // too big to buffer
var rd=r.body.getReader(),chunks=[],got=0;
for(;;){var c=await rd.read();if(c.done)break;chunks.push(c.value);got+=c.value.length;
status(progressText(name,got,total));}
var b=new Blob(chunks),u=URL.createObjectURL(b),l=document.createElement('a');
l.href=u;l.download=name;document.body.appendChild(l);l.click();l.remove();
setTimeout(function(){URL.revokeObjectURL(u);},60000);
statusLater('\\u2713 downloaded '+name+' ('+hum(b.size)+')');
}catch(e){statusLater('\\u2717 '+name+' failed');}finally{BUSY=false;}}
// In the Android app the picked files go to a background service, which reports here: show
// its progress, and reload the listing once a batch that stored something has finished.
var NWAS=false;
window.rcNativeUpload=function(s){
if(s.active){NWAS=true;status('\\u2b06 '+(s.done+s.failed+1)+'/'+s.total+' '+s.current+' '+s.percent+'%');return;}
if(!NWAS)return;NWAS=false;
statusLater(s.done+' uploaded'+(s.failed?', '+s.failed+' failed':''));
if(s.done)setTimeout(function(){if(!window.rcBusy())location.reload();},800);};
function sleep(ms){return new Promise(function(r){setTimeout(r,ms);});}
__UPLOAD__
function putSlice(url,fl,off,end,total,rid){return new Promise(function(res){
var x=new XMLHttpRequest();x.open('PUT',url);
x.setRequestHeader('X-Rc-Offset',off);x.setRequestHeader('X-Rc-Total',total);x.setRequestHeader('X-Rc-Id',rid);
x.upload.onprogress=function(e){ut.textContent=fl.name+' '+Math.floor((off+e.loaded)*100/total)+'% '+hum(off+e.loaded)+'/'+hum(total);};
// 200 also answers a PUT that ended short (disk full, stalled body): only the body says
x.onload=function(){var d;try{d=JSON.parse(x.responseText);}catch(e){}
res(x.status===200&&!!d&&(d.done===true||d.have>=end));};x.onerror=function(){res(false);};x.onabort=function(){res(false);};
x.send(fl.slice(off,end));});}
async function uploadFile(fl){
var url='/files'+REL+'/'+encodeURIComponent(fl.name),total=fl.size;
var rid=fl.size+'-'+fl.lastModified,idh={'X-Rc-Id':rid};
async function probe(){
try{var h=await fetch(url,{method:'HEAD',headers:idh});
if(!h.ok)return -1;
return parseInt(h.headers.get('X-Rc-Have')||'0',10)||0;}catch(e){return -1;}}
function send(off,end){return putSlice(url,fl,off,end,total,rid);}
var r=await resumeUpload(total,probe,send,
{onRetry:async function(){ut.textContent=fl.name+' dropped \\u2014 retrying\\u2026';await sleep(1500);}});
if(!r.ok)ut.textContent='\\u2717 '+fl.name+' failed';
return r.ok;}
// SENDING is the batch in flight. One batch at a time, with the picker locked meanwhile: a
// second loop over the same files interleaves PUTs on one target, and the server (one writer
// per temp, no lock) truncates to the other loop's offset, so a file finishes with a gap.
var PEND=[],SENDING=[],qbox=document.getElementById('q'),go=document.getElementById('go');
var picker=document.getElementById('f');
// pull-to-refresh (the shared overlay) asks first, and the delete reload waits, while a batch
// sends or a download is being collected: a reload would drop either
window.rcBusy=function(){return SENDING.length>0||BUSY;};
function showQ(){qbox.hidden=!PEND.length||SENDING.length>0;
go.textContent='upload '+PEND.length+' ('+hum(PEND.reduce(function(n,f){return n+f.size;},0))+')';}
// The share's disk is case-insensitive (APFS), so two names that differ only in case or
// Unicode form are one file there.
function key(f){return f.name.normalize('NFC').toLowerCase();}
// One queue entry per name, because two would PUT the same /files/<name> and the second
// would silently replace the first. A re-pick replaces the queued copy and says so (the
// fix-and-retry path after a failure); a name already sending is refused, as is an empty
// file (the upload policy never sends 0 bytes, so it would sit in the queue for good).
function pick(f){
if(!f.size)return '\\u2717 '+f.name+' is empty';
// the disk allows 255 bytes and the resume temp appends 20 to the name
if(new TextEncoder().encode(f.name).length>235)return '\\u2717 '+f.name+' has too long a name';
var same=function(p){return key(p)===key(f);},was=PEND.filter(same);
if(SENDING.some(same))return '\\u2717 '+f.name+' is uploading now';
PEND=PEND.filter(function(p){return !same(p);});PEND.push(f);
return was.some(function(p){return p.size!==f.size||p.lastModified!==f.lastModified;})?
'\\u21bb '+f.name+' replaced the queued copy':'';}
picker.addEventListener('change',function(e){
var notes=[].slice.call(e.target.files).map(pick).filter(Boolean);
e.target.value='';showQ();if(notes.length)statusLater(notes.join('; '));});
document.getElementById('clr').addEventListener('click',function(){PEND=[];showQ();});
go.addEventListener('click',async function(){
if(SENDING.length||!PEND.length)return;
SENDING=PEND;PEND=[];picker.disabled=true;showQ();
var ok=0,left=[];
try{for(var i=0;i<SENDING.length;i++){if(await uploadFile(SENDING[i]))ok++;else left.push(SENDING[i]);}}
catch(e){left=left.concat(SENDING.slice(i));}  // a throw fails the rest, never wedges it
// a pick that got past the locked picker is kept behind the failures, never dropped
SENDING=[];picker.disabled=false;PEND=left.concat(PEND);
if(!PEND.length&&!BUSY){location.reload();return;}  // BUSY: a download, which a reload ends
showQ();ut.textContent='+ add files';
statusLater(left.length?ok+' uploaded, '+left.length+' failed \\u2014 tap upload to retry':ok+' uploaded');});
document.querySelectorAll('li:not(.dir):not(.empty)').forEach(function(li){
var a=li.querySelector('a');if(!a)return;var lp=false,t;
function start(){lp=false;t=setTimeout(function(){lp=true;del(a);},550);}
function cancel(){clearTimeout(t);}
a.addEventListener('contextmenu',function(e){e.preventDefault();});
a.addEventListener('touchstart',start,{passive:true});
a.addEventListener('touchend',cancel);a.addEventListener('touchmove',cancel);
a.addEventListener('mousedown',start);a.addEventListener('mouseup',cancel);
a.addEventListener('mouseleave',cancel);
a.addEventListener('click',function(e){if(lp){e.preventDefault();lp=false;return;}
if(IS_APP){download(a);return;}
if(OLD_APP||e.metaKey||e.ctrlKey||e.shiftKey||VIEWABLE.test(a.getAttribute('href')))return;  // native
e.preventDefault();if(!BUSY)download(a);});});
async function del(a){
if(window.rcBusy()){statusLater('wait for the transfer to finish');return;}
var name=a.querySelector('.nm').textContent;
if(!confirm('Delete '+name+'?'))return;
try{var r=await fetch(a.getAttribute('href'),{method:'DELETE'});
if(!r.ok){statusLater('\\u2717 could not delete '+name);return;}
// a batch may have run while the DELETE was in flight: a reload would drop it or the
// failures it re-queued, so drop just the row
if(window.rcBusy()||PEND.length)a.closest('li').remove();else location.reload();}
catch(e){statusLater('\\u2717 could not delete '+name);}}
var UL=document.querySelector('ul');
function getSort(){try{return JSON.parse(localStorage.getItem('rc_sort'))||{k:'t',d:-1}}catch(e){return{k:'t',d:-1}}}
function applySort(){
var s=getSort(),lis=[].slice.call(UL.querySelectorAll('li[data-n]'));
lis.sort(function(a,b){
var dd=(+b.dataset.d)-(+a.dataset.d);if(dd)return dd;  // directories always on top
var c=s.k==='n'?a.dataset.n.localeCompare(b.dataset.n):(+a.dataset[s.k])-(+b.dataset[s.k]);
if(c)return c*s.d;
return a.dataset.n.localeCompare(b.dataset.n);});  // tie-break by name, always A-to-Z
lis.forEach(function(li){UL.appendChild(li);});
document.querySelectorAll('.sortbtn').forEach(function(b){var on=b.dataset.k===s.k;
b.classList.toggle('on',on);b.textContent=b.dataset.lbl+(on?(s.d>0?' \\u2191':' \\u2193'):'');});}
document.querySelectorAll('.sortbtn').forEach(function(b){b.dataset.lbl=b.textContent;
b.addEventListener('click',function(){var s=getSort();
if(s.k===b.dataset.k)s.d=-s.d;else{s.k=b.dataset.k;s.d=b.dataset.k==='n'?1:-1;}
localStorage.setItem('rc_sort',JSON.stringify(s));applySort();});});
applySort();
__PTR__
</script>
</body></html>""")
