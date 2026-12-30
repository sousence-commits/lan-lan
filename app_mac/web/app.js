/* 局域网通信 · 网页前端逻辑
 * 浏览器只是"遥控器"：真正的文件传输由本机 C++ 服务并行多流搬运，速度不受浏览器影响。
 * 实时事件走 SSE（/api/events），动作走 REST（/api/...）。
 */
'use strict';

// ===================== 全局状态 =====================
let self = null;
let peers = {};            // key -> peer
let selectedKey = null;
let messages = {};         // key -> [ {dir:'in'|'out', kind:'text'|'file', text, name, size, time} ]
let unread = {};           // key -> count
let transfers = {};        // fileId -> {name, transferred, total, dir, status, reason}
let offers = {};           // fileId -> {name, size, peerKey, peerName}
let offerQueue = [];       // 待展示的文件 offer（fileId 顺序）
let offerShown = false;
let es = null;

const $ = (id)=>document.getElementById(id);

// ===================== 小工具 =====================
function hashStr(s){ let h=0; for(let i=0;i<s.length;i++){ h=((h<<5)-h+s.charCodeAt(i))|0; } return Math.abs(h); }
function avatarColor(name){ const h=hashStr(name||'?')%360; return 'hsl('+h+',68%,44%)'; }
function avatarChar(name){ const t=(name||'?').trim(); return t? t.charAt(0).toUpperCase() : '?'; }
function fmtSize(b){ const u=['B','KB','MB','GB','TB']; let i=0,v=b; while(v>=1024&&i<4){v/=1024;i++;} return v.toFixed(v>=100||i===0?0:1)+' '+u[i]; }
function fmtTime(d){ return new Date(d).toLocaleTimeString('zh-CN',{hour:'2-digit',minute:'2-digit'}); }
function esc(s){ const d=document.createElement('div'); d.textContent=s; return d.innerHTML; }

function toast(msg, isErr){
  const wrap=$('toastWrap');
  const t=document.createElement('div');
  t.className='toast'+(isErr?' err':'');
  t.textContent=msg;
  wrap.appendChild(t);
  requestAnimationFrame(()=>t.classList.add('show'));
  setTimeout(()=>{ t.classList.remove('show'); setTimeout(()=>t.remove(),300); }, 3200);
}

// ===================== 渲染：peer 列表 =====================
function renderPeers(){
  const list=$('peerList');
  const keys=Object.keys(peers);
  $('peerCount').textContent=keys.length;
  if(keys.length===0){
    list.innerHTML='<div class="peer-empty">暂无在线节点<br><small>等待其它电脑加入…</small></div>';
    return;
  }
  keys.sort((a,b)=>(peers[b].online?1:0)-(peers[a].online?1:0) || String(peers[a].name).localeCompare(String(peers[b].name)));
  list.innerHTML='';
  keys.forEach(k=>{
    const p=peers[k];
    const el=document.createElement('div');
    el.className='peer-item'+(k===selectedKey?' active':'')+(p.online?'':' offline');
    const av=document.createElement('div'); av.className='avatar';
    av.style.background=avatarColor(p.name); av.textContent=avatarChar(p.name);
    const info=document.createElement('div'); info.className='pinfo';
    const nm=document.createElement('div'); nm.className='pname'; nm.textContent=p.name;
    const ip=document.createElement('div'); ip.className='pip'; ip.textContent=p.ip+(p.online?'':' · 离线');
    info.appendChild(nm); info.appendChild(ip);
    el.appendChild(av); el.appendChild(info);
    if((unread[k]||0)>0){ const b=document.createElement('span'); b.className='badge'; b.textContent=unread[k]; el.appendChild(b); }
    el.addEventListener('click',()=>selectPeer(k));
    list.appendChild(el);
  });
}

