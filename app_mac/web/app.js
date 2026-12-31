/* 局域网通信 · 网页前端逻辑
 * 浏览器只是"遥控器"：真正的文件传输由本机 Go 服务并行多流搬运，速度不受浏览器影响。
 * 实时事件走 SSE（/api/events），动作走 REST（/api/...）。
 * 聊天记录由服务端持久化到本地 SQLite（data/chat.db），选朋友时自动加载历史。
 * 图片消息（≤10MB）走消息通道单帧收发，双方内联显示并存入历史。
 */
'use strict';

// ===================== 全局状态 =====================
let self = null;
let peers = {};            // key -> peer
let selectedKey = null;
let messages = {};         // key -> [ {dir, kind, text, name, size, time, fileId, status, reason, imgId} ]
let unread = {};           // key -> count
let transfers = {};        // fileId -> {name, transferred, total, dir, status, reason}
let uploads = {};          // uploadKey(负数) -> {name, size, pct, status, reason} 上传暂存阶段
let uploadSeq = 0;         // 上传序号（递减产生负数 key，区别于真实 fileId）
let notifReady = false;    // 浏览器通知权限是否已授予
let offers = {};           // fileId -> {name, size, peerKey, peerName}
let offerQueue = [];       // 待展示的文件 offer（fileId 顺序）
let offerShown = false;
let histMeta = {};         // key -> {loaded, oldestId, hasMore, loading} 历史分页状态
let pendingItems = [];     // 待发送附件 [{file, url}]（粘贴截图 / 拖拽 / 选择文件）
let newMsgCount = 0;       // 「往上翻看历史」时新收到的消息条数（回到底部提示用）
const CHAT_PAGE = 50;      // 历史分页每页条数（首屏不全量加载，往上翻再动态加载）
let dests = null;          // 可选保存目录缓存
let es = null;

const $ = (id)=>document.getElementById(id);

// ===================== 小工具 =====================
function hashStr(s){ let h=0; for(let i=0;i<s.length;i++){ h=((h<<5)-h+s.charCodeAt(i))|0; } return Math.abs(h); }
function avatarColor(name){ const h=hashStr(name||'?')%360; return 'hsl('+h+',68%,44%)'; }
function avatarChar(name){ const t=(name||'?').trim(); return t? t.charAt(0).toUpperCase() : '?'; }
function fmtSize(b){ const u=['B','KB','MB','GB','TB']; let i=0,v=b; while(v>=1024&&i<4){v/=1024;i++;} return v.toFixed(v>=100||i===0?0:1)+' '+u[i]; }
// 传输速度格式化（字节/秒 -> 人类可读），与 fmtSize 同风格
function fmtSpeed(bps){ const u=['B/s','KB/s','MB/s','GB/s','TB/s']; let i=0,v=bps; while(v>=1024&&i<4){v/=1024;i++;} return v.toFixed(v>=100||i===0?0:1)+' '+u[i]; }
// 消息时间智能显示：今天显示「HH:mm」；更早显示「月-日 HH:mm」（跨年补年份）
function fmtTime(d){
  const dt=new Date(d);
  const now=new Date();
  const p=n=>String(n).padStart(2,'0');
  const hm=p(dt.getHours())+':'+p(dt.getMinutes());
  const sameDay=dt.getFullYear()===now.getFullYear() && dt.getMonth()===now.getMonth() && dt.getDate()===now.getDate();
  if(sameDay) return hm;
  const md=(dt.getMonth()+1)+'-'+p(dt.getDate());
  return (dt.getFullYear()!==now.getFullYear()? dt.getFullYear()+'-' : '')+md+' '+hm;
}
function esc(s){ const d=document.createElement('div'); d.textContent=s; return d.innerHTML; }
function shortLabel(p){ const parts=String(p).split(/[\\/]/); const b=parts[parts.length-1]; return b||p; }

const MAX_IMG = 10*1024*1024; // 图片消息上限 10MB（与后端一致）
function isImageFile(name){ return /\.(jpe?g|png|gif|webp|bmp|svg|ico|tiff?|avif)$/i.test(name||''); }

function toast(msg, isErr){
  const wrap=$('toastWrap');
  const t=document.createElement('div');
  t.className='toast'+(isErr?' err':'');
  t.textContent=msg;
  wrap.appendChild(t);
  requestAnimationFrame(()=>t.classList.add('show'));
  setTimeout(()=>{ t.classList.remove('show'); setTimeout(()=>t.remove(),300); }, 3200);
}

// ===================== 浏览器通知 =====================
// 新消息/传输结果到达时弹系统通知（localhost 为安全上下文，Notification API 可用）
function ensureNotification(){
  if(!('Notification' in window)) return;
  if(Notification.permission==='granted'){ notifReady=true; return; }
  if(Notification.permission==='denied'){ notifReady=false; return; }
  Notification.requestPermission().then(p=>{ notifReady=(p==='granted'); }).catch(()=>{});
}
function notify(title, body, tag){
  if(!notifReady || !('Notification' in window)) return;
  try{
    const n=new Notification(title, {body:body, tag:tag||'lanchat'});
    n.onclick=()=>{ window.focus(); };
  }catch(e){}
}
function notifyIfDistracted(peerKey, title, body){
  // 窗口未聚焦、或该朋友不是当前打开的聊天时才提醒（避免重复打扰）
  if(document.hidden || (peerKey && peerKey!==selectedKey)) notify(title, body, 'lanchat-'+(peerKey||''));
}

