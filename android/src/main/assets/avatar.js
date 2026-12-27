// Desktop presets follow the order in channels_im.go.
const palette=['#3370FF','#E88B23','#00B386','#52C41A','#7B61FF','#E05252','#E04F8A'];
const groupColors=[0,1,2,4,5,3,6,'#1D5FD6',0,1,2,4,5,3,6,'#4E5969'];
const groupIcons=['feishu-group','feishu-group','feishu-group','feishu-group',
  'alert','code','sparkles','shield-check','feishu-group','cpu','workflow','git-branch',
  'wrench','list-checks','bell','terminal'];

function avatarHash(seed){
  let hash=2166136261;
  for(const b of new TextEncoder().encode(seed.trim())) hash=Math.imul(hash^b,16777619);
  return hash>>>0;
}
function groupLabel(name){
  const chars=Array.from(name.trim().replace(/^#?【?\[?/,'').replaceAll(' ',''));
  return escapeHtml(chars.slice(0,2).join('')||t('群','Group'))+
    (chars.length>2?'<br>'+escapeHtml(chars.slice(2,4).join('')):'');
}
function avatarHTML(view,type,ref,size='md',extra=''){
  const cls='av '+size+' '+extra;
  if(type==='topic') return '<div class="'+cls+' topic">'+svg('hash',22,2)+'</div>';
  const group=type==='group';
  const model=type==='self'?{avatar:state.selfAvatar||'portrait:14'}:group?findGroup(view,ref):memberOf(view,ref);
  const key=model.avatar||'';
  function circle(style,content,kind=''){
    return '<div class="'+cls+' desktop-avatar '+kind+'" style="'+style+'">'+content+'</div>';
  }
  if(/^photo:[A-Za-z0-9+/]+=*$/.test(key)){
    return circle('', '<img alt="" src="data:image/jpeg;base64,'+key.slice(6)+'">');
  }
  const portrait=/^portrait:([1-9]|1[0-6])$/.exec(key);
  if(portrait){
    // The desktop crops two pixels from each side of a 256px tile.
    const n=Number(portrait[1])-1;
    const pos=i=>(256*i+2)*100/(1024-252)+'%';
    return circle('background-position:'+pos(n%4)+' '+pos(n>>2),'','portrait');
  }
  if(!group){
    const name=model.name||model.handle||'?';
    const agent=model.agent||'';
    const color=palette[avatarHash(name+'|'+agent)%palette.length];
    const icon=agent.replace(/^custom:/,'').toLowerCase();
    const file=icon==='claude'?'claudecode':icon==='agy'?'antigravity':icon;
    return circle('background:'+color+'24;border:1.5px solid '+color+'6b;color:var(--text)',
      desktopIcons['agents/'+file]||escapeHtml(Array.from(name)[0].toUpperCase()));
  }
  const preset=/^group:([1-9]|1[0-6])$/.exec(key);
  const text=/^text:(ring|solid):([0-6])$/.exec(key);
  const hash=avatarHash(model.id+'|'+model.name);
  const index=preset?Number(preset[1])-1:-1;
  const label=!!text||(!preset&&hash%3===1&&Array.from(model.name.trim()).length>=2);
  const solid=text?text[1]==='solid':index>=8;
  const colorKey=preset?groupColors[index]:text?Number(text[2]):hash%palette.length;
  const accent=palette[colorKey]||colorKey;
  const style=solid?'background:'+accent+';color:white':
    'background-color:var(--surface);color:'+accent+';border:2px solid '+accent+
    (label?';background-image:linear-gradient('+accent+'1f,'+accent+'1f)':'');
  return circle(style,label?groupLabel(model.name):desktopIcons['uiicons/'+(groupIcons[index]||'feishu-group')],label?'group-label':'');
}
