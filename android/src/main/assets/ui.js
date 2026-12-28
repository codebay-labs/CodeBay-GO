/* ========== Icons ========== */
const ICONS = {
  system:'<rect x="2.5" y="4" width="19" height="13" rx="3"/><path d="M12 17v3m-4 0h8"/>',
  sun:'<circle cx="12" cy="12" r="4.3"/><path d="M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.5 1.5m11 11L19 19M5 19l1.5-1.5m11-11L19 5"/>',
  moon:'<path d="M20.8 14.2A9.1 9.1 0 0 1 9.8 3.1a9.1 9.1 0 1 0 11 11.1Z"/>',
  qr: '<rect x="3" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="3" width="7" height="7" rx="1.5"/><rect x="3" y="14" width="7" height="7" rx="1.5"/><path d="M14 14h3v3h-3z"/><path d="M20 14v3M14 20h.01M17 20h.01M20 20h.01"/>',
  xmark: '<path d="M6.5 6.5l11 11M17.5 6.5l-11 11"/>',
  'chevron-left': '<path d="M14.5 5.5L8 12l6.5 6.5"/>',
  'chevron-right': '<path d="M9.5 5.5L16 12l-6.5 6.5"/>',
  'chevron-down': '<path d="M6 9.5l6 6 6-6"/>',
  plus: '<path d="M12 5v14M5 12h14"/>',
  refresh: '<path d="M20 9a8.4 8.4 0 1 0-.4 7M20 4v5h-5"/>',
  ellipsis: '<circle cx="5" cy="12" r="1.4" fill="currentColor" stroke="none"/><circle cx="12" cy="12" r="1.4" fill="currentColor" stroke="none"/><circle cx="19" cy="12" r="1.4" fill="currentColor" stroke="none"/>',
  search: '<circle cx="11" cy="11" r="6.5"/><path d="M20 20l-4.2-4.2"/>',
  'camera-off': '<path d="M4 8.8A2.8 2.8 0 0 1 6.8 6h1.5l1.2-2h5l1.2 2h1.5A2.8 2.8 0 0 1 20 8.8v7.4a2.8 2.8 0 0 1-2.8 2.8H6.8A2.8 2.8 0 0 1 4 16.2z"/><circle cx="12" cy="12.5" r="3.3"/><path d="M3 3l18 18"/>',
  'arrow-up': '<path d="M12 19V5M6 11l6-6 6 6"/>',
  logout: '<path d="M10 5H6.5A2.5 2.5 0 0 0 4 7.5v9A2.5 2.5 0 0 0 6.5 19H10M15 8l4 4-4 4M19 12H9"/>',
  shield: '<path d="M12 3l7.5 3v5.2c0 4.6-3.1 8.1-7.5 10-4.4-1.9-7.5-5.4-7.5-10V6z"/><path d="M9 12l2.2 2.2L15.2 10"/>',
  alert: '<circle cx="12" cy="12" r="8.5"/><path d="M12 7.5v5.5M12 16.5v.01"/>',
  message: '<path d="M20.8 11.5c0 4.6-3.9 8.2-8.8 8.2-1.4 0-2.7-.3-3.9-.8L3.5 20l1.2-4.1a7.7 7.7 0 0 1-1.5-4.4C3.2 7 7.1 3.4 12 3.4s8.8 3.6 8.8 8.1Z"/><path d="M8.4 10h7.2m-7.2 3.5H13"/>',
  lock: '<rect x="5" y="10.5" width="14" height="9.5" rx="2.2"/><path d="M8 10.5V8a4 4 0 0 1 8 0v2.5"/>',
  users: '<circle cx="9" cy="8" r="3"/><path d="M3.5 19v-1.3A3.7 3.7 0 0 1 7.2 14h3.6a3.7 3.7 0 0 1 3.7 3.7V19"/><path d="M16 5.2a3 3 0 0 1 0 5.6M17.6 14.2a3.7 3.7 0 0 1 2.9 3.6V19"/>',
  contacts: '<circle cx="9.5" cy="8" r="3.7"/><path d="M2.7 19.5c.1-3.5 3-5.3 6.8-5.3s6.7 1.8 6.8 5.3M16 4.6a3.6 3.6 0 0 1 0 6.8m2 3.3c2.1.7 3.2 2.3 3.3 4.6"/>',
  user: '<circle cx="12" cy="7.6" r="4"/><path d="M4.5 19c0-3.2 3.3-5.1 7.5-5.1s7.5 1.9 7.5 5.1c0 1-1 1.5-2.1 1.5H6.6c-1.1 0-2.1-.5-2.1-1.5Z"/>',
  hash: '<path d="M9.8 4 6.9 20M17 4l-2.9 16M5 9h15M4 15h15"/>',
};
const APP_MARK = '<img alt="" class="brand-icon" src="data:image/png;base64,/*BRAND*/">';

function svg(name, size, stroke){
  size = size || 20; stroke = stroke || 1.75;
  return '<svg width="'+size+'" height="'+size+'" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="'+stroke+'" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">'+(ICONS[name]||'')+'</svg>';
}
function escapeHtml(str){
  return String(str==null?'':str).replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;').replace(/"/g,'&quot;').replace(/'/g,'&#39;');
}
function plainOf(html){
  return String(html||'').replace(/<[^>]*>/g,'').replace(/&nbsp;|\u00a0/g,' ').trim();
}
function findGroup(view, id){
  return view.groups.find(function(g){return g.id===id;}) || view.groups[0];
}
function findTopic(view, id){
  for(var i=0;i<view.groups.length;i++){
    var g = view.groups[i];
    var list = view.topics[g.id] || [];
    var match = list.find(function(x){return x.id===id;});
    if(match) return {topic:match, group:g};
  }
  return {topic:{id:id, title:view.topicTitle||t('话题','Topic'), preview:'', time:''}, group:view.groups[0]};
}
function findTopicInState(id){ return findTopic(state, id); }
function memberOf(view, key){
  if(view.members && view.members[key]) return view.members[key];
  for(var k in view.members){
    if(view.members[k].handle === key) return view.members[k];
  }
  return {name:key, color:'c1', host:''};
}
function memberKeyOf(view, handleOrKey){
  if(view.members && view.members[handleOrKey]) return handleOrKey;
  for(var k in view.members){
    if(view.members[k].handle === handleOrKey) return k;
  }
  return handleOrKey;
}
function unreadTotal(view){
  return view.convs.reduce(function(sum,c){return sum + (c.unread||0);}, 0);
}
function verifyBadgeHTML(verify){
  if(verify === 'pass') return '<span class="verify-pill verify-pass">PASS</span>';
  if(verify === 'fail') return '<span class="verify-pill verify-fail">FAIL</span>';
  if(verify === 'run')  return '<span class="verify-pill verify-run">'+t('验收中','Verifying')+'</span>';
  return '';
}
function avatarForConv(view, conv, sizeCls){
  return avatarHTML(view, conv.type, conv.ref, sizeCls || 'md');
}
function wrapScreen(theme, name, inner, opts){
  opts = opts || {};
  return '<div class="screen theme-'+theme+' screen-'+name+(opts.static?' static':'')+(opts.cls?' '+opts.cls:'')+'">'+inner+'</div>';
}