// ===================== 渲染：朋友列表 =====================
function renderPeers(){
  const list=$('peerList');
  const keys=Object.keys(peers);
  $('peerCount').textContent=keys.length;
  if(keys.length===0){
    list.innerHTML='<div class="peer-empty">暂无朋友<br><small>等待其它电脑加入局域网…</small></div>';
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
    if(p.mac){ const mac=document.createElement('div'); mac.className='pmac'; mac.textContent='MAC '+p.mac; info.appendChild(mac); } // MAC 识别同一台机器（IP 会变、名称可能重复）
    el.appendChild(av); el.appendChild(info);
    if((unread[k]||0)>0){ const b=document.createElement('span'); b.className='badge'; b.textContent=unread[k]; el.appendChild(b); }
    el.addEventListener('click',()=>selectPeer(k));
    list.appendChild(el);
  });
}

// ===================== 渲染：聊天 =====================
// mode: 'bottom'=滚到最新；'preserve'=上翻加载历史时保持阅读位置；'none'=不打断；缺省=在底部则自动滚到最新、否则保持位置
function renderChat(mode){
  const box=$('chatMessages');
  const p=selectedKey? peers[selectedKey]:null;
  if(!p){
    $('chatName').textContent='未选择朋友';
    $('chatIp').textContent='点击左侧朋友开始聊天 / 传文件';
    $('chatAvatar').style.background='var(--accent)';
    $('chatAvatar').innerHTML='<span>?</span>';
    box.innerHTML='<div class="msg-empty">选择一个朋友，即可聊天、发图片或拖拽文件</div>';
    $('sendBtn').disabled=true;
    return;
  }
  // 重绘前先记录滚动位置与「是否在底部附近」，供重绘后恢复/决定滚动
  const prevTop=box.scrollTop, prevH=box.scrollHeight;
  const nearBottom=(prevH - prevTop - box.clientHeight) < 80;
  $('sendBtn').disabled=false;
  $('chatName').textContent=p.name;
  $('chatIp').textContent=p.ip+' : '+p.port;
  $('chatAvatar').style.background=avatarColor(p.name);
  $('chatAvatar').innerHTML='<span>'+esc(avatarChar(p.name))+'</span>';
  const msgs=messages[selectedKey]||[];
  if(msgs.length===0){ box.innerHTML='<div class="msg-empty">还没有消息，发一句、发张图片或拖个文件试试</div>'; return; }
  box.innerHTML='';
  const selfName=self? self.name : '';
  msgs.forEach(m=>{ box.appendChild(buildMsgRow(m, p.name, selfName)); });
  // 滚动策略：'bottom'=滚到最新（发消息/切换朋友/初始加载用）；'preserve'=上翻加载历史保持阅读位置；
  // 'none'：不打断，恢复原阅读位置；缺省：人在底部则滚到最新（新消息自动追底），否则保持原阅读位置（上翻不打断）
  if(mode==='bottom' || (mode===undefined && nearBottom)){
    box.scrollTop=box.scrollHeight;
  }else if(mode==='preserve'){
    box.scrollTop=prevTop + (box.scrollHeight - prevH);
  }else{ // 'none'：不打断，恢复原阅读位置
    box.scrollTop=prevTop;
  }
}

// 构建一条消息行（文件消息的进度/状态挂在气泡内，见 updateTransferUI）
function buildMsgRow(m, inName, selfName){
  const row=document.createElement('div'); row.className='msg-row '+(m.dir==='in'?'in':'out');
  const av=document.createElement('div'); av.className='msg-avatar';
  av.style.background=avatarColor(m.dir==='in'? inName : selfName);
  av.textContent=avatarChar(m.dir==='in'? inName : selfName);
  const bubble=document.createElement('div'); bubble.className='msg-bubble';
  if(m.kind==='image'){
    if(m.imgId){
      const img=document.createElement('img');
      img.className='msg-img'; img.src='/api/image/'+m.imgId; img.alt=m.name||'图片';
      bubble.appendChild(img);
    }else{
      const ph=document.createElement('div'); ph.className='msg-img-ph';
      ph.textContent='🖼 '+(m.name||'图片');
      bubble.appendChild(ph);
    }
  }else if(m.kind==='file'){
    const f=document.createElement('div'); f.className='msg-file';
    const ic=document.createElement('span'); ic.className='ficon'; ic.textContent='📄';
    const fn=document.createElement('div');
    const nm=document.createElement('div'); nm.className='fname'; nm.textContent=m.name;
    const sz=document.createElement('div'); sz.className='fsize'; sz.textContent=fmtSize(m.size||0);
    fn.appendChild(nm); fn.appendChild(sz); f.appendChild(ic); f.appendChild(fn);
    bubble.appendChild(f);
    // 传输状态区：上传阶段 -> 上传进度条；传输阶段 -> 传输进度条；否则用历史记录里的终态
    const u=m.fileId? uploads[m.fileId]:null;   // 上传暂存阶段（fileId 为负数 uploadKey）
    const t=m.fileId? transfers[m.fileId]:null; // 传输阶段
    if(u){
      bubble.appendChild(buildUploadPanel(m.fileId, u));
    }else if(t){
      bubble.appendChild(buildProgressPanel(m.fileId, t));
    }else if(m.status){
      const st=document.createElement('div'); st.className='msg-progress mp-static';
      const tx=document.createElement('span');
      tx.className='mp-text '+m.status;
      if(m.status==='done'){ tx.textContent='✓ '+(m.dir==='in'?'已接收':'已发送')+' '+fmtSize(m.size||0); }
      else if(m.status==='cancel'){ tx.textContent=(m.reason && m.reason.indexOf('对端')>=0)? '对方已取消' : '已取消'; }
      else{ tx.textContent='✗ '+(m.reason||'失败'); }
      st.appendChild(tx);
      bubble.appendChild(st);
    }
  }else{
    bubble.textContent=m.text;
  }
  const meta=document.createElement('div'); meta.className='msg-meta'; meta.textContent=fmtTime(m.time);
  if(m.dir==='out'){ row.appendChild(meta); row.appendChild(bubble); row.appendChild(av); }
  else { row.appendChild(av); row.appendChild(bubble); row.appendChild(meta); }
  return row;
}