// ===================== 渲染：聊天 =====================
function renderChat(){
  const box=$('chatMessages');
  const p=selectedKey? peers[selectedKey]:null;
  if(!p){
    $('chatName').textContent='未选择节点';
    $('chatIp').textContent='点击左侧节点开始聊天 / 传文件';
    $('chatAvatar').style.background='var(--accent)';
    $('chatAvatar').innerHTML='<span>?</span>';
    box.innerHTML='<div class="msg-empty">选择一个节点，即可聊天或拖拽文件发送</div>';
    $('sendBtn').disabled=true;
    return;
  }
  $('sendBtn').disabled=false;
  $('chatName').textContent=p.name;
  $('chatIp').textContent=p.ip+' : '+p.port;
  $('chatAvatar').style.background=avatarColor(p.name);
  $('chatAvatar').innerHTML='<span>'+esc(avatarChar(p.name))+'</span>';
  const msgs=messages[selectedKey]||[];
  if(msgs.length===0){ box.innerHTML='<div class="msg-empty">还没有消息，发一句或拖个文件试试</div>'; return; }
  box.innerHTML='';
  const selfName=self? self.name : '';
  msgs.forEach(m=>{
    const row=document.createElement('div'); row.className='msg-row '+(m.dir==='in'?'in':'out');
    const av=document.createElement('div'); av.className='msg-avatar';
    av.style.background=avatarColor(m.dir==='in'? p.name : selfName);
    av.textContent=avatarChar(m.dir==='in'? p.name : selfName);
    const bubble=document.createElement('div'); bubble.className='msg-bubble';
    if(m.kind==='file'){
      const f=document.createElement('div'); f.className='msg-file';
      const ic=document.createElement('span'); ic.className='ficon'; ic.textContent='📄';
      const fn=document.createElement('div');
      const nm=document.createElement('div'); nm.className='fname'; nm.textContent=m.name;
      const sz=document.createElement('div'); sz.className='fsize'; sz.textContent=fmtSize(m.size||0);
      fn.appendChild(nm); fn.appendChild(sz); f.appendChild(ic); f.appendChild(fn);
      bubble.appendChild(f);
    }else{
      bubble.textContent=m.text;
    }
    const meta=document.createElement('div'); meta.className='msg-meta'; meta.textContent=fmtTime(m.time);
    if(m.dir==='out'){ row.appendChild(meta); row.appendChild(bubble); row.appendChild(av); }
    else { row.appendChild(av); row.appendChild(bubble); row.appendChild(meta); }
    box.appendChild(row);
  });
  box.scrollTop=box.scrollHeight;
}

// ===================== 渲染：传输进度 =====================
function renderTransfers(){
  const area=$('transferArea');
  const ids=Object.keys(transfers);
  if(ids.length===0){ area.hidden=true; area.innerHTML=''; return; }
  area.hidden=false; area.innerHTML='';
  ids.forEach(id=>{
    const t=transfers[id];
    const row=document.createElement('div'); row.className='transfer-item';
    if(t.status==='done') row.classList.add('done');
    if(t.status==='fail') row.classList.add('fail');
    const nm=document.createElement('div'); nm.className='tname';
    nm.textContent=(t.dir==='in'?'⬇ 收 ':'⬆ 发 ')+(t.name||'');
    const bar=document.createElement('div'); bar.className='tbar';
    const fill=document.createElement('div'); fill.className='tfill';
    const pct=t.total? Math.min(100, Math.round(t.transferred/t.total*100)) : 0;
    fill.style.width=pct+'%';
    bar.appendChild(fill);
    const tp=document.createElement('div'); tp.className='tpct';
    if(t.status==='done') tp.textContent='✓ 完成 '+fmtSize(t.total);
    else if(t.status==='fail') tp.textContent='✗ '+(t.reason||'失败');
    else tp.textContent=pct+'%  '+fmtSize(t.transferred)+' / '+fmtSize(t.total);
    row.appendChild(nm); row.appendChild(bar); row.appendChild(tp);
    area.appendChild(row);
  });
}

