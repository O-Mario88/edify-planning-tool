/**
 * The page shown when a page cannot be fetched (templates/pages/offline.html).
 * The service worker keeps one copy per phone and shows it to whoever holds
 * the phone, so it is the same for everyone: nothing of a reader or a session
 * is in it. What it lists is on the device. Its styles and scripts are inside
 * it, because without a connection it can fetch nothing.
 */
const STYLE = `
:root{--bg:#e7eff7;--surface:#fff;--text:#17232b;--muted:#4d6170;--border:#c7d1d7;--brand:#0b55a0;--danger:#9f1239}
:root.dark{--bg:#0b1726;--surface:#122234;--text:#e4edf6;--muted:#a9bccd;--border:#42586c;--brand:#2f7dc9;--danger:#fda4af}
*{box-sizing:border-box}
body{margin:0;padding:24px 16px;background:var(--bg);color:var(--text);font:15px/1.5 "Geist Sans",system-ui,-apple-system,"Segoe UI",sans-serif}
main{max-width:48rem;margin:0 auto;padding:24px 20px;background:var(--surface);border:1px solid var(--border);border-radius:12px}
header{display:flex;flex-wrap:wrap;gap:16px;align-items:flex-start;justify-content:space-between}
header>div{flex:1 1 16rem;min-width:0}
.eyebrow{margin:0;font-size:13px;font-weight:600;color:var(--brand)}
:root.dark .eyebrow{color:#8fd0f7}
h1{margin:2px 0 6px;font-size:22px;line-height:1.25}
h2{margin:0;font-size:16px}
p{margin:4px 0}
.muted{color:var(--muted)}
.problem{color:var(--danger);font-weight:600}
section{margin-top:20px;padding:16px;border:1px solid var(--border);border-radius:10px}
ul{margin:8px 0 0;padding:0;list-style:none}
li{display:flex;gap:12px;align-items:flex-start;justify-content:space-between;padding:12px 0;border-top:1px solid var(--border);overflow-wrap:anywhere}
li>div{min-width:0}
button{flex-shrink:0;min-height:44px;padding:8px 18px;border:1px solid var(--brand);border-radius:8px;background:var(--brand);color:#fff;font:inherit;font-weight:600;cursor:pointer}
button.plain{background:transparent;color:var(--text);border-color:var(--border)}
button:focus-visible{outline:3px solid var(--brand);outline-offset:2px}
[hidden]{display:none!important}
`;

const THEME = `try{var p=localStorage.getItem('edify_theme');if(p==='dark'||(p==='system'&&matchMedia('(prefers-color-scheme: dark)').matches))document.documentElement.classList.add('dark')}catch(e){}`;

const SCRIPT = `(function(){
var page=document.querySelector('main'),outbox=window.EdifyFieldOutbox,failed=page.hasAttribute('data-navigation-failed');
function at(name){return document.querySelector('[data-'+name+']')}
function add(to,tag,words,look){var n=document.createElement(tag);n.textContent=words;if(look)n.className=look;to.appendChild(n);return n}
function title(){
  var online=navigator.onLine&&!failed;
  at('title').textContent=online?'Pending uploads':'You are offline';
  at('lead').textContent=online?'Actions saved on this device are listed below and send in the order you saved them.'
    :'This page could not be loaded without a connection. Anything you saved while offline is kept on this device and sends itself when you are back online.';
}
function draw(){
  if(!outbox)return Promise.resolve();
  return outbox.list().then(function(entries){
    at('count').textContent=String(entries.length);
    at('empty').hidden=entries.length>0;
    var list=at('list');list.textContent='';list.hidden=!entries.length;
    entries.forEach(function(entry){
      var row=document.createElement('li'),words=document.createElement('div'),stuck=entry.status==='attention';
      add(words,'p',entry.label+(entry.subject?' · '+entry.subject:'')).style.fontWeight='600';
      add(words,'p',new Date(entry.createdAt).toLocaleString(),'muted');
      add(words,'p',stuck?'Needs attention: '+entry.message:'Waiting to send',stuck?'problem':'muted');
      row.appendChild(words);
      if(stuck){var b=add(row,'button','Discard','plain');b.type='button';b.addEventListener('click',function(){outbox.discard(entry.id)})}
      list.appendChild(row);
    });
  }).catch(function(){});
}
function plan(){
  try{
    var kept=JSON.parse(localStorage.getItem('edify_my_day')||'null'),owner=localStorage.getItem('edify_outbox_owner'),from=new Date();
    from.setHours(0,0,0,0);
    if(!kept||!owner||kept.owner!==owner)return;
    var items=kept.items.filter(function(item){return new Date(item.starts)>=from});
    at('plan').hidden=false;
    at('plan-at').textContent=(items.length?'':'Nothing was planned for these days. ')+'As it was on '+new Date(kept.at).toLocaleString()+'.';
    items.forEach(function(item){
      var row=document.createElement('li'),words=document.createElement('div');
      add(words,'p',item.title).style.fontWeight='600';
      add(words,'p',item.when+' · '+item.place,'muted');
      item.lines.forEach(function(line){add(words,'p',line).style.whiteSpace='pre-line'});
      row.appendChild(words);at('plan-list').appendChild(row);
    });
  }catch(e){}
}
plan();
at('retry').addEventListener('click',function(){location.reload()});
window.addEventListener('online',function(){if(failed)location.reload();else{title();if(outbox)outbox.sendAll().then(draw)}});
window.addEventListener('offline',title);
if(outbox)window.addEventListener(outbox.CHANGED,draw);
title();
draw().then(function(){if(outbox&&!failed)return outbox.sendAll().then(draw)});
})();`;

/** The page, carrying the outbox script it reads the device with. */
export function offlinePage(outboxScript: string): string {
  return `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover">
<meta name="robots" content="noindex"><title>Offline · Edify</title><style>${STYLE}</style><script>${THEME}</script></head>
<body><main data-offline-page>
<header><div><p class="eyebrow">Connection</p><h1 data-title>You are offline</h1>
<p class="muted" data-lead>This page could not be loaded without a connection. Anything you saved while offline is kept on this device and sends itself when you are back online.</p></div>
<button type="button" data-retry>Retry</button></header>
<section aria-labelledby="plan" data-plan hidden><h2 id="plan">My plan</h2><p class="muted" data-plan-at></p><ul data-plan-list></ul></section>
<section aria-labelledby="queue"><h2 id="queue">Pending uploads (<span data-count>0</span>)</h2>
<p class="muted" data-empty>Nothing is waiting to send.</p><ul data-list hidden></ul></section>
</main><script>${outboxScript}</script><script>${SCRIPT}</script></body></html>`;
}