/* ========== Welcome / pairing screens ========== */
function connectInner(v){
  var inner =
    '<div class="welcome">' +
      '<div class="welcome-hero">' +
        '<div class="app-icon">'+APP_MARK+'</div>' +
        '<h1 class="welcome-title">CodeBay Chat</h1>' +
        '<p class="welcome-sub">'+t('群聊、话题与私聊，','Groups, topics and chats')+'<br>'+t('随身在线。','on the go.')+'</p>' +
        '<p class="welcome-desc">'+(Native.pairedBefore()?t('上次配对已失效，请在电脑端打开手机配对并重新扫码。','Previous pairing expired. Open pairing on your computer and scan again.'):t('当前未配对。请在电脑端打开手机配对并扫码。','Not paired. Open pairing on your computer and scan the code.'))+'</p>' +
      '</div>' +
      '<div class="welcome-bottom">' +
        '<button class="btn-primary" data-nav="scan">'+svg('qr',20)+'<span>'+t('扫码配对','Scan to pair')+'</span></button>' +
        '<div class="welcome-note">'+svg('shield',14)+'<span>'+t('仅通过 Tailscale 安全连接 · 无需输入地址或令牌','Tailscale only · No address or token needed')+'</span></div>' +
        '<div class="welcome-foot">'+t('二维码有效期 120 秒，失效可在电脑端刷新','Code expires in 120s. Refresh it on your computer.')+'</div>' +
      '</div>' +
    '</div>';
  return wrapScreen(v.theme, 'connect', inner, {static:v.static});
}
function scanInner(v){
  var inner =
    '<div class="scan-top">' +
      '<button class="scan-close" data-action="cancel-scan" aria-label="'+t('取消扫码','Cancel scan')+'">'+svg('xmark',20)+'</button>' +
      '<div class="scan-title">'+t('扫码配对','Scan to pair')+'</div><div class="scan-spacer"></div>' +
    '</div>' +
    '<div class="scan-center">' +
      '<div class="reticle"></div>' +
    '</div>' +
    '<div class="scan-bottom">' +
      '<div class="scan-hint">' +
        '<div class="h-title">'+t('将二维码放入框内','Center the QR code in the frame')+'</div>' +
        '<div class="h-sub">'+t('有效期 120 秒 · 过期请在电脑端刷新','Valid for 120s · Refresh on your computer')+'</div>' +
      '</div>' +
    '</div>';
  return wrapScreen(v.theme, 'scan', inner, {static:v.static, onDark:true, cls:'scan-screen'});
}
function pairingInner(v){
  var inner =
    '<div class="pair-top"><button class="icon-btn" data-nav="connect" aria-label="'+t('取消配对','Cancel pairing')+'">'+svg('xmark',18)+'</button></div>' +
    '<div class="pair-body">' +
      '<div class="app-icon sm">'+APP_MARK+'</div>' +
      '<div class="spinner-ring"></div>' +
      '<h2>'+t('正在配对…','Pairing…')+'</h2>' +
      '<p>'+t('正在通过 Tailscale 建立安全连接，请稍候。','Connecting securely over Tailscale. Please wait.')+'</p>' +
    '</div>' +
    '<div class="pair-foot">'+t('配对完成后将自动进入消息首页','Your chats will open automatically')+'</div>';
  return wrapScreen(v.theme, 'pairing', inner, {static:v.static});
}
function deniedInner(v){
  var inner =
    '<div class="black-top"><button class="black-close" data-action="cancel-scan" aria-label="'+t('返回','Back')+'">'+svg('xmark',20)+'</button></div>' +
    '<div class="denied-body">' +
      '<div class="icon-circle-dark">'+svg('camera-off',30,1.6)+'</div>' +
      '<h2>'+t('需要相机权限','Camera permission needed')+'</h2>' +
      '<p>'+t('请允许 CodeBay Chat 使用相机，用于扫描电脑端配对二维码。','Allow CodeBay Chat to scan the pairing code on your computer.')+'</p>' +
      '<button class="btn-outline-white" data-action="open-settings">'+t('打开系统设置','Open settings')+'</button>' +
      '<button class="denied-retry" data-action="retry-scan">'+t('重试','Retry')+'</button>' +
    '</div>' +
    '<div class="denied-foot">'+t('相机仅用于扫码，不会在后台使用','The camera is only used while scanning.')+'</div>';
  return wrapScreen(v.theme, 'denied', inner, {static:v.static, onDark:true, cls:'blackpage'});
}
function failedInner(v){
  var inner =
    '<div class="failed-top"><button class="icon-btn solid" data-nav="connect" aria-label="'+t('返回','Back')+'">'+svg('chevron-left',20)+'</button></div>' +
    '<div class="failed-body">' +
      '<div class="failed-icon">'+svg('alert',30,1.6)+'</div>' +
      '<h2>'+t('配对未完成','Pairing failed')+'</h2>' +
      '<p>'+t('二维码可能已失效、被使用，或无法连接到电脑。','The code may have expired or been used, or the computer is unreachable.')+'</p>' +
      '<div class="sub">'+t('请在电脑端刷新二维码后再试。','Refresh the code on your computer and try again.')+'</div>' +
      '<div class="failed-actions">' +
        '<button class="btn-primary" data-nav="scan">'+svg('qr',19)+'<span>'+t('重新扫码','Scan again')+'</span></button>' +
        '<button class="text-btn" data-nav="connect">'+t('返回','Back')+'</button>' +
      '</div>' +
    '</div>';
  return wrapScreen(v.theme, 'failed', inner, {static:v.static, cls:'failed-screen'});
}