// 文件传输进度面板（挂在消息气泡内；进行中带「取消」按钮）
function buildProgressPanel(fileId, t){
  const panel=document.createElement('div'); panel.className='msg-progress';
  panel.dataset.fileid=fileId;
  const top=document.createElement('div'); top.className='mp-top';
  const track=document.createElement('div'); track.className='mp-track';
  const fill=document.createElement('div'); fill.className='mp-fill';
  const pct=t.total? Math.min(100, Math.round(t.transferred/t.total*100)) : 0;
  fill.style.width=pct+'%';
  if(t.status==='done') fill.classList.add('done');
  if(t.status==='fail') fill.classList.add('fail');
  if(t.status==='cancel') fill.classList.add('cancel');
  track.appendChild(fill);
  const tx=document.createElement('span'); tx.className='mp-text';
  tx.textContent=progressText(t);
  if(t.status==='done'||t.status==='fail'||t.status==='cancel') tx.classList.add(t.status);
  top.appendChild(track); top.appendChild(tx);
  // 取消按钮：仅在传输进行中显示
  if(t.status!=='done' && t.status!=='fail' && t.status!=='cancel'){
    const btn=document.createElement('button'); btn.className='mp-cancel'; btn.textContent='取消';
    btn.addEventListener('click',()=>cancelTransfer(fileId));
    top.appendChild(btn);
  }
  panel.appendChild(top);
  return panel;
}

// 上传暂存进度面板（浏览器 -> 本机服务；fileId 为负数 uploadKey）
function buildUploadPanel(key, u){
  const panel=document.createElement('div'); panel.className='msg-progress';
  panel.dataset.uploadid=key;
  const top=document.createElement('div'); top.className='mp-top';
  const track=document.createElement('div'); track.className='mp-track';
  const fill=document.createElement('div'); fill.className='mp-fill';
  const pct=Math.min(100, Math.round(u.pct||0));
  fill.style.width=pct+'%';
  if(u.status==='fail') fill.classList.add('fail');
  track.appendChild(fill);
  const tx=document.createElement('span'); tx.className='mp-text';
  tx.textContent = u.status==='fail' ? ('✗ '+(u.reason||'上传失败')) : ('上传中 '+pct+'%');
  if(u.status==='fail') tx.classList.add('fail');
  top.appendChild(track); top.appendChild(tx);
  panel.appendChild(top);
  return panel;
}

function progressText(t){
  const pct=t.total? Math.min(100, Math.round(t.transferred/t.total*100)) : 0;
  if(t.status==='done') return '✓ 完成 '+fmtSize(t.total);
  // 取消：对端取消显示「对方已取消」，本机取消显示「已取消」
  if(t.status==='cancel') return (t.reason && t.reason.indexOf('对端')>=0) ? '对方已取消' : '已取消';
  if(t.status==='fail') return '✗ '+(t.reason||'失败');
  // 进行中：百分比 · 已传/总 · 速度（速度未就绪时不显示）
  let txt=pct+'% · '+fmtSize(t.transferred)+' / '+fmtSize(t.total);
  if(t.speed>0) txt+=' · '+fmtSpeed(t.speed);
  return txt;
}

