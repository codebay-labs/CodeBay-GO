'use strict';
const phoneEl = document.getElementById('app');
const pending = new Map();
let themeMode=Native.themeMode();
let serial = 0, toastTimer, state;
const t = (zh,en) => navigator.language.toLowerCase().startsWith('zh') ? zh : en;
const dict = () => Object.create(null);
const identity = (a,b) => JSON.stringify([a,b]);

function reset() {
  Native.control('stop');
  pending.clear();
  clearMarkdown();
  state = {
    screen:'connect', overlay:'', theme:Native.dark()?'dark':'light', variant:'normal',
    homeFilter:'all', homeQuery:'', contactQuery:'', groupTab:'messages',
    groups:[], members:dict(), memberList:[], topics:dict(), convs:[], routes:dict(),
    chats:dict(), pages:dict(), drafts:dict(), openTools:dict(), sending:new Set(),
    newTopicDraft:'', active:false, seen:dict(), positions:dict(), previews:dict()
  };
}
function call(action,args={}) {
  return new Promise((resolve,reject)=>{
    pending.set(++serial,{resolve,reject});
    Native.call(serial,action,JSON.stringify(args));
  });
}
function receive(id,status,result) {
  const task=pending.get(id);
  if(!task) return;
  pending.delete(id);
  if(status===401){
    if(showingMessages()){
      Native.control('stop');
      pending.clear();
      state.active=false;
      state.variant='unauthorized';
      state.overlay='';
      render();
    }else{
      reset();
      render();
      showToast(t('会话已失效，请重新扫码','Session expired. Please scan again.'));
    }
    return;
  }
  if(status) task.reject(status);
  else task.resolve(result);
}
function applyTheme(){
  state.theme=themeMode==='system'?(Native.dark()?'dark':'light'):themeMode;
  const node=phoneEl.firstElementChild;
  if(node){
    node.classList.toggle('theme-dark',state.theme==='dark');
    node.classList.toggle('theme-light',state.theme==='light');
  }
  Native.bars(state.theme==='dark'||['scan','denied'].includes(state.screen));
}
function openScreen(name){
  if(name==='connect'||name==='scan') reset();
  else syncDrafts();
  state.screen=name;
  state.overlay='';
  render();
  if(name==='scan') Native.control('scan');
  if(showingMessages()) loadMessages();
}
function connected(computer='Tailscale'){
  state.computer=computer;
  state.active=true;
  openScreen('home');
  refresh();
}
function showingMessages(){
  return currentChatKey() && (state.screen!=='group'||state.groupTab==='messages');
}
function render(){
  const old=phoneEl.querySelector('.messages,.conv-list,.page-scroll,.topics-body');
  if(old&&state.active) state.positions[phoneEl.dataset.page]=old.scrollTop;
  const page=JSON.stringify([state.screen,currentChatKey(),state.screen==='group'?state.groupTab:state.homeFilter]);
  const same=phoneEl.dataset.page===page;
  phoneEl.dataset.page=page;
  phoneEl.innerHTML=renderScreen(state.screen,state.theme,currentView());
  applyTheme();
  const list=phoneEl.querySelector('.messages,.conv-list,.page-scroll,.topics-body');
  if(list) list.scrollTop=state.positions[page]??(showingMessages()?list.scrollHeight:0);
  if(state.variant==='offline'&&!showingMessages()){
    phoneEl.firstElementChild.insertAdjacentHTML('afterbegin',chatBannerHTML('offline'));
    phoneEl.querySelectorAll('.host-chip,.profile-status,.info-val .dot').forEach(n=>{
      const label=n.matches('.dot')?n.parentElement:n;
      label.textContent=label.matches('.profile-status')?t('已配对 · 暂时离线，正在重连','Paired · Reconnecting'):t('离线','Offline');
    });
  }
  if(showingMessages()) drawMessages(!same&&state.positions[page]===undefined);
}
function drawMessages(bottom=false,older=false){
  const box=phoneEl.querySelector('.messages');
  if(!box) return;
  const key=currentChatKey(), page=state.pages[key];
  const top=box.scrollTop, height=box.scrollHeight;
  const follow=height-top-box.clientHeight<48;
  const more=page && page.more ? '<button class="more" data-action="older">'+t('加载更早消息','Load earlier messages')+'</button>' : '';
  const html=more+messagesHTML(currentView(),key,state.screen==='dm-chat'?'dm':'group');
  if(box._last===html) return;
  box._last=html;
  box.innerHTML=html;
  box.scrollTop=older ? top+box.scrollHeight-height : bottom||follow ? box.scrollHeight : top;
}
function registerMember(m,group){
  const key=m.id?identity(group.id,m.id):identity(m.handle,m.remote||'');
  if(!state.members[key]){
    state.members[key]={key,profile:m.profile_id,group:group.id,id:m.id,avatar:m.avatar,agent:m.agent_kind,name:m.name||m.handle,handle:m.handle,host:m.remote||t('本机','Local'),
      model:m.model||m.agent_kind||'Agent',color:'c'+(1+state.memberList.length%5)};

  }
  return state.members[key];
}
function topicOf(group,item){
  return {id:identity(group.id,item.id),title:item.title,raw:item.id,done:item.done_means,
    parent:item.parent_msg_id,verify:item.verify_state==='running'?'run':item.verify_state==='error'?'fail':item.verify_state};
}
function indexChannels(rows){
  state.members=dict();
  state.memberList=[];
  state.groups=[];
  state.convs=[];
  state.routes=dict();
  state.topics=dict();
  for(const [group,topics] of rows){
    const members=(group.members||[]).map(m=>registerMember(m,group));
    const dm=group.kind==='dm';
    if(dm&&!members.length) continue;
    const main=topics.find(x=>x.is_main)||(dm?topics[0]:null);
    const type=dm?'dm':'group', ref=dm?members[0].key:group.id;
    if(dm) members[0].dm=group.id;
    else state.groups.push({id:group.id,avatar:group.avatar,name:group.name,members:members.map(x=>x.key)});
    if(main) state.routes[type+':'+ref]={group_id:group.id,topic_id:main.id};
    state.convs.push({type,ref,pinned:group.pinned,title:dm?members[0].name:group.name,
      preview:dm?members[0].model:members.map(x=>x.name).join('、'),host:members.map(x=>x.host).join(' ')});
    if(dm) continue;
    state.topics[group.id]=topics.filter(x=>!x.is_main).map(x=>topicOf(group,x));
    for(const topic of state.topics[group.id]){
      state.routes['topic:'+topic.id]={group_id:group.id,topic_id:topic.raw};
      state.convs.push({...topic,type:'topic',ref:topic.id,groupId:group.id,preview:group.name});
    }
  }
  for(const c of state.convs) updatePreview(c.type+':'+c.ref);
  state.convs.sort((a,b)=>(b.timestamp||0)-(a.timestamp||0));
  rebuildDirectory();
}
function rebuildDirectory(){
  // Group aliases are for mentions. Only the directory shares a profile identity.
  const entries=new Map();
  for(const m of Object.values(state.members)){
    if(!m.group) continue;
    const id=m.profile?'profile:'+m.profile:JSON.stringify([m.name.trim().toLowerCase(),m.host,m.agent,m.model,m.avatar]);
    const entry=entries.get(id)||{member:m,aliases:new Set()};
    entry.aliases.add(m.handle);
    if(m.dm) entry.member=m;
    entries.set(id,entry);
  }
  state.memberList=Array.from(entries.values(),e=>({...e.member,aliases:Array.from(e.aliases).join(' ')}));
}
async function refresh(){
  if(state.refreshing||!state.active) return;
  const initialPage=phoneEl.dataset.page;
  const owner=state;
  owner.refreshing=true;
  try{
    const rows=[];
    try{
      const data=await call('inbox');
      for(const g of data.groups) rows.push([g,data.topics[g.id]||[]]);
      owner.previews=Object.assign(dict(),data.previews);
      owner.selfAvatar=data.self_avatar;
    }catch(status){
      // Older desktops only expose the separate groups and topics endpoints.
      if(status!==404) throw status;
      const {groups}=await call('groups');
      for(let i=0;i<(groups||[]).length;i+=3){
        rows.push(...await Promise.all(groups.slice(i,i+3).map(async g=>
          [g,(await call('topics',{group_id:g.id})).topics||[]])));
      }
    }
    if(owner!==state||state.creating||state.opening||initialPage!==phoneEl.dataset.page) return;
    if(document.activeElement.matches('input,textarea,[contenteditable=true]')&&state.variant==='normal') return;
    syncDrafts();
    indexChannels(rows);
    if((currentChatKey()&&!state.routes[currentChatKey()]&&!(state.screen==='group'&&state.topics[state.groupId]))||state.screen==='new-topic'&&!state.topics[state.newTopicGroup]){
      state.screen='home';
      state.overlay='';
    }
    state.retryAt=state.delay=0;
    state.pageError=0;
    state.variant='normal';
    render();
    if(showingMessages()) loadMessages();
  }catch(e){
    if(owner===state&&initialPage===phoneEl.dataset.page){backoff();syncDrafts();state.variant='offline';render();}
  }finally{owner.refreshing=false;}
}
function stamp(ms){
  if(!ms) return '';
  const d=new Date(ms);
  return d.toDateString()===new Date().toDateString()?d.toTimeString().slice(0,5):(d.getMonth()+1)+'/'+d.getDate();
}
function updatePreview(key){
  const route=state.routes[key];
  if(!route) return;
  const latest=state.previews[route.topic_id];
  const page=state.pages[key];
  const cached=page?.list[page.list.length-1];
  const m=cached&&(!latest||cached.id>=latest.id)?cached:latest;
  const conv=state.convs.find(c=>c.type+':'+c.ref===key);
  if(!conv) return;
  if(!(key in state.seen)) state.seen[key]=m?.id||0;
  if(!m) return;
  if(key===currentChatKey()&&showingMessages()&&!document.hidden) state.seen[key]=m.id;
  conv.unread=m.id>state.seen[key]?1:0;
  conv.preview=m.text;
  conv.timestamp=m.created_at;
  conv.time=stamp(m.created_at);
  if(conv.type==='topic') Object.assign(findTopicInState(conv.ref).topic,{preview:m.text,time:conv.time,unread:conv.unread});
}
function displayMessages(key,route,page){
  const list=[];
  let last=0;
  for(const m of page.list){
    if(m.created_at-last>300000) list.push({kind:'time',text:stamp(m.created_at)});
    last=m.created_at;
    const member=state.members[identity(route.group_id,m.sender_id)]||
      Object.values(state.members).find(x=>x.group===route.group_id&&(x.name===m.sender||x.handle===m.sender));
    const sender=member?.key||identity(m.sender,m.sender_remote||'');
    if(!state.members[sender]) state.members[sender]={name:m.sender,host:m.sender_remote||'',color:'c1'};
    const topic=key.startsWith('group:')&&(state.topics[route.group_id]||[]).find(x=>x.parent===m.id);
    list.push({id:m.id,kind:m.kind==='user'?'me':m.kind==='system'?'time':'other',
      sender,text:m.text,status:m.status,thread:topic&&{topicId:topic.id,title:topic.title},
      tools:m.tool_names&&m.tool_names.length?{summary:t('工具调用','Tools')+' · '+m.tool_names.length,lines:m.tool_names}:null});
  }
  state.chats[key]=list;
  updatePreview(key);
}
// Keep partial batches private until all fragments of the page have arrived.
async function fetchPage(key,args){
  const owner=state;
  let before=args.before, more=false;
  const rows=[];
  do{
    const batch=await call('messages',{...args,before});
    const items=batch.messages||[];
    if(owner!==state||currentChatKey()!==key) return null;
    if(!items.length){
      if(batch.split||batch.next_part) throw Error('Empty batch');
      more=false;
      break;
    }
    if(before&&items.some(m=>m.id>=before)) throw Error('Invalid page cursor');
    if(batch.next_part){
      if(items.length!==1) throw Error('Invalid fragment');
      const row=items[0], chunks=[row.text];
      let next=batch.next_part;
      const visited=new Set();
      while(next){
        if(visited.has(next)) throw Error('Repeated continuation');
        visited.add(next);
        const part=await call('messages',{group_id:args.group_id,topic_id:args.topic_id,part:next});
        if(owner!==state||currentChatKey()!==key) return null;
        if(part.id!==row.id||!part.text) throw Error('Message changed');
        chunks.push(part.text);
        next=part.next_part;
      }
      row.text=chunks.join('');
    }
    rows.unshift(...items);
    before=items[0].id;
    more=batch.has_more;
    if(!batch.split||!more) break;
  }while(rows.length<50);
  if(rows.length>50){rows.splice(0,rows.length-50);more=true;}
  return {messages:rows,has_more:more};
}
async function loadMessages(older=false,force=false){
  const key=currentChatKey(),route=state.routes[key];
  if(!state.active||!route||!showingMessages()) return;
  const page=state.pages[key]||(state.pages[key]={list:[]});
  if(page.busy){if(force) page.again=true;return;}
  page.busy=true;
  try{
    const args={...route};
    if(older&&page.list.length) args.before=page.list[0].id;
    let data=await fetchPage(key,args);
    if(!data) return;
    if(page!==state.pages[key]) return;
    const incoming=data.messages||[];
    // Fill a gap after suspension before publishing any new rows.
    const boundary=page.list[page.list.length-1]?.id;
    if(!older&&boundary&&incoming.length){
      let cursor=Math.min(...incoming.map(m=>m.id));
      while(data.has_more&&cursor>boundary){
        if(key!==currentChatKey()||document.hidden||state.pages[key]!==page) return;
        data=await fetchPage(key,{...route,before:cursor});
        if(!data) return;
        const batch=data.messages||[];
        if(!batch.length) break;
        const next=Math.min(...batch.map(m=>m.id));
        if(next>=cursor) throw Error('Invalid pagination cursor');
        incoming.push(...batch);
        cursor=next;
      }
    }
    // Drop deleted or archived entries in the refreshed range.
    const floor=incoming.reduce((n,m)=>Math.min(m.id,n),Infinity);
    const keep=older?page.list:data.has_more?page.list.filter(m=>m.id<floor):[];
    const merged=new Map(keep.map(m=>[m.id,m]));
    for(const m of incoming) merged.set(m.id,m);
    if(older||!keep.length) page.more=data.has_more&&incoming.length>0;
    page.list=Array.from(merged.values()).sort((a,b)=>a.id-b.id);
    displayMessages(key,route,page);
    if(key===currentChatKey()){
      state.retryAt=state.delay=0;
      if(state.variant==='offline'){syncDrafts();state.pageError=0;state.variant='normal';render();}
      drawMessages(force,older);
    }
  }catch(e){
    if(key===currentChatKey()){state.pageError=Number.isInteger(e)?e:0;backoff();}
    if(key===currentChatKey()&&state.variant!=='offline'){
      syncDrafts();state.variant='offline';render();
    }
  }finally{
    page.busy=false;
    if(page.again&&key===currentChatKey()){page.again=false;loadMessages(false,true);}
  }
}