/* ========== Bottom tab bar ========== */
function tabBarHTML(v, active){
  var total = unreadTotal(v);
  return '<nav class="tabbar">' +
    '<button class="tab-item'+(active==='messages'?' active':'')+'" data-nav="home">' +
      '<span class="tab-icon">'+svg('message',23,1.8)+(total?'<span class="tab-badge">'+total+'</span>':'')+'</span><span>'+t('消息','Chats')+'</span>' +
    '</button>' +
    '<button class="tab-item'+(active==='contacts'?' active':'')+'" data-nav="contacts">' +
      '<span class="tab-icon">'+svg('contacts',23,1.8)+'</span><span>'+t('通讯录','Contacts')+'</span>' +
    '</button>' +
    '<button class="tab-item'+(active==='me'?' active':'')+'" data-nav="me">' +
      '<span class="tab-icon">'+svg('user',23,1.8)+'</span><span>'+t('我的','Me')+'</span>' +
    '</button>' +
  '</nav>';
}

/* ========== Home (messages) ========== */
function filteredConvs(view, query){
  var q = String(query||'').trim().toLowerCase();
  return view.convs.filter(function(c){
    if(view.homeFilter !== 'all' && c.type !== view.homeFilter) return false;
    if(!q) return true;
    var title = c.title || '';
    var preview = c.preview || '';
    var extra = c.host || '';
    if(c.type === 'group'){
      var g = findGroup(view, c.ref);
      extra = g.members.map(function(h){ var m = memberOf(view,h); return m.name+' '+m.host; }).join(' ');
    }
    return (title+' '+preview+' '+extra).toLowerCase().indexOf(q) >= 0;
  });
}
function convRowHTML(view, conv){
  var tag = '';
  if(conv.type === 'dm'){
    var m = memberOf(view, conv.ref);
    tag = '<span class="tag tag-dm">'+t('私聊','DM')+'</span><span class="tag tag-host">'+escapeHtml(m.host)+'</span>';
  } else if(conv.type === 'topic'){
    tag = '<span class="tag tag-topic">'+t('话题','Topic')+'</span>';
  }
  var unread = conv.unread ? '<span class="unread-badge">•</span>' : '';
  var rightBadge = unread || (conv.verify ? verifyBadgeHTML(conv.verify) : (conv.pinned ? '<span class="pin-label">'+t('置顶','Pinned')+'</span>' : ''));
  var attrs = '';
  if(conv.type === 'group') attrs = 'data-nav="group" data-group="'+escapeHtml(conv.ref)+'"';
  else if(conv.type === 'topic') attrs = 'data-nav="topic-chat" data-topic="'+escapeHtml(conv.ref)+'" data-group="'+escapeHtml(conv.groupId||'')+'"';
  else attrs = 'data-nav="dm-chat" data-member="'+escapeHtml(conv.ref)+'"';
  return '<div class="conv-item" '+attrs+'>' +
    '<div class="conv-avatar">'+avatarForConv(view, conv, 'md')+'</div>' +
    '<div class="conv-main">' +
      '<div class="conv-title-row"><span class="conv-title">'+escapeHtml(conv.title)+'</span>'+tag+'</div>' +
      '<div class="conv-preview">'+escapeHtml(conv.preview||'')+'</div>' +
    '</div>' +
    '<div class="conv-meta"><span class="conv-time">'+escapeHtml(conv.time||'')+'</span>'+rightBadge+'</div>' +
  '</div>';
}
function convRowsHTML(view, query){
  var list = filteredConvs(view, query);
  if(view.static) list = list.slice(0, 6);
  if(!list.length){
    return '<div class="empty-list"><strong>'+t('没有找到匹配的会话','No matching chats')+'</strong>'+t('换个关键词，或切换筛选条件试试。','Try a different search or filter.')+'</div>';
  }
  return list.map(function(c){ return convRowHTML(view, c); }).join('');
}
function pinnedHTML(view){
  var pinned = view.convs.filter(function(c){return c.pinned;});
  if(!pinned.length) return '';
  var items = pinned.map(function(c){
    var attrs = '';
    if(c.type === 'group') attrs = 'data-nav="group" data-group="'+escapeHtml(c.ref)+'"';
    else if(c.type === 'topic') attrs = 'data-nav="topic-chat" data-topic="'+escapeHtml(c.ref)+'" data-group="'+escapeHtml(c.groupId||'')+'"';
    else attrs = 'data-nav="dm-chat" data-member="'+escapeHtml(c.ref)+'"';
    var shortName = c.title.length > 5 ? c.title.slice(0,5) + '…' : c.title;
    return '<button class="pin-item" '+attrs+' aria-label="'+escapeHtml(c.title)+'">' +
      avatarForConv(view, c, 'pin') +
      '<span class="pin-name">'+escapeHtml(shortName)+'</span>' +
    '</button>';
  }).join('');
  return '<div class="pinned-block">' +
    '<div class="section-bar"><span>'+t('置顶会话','Pinned chats')+'</span><span>'+svg('chevron-down',13)+'</span></div>' +
    '<div class="pinned-row">'+items+'</div>' +
  '</div>';
}
function homeInner(v){
  var total = unreadTotal(v);
  var filters = [['all',t('全部','All')],['group',t('群聊','Groups')],['dm',t('私聊','DM')],['topic',t('话题','Topic')]];
  var tabs = filters.map(function(f){
    return '<button class="filter-tab'+(v.homeFilter===f[0]?' active':'')+'" data-action="filter" data-filter="'+f[0]+'">'+f[1]+'</button>';
  }).join('');
  var inner =
    '<div class="home-head">' +
      '<div class="home-title-row">' +
        '<div class="home-title"><span>'+t('消息','Chats')+'</span>'+(total?'<span class="count-pill">'+total+'</span>':'')+'<button class="host-chip" data-nav="me"><span class="dot"></span>'+t('电脑','PC')+'</button></div>' +
        '<div class="home-actions">' +
          '<button class="icon-btn" data-action="refresh" aria-label="'+t('刷新','Refresh')+'">'+svg('refresh',19)+'</button>' +
          '<button class="icon-btn" data-action="open-menu" aria-label="'+t('新建','New')+'">'+svg('plus',21)+'</button>' +
        '</div>' +
      '</div>' +
      '<div class="search-box">'+svg('search',17)+
        '<input id="home-search" type="text" placeholder="'+t('搜索群聊、成员、节点或话题','Search groups, members, hosts or topics')+'" value="'+escapeHtml(v.homeQuery||'')+'" autocomplete="off">' +
      '</div>' +
      '<div class="filter-tabs">'+tabs+'</div>' +
    '</div>' +
    pinnedHTML(v) +
    '<div class="conv-list" id="conv-list">'+convRowsHTML(v, v.homeQuery)+'</div>' +
    tabBarHTML(v, 'messages');
  return inner;
}