// 就地更新已渲染的进度面板（不整页重绘）
function updateTransferUI(fileId){
  const t=transfers[fileId];
  if(!t) return;
  const panel=document.querySelector('.msg-progress[data-fileid="'+fileId+'"]');
  if(!panel) return; // 该消息当前未渲染，切回该朋友时会按最新状态重绘
  const fill=panel.querySelector('.mp-fill');
  const tx=panel.querySelector('.mp-text');
  const pct=t.total? Math.min(100, Math.round(t.transferred/t.total*100)) : 0;
  fill.style.width=pct+'%';
  fill.classList.toggle('done', t.status==='done');
  fill.classList.toggle('fail', t.status==='fail');
  fill.classList.toggle('cancel', t.status==='cancel');
  tx.textContent=progressText(t);
  tx.classList.toggle('done', t.status==='done');
  tx.classList.toggle('fail', t.status==='fail');
  tx.classList.toggle('cancel', t.status==='cancel');
  const btn=panel.querySelector('.mp-cancel');
  if(btn && (t.status==='done'||t.status==='fail'||t.status==='cancel')) btn.style.display='none';
}

// 就地更新上传进度面板
function updateUploadUI(key){
  const u=uploads[key];
  if(!u) return;
  const panel=document.querySelector('.msg-progress[data-uploadid="'+key+'"]');
  if(!panel) return;
  const fill=panel.querySelector('.mp-fill');
  const tx=panel.querySelector('.mp-text');
  const pct=Math.min(100, Math.round(u.pct||0));
  fill.style.width=pct+'%';
  fill.classList.toggle('fail', u.status==='fail');
  tx.textContent = u.status==='fail' ? ('✗ '+(u.reason||'上传失败')) : ('上传中 '+pct+'%');
  tx.classList.toggle('fail', u.status==='fail');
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
      addMessage(k,'in','text',e.text,name,0,0,'','',0); // 选中该朋友时 addMessage 已处理滚动
      if(k!==selectedKey){ unread[k]=(unread[k]||0)+1; renderPeers(); }
      notifyIfDistracted(k, '收到消息 · '+name, String(e.text||'').slice(0,100));
      break;
    }
    case 'image': {
      const k=e.peerKey||'';
      const p=peers[k];
      const name=p? p.name : (e.peer||'对方');
      addMessage(k,'in','image','',name,e.size||0,0,'','',e.imgId||0); // 选中该朋友时 addMessage 已处理滚动
      if(k!==selectedKey){ unread[k]=(unread[k]||0)+1; renderPeers(); }
      notifyIfDistracted(k, '收到图片 · '+name, (e.name||'图片')+'（'+fmtSize(e.size||0)+'）');
      break;
    }
    case 'offer': {
      const k=e.peerKey||''; const p=peers[k];
      offers[e.fileId]={name:e.name, size:e.size||0, peerKey:k, peerName:p? p.name : (e.peer||'对方')};
      offerQueue.push(e.fileId);
      showNextOffer();
      notifyIfDistracted(k, '收到文件请求 · '+(p? p.name : (e.peer||'对方')), e.name+'（'+fmtSize(e.size||0)+'）');
      break;
    }
    case 'ack': {
      const t=transfers[e.fileId];
      if(t && e.status===1){ // 对方拒绝接收
        t.status='fail'; t.reason='对方拒绝';
        updateTransferUI(e.fileId);
        toast('对方拒绝了 '+(t.name||''), true);
      }
      break;
    }
    case 'progress': {
      const t=transfers[e.fileId];
      // e.speed 为字节/秒（后端按 100ms 窗口采样；仅 >0 时下发）。进行中显示速度
      if(t){ t.transferred=e.transferred; t.total=e.total; t.speed=e.speed||0; updateTransferUI(e.fileId); }
      break;
    }
    case 'done': {
      const t=transfers[e.fileId];
      if(t){ t.status='done'; t.transferred=t.total; updateTransferUI(e.fileId); toast('传输完成：'+(t.name||'')); }
      else toast('传输完成：'+(e.name||''));
      notifyIfDistracted(e.peerKey||'', '传输完成', (t? t.name : e.name)||'');
      break;
    }
    case 'fail': {
      const t=transfers[e.fileId];
      if(t){ t.status='fail'; t.reason=e.reason||'失败'; updateTransferUI(e.fileId); toast('传输失败：'+(t.name||'')+(e.reason?'（'+e.reason+'）':''), true); }
      else toast('传输失败：'+(e.reason||''), true);
      notifyIfDistracted(e.peerKey||'', '传输失败', (t? t.name : (e.name||''))+(e.reason?'（'+e.reason+'）':''));
      break;
    }
    case 'cancel': {
      // 传输被取消（本机取消 / 对端取消）：气泡显示「已取消」/「对方已取消」；本机点取消时已 toast，此处不再重复
      const t=transfers[e.fileId];
      if(t){ t.status='cancel'; t.reason=e.reason||'已取消'; updateTransferUI(e.fileId); }
      break;
    }
    case 'offer-cancel': {
      // 对端取消了文件请求（本端还没确认）：自动关闭确认对话框、移出队列，不再等用户操作
      const fid=e.fileId;
      delete offers[fid];
      const i=offerQueue.indexOf(fid); if(i>=0) offerQueue.splice(i,1);
      if(offerShown && String($('offerOverlay').dataset.fileId)===String(fid)){
        $('offerOverlay').hidden=true; offerShown=false; showNextOffer();
      }
      toast('对方已取消文件请求：'+(e.name||''), true);
      break;
    }
    case 'peerjoin': renderPeers(); break;
    case 'peerleave': { const k=e.peerKey||''; if(peers[k]){ peers[k].online=false; renderPeers(); } break; }
    case 'log': console.log('[lan]', e.text); break;
    default: break;
  }
}