// ===================== SSE =====================
function connectSSE(){
  if(es) es.close();
  es=new EventSource('/api/events');
  es.onmessage=(ev)=>{ try{ handleEvent(JSON.parse(ev.data)); }catch(e){ console.warn('SSE parse',e); } };
  es.onopen=()=>{ $('connState').textContent='● 已连接'; $('connState').classList.remove('down'); };
  es.onerror=()=>{ $('connState').textContent='● 重连中…'; $('connState').classList.add('down'); };
}

function handleEvent(e){
  switch(e.type){
    case 'peers': {
      const d=e.data||{};
      if(d.self){ self=d.self; updateSelfInfo(); }
      peers={};
      (d.peers||[]).forEach(p=>{ peers[p.key]=p; });
      renderPeers();
      break;
    }
    case 'text': {
      const k=e.peerKey||'';
      const p=peers[k];
      const name=p? p.name : (e.peer||'对方');
      addMessage(k,'in','text',e.text,name);
      if(k===selectedKey) renderChat();
      else { unread[k]=(unread[k]||0)+1; renderPeers(); }
      break;
    }
    case 'offer': {
      const k=e.peerKey||''; const p=peers[k];
      offers[e.fileId]={name:e.name, size:e.size||0, peerKey:k, peerName:p? p.name : (e.peer||'对方')};
      offerQueue.push(e.fileId);
      showNextOffer();
      break;
    }
    case 'ack': {
      const t=transfers[e.fileId];
      if(e.status===1){ // 对方拒绝接收
        if(t){ t.status='fail'; t.reason='对方拒绝'; renderTransfers(); toast('对方拒绝了 '+(t.name||''), true); }
      }
      break;
    }
    case 'progress': {
      const t=transfers[e.fileId];
      if(t){ t.transferred=e.transferred; t.total=e.total; renderTransfers(); }
      break;
    }
    case 'done': {
      const t=transfers[e.fileId];
      if(t){ t.status='done'; t.transferred=t.total; renderTransfers(); toast('传输完成：'+(t.name||'')); }
      else toast('传输完成：'+(e.name||''));
      break;
    }
    case 'fail': {
      const t=transfers[e.fileId];
      if(t){ t.status='fail'; t.reason=e.reason||'失败'; renderTransfers(); toast('传输失败：'+(t.name||'')+(e.reason?'（'+e.reason+'）':''), true); }
      else toast('传输失败：'+(e.reason||''), true);
      break;
    }
    case 'peerjoin': renderPeers(); break;
    case 'peerleave': { const k=e.peerKey||''; if(peers[k]){ peers[k].online=false; renderPeers(); } break; }
    case 'log': console.log('[lan]', e.text); break;
    default: break;
  }
}

function addMessage(key, dir, kind, text, name, size){
  if(!messages[key]) messages[key]=[];
  messages[key].push({dir, kind, text:text||'', name:name||'', size:size||0, time:Date.now()});
  if(key===selectedKey) renderChat();
}
function updateSelfInfo(){ if(self) $('selfText').textContent=self.name+'（'+self.ip+'）'; }

// ===================== 选择 / 发送 =====================
function selectPeer(key){
  selectedKey=key; unread[key]=0;
  renderPeers(); renderChat(); $('msgInput').focus();
}

function sendText(){
  const txt=$('msgInput').value.trim();
  if(!txt) return;
  if(!selectedKey){ toast('请先选择一个节点', true); return; }
  const p=peers[selectedKey];
  if(!p||!p.online){ toast('对方不在线', true); return; }
  fetch('/api/send-text?peerKey='+encodeURIComponent(selectedKey)+'&text='+encodeURIComponent(txt),{method:'POST'})
    .then(r=>r.json()).then(d=>{
      if(d.ok){ addMessage(selectedKey,'out','text',txt,self?self.name:''); $('msgInput').value=''; renderChat(); }
      else toast('发送失败', true);
    }).catch(()=>toast('发送失败（网络）', true));
}