/* ========== Contacts ========== */
function contactListsHTML(view, query){
  var q = String(query||'').trim().toLowerCase();
  var groups = view.groups.filter(function(g){
    if(!q) return true;
    var names = g.members.map(function(h){ var m = memberOf(view,h); return m.name+' '+m.host; }).join(' ');
    return (g.name+' '+names).toLowerCase().indexOf(q) >= 0;
  });
  var members = view.memberList.filter(function(m){
    if(!q) return true;
    return (m.name+' '+m.aliases+' '+m.host+' '+m.model).toLowerCase().indexOf(q) >= 0;
  });
  var groupRows = groups.map(function(g){
    return '<div class="row-item" data-nav="group" data-group="'+escapeHtml(g.id)+'">' +
      avatarHTML(view, 'group', g.id, 'md') +
      '<div class="row-main"><div class="row-title">'+escapeHtml(g.name)+'</div>' +
      '<div class="row-sub">'+g.members.length+' '+t('位成员 · 点击进入群聊','members · Open group')+'</div></div>' +
      '<span class="chev">'+svg('chevron-right',17)+'</span>' +
    '</div>';
  }).join('');
  var memberRows = members.map(function(m){
    var key = m.key;
    return '<div class="row-item" data-nav="dm-chat" data-member="'+escapeHtml(key)+'">' +
      avatarHTML(view, 'dm', key, 'md') +
      '<div class="row-main"><div class="row-title">'+escapeHtml(m.name)+'<span class="tag tag-host">'+escapeHtml(m.host)+'</span></div>' +
      '<div class="row-sub">'+escapeHtml(m.model)+' · @'+escapeHtml(m.handle)+'</div></div>' +
      '<span class="row-side">'+svg('message',16)+'</span>' +
    '</div>';
  }).join('');
  return '<div class="section-label"><span>'+t('群组','Groups')+'</span><span>'+groups.length+' '+t('个','')+'</span></div>' +
    '<div class="list-card">'+(groupRows || '<div class="row-item"><div class="row-main"><div class="row-sub">'+t('没有匹配的群组','No matching groups')+'</div></div></div>')+'</div>' +
    '<div class="section-label"><span>Agent '+t('成员','members')+'</span><span>'+members.length+' '+t('位','')+'</span></div>' +
    '<div class="list-card">'+(memberRows || '<div class="row-item"><div class="row-main"><div class="row-sub">'+t('没有匹配的成员','No matching members')+'</div></div></div>')+'</div>';
}
function contactsInner(v){
  var inner =
    '<div class="page-head">' +
      '<h1 class="page-title">'+t('通讯录','Contacts')+'</h1>' +
      '<div class="search-box" style="margin-top:12px">'+svg('search',17)+
        '<input id="contact-search" type="text" placeholder="'+t('搜索群组、成员或节点','Search groups, members or hosts')+'" value="'+escapeHtml(v.contactQuery||'')+'" autocomplete="off">' +
      '</div>' +
    '</div>' +
    '<div class="page-scroll" id="contact-lists">'+contactListsHTML(v, v.contactQuery)+'</div>' +
    tabBarHTML(v, 'contacts');
  return inner;
}

/* ========== Me ========== */
function themePicker(){
  const options=[['system',t('跟随系统','System'),'system'],['light',t('浅色','Light'),'sun'],['dark',t('深色','Dark'),'moon']];
  return '<div class="theme-picker" role="group" aria-label="'+t('外观','Appearance')+'">'+
    options.map(([mode,label,icon])=>'<button data-action="theme" data-mode="'+mode+'" aria-pressed="'+(themeMode===mode)+'">'+svg(icon,17)+label+'</button>').join('')+'</div>';
}
function meInner(v){
  var inner =
    '<div class="page-head"><h1 class="page-title">'+t('我的','Me')+'</h1></div>' +
    '<div class="page-scroll">' +
      '<div class="profile-card">' +
        avatarHTML(v,'self',null,'lg') +
        '<div style="min-width:0;flex:1">' +
          '<div class="profile-name">CodeBay Chat</div>' +
          '<div class="profile-status"><span class="dot"></span><span>'+t('已配对 · 无需重新扫码','Paired · No scan needed')+'</span></div>' +
          '<div class="profile-sub">'+t('手机进程退出或电脑后台重启后需重新扫码。','Scan again after the app process exits or the desktop service restarts.')+'</div>' +
        '</div>' +
      '</div>' +
      '<div class="section-label"><span>'+t('外观','Appearance')+'</span></div>'+themePicker()+
      '<div class="section-label"><span>'+t('连接','Connection')+'</span><span>'+t('本机配对会话','Local session')+'</span></div>' +
      '<div class="list-card">' +
        '<div class="info-row"><span class="info-key">'+t('配对电脑','Paired computer')+'</span><span class="info-val">'+escapeHtml(state.computer)+'</span></div>' +
        '<div class="info-row"><span class="info-key">'+t('连接状态','Status')+'</span><span class="info-val"><span class="dot"></span>Tailscale '+t('已连接','connected')+'</span></div>' +
        '<div class="info-row"><span class="info-key">'+t('凭据保存','Credentials')+'</span><span class="info-val">'+t('仅内存 · 退出即清除','In memory until disconnect')+'</span></div>' +
      '</div>' +
      '<div class="section-label"><span>'+t('操作','Actions')+'</span></div>' +
      '<div class="list-card">' +
        '<button class="action-row" data-action="pair-again">'+svg('qr',18)+'<span>'+t('重新配对','Pair again')+'</span><span class="row-chev">'+svg('chevron-right',16)+'</span></button>' +
        '<button class="action-row danger" data-action="open-confirm">'+svg('logout',18)+'<span>'+t('取消配对','Unpair')+'</span><span class="row-chev">'+svg('chevron-right',16)+'</span></button>' +
      '</div>' +
      '<div class="section-label"><span>'+t('关于','About')+'</span></div>' +
      '<div class="list-card">' +
        '<div class="info-row"><span class="info-key">'+t('版本','Version')+'</span><span class="info-val">0.2.0</span></div>' +
      '</div>' +
      '<div class="me-note">'+t('所有群聊、话题与私聊数据均实时同步自已连接的电脑端。','Chats and topics sync from your computer.')+'</div>' +
    '</div>' +
    tabBarHTML(v, 'me');
  return inner;
}