function addMessage(key, dir, kind, text, name, size, fileId, status, reason, imgId){
  if(!messages[key]) messages[key]=[];
  messages[key].push({dir, kind, text:text||'', name:name||'', size:size||0, time:Date.now(), fileId:fileId||0, status:status||'', reason:reason||'', imgId:imgId||0});
  if(key===selectedKey){
    const box=$('chatMessages');
    const nearBottom=(box.scrollHeight - box.scrollTop - box.clientHeight) < 80;
    if(dir==='out'){
      renderChat('bottom'); // 自己发出的消息：滚到最新（确保新气泡可见）
    }else{
      renderChat(); // 收到的消息：人在底部则自动追底，否则保持阅读位置（不打断）
      if(!nearBottom) showNewMsgPill(); // 上翻历史时收到新消息：给出「回到底部」提示
    }
  }
}
function updateSelfInfo(){ if(self) $('selfText').textContent=self.name+'（'+self.ip+'）'; }

// ===================== 本地聊天记录（分页：首屏只加载最近一页，往上翻再动态加载更早） =====================
function recToMsg(rec){
  return {
    dir:rec.dir, kind:rec.kind, text:rec.text||'', name:rec.name||'',
    size:rec.size||0, time:rec.ts||0, fileId:0,
    status:rec.status||'', reason:rec.reason||'',
    imgId: rec.kind==='image'? (rec.id||0) : 0 // 图片消息凭记录 ID 回显
  };
}
// 首屏：只取最近 CHAT_PAGE 条，不全量加载
function loadHistory(key){
  const meta=histMeta[key];
  if(meta && meta.loaded) return; // 已加载过首屏
  fetch('/api/history?peerKey='+encodeURIComponent(key)+'&limit='+CHAT_PAGE)
    .then(r=>r.json())
    .then(d=>{
      const recs=(d.records||[]);
      messages[key]=recs.map(recToMsg).concat(messages[key]||[]);
      histMeta[key]={loaded:true, oldestId: recs.length? recs[0].id : 0, hasMore: recs.length>=CHAT_PAGE, loading:false};
      if(key===selectedKey) renderChat('bottom'); // 初始视图滚到最新
    })
    .catch(()=>{});
}
// 往上翻到顶部时：用最早记录的 id 作为 before 拉取更早一页，并保持阅读位置
function loadMoreHistory(key){
  const meta=histMeta[key];
  if(!meta || !meta.loaded || meta.loading || !meta.hasMore) return;
  meta.loading=true;
  fetch('/api/history?peerKey='+encodeURIComponent(key)+'&before='+meta.oldestId+'&limit='+CHAT_PAGE)
    .then(r=>r.json())
    .then(d=>{
      const recs=(d.records||[]);
      meta.loading=false;
      if(recs.length===0){ meta.hasMore=false; return; } // 没有更早的消息了
      messages[key]=recs.map(recToMsg).concat(messages[key]||[]);
      meta.oldestId=recs[0].id;
      meta.hasMore=recs.length>=CHAT_PAGE;
      if(key===selectedKey) renderChat('preserve'); // 保持当前阅读位置，不被打断
    })
    .catch(()=>{ meta.loading=false; });
}

// ===================== 选择 / 发送 =====================
function selectPeer(key){
  selectedKey=key; unread[key]=0;
  hideNewMsgPill(); // 切换朋友时清掉「回到底部」提示
  ensureNotification(); // 用户手势下再请求一次通知权限（更易获授权）
  renderPeers();
  loadHistory(key); // 异步加载首屏（最近一页），到达后自动重绘
  renderChat('bottom'); $('msgInput').focus(); // 切换朋友：滚到最新（有历史时可见最新一条）
}

// 统一发送：文字 + 待发送附件（粘贴截图 / 拖拽 / 选择文件）一起发出
function sendAll(){
  const txt=$('msgInput').value.trim();
  const files=pendingItems.map(it=>it.file);
  if(!txt && files.length===0) return; // 没内容可发
  if(!selectedKey){ toast('请先选择一个朋友', true); return; }
  const p=peers[selectedKey];
  if(!p||!p.online){ toast('对方不在线', true); return; }
  // 立即清空输入区（乐观）：文字与附件离开输入框，后台发送
  $('msgInput').value='';
  clearPending();
  if(txt) sendTextRaw(txt);
  files.forEach(f=>sendAny(f)); // 图片走消息通道，其余文件走传输管线
}
// 发送纯文字（假定 selectedKey / 在线已校验）
function sendTextRaw(txt){
  fetch('/api/send-text?peerKey='+encodeURIComponent(selectedKey)+'&text='+encodeURIComponent(txt),{method:'POST'})
    .then(r=>r.json()).then(d=>{
      if(d.ok){ addMessage(selectedKey,'out','text',txt,self?self.name:'',0,0,'','',0); }
      else toast('发送失败', true);
    }).catch(()=>toast('发送失败（网络）', true));
}

