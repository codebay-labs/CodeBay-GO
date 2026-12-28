import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { register } from 'node:module'
import { pathToFileURL } from 'node:url'
import { initialize, load as loadHook, restoreGoogleBatch } from '../google_fold.mjs'

const ids = ['a', 'b', 'c', 'd']
const contents = [
  {role:'user', parts:[{text:'earlier'}]},
  {role:'model', parts:[{text:'before'}]},
  {role:'user', parts:[{text:'files'}]},
  {role:'model', parts:ids.map((id,i) => ({
    functionCall:{name:'read_file',id,args:{path:id}},
    ...i ? {} : {thoughtSignature:'fixture-signature'}
  }))},
  {role:'user', parts:ids.map(id => ({functionResponse:{name:'read_file',id,response:{output:id}}}))}
]
const fixture = contents.slice(3).flatMap((c,index) => c.parts.map((part,i) => ({
  id:index+':'+i, toolCallId:ids[i], contentType:index?'tool-result':'tool-call',
  rawGoogleParts:[part], wireIndex:index
})))
function checkHistory(batch) {
  const removed = [0,1,4,5].map(i=>batch[i].id)
  const kept = batch.filter(m=>!removed.includes(m.id))
  const blocks = [{active:true,effectiveMessageIds:removed}]
  assert.deepEqual(restoreGoogleBatch(batch, kept, blocks),batch)
  assert.equal(restoreGoogleBatch(batch,batch,blocks),batch)
  assert.equal(restoreGoogleBatch(batch,kept,[]),kept)
  assert.equal(restoreGoogleBatch(batch,kept,[{...blocks[0],active:false}]),kept)
  assert.deepEqual(restoreGoogleBatch(batch,[],blocks),[])
  const unsigned=structuredClone(batch)
  delete unsigned[0].rawGoogleParts[0].thoughtSignature
  assert.equal(restoreGoogleBatch(unsigned,kept,blocks),kept)
  const ambiguous=structuredClone(batch)
  ambiguous[4].toolCallId='unrelated'
  assert.equal(restoreGoogleBatch(ambiguous,kept,blocks),kept)
}
checkHistory(fixture)
if (!process.argv[2]) process.exit(0)

// Expose the actual kernel projection to this disposable test process only.
const dir=pathToFileURL(process.argv[2]+'/dist/chunks/')
const probe=`export async function load(url,ctx,next){
 const r=await next(url,ctx)
 if(url.endsWith('/bili-GMQIBOHH.js')) r.source=Buffer.from(r.source).toString()+'\\nexport {projectUnit,buildProjectionShared}'
 return r
}`
register('data:text/javascript;base64,'+Buffer.from(probe).toString('base64'))
const k=await import(new URL('bili-GMQIBOHH.js',dir))
const {googleToCore,coreToGoogle}=await import(new URL('bili-74GWUQYD.js',dir))
initialize(new URL('bili-GMQIBOHH.js',dir).href)
const adapterURL=new URL('bili-KKNVCWT4.js',dir)
const adapterSource=readFileSync(process.argv[2]+'/dist/chunks/bili-KKNVCWT4.js','utf8')
const loadedAdapter=await loadHook(adapterURL.href,{},async()=>({format:'module',source:adapterSource}))
assert.ok(loadedAdapter.source.includes('processedMessages=restoreGoogleBatch(msgs,processedMessages,turn.state.blocks);'))
assert.ok(loadedAdapter.source.includes("prepared.protocol==='google'?restoreGoogleBatch(prepared.originalMessages,outBase,turn.state.blocks):outBase"))
const model='gemini-pro-orchestrator-neon'
function fold(input, partial) {
  const messages=googleToCore({contents:input}).msgs
  const state=k.createInitialState()
  const refs=messages.map((m,i)=>{
    const ref='m'+String(87+i).padStart(5,'0')
    state.messageRefs.byRef[ref]=m.id
    state.messageRefs.byRaw[m.id]=ref
    return ref
  })
  const config={preserveRecentMessages:0,preserveRecentTokens:0,protectedTools:[],protectedFilePatterns:[],preservePatterns:[]}
  const result=k.projectUnit({
    messages,state,config,shared:k.buildProjectionShared(messages,state,config),
    startRef:refs[0],endRef:partial?'m00091':'m00097',preExistingCoverage:new Set(),
    protectedMessageIds:new Set(partial?['m00092','m00093','m00096','m00097']:[])
  })
  assert.equal(result.fatal,null)
  return coreToGoogle(messages.filter(m=>!result.effectiveMessageIds.has(m.id)),{model})
}
checkHistory(googleToCore({contents}).msgs.slice(3))
const unsigned=structuredClone(contents)
delete unsigned[3].parts[0].thoughtSignature
assert.equal(fold(unsigned,true)[0].parts.length,2)
assert.deepEqual(fold(contents,false),[])
if (process.argv[3]==='baseline') {
  const partial=fold(contents,true)
  assert.equal(partial[0].parts[0].functionCall.id,'c')
  assert.equal(partial[0].parts[0].thoughtSignature,undefined)
} else {
  assert.deepEqual(fold(contents,true),contents.slice(3))
}