/* ========== Message renderers ========== */
function messagesHTML(view, chatKey, mode){
  var list = view.chats[chatKey] || [];
  if(!list.length&&view.variant==='offline') return '';
  if(!list.length){
    return '<div class="chat-empty"><div class="empty-icon">'+svg('message',25,1.6)+'</div>' +
      '<div class="empty-title">'+t('还没有消息','No messages yet')+'</div><div class="empty-sub">'+(mode==='dm'?t('发一条消息，开始和对方的私聊。','Send a message to start chatting.'):t('发一条消息，开始这个话题。','Send the first message in this topic.'))+'</div></div>';
  }
  return list.map(function(m, idx){
    if(m.kind === 'time') return '<div class="msg-time">'+escapeHtml(m.text)+'</div>';
    const threadBlock=m.thread?
      '<button class="thread-chip" data-nav="topic-chat" data-topic="'+escapeHtml(m.thread.topicId)+'">' +
      '<span>↳ '+escapeHtml(m.thread.title)+'</span><span class="sub">'+t('进入话题','Open topic')+' ›</span></button>':'';
    if(m.kind === 'me'){
      var st = '';
      if(m.status === 'failed') st = '<span class="msg-status failed">'+t('发送失败','Send failed')+'</span>';
      return '<div class="msg-me"><div class="bubble-me">'+fmt(m.text)+'</div>'+st+threadBlock+'</div>';
    }
    var sender = memberOf(view, m.sender);
    var text = m.text == null ? '' : String(m.text);
    var hasText = text.trim() !== '';
    var status = '';
    if(m.status === 'running'){
      if(hasText){
        status = '<span class="msg-status running"><span class="typing-dots"><i></i><i></i><i></i></span>'+t('回复中…','Replying…')+'</span>';
      } else {
        var thinkingLabel = m.tools ? t('正在处理…','Working…') : t('思考中…','Thinking…');
        status = '<div class="msg-thinking" role="status"><span class="typing-dots"><i></i><i></i><i></i></span><span>'+thinkingLabel+'</span></div>';
      }
    } else if(m.status === 'failed'){
      status = '<span class="msg-status failed">'+t('发送失败','Send failed')+'</span>';
    }
    if(m.status==='canceled') status='<span class="msg-status">'+t('已取消','Canceled')+'</span>';
    var bubble = hasText ? '<div class="bubble-other">'+fmt(text)+'</div>' : '';
    var toolBlock = '';
    if(m.tools){
      var toolKey = chatKey + ':' + m.id;
      var opened = !!(view.openTools && view.openTools[toolKey]);
      toolBlock = '<button class="tool-toggle" data-action="toggle-tool" data-tool-key="'+escapeHtml(toolKey)+'">'+(opened?'▾ ':'▸ ')+escapeHtml(m.tools.summary)+'</button>' +
        '<div class="tool-box'+(opened?' open':'')+'">'+m.tools.lines.map(function(l){return escapeHtml(l);}).join('<br>')+'</div>';
    }
    if(!bubble && !toolBlock && !status && !threadBlock) return '';
    if(mode === 'dm'){
      return '<div class="msg-other">'+avatarHTML(view, 'dm', m.sender, 'sm') +
        '<div class="msg-col">'+toolBlock+bubble+status+'</div></div>';
    }
    return '<div class="msg-other">'+avatarHTML(view, 'dm', m.sender, 'sm') +
      '<div class="msg-col"><div class="msg-sender"><span>'+escapeHtml(sender.name)+'</span><span class="host">'+escapeHtml(sender.host)+'</span></div>' +
      toolBlock +
      bubble+status+threadBlock+'</div></div>';
  }).join('');
}
function composerHTML(view, chatKey, opts){
  opts = opts || {};
  var mode = opts.mode || 'group';
  var variant = opts.variant || 'normal';
  var draft = (typeof opts.draftHTML === 'string' && opts.draftHTML) ? opts.draftHTML : (view.drafts && view.drafts[chatKey] || '');
  if(variant === 'unauthorized'){
    return '<div class="composer-area">' +
      '<div class="composer-row"><div class="composer-box is-disabled">' +
        '<div class="composer-input">'+t('重新配对后可继续发送消息','Pair again to send messages')+'</div>' +
        '<button class="send-btn is-disabled" disabled aria-label="'+t('发送','Send')+'">'+svg('arrow-up',17)+'</button>' +
      '</div></div></div>';
  }
  var mentionRow = '';
  if(mode !== 'dm'){
    var group = opts.group;
    mentionRow = '<div class="mention-row">' + group.members.map(function(h){
      var m = memberOf(view, h);
      return '<button class="mention-chip" data-action="mention" data-handle="'+escapeHtml(m.handle)+'">@'+escapeHtml(m.handle)+'</button>';
    }).join('') + '</div>';
  }
  var hasDraft = plainOf(draft).length > 0;
  var err = '';
  if(state.failed === chatKey){
    err = '<div class="send-error">'+svg('alert',14)+'<span>'+t('发送失败，草稿已保留','Send failed. Draft saved.')+'</span></div>';
  }
  return '<div class="composer-area">' + mentionRow + err +
    '<div class="composer-row">' +
      '<button class="composer-side" data-action="composer-plus" aria-label="'+t('更多','More')+'">'+svg('plus',20)+'</button>' +
      '<div class="composer-box">' +
        '<div class="composer-input" contenteditable="'+(view.interactive?'true':'false')+'" data-placeholder="'+t('发消息…','Message…')+'" aria-label="'+t('消息输入框','Message input')+'">'+draft+'</div>' +
        '<button class="send-btn'+(hasDraft?'':' is-disabled')+'" data-action="send"'+(hasDraft?'':' disabled')+' aria-label="'+t('发送','Send')+'">'+svg('arrow-up',17)+'</button>' +
      '</div>' +
    '</div></div>';
}
function chatBannerHTML(variant){
  if(variant === 'offline'){
    return '<div class="banner banner-warning"><span class="dot" style="background:var(--warning)"></span>' +
      '<span class="banner-text">'+(state.pageError>0?t('消息加载失败，正在重试','Retrying messages')+' ('+state.pageError+')':t('连接中断，正在重连…','Disconnected. Reconnecting…'))+'</span>' +
      '<button class="banner-action" data-action="retry-connect">'+t('重试','Retry')+'</button></div>';
  }
  if(variant === 'unauthorized'){
    return '<div class="banner banner-danger">'+svg('alert',14)+
      '<span class="banner-text">'+t('会话已失效，需要重新扫码配对','Session expired. Pair again.')+'</span>' +
      '<button class="banner-action" data-nav="connect">'+t('重新配对','Pair again')+'</button></div>';
  }
  return '';
}