// 上传文件到本机服务（XHR 以便显示上传进度）。resolve 服务端 JSON，reject 网络/HTTP 错误
function uploadWithProgress(url, file, onProgress){
  return new Promise((resolve,reject)=>{
    const xhr=new XMLHttpRequest();
    xhr.open('POST', url);
    xhr.upload.onprogress=(e)=>{ if(e.lengthComputable && onProgress) onProgress(e.loaded/e.total*100); };
    xhr.onload=()=>{
      if(xhr.status>=200 && xhr.status<300){
        try{ resolve(JSON.parse(xhr.responseText)); }catch(err){ reject(err); }
      }else{
        let msg='HTTP '+xhr.status;
        try{ msg=JSON.parse(xhr.responseText).error||msg; }catch(err){}
        reject(new Error(msg));
      }
    };
    xhr.onerror=()=>reject(new Error('网络错误'));
    xhr.onabort=()=>reject(new Error('已取消'));
    xhr.send(file);
  });
}

function sendFile(file){
  if(!file) return;
  if(!selectedKey){ toast('请先选择一个朋友', true); return; }
  const p=peers[selectedKey];
  if(!p||!p.online){ toast('对方不在线', true); return; }
  // 乐观添加：选中文件立刻出现在对话框（上传阶段带进度），避免"等会儿才显示"
  const upKey=--uploadSeq; // 负数，区别于真实 fileId
  uploads[upKey]={name:file.name, size:file.size, pct:0, status:'uploading'};
  addMessage(selectedKey,'out','file','',self?self.name:'',file.size,upKey,'uploading','',0);
  const url='/api/send-file?peerKey='+encodeURIComponent(selectedKey)+'&name='+encodeURIComponent(file.name);
  uploadWithProgress(url, file, (pct)=>{
    const u=uploads[upKey];
    if(u){ u.pct=pct; updateUploadUI(upKey); }
  }).then(d=>{
    delete uploads[upKey];
    const arr=messages[selectedKey]||[];
    if(d.ok){
      transfers[d.fileId]={name:file.name, transferred:0, total:file.size, dir:'out', status:'sending'};
      for(const m of arr){ if(m.fileId===upKey){ m.fileId=d.fileId; m.status=''; break; } }
      renderChat('bottom');
      toast('已发起传输：'+file.name);
    }else{
      for(const m of arr){ if(m.fileId===upKey){ m.status='fail'; m.reason=d.error||'发起失败'; break; } }
      renderChat('bottom');
      toast('发起传输失败：'+(d.error||''), true);
    }
  }).catch((err)=>{
    delete uploads[upKey];
    const arr=messages[selectedKey]||[];
    for(const m of arr){ if(m.fileId===upKey){ m.status='fail'; m.reason=(err&&err.message)||'上传失败'; break; } }
    renderChat('bottom');
    toast('上传失败：'+((err&&err.message)||'网络'), true);
  });
}

// ===================== 原生选件框直发 =====================
// 点「选择文件」=> 本机服务弹原生选件框（Windows PowerShell / macOS osascript）拿路径
// => 本机服务直接从磁盘读并经 TCP 发给对方。不经过浏览器上传、不写暂存 => 没有「上传中」阶段。
let activePickDialog = null; // 正在等待的原生选件框 dialogId（防止重复弹框）
function pickAndSendFile(){
  if(activePickDialog){ toast('已有文件选择进行中，请先完成当前选择', true); return; }
  if(!selectedKey){ toast('请先选择一个朋友', true); return; }
  const p=peers[selectedKey];
  if(!p||!p.online){ toast('对方不在线', true); return; }
  fetch('/api/pick-file?peerKey='+encodeURIComponent(selectedKey),{method:'POST'})
    .then(r=>r.json()).then(d=>{
      if(!d.ok||!d.dialogId){ toast('打开文件选择框失败：'+(d.error||''), true); return; }
      activePickDialog=d.dialogId;
      toast('已打开文件选择框，请选择要发送的文件…');
      pollPickResult(d.dialogId);
    }).catch(()=>toast('打开文件选择框失败（网络）', true));
}
// 轮询原生选件框结果：waiting=用户还在选；done=取到路径（或取消/失败）
function pollPickResult(dialogId){
  const timer=setInterval(()=>{
    fetch('/api/pick-file-result?dialogId='+encodeURIComponent(dialogId))
      .then(r=>r.json()).then(d=>{
        if(d.status==='waiting') return; // 继续等用户操作选件框
        clearInterval(timer); activePickDialog=null;
        if(!d.ok){
          if(d.error && d.error.indexOf('取消')>=0) toast('已取消文件选择');
          else toast('文件选择失败：'+(d.error||''), true);
          return;
        }
        sendFileByPath(d.path); // 拿到路径 => 本机服务直接读盘发送
      })
      .catch(()=>{ clearInterval(timer); activePickDialog=null; toast('查询选择结果失败（网络）', true); });
  },400);
}
// 按路径直发：本机服务直接读盘发送，进度走现有 SSE 传输事件
function sendFileByPath(path){
  const name=path.split(/[\\/]/).pop(); // 文件名（显示用）
  fetch('/api/send-file-path?peerKey='+encodeURIComponent(selectedKey)+'&path='+encodeURIComponent(path))
    .then(r=>r.json()).then(d=>{
      if(d.ok){
        transfers[d.fileId]={name:d.name||name, transferred:0, total:d.size||0, dir:'out', status:'sending'};
        addMessage(selectedKey,'out','file','',d.name||name,d.size||0,d.fileId,'','',0); // addMessage 内部已滚到最新，transfers 已就位 => 直接显示进度条
        toast('已发起传输：'+(d.name||name));
      }else{
        toast('发起传输失败：'+(d.error||''), true);
      }
    }).catch(()=>toast('发起传输失败（网络）', true));
}