function sendFile(file){
  if(!file) return;
  if(!selectedKey){ toast('请先选择一个节点', true); return; }
  const p=peers[selectedKey];
  if(!p||!p.online){ toast('对方不在线', true); return; }
  const url='/api/send-file?peerKey='+encodeURIComponent(selectedKey)+'&name='+encodeURIComponent(file.name);
  fetch(url,{method:'POST', body:file})
    .then(r=>r.json()).then(d=>{
      if(d.ok){
        transfers[d.fileId]={name:file.name, transferred:0, total:file.size, dir:'out', status:'sending'};
        renderTransfers();
        addMessage(selectedKey,'out','file','',self?self.name:'',file.size);
        toast('已发起传输：'+file.name);
      }else{ toast('发起传输失败：'+(d.error||''), true); }
    }).catch(()=>toast('上传失败（网络）', true));
}

// ===================== 文件接收确认 =====================
function showNextOffer(){
  if(offerShown || offerQueue.length===0){ $('offerOverlay').hidden=true; return; }
  const fileId=offerQueue.shift();
  const o=offers[fileId];
  if(!o){ showNextOffer(); return; }
  offerShown=true;
  $('offerPeer').textContent=o.peerName;
  $('offerName').textContent=o.name;
  $('offerSize').textContent=fmtSize(o.size);
  $('offerOverlay').dataset.fileId=fileId;
  $('offerOverlay').hidden=false;
}
function resolveOffer(accept){
  const ov=$('offerOverlay');
  const fileId=ov.dataset.fileId;
  const o=offers[fileId];
  if(!fileId||!o){ ov.hidden=true; offerShown=false; return; }
  const url=accept? '/api/accept-file?fileId='+fileId : '/api/reject-file?fileId='+fileId;
  fetch(url,{method:'POST'}).then(r=>r.json()).then(()=>{
    if(accept){
      transfers[fileId]={name:o.name, transferred:0, total:o.size, dir:'in', status:'receiving'};
      renderTransfers();
      addMessage(o.peerKey,'in','file','',o.peerName,o.size);
    }
    delete offers[fileId];
    ov.hidden=true; offerShown=false;
    showNextOffer();
  }).catch(()=>{ toast('操作失败', true); ov.hidden=true; offerShown=false; });
}

// ===================== 拖拽发送 =====================
function setupDragDrop(){
  ['dragenter','dragover'].forEach(ev=>document.addEventListener(ev,(e)=>{ e.preventDefault(); document.body.classList.add('dragging'); }));
  document.addEventListener('dragleave',(e)=>{ if(!e.relatedTarget) document.body.classList.remove('dragging'); });
  document.addEventListener('drop',(e)=>{
    e.preventDefault(); document.body.classList.remove('dragging');
    if(e.dataTransfer && e.dataTransfer.files && e.dataTransfer.files.length) sendFile(e.dataTransfer.files[0]);
  });
}

// ===================== 初始化 =====================
function refreshState(){
  fetch('/api/state').then(r=>r.json()).then(d=>{
    if(d.self){ self=d.self; updateSelfInfo(); }
    peers={}; (d.peers||[]).forEach(p=>{ peers[p.key]=p; });
    renderPeers();
  }).catch(()=>{});
}
function init(){
  refreshState();
  connectSSE();
  setupDragDrop();
  $('sendBtn').addEventListener('click', sendText);
  $('msgInput').addEventListener('keydown',(e)=>{ if(e.key==='Enter'&&!e.shiftKey){ e.preventDefault(); sendText(); } });
  $('pickFileBtn').addEventListener('click',()=>$('fileInput').click());
  $('fileInput').addEventListener('change',(e)=>{ if(e.target.files.length) sendFile(e.target.files[0]); e.target.value=''; });
  $('refreshBtn').addEventListener('click', refreshState);
  $('offerAccept').addEventListener('click',()=>resolveOffer(true));
  $('offerReject').addEventListener('click',()=>resolveOffer(false));
}
document.addEventListener('DOMContentLoaded', init);