/* ========== Group screen (messages + topics) ========== */
function topicsBodyHTML(view, group){
  var list = view.topics[group.id] || [];
  var cards = list.map(function(item){
    var unread = item.unread ? '<span class="unread-badge">•</span>' : '';
    var rightBadge = unread || verifyBadgeHTML(item.verify);
    return '<div class="topic-card" data-nav="topic-chat" data-topic="'+escapeHtml(item.id)+'" data-group="'+escapeHtml(group.id)+'">' +
      '<div class="topic-ic">'+svg('hash',20,2)+'</div>' +
      '<div class="topic-main"><div class="topic-title">'+escapeHtml(item.title)+'</div>' +
      '<div class="topic-sub">'+escapeHtml(item.preview || t('群内话题 · 点击进入讨论','Group topic · Join discussion'))+'</div></div>' +
      '<div class="topic-meta"><span class="conv-time">'+escapeHtml(item.time||'')+'</span>'+rightBadge+'</div>' +
    '</div>';
  }).join('');
  return '<div class="topics-body">' +
    '<div class="topic-card new-topic" data-action="go-new-topic">' +
      '<div class="topic-ic plus">'+svg('plus',20,2)+'</div>' +
      '<div class="topic-main"><div class="topic-title">'+t('新建话题','New topic')+'</div><div class="topic-sub">'+t('发起一个新的群内讨论','Start a group discussion')+'</div></div>' +
      '<span class="chev">'+svg('chevron-right',17)+'</span>' +
    '</div>' +
    cards +
    (list.length ? '' : '<div class="empty-list"><strong>'+t('还没有话题','No topics yet')+'</strong>'+t('点击上方「新建话题」，发起群内第一个讨论。','Tap New topic above to start a discussion.')+'</div>') +
    '<div class="topic-foot">'+svg('lock',12)+'<span>'+t('仅显示当前群聊的话题','Only topics from this group are shown')+'</span></div>' +
  '</div>';
}
function groupInner(v, opts){
  opts = opts || {};
  var group = findGroup(v, v.groupId || '');
  var tab = opts.tab || v.groupTab || 'messages';
  var variant = v.variant || 'normal';
  var topicCount = (v.topics[group.id] || []).length;
  var hosts = Array.from(new Set(group.members.map(function(h){ return memberOf(v,h).host; }))).join(' / ');
  var seg = '<div class="seg-tabs">' +
    '<button class="seg-tab'+(tab==='messages'?' active':'')+'" data-action="group-tab" data-tab="messages">'+t('消息','Chats')+'</button>' +
    '<button class="seg-tab'+(tab==='topics'?' active':'')+'" data-action="group-tab" data-tab="topics">'+t('话题','Topic')+''+(topicCount?'<span class="seg-count">'+topicCount+'</span>':'')+'</button>' +
  '</div>';
  var nav = '<div class="nav-bar">' +
    '<button class="icon-btn" data-nav="home" aria-label="'+t('返回消息','Back to chats')+'">'+svg('chevron-left',21)+'</button>' +
    '<div class="nav-title"><div class="t">'+escapeHtml(group.name)+'</div>' +
      '<div class="s">'+group.members.length+' '+t('位成员 · ','members · ')+''+escapeHtml(hosts)+'</div></div>' +
    '<button class="icon-btn" data-action="open-group-info" aria-label="'+t('群信息','Group info')+'">'+svg('ellipsis',19)+'</button>' +
  '</div>';
  var body;
  if(tab === 'topics'){
    body = topicsBodyHTML(v, group);
  } else {
    var key = 'group:' + group.id;
    var draftHTML = (typeof v.draftHTML === 'string' && v.draftHTML) ? v.draftHTML : '';
    body = chatBannerHTML(variant) +
      '<div class="messages">'+messagesHTML(v, key, 'group')+'</div>' +
      composerHTML(v, key, {mode:'group', group:group, variant:variant, draftHTML:draftHTML});
  }
  return nav + seg + body;
}

/* ========== Topic chat screen ========== */
function topicChatInner(v){
  var info = findTopic(v, v.topicId || '');
  var group = info.group;
  var topic = info.topic;
  var variant = v.variant || 'normal';
  var key = 'topic:' + topic.id;
  var draftHTML = (typeof v.draftHTML === 'string' && v.draftHTML) ? v.draftHTML : '';
  var metaBar = (topic.done || topic.verify) ?
    '<div class="topic-meta-bar"><span class="done-text">'+escapeHtml(topic.done || t('群内独立话题','Group topic'))+'</span>'+verifyBadgeHTML(topic.verify)+'</div>' : '';
  var inner =
    '<div class="nav-bar">' +
      '<button class="icon-btn" data-nav="group-topics" data-group="'+escapeHtml(group.id)+'" aria-label="'+t('返回话题','Back to topics')+'">'+svg('chevron-left',21)+'</button>' +
      '<div class="nav-title"><div class="t">'+escapeHtml(topic.title)+'</div>' +
        '<div class="s">'+escapeHtml(group.name)+' · '+t('话题','Topic')+'</div></div>' +
      '<button class="icon-btn" data-action="open-group-info" aria-label="'+t('话题信息','Topic info')+'">'+svg('ellipsis',19)+'</button>' +
    '</div>' +
    metaBar +
    chatBannerHTML(variant) +
    '<div class="messages">'+messagesHTML(v, key, 'group')+'</div>' +
    composerHTML(v, key, {mode:'group', group:group, variant:variant, draftHTML:draftHTML});
  return inner;
}

/* ========== Private chat (DM) ========== */
function dmChatInner(v){
  var peer = memberOf(v, v.dmHandle || '');
  var key = 'dm:' + peer.key;
  var variant = v.variant || 'normal';
  var draftHTML = (typeof v.draftHTML === 'string' && v.draftHTML) ? v.draftHTML : '';
  var inner =
    '<div class="nav-bar">' +
      '<button class="icon-btn" data-nav="home" aria-label="'+t('返回消息','Back to chats')+'">'+svg('chevron-left',21)+'</button>' +
      '<div class="nav-title"><div class="t">'+escapeHtml(peer.name)+'</div>' +
        '<div class="s">'+escapeHtml(peer.host)+' · '+escapeHtml(peer.model)+'</div></div>' +
      '<button class="icon-btn" data-action="open-dm-info" aria-label="'+t('私聊信息','Chat info')+'">'+svg('ellipsis',19)+'</button>' +
    '</div>' +
    chatBannerHTML(variant) +
    '<div class="messages">'+messagesHTML(v, key, 'dm')+'</div>' +
    composerHTML(v, key, {mode:'dm', variant:variant, draftHTML:draftHTML});
  return inner;
}

