// Optional controlled Chromium/CDP integration. Temporary profile, local
// preview URL only, no real websites or account state.
import {spawn} from 'node:child_process';
import {readFile,mkdtemp,rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
const [browser, url, blockedOrigin] = process.argv.slice(2);
const dir=await mkdtemp(join(tmpdir(),'codebay-preview-test-'));
const proc=spawn(browser,['--headless=new','--no-first-run','--no-default-browser-check','--disable-background-networking','--disable-component-update','--disable-sync','--disable-extensions','--disable-breakpad','--disable-domain-reliability','--no-proxy-server','--remote-debugging-port=0','--user-data-dir='+dir,'about:blank'],{stdio:'ignore'});
const sleep=ms=>new Promise(r=>setTimeout(r,ms));
let ws,returnDone=false,lastResult=[];
try {
 let port;
 for(let i=0;i<80;i++){try{port=(await readFile(join(dir,'DevToolsActivePort'),'utf8')).split('\n')[0];break}catch{}await sleep(100)}
 if(!port)throw Error('Chromium debugger unavailable');
 const target=await (await fetch('http://127.0.0.1:'+port+'/json/new?'+encodeURIComponent(url),{method:'PUT'})).json();
 ws=new WebSocket(target.webSocketDebuggerUrl);
 await new Promise((resolve,reject)=>{ws.addEventListener('open',resolve,{once:true});ws.addEventListener('error',reject,{once:true})});
 let id=0;const pending=new Map(),contexts=new Map();
 const send=(method,params={},sessionId)=>new Promise((resolve,reject)=>{const k=++id;pending.set(k,{resolve,reject});ws.send(JSON.stringify({id:k,method,params,...(sessionId?{sessionId}:{})}))});
 ws.addEventListener('message',e=>{const d=JSON.parse(e.data),sid=d.sessionId||'';
 if(d.id){const p=pending.get(d.id);if(p){pending.delete(d.id);d.error?p.reject(Error(d.error.message)):p.resolve(d.result)}}
 else if(d.method==='Target.attachedToTarget'){if(d.params.targetInfo.type==='iframe'){send('Runtime.enable',{},d.params.sessionId).catch(()=>{});send('Target.setAutoAttach',{autoAttach:true,waitForDebuggerOnStart:false,flatten:true},d.params.sessionId).catch(()=>{})}}
 else if(d.method==='Runtime.executionContextCreated'){const cid=d.params.context.id;contexts.set(sid+':'+cid,{sessionId:sid,contextId:cid})}
 else if(d.method==='Runtime.executionContextsCleared'){for(const [k,v] of contexts){if(v.sessionId===sid)contexts.delete(k)}}
 else if(d.method==='Runtime.executionContextDestroyed'){contexts.delete(sid+':'+d.params.executionContextId)}
 });
 await send('Target.setAutoAttach',{autoAttach:true,waitForDebuggerOnStart:false,flatten:true});
 await send('Runtime.enable');
 const expression=`(()=>{let cookieBlocked=false;try{document.cookie}catch{cookieBlocked=true}return {module:document.body?.dataset.module,local:document.body?.dataset.local,blocked:document.body?.dataset.blocked,style:document.body?getComputedStyle(document.body).backgroundColor:'',cookieBlocked}})()`;
 for(let i=0;i<60;i++){
  for(const {contextId,sessionId} of contexts.values()){try{const d=await send('Runtime.evaluate',{expression,contextId,returnByValue:true},sessionId);const r=d.result?.value;lastResult.push(r);if(lastResult.length>6)lastResult.shift();if(r?.module==='yes'&&r?.local==='fixture'&&r?.blocked==='yes'&&r?.style==='rgb(18, 52, 86)'&&r.cookieBlocked){console.log('module, css, local fetch, opaque cookies, external-block verified');
 // A sandbox document can attempt its own frame navigation; the trusted
 // wrapper's frame-src must keep it within the preview origin.
 try{await send('Runtime.evaluate',{expression:'location.href='+JSON.stringify(blockedOrigin+'/navigate'),contextId},sessionId)}catch{}
 await sleep(500);process.exitCode=0;returnDone=true;break}}catch{}}
  if(returnDone)break;
  await sleep(100);
 }
 if(!returnDone)throw Error('preview script/style or sandbox assertion missing: '+JSON.stringify(lastResult));
} catch(e){console.error(e.message);process.exitCode=1}
finally {if(ws)ws.close();proc.kill('SIGTERM');await Promise.race([new Promise(r=>proc.once('exit',r)),sleep(1500)]);await rm(dir,{recursive:true,force:true}).catch(()=>{})}