async function sendMessage(){
  const input=phoneEl.querySelector('.composer-input');
  const key=currentChatKey(), route=state.routes[key];
  if(!state.active||!input||!route||state.sending.has(key)) return;
  const text=input.innerText.trim().replace(/\u00a0/g,' ');
  if(!text) return;
  if(Array.from(text).length>16000||new TextEncoder().encode(text).length>16384) return showToast(t('消息过长，请分段发送','Message too long. Split it into parts.'));
  syncDrafts();
  const draft=state.drafts[key];
  state.sending.add(key);
  updateSendState(input);
  try{
    const result=await call('send',{...route,text});
    if(!result.ok) throw Error();
    if(state.drafts[key]===draft){
      delete state.drafts[key];
      if(key===currentChatKey()){
        const field=phoneEl.querySelector('.composer-input');
        if(field){field.textContent='';updateSendState(field);}
      }
    }
    if(state.failed===key) state.failed='';
    if(currentChatKey()===key){
      phoneEl.querySelector('.send-error')?.remove();
      loadMessages(false,true);
    }
  }catch(e){
    state.failed=key;
    if(key===currentChatKey()){syncDrafts();render();}
    showToast(t('发送未确认，草稿已保留','Send unconfirmed. Draft kept.'));
  }finally{
    state.sending.delete(key);
    if(currentChatKey()===key) updateSendState(phoneEl.querySelector('.composer-input'));
  }
}
function newTopic(id){
  if(!id) return showToast(t('请先在电脑创建群聊','Create a group on your computer first'));
  state.newTopicGroup=id;
  state.newTopicDraft='';
  openScreen('new-topic');
  phoneEl.querySelector('#topic-input').focus();
}
async function createTopic(){
  syncDrafts();
  const title=state.newTopicDraft.trim(),id=state.newTopicGroup;
  if(!title||state.creating) return;
  if(new TextEncoder().encode(title).length>512) return showToast(t('标题过长，请缩短后重试','Shorten the title and retry'));
  state.creating=true;
  try{
    const item=await call('create',{group_id:id,title});
    if(!item.id) throw Error();
    const group=findGroup(state,id);
    const topic=topicOf(group,item);
    state.topics[id].unshift(topic);
    state.convs.unshift({...topic,type:'topic',ref:topic.id,groupId:id,preview:group.name});
    state.routes['topic:'+topic.id]={group_id:id,topic_id:item.id};
    if(state.screen==='new-topic'&&state.newTopicGroup===id) navigate('topic-chat',{topic:topic.id});
  }catch(e){showToast(t('创建未确认，请刷新话题列表','Creation unconfirmed. Refresh topics.'));}
  finally{state.creating=false;}
}
async function openDM(key){
  const member=state.members[key];
  if(!member?.id) return showToast(t('请更新电脑端后再试','Update the desktop app first'));
  if(state.opening) return;
  state.opening=true;
  const page=state.screen, origin=state.overlay;
  try{
    const {id}=await call('dm',{group_id:member.group,member_id:member.id});
    const {groups}=await call('groups');
    const group=groups.find(g=>g.id===id&&g.kind==='dm');
    const {topics}=await call('topics',{group_id:id});
    const topic=topics.find(x=>x.is_main)||topics[0];
    const peer=registerMember(group.members[0],group);
    peer.dm=id;
    rebuildDirectory();
    state.routes['dm:'+peer.key]={group_id:id,topic_id:topic.id};
    if(!state.convs.some(c=>c.type==='dm'&&c.ref===peer.key)){
      state.convs.unshift({type:'dm',ref:peer.key,title:peer.name,host:peer.host,preview:peer.model});
    }
    if(state.screen===page&&state.overlay===origin) navigate('dm-chat',{member:peer.key});
  }catch(e){
    showToast(t('无法开启私聊，请检查成员和连接','Cannot open chat. Check member and connection.'));
  }finally{state.opening=false;}
}
function navigate(target,data={}){
  syncDrafts();
  if(target==='group'||target==='group-topics'){
    state.groupId=data.group||state.groupId;
    state.groupTab=target==='group-topics'||!state.routes['group:'+state.groupId]?'topics':'messages';
    target='group';
  }else if(target==='topic-chat'){
    state.topicId=data.topic;
    state.groupId=findTopicInState(data.topic).group.id;
  }else if(target==='dm-chat'){
    if(!state.routes['dm:'+data.member]) return openDM(data.member);
    state.dmHandle=data.member;
  }
  if(target==='scan'||target==='connect') return openScreen(target);
  state.screen=target;
  state.overlay='';
  render();
  if(showingMessages()) loadMessages();

}
async function unpair(){
  const owner=state;
  owner.unpairing=true;
  render();
  try{
    const result=await call('unpair');
    if(!result.ok) throw Error('Unconfirmed');
    if(owner!==state) return;
    Native.control('forget');
    openScreen(owner.repair?'scan':'connect');
    if(!owner.repair) showToast(t('已取消配对','Unpaired'));
  }catch{
    if(owner!==state) return;
    owner.unpairing=false;
    owner.unpairFailed=true;
    render();
  }
}
function goBack(){
  if(state.unpairing) return true;
  syncDrafts();
  if(state.overlay){state.overlay='';render();}
  else if(state.screen==='connect'||state.screen==='home') return false;
  else if(!state.active) openScreen('connect');
  else if(state.screen==='topic-chat'||state.screen==='new-topic') navigate('group-topics',{group:state.screen==='new-topic'?state.newTopicGroup:state.groupId});
  else openScreen('home');
  return true;
}
function sheet(type){
  syncDrafts();
  state.overlay=type;
  render();
}
phoneEl.addEventListener('click',event=>{
  const el=event.target.closest('[data-nav],[data-action]');
  if(!el||state.unpairing) return;
  const d=el.dataset;
  if(state.variant==='unauthorized') return openScreen('connect');
  if(d.action==='theme'){
    themeMode=d.mode;
    Native.setThemeMode(themeMode);
    applyTheme();
    phoneEl.querySelectorAll('[data-mode]').forEach(button=>{
      button.setAttribute('aria-pressed',String(button.dataset.mode===themeMode));
    });
    return;
  }
  if(d.nav) return navigate(d.nav,d);
  switch(d.action){
    case 'cancel-scan': return openScreen('connect');
    case 'retry-scan': return openScreen('scan');
    case 'open-settings': return Native.control('settings');
    case 'open-menu': return sheet('menu');
    case 'close-overlay': return sheet('');
    case 'pair-again':
    case 'open-confirm':
      state.repair=d.action==='pair-again';
      state.unpairFailed=false;
      return sheet('confirm');
    case 'confirm-disconnect': return unpair();
    case 'forget':
      Native.control('forget');
      return openScreen('connect');
    case 'open-group-info': return sheet('group-info');
    case 'open-dm-info': return sheet('dm-info');
    case 'open-dm-picker':
      if(!state.memberList.length) return showToast(t('暂无成员','No members yet'));
      return sheet('dm-picker');
    case 'composer-plus': return sheet(state.screen==='dm-chat'?'dm-info':'group-info');
    case 'go-group-topics': return navigate('group-topics');
    case 'pick-group': return newTopic(d.group);
    case 'go-new-topic':
      if(state.screen!=='home') return newTopic(state.groupId);
      if(state.groups.length>1) return sheet('groups');
      return newTopic(state.groups[0]?.id);
    case 'cancel-new-topic': return goBack();
    case 'create-topic': return createTopic();
    case 'retry-connect': if(showingMessages()) return loadMessages(false,true);
    case 'refresh':
      if(state.overlay) sheet('');
      el.querySelector('svg')?.classList.add('spin-once');
      return refresh();
    case 'group-tab':
      if(d.tab==='messages'&&!state.routes[currentChatKey()]) return showToast(t('该群暂无主话题','No main topic in this group'));
      syncDrafts();
      state.groupTab=d.tab;
      render();
      if(showingMessages()) loadMessages();
      return;
    case 'filter': state.homeFilter=d.filter;return render();
    case 'mention': return insertMention(d.handle);
    case 'send': return sendMessage();
    case 'older': return loadMessages(true);
    case 'toggle-tool':
      state.openTools[d.toolKey]=!state.openTools[d.toolKey];
      return drawMessages();
  }
});
phoneEl.addEventListener('input',({target:field})=>{
  syncDrafts();
  if(field.id==='home-search') document.getElementById('conv-list').innerHTML=convRowsHTML(currentView(),field.value);
  if(field.id==='contact-search') document.getElementById('contact-lists').innerHTML=contactListsHTML(currentView(),field.value);
  if(field.id==='topic-input'){
    phoneEl.querySelector('.char-count').textContent=Array.from(field.value).length+' / 200';
    phoneEl.querySelector('[data-action="create-topic"]').disabled=!field.value.trim();
  }
  if(field.classList.contains('composer-input')){
    if(field.innerText==='\n') field.textContent='';
    updateSendState(field);
  }
});
phoneEl.addEventListener('paste',event=>{
  if(!event.target.closest('.composer-input')) return;
  event.preventDefault();
  document.execCommand('insertText',false,event.clipboardData.getData('text/plain'));
});
phoneEl.addEventListener('drop',event=>event.preventDefault());
phoneEl.addEventListener('keydown',event=>{
  if(event.isComposing||event.key!=='Enter'||event.shiftKey) return;
  if(event.target.classList.contains('composer-input')){event.preventDefault();sendMessage();}
  if(event.target.id==='topic-input'){event.preventDefault();createTopic();}
});
function backoff(){
  state.delay=Math.min(16000,(state.delay||1250)*2);
  state.retryAt=Date.now()+state.delay;
}
let ticks=0;
function poll(){
  if(!state.active||document.hidden||state.unpairing||state.creating||state.opening||Date.now()<state.retryAt) return;
  if(showingMessages()) loadMessages();
  else if((state.variant==='offline'||++ticks%6===0)&&!state.overlay&&state.screen!=='new-topic'&&!document.activeElement.matches('input,textarea')) refresh();
}
document.addEventListener('visibilitychange',()=>{ticks=0;state.retryAt=0;poll();});
setInterval(poll,2500);
reset();
render();