/* ========== New topic form ========== */
function newTopicInner(v){
  var group = findGroup(v, v.newTopicGroup || '');
  var draft = v.newTopicDraft || '';
  var len = Array.from(draft).length;
  var empty = draft.trim().length === 0;
  var inner =
    '<div class="nav-bar">' +
      '<button class="nav-text" data-action="cancel-new-topic">'+t('取消','Cancel')+'</button>' +
      '<div class="nav-title"><div class="t">'+t('新建话题','New topic')+'</div></div>' +
      '<button class="nav-text primary" data-action="create-topic"'+(empty?' disabled':'')+'>'+t('创建','Create')+'</button>' +
    '</div>' +
    '<div class="new-topic-body">' +
      '<div class="group-context">' +
        avatarHTML(v, 'group', group.id, 'sm') +
        '<div><div class="g-name">'+escapeHtml(group.name)+'</div>' +
        '<div class="g-sub">'+t('发布到当前群聊 · 所有成员可见','Visible to everyone in this group')+'</div></div>' +
      '</div>' +
      '<div class="input-card">' +
        '<textarea id="topic-input" maxlength="200" placeholder="'+t('输入话题标题，例如：接口评审','Topic title, e.g. API review')+'"'+(v.interactive?'':' readonly')+'>'+escapeHtml(draft)+'</textarea>' +
        '<div class="input-foot"><span>'+t('话题标题','Topic title')+'</span><span class="char-count">'+len+' / 200</span></div>' +
      '</div>' +
      '<p class="form-help">'+t('创建后会自动进入该话题，你可以直接发送第一条消息。最多 200 个字。','Up to 200 characters. The topic opens as soon as you create it.')+'</p>' +
    '</div>';
  return inner;
}


function overlayHTML(type, v){
  if(type === 'groups'){
    const rows=v.groups.map(g=>'<button class="sheet-action" data-action="pick-group" data-group="'+escapeHtml(g.id)+'">'+avatarHTML(v,'group',g.id,'sm')+escapeHtml(g.name)+'</button>').join('');
    return '<div class="overlay"><div class="scrim" data-action="close-overlay"></div><div class="sheet"><div class="sheet-grab"></div><div class="sheet-title">'+t('选择群聊','Select group')+'</div><div class="sheet-list">'+rows+'</div></div></div>';
  }
  if(type === 'menu'){
    return '<div class="overlay"><div class="scrim" data-action="close-overlay"></div>' +
      '<div class="sheet">' +
        '<div class="sheet-grab"></div>' +
        '<div class="sheet-head"><div class="sheet-title">'+t('新建','New')+'</div><div class="sheet-sub">'+t('发起单聊、创建话题或刷新会话','Start a chat, create a topic or refresh')+'</div></div>' +
        '<div style="height:4px"></div>' +
        '<button class="sheet-action" data-action="open-dm-picker">'+svg('message',18)+'<span>'+t('发起私聊','Start chat')+'</span></button>' +
        '<button class="sheet-action" data-action="go-new-topic">'+svg('hash',18)+'<span>'+t('新建话题','New topic')+'</span></button>' +
        '<div class="sheet-divider"></div>' +
        '<button class="sheet-action" data-action="refresh">'+svg('refresh',18)+'<span>'+t('刷新列表','Refresh chats')+'</span></button>' +
        '<button class="sheet-cancel" data-action="close-overlay">'+t('取消','Cancel')+'</button>' +
      '</div></div>';
  }
  if(type === 'dm-picker'){
    var rows = v.memberList.map(function(m){
      var key = m.key;
      return '<button class="sheet-member" data-nav="dm-chat" data-member="'+escapeHtml(key)+'">' +
        avatarHTML(v, 'dm', key, 'sheet-av') +
        '<div><div class="m-name">'+escapeHtml(m.name)+'</div><div class="m-sub">'+escapeHtml(m.host)+' · '+escapeHtml(m.model)+'</div></div>' +
        '<span class="m-go">'+svg('chevron-right',16)+'</span>' +
      '</button>';
    }).join('');
    return '<div class="overlay"><div class="scrim" data-action="close-overlay"></div>' +
      '<div class="sheet">' +
        '<div class="sheet-grab"></div>' +
        '<div class="sheet-head"><div class="sheet-title">'+t('发起私聊','Start chat')+'</div><div class="sheet-sub">'+t('选择一位成员开始单聊','Choose a member')+'</div></div>' +
        '<div class="sheet-list">'+rows+'</div>' +
        '<button class="sheet-cancel" data-action="close-overlay">'+t('取消','Cancel')+'</button>' +
      '</div></div>';
  }
  if(type === 'group-info'){
    var group = findGroup(v, v.groupId || '');
    var topics = v.topics[group.id] || [];
    var cells = group.members.map(function(h){
      var m = memberOf(v, h);
      return '<button class="member-cell" data-nav="dm-chat" data-member="'+escapeHtml(h)+'">' +
        avatarHTML(v, 'dm', h, 'sheet-av') +
        '<span class="mc-name">'+escapeHtml(m.name)+'</span>' +
      '</button>';
    }).join('');
    return '<div class="overlay"><div class="scrim" data-action="close-overlay"></div>' +
      '<div class="sheet">' +
        '<div class="sheet-grab"></div>' +
        '<div class="sheet-profile">' +
          avatarHTML(v, 'group', group.id, 'lg') +
          '<div class="p-name">'+escapeHtml(group.name)+'</div>' +
          '<div class="p-sub">'+group.members.length+' '+t('位成员 · ','members · ')+''+topics.length+' '+t('个话题','topics')+'</div>' +
        '</div>' +
        '<div class="member-grid">'+cells+'</div>' +
        '<div class="sheet-divider"></div>' +
        '<button class="sheet-action" data-action="go-group-topics">'+svg('hash',18)+'<span>'+t('群内话题','Group topics')+'</span><span class="row-chev">'+svg('chevron-right',16)+'</span></button>' +
        '<button class="sheet-action" data-action="go-new-topic">'+svg('plus',18)+'<span>'+t('新建话题','New topic')+'</span><span class="row-chev">'+svg('chevron-right',16)+'</span></button>' +
        '<button class="sheet-cancel" data-action="close-overlay">'+t('取消','Cancel')+'</button>' +
      '</div></div>';
  }
  if(type === 'dm-info'){
    var peer = memberOf(v, v.dmHandle || '');
    return '<div class="overlay"><div class="scrim" data-action="close-overlay"></div>' +
      '<div class="sheet">' +
        '<div class="sheet-grab"></div>' +
        '<div class="sheet-profile">' +
          avatarHTML(v, 'dm', v.dmHandle || '', 'lg') +
          '<div class="p-name">'+escapeHtml(peer.name)+'</div>' +
          '<div class="p-sub">'+escapeHtml(peer.host)+' · '+escapeHtml(peer.model)+'</div>' +
        '</div>' +
        '<div class="sheet-divider"></div>' +
        '<button class="sheet-action" data-nav="contacts">'+svg('contacts',18)+'<span>'+t('查看通讯录','View contacts')+'</span><span class="row-chev">'+svg('chevron-right',16)+'</span></button>' +
        '<button class="sheet-action" data-nav="me">'+svg('shield',18)+'<span>'+t('连接状态','Status')+'</span><span class="row-chev">'+svg('chevron-right',16)+'</span></button>' +
        '<button class="sheet-cancel" data-action="close-overlay">'+t('取消','Cancel')+'</button>' +
      '</div></div>';
  }
  if(type === 'confirm'){
    const title=state.repair?t('更换配对电脑？','Change computer?'):t('取消配对？','Unpair this phone?');
    const detail=state.unpairFailed?
      t('电脑未确认解除。可以重试，或仅清除此手机的连接，然后在电脑端取消配对。','The computer did not confirm. Retry or forget locally and remove this device on the computer.'):
      t('将撤销此手机的访问权限。其他设备不受影响，再次连接需要扫码。','This phone will lose access. Other devices stay paired. Scan again to reconnect.');
    return '<div class="dialog-wrap"><div class="scrim" data-action="close-overlay"></div>'+
      '<div class="dialog"><h3>'+title+'</h3><p>'+detail+'</p>'+
      (state.unpairFailed?'<button class="text-btn" data-action="forget">'+t('仅清除此手机','Forget locally')+'</button>':'')+
      '<div class="dialog-actions"><button data-action="close-overlay">'+t('取消','Cancel')+'</button>'+
      '<button class="danger" data-action="confirm-disconnect">'+(state.unpairing?t('处理中…','Working…'):state.unpairFailed?t('重试','Retry'):state.repair?t('解除并扫码','Unpair and scan'):t('取消配对','Unpair'))+'</button></div></div></div>';
  }
  return '';
}