// 取消进行中的文件传输（发送端/接收端）
function cancelTransfer(fileId){
  const t=transfers[fileId];
  if(!t || t.status==='done' || t.status==='fail' || t.status==='cancel') return;
  fetch('/api/cancel-file?fileId='+fileId,{method:'POST'})
    .then(r=>r.json()).then(()=>{
      t.status='cancel'; t.reason='已取消';
      updateTransferUI(fileId);
      toast('已取消传输：'+(t.name||''));
    }).catch(()=>toast('取消失败（网络）', true));
}

// sendImage 发送图片消息（≤10MB，消息通道单帧，双方内联显示）
function sendImage(file){
  if(!file) return;
  if(!selectedKey){ toast('请先选择一个朋友', true); return; }
  const p=peers[selectedKey];
  if(!p||!p.online){ toast('对方不在线', true); return; }
  const url='/api/send-image?peerKey='+encodeURIComponent(selectedKey)+'&name='+encodeURIComponent(file.name);
  fetch(url,{method:'POST', body:file})
    .then(r=>r.json()).then(d=>{
      if(d.ok){ addMessage(selectedKey,'out','image','',self?self.name:'',d.size||file.size,0,'','',d.imgId||0); toast('图片已发送'); }
      else toast('发送图片失败：'+(d.error||''), true);
    }).catch(()=>toast('发送图片失败（网络）', true));
}

// sendAny 统一入口：图片（≤上限）走消息通道，其余走文件传输管线
function sendAny(file){
  if(!file) return;
  if(isImageFile(file.name)){
    if(file.size<=MAX_IMG){ sendImage(file); return; }
    toast('图片超过 10MB，改为作为文件发送');
  }
  sendFile(file);
}

// ===================== 待发送附件（粘贴截图 / 拖拽 / 选择文件，按「发送」才一起发出） =====================
function addPending(file){
  if(!file) return;
  const url=isImageFile(file.name)? URL.createObjectURL(file) : null; // 图片缩略图用 object URL，普通文件不需缩略图
  pendingItems.push({file, url});
  renderPending();
}
function removePending(i){
  const it=pendingItems[i];
  if(it && it.url) URL.revokeObjectURL(it.url); // 释放缩略图，避免内存泄漏
  pendingItems.splice(i,1);
  renderPending();
}
function clearPending(){
  pendingItems.forEach(it=>{ if(it.url) URL.revokeObjectURL(it.url); });
  pendingItems=[];
  renderPending();
}
function renderPending(){
  const strip=$('pendingStrip');
  if(!strip) return;
  strip.innerHTML='';
  if(pendingItems.length===0){ strip.hidden=true; return; }
  strip.hidden=false;
  pendingItems.forEach((it,i)=>{
    const chip=document.createElement('div'); chip.className='pending-chip';
    if(it.url){
      const img=document.createElement('img'); img.className='pending-thumb'; img.src=it.url; img.alt=it.file.name;
      chip.appendChild(img);
    }else{
      const ic=document.createElement('span'); ic.className='pending-icon'; ic.textContent='📄';
      chip.appendChild(ic);
    }
    const nm=document.createElement('span'); nm.className='pending-name'; nm.textContent=it.file.name+'（'+fmtSize(it.file.size)+'）';
    chip.appendChild(nm);
    const rm=document.createElement('button'); rm.className='pending-remove'; rm.textContent='×'; rm.title='移除';
    rm.addEventListener('click',()=>removePending(i));
    chip.appendChild(rm);
    strip.appendChild(chip);
  });
}

// ===================== 「回到底部」提示（往上翻历史时收到新消息才显示） =====================
function showNewMsgPill(){
  newMsgCount++;
  const pill=$('newMsgPill');
  if(!pill) return;
  pill.textContent='↓ '+newMsgCount+' 条新消息';
  pill.hidden=false;
}
function hideNewMsgPill(){
  newMsgCount=0;
  const pill=$('newMsgPill');
  if(pill) pill.hidden=true;
}