/* ========== Screen dispatcher ========== */
function renderScreen(name, theme, view){
  var v = Object.assign({theme:theme}, view || {});
  var inner;
  switch(name){
    case 'connect': return connectInner(v);
    case 'scan': return scanInner(v);
    case 'pairing': return pairingInner(v);
    case 'denied': return deniedInner(v);
    case 'failed': return failedInner(v);
    case 'home': inner = homeInner(v); break;
    case 'contacts': inner = contactsInner(v); break;
    case 'me': inner = meInner(v); break;
    case 'group': inner = groupInner(v); break;
    case 'topic-chat': inner = topicChatInner(v); break;
    case 'dm-chat': inner = dmChatInner(v); break;
    case 'new-topic': inner = newTopicInner(v); break;
    default: return connectInner(v);
  }
  if(v.overlay) inner += overlayHTML(v.overlay, v);
  var cls = '';
  if(name === 'home' || name === 'contacts' || name === 'me') cls = 'page-screen';
  if(name === 'group' || name === 'topic-chat' || name === 'dm-chat') cls = 'chat-screen';
  if(name === 'new-topic') cls = 'form-screen';
  if(name === 'failed') cls = 'failed-screen';
  return wrapScreen(theme, name, inner, {static:v.static, cls:cls});
}
function currentView(){
  return {
    interactive:true, static:false, theme:state.theme,
    groups:state.groups, members:state.members, memberList:state.memberList,
    topics:state.topics, chats:state.chats, convs:state.convs, drafts:state.drafts, openTools:state.openTools,
    homeFilter:state.homeFilter, homeQuery:state.homeQuery, contactQuery:state.contactQuery,
    tab:state.tab, groupId:state.groupId, groupTab:state.groupTab,
    topicId:state.topicId, topicTitle:state.topicTitle, dmHandle:state.dmHandle,
    variant:state.variant, overlay:state.overlay,
    newTopicDraft:state.newTopicDraft, newTopicGroup:state.newTopicGroup,
    draftHTML:''
  };
}
function currentChatKey(){
  if(state.screen === 'topic-chat') return 'topic:' + state.topicId;
  if(state.screen === 'dm-chat') return 'dm:' + memberKeyOf(state, state.dmHandle);
  if(state.screen === 'group') return 'group:' + state.groupId;
  return '';
}
function syncDrafts(){
  if(!phoneEl) return;
  var input = phoneEl.querySelector('.composer-input[contenteditable="true"]');
  if(input){
    var key = currentChatKey();
    if(key) state.drafts[key] = input.innerText.trim() ? escapeHtml(input.innerText) : '';
  }
  var topicInput = phoneEl.querySelector('#topic-input');
  if(topicInput && state.screen === 'new-topic'){
    state.newTopicDraft = topicInput.value;
  }
  var search = phoneEl.querySelector('#home-search');
  if(search) state.homeQuery = search.value;
  var cSearch = phoneEl.querySelector('#contact-search');
  if(cSearch) state.contactQuery = cSearch.value;
}
function showToast(msg){
  var el = document.getElementById('toast');
  if(!el) return;
  el.textContent = msg;
  el.classList.add('show');
  clearTimeout(toastTimer);
  toastTimer = setTimeout(function(){ el.classList.remove('show'); }, 1900);
}
function insertMention(handle){
  if(!phoneEl) return;
  var input = phoneEl.querySelector('.composer-input[contenteditable="true"]');
  if(!input) return;
  var span = document.createElement('span');
  span.className = 'mention';
  span.textContent = '@' + handle;
  input.appendChild(span);
  input.appendChild(document.createTextNode('\u00a0'));
  input.focus();
  var range = document.createRange();
  range.selectNodeContents(input);
  range.collapse(false);
  var sel = window.getSelection();
  sel.removeAllRanges();
  sel.addRange(range);
  var key = currentChatKey();
  if(key) state.drafts[key] = escapeHtml(input.innerText);
  updateSendState(input);
}
function updateSendState(input){
  if(!input) return;
  var btn = input.closest('.composer-box').querySelector('.send-btn');
  if(!btn) return;
  var empty = state.sending.has(currentChatKey()) || input.innerText.trim() === '';
  btn.disabled = empty;
  btn.classList.toggle('is-disabled', empty);
}