// ===================== 文件接收确认 =====================
function loadDests(){
  if(dests) return;
  fetch('/api/dests').then(r=>r.json()).then(d=>{ dests=d.dests||[]; }).catch(()=>{ dests=[]; });
}
function fillDestSelect(){
  const sel=$('offerDest');
  sel.innerHTML='';
  (dests||[]).forEach((d,i)=>{
    const opt=document.createElement('option');
    opt.value=d; opt.title=d;
    opt.textContent=shortLabel(d)+(i===0?'（默认）':'');
    sel.appendChild(opt);
  });
}
function showNextOffer(){
  if(offerShown || offerQueue.length===0){ $('offerOverlay').hidden=true; return; }
  const fileId=offerQueue.shift();
  const o=offers[fileId];
  if(!o){ showNextOffer(); return; }
  offerShown=true;
  $('offerPeer').textContent=o.peerName;
  $('offerName').textContent=o.name;
  $('offerSize').textContent=fmtSize(o.size);
  fillDestSelect();
  $('offerOverlay').dataset.fileId=fileId;
  $('offerOverlay').hidden=false;
}
function resolveOffer(accept){
  const ov=$('offerOverlay');
  const fileId=ov.dataset.fileId;
  const o=offers[fileId];
  if(!fileId||!o){ ov.hidden=true; offerShown=false; return; }
  const dest=$('offerDest').value;
  let url=accept? '/api/accept-file?fileId='+fileId : '/api/reject-file?fileId='+fileId;
  if(accept && dest) url+='&dest='+encodeURIComponent(dest);
  fetch(url,{method:'POST'}).then(r=>r.json()).then(d=>{
    if(accept){
      if(d && d.ok){
        transfers[fileId]={name:o.name, transferred:0, total:o.size, dir:'in', status:'receiving'};
        addMessage(o.peerKey,'in','file','',o.peerName,o.size,fileId,'','',0);
        toast(dest? '已接收，保存到：'+dest : '已接收，保存到默认目录');
      }else{
        // offer 已失效（对端先取消了）：不创建假的 0% 传输条目，明确提示
        toast('对方已取消该文件传输', true);
      }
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
    if(e.dataTransfer && e.dataTransfer.files && e.dataTransfer.files.length) addPending(e.dataTransfer.files[0]); // 加入待发送区，按「发送」才发出
  });
}

// ===================== 粘贴截图（放入待发送区，按「发送」才发出，可与文字一起发） =====================
// 剪贴板里的图片通常没有文件名，按类型生成「截图_时间.png」
function stampName(ext){
  const d=new Date(); const p=n=>String(n).padStart(2,'0');
  return '截图_'+d.getFullYear()+p(d.getMonth()+1)+p(d.getDate())+'_'+p(d.getHours())+p(d.getMinutes())+p(d.getSeconds())+'.'+ext;
}
function setupPaste(){
  document.addEventListener('paste',(e)=>{
    const cd=e.clipboardData;
    if(!cd) return;
    const items=cd.items||[];
    let imgBlob=null;
    for(let i=0;i<items.length;i++){
      const it=items[i];
      if(it.kind==='file' && it.type && it.type.indexOf('image/')===0){ imgBlob=it.getAsFile(); break; }
    }
    if(!imgBlob) return; // 非图片粘贴：不干预，走默认行为（如粘贴文字）
    e.preventDefault();
    const ext=(imgBlob.type.split('/')[1]||'png').replace('jpeg','jpg');
    const f=new File([imgBlob], stampName(ext), {type:imgBlob.type||'image/png'});
    addPending(f); // 不立即发送：进入待发送区，点「发送」时与输入框文字一起发出
    toast('截图已加入待发送，点「发送」发出');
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
  loadDests();
  setupDragDrop();
  setupPaste();
  ensureNotification(); // 请求浏览器通知权限（新消息提醒）
  $('sendBtn').addEventListener('click', sendAll); // 文字 + 待发送附件一起发出
  $('msgInput').addEventListener('keydown',(e)=>{ if(e.key==='Enter'&&!e.shiftKey){ e.preventDefault(); sendAll(); } });
  $('pickFileBtn').addEventListener('click', pickAndSendFile); // 原生选件框直发（本机服务弹框拿路径，不上传）
  $('fileInput').addEventListener('change',(e)=>{ if(e.target.files.length) addPending(e.target.files[0]); e.target.value=''; }); // 备用：浏览器选文件加入待发送区
  $('refreshBtn').addEventListener('click', refreshState);
  $('offerAccept').addEventListener('click',()=>resolveOffer(true));
  $('offerReject').addEventListener('click',()=>resolveOffer(false));
  // 聊天区滚动：滚到顶部时动态加载更早历史（分页）；滚回底部时隐藏「回到底部」提示
  $('chatMessages').addEventListener('scroll', ()=>{
    const box=$('chatMessages');
    const nearBottom=(box.scrollHeight - box.scrollTop - box.clientHeight) < 80;
    if(nearBottom) hideNewMsgPill();
    if(selectedKey && box.scrollTop<=20){
      const meta=histMeta[selectedKey];
      if(meta && meta.loaded && meta.hasMore && !meta.loading) loadMoreHistory(selectedKey); // 上翻到顶：加载更早一页
    }
  });
  // 「回到底部」提示：点击滚到最新消息
  $('newMsgPill').addEventListener('click', ()=>{
    const box=$('chatMessages');
    box.scrollTop=box.scrollHeight;
    hideNewMsgPill();
  });
}
document.addEventListener('DOMContentLoaded', init);