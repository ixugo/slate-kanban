#!/usr/bin/env node
import fs from 'node:fs'
import path from 'node:path'
import { createHash, randomUUID } from 'node:crypto'

const args = process.argv.slice(2)
if (args[0] === 'debug') {
  console.log(JSON.stringify({models:[{slug:'fixture-model',visibility:'list'}]}))
  process.exit(0)
}
const root = process.env.SLATE_DESKTOP_E2E_ROOT
if (!root || !fs.existsSync(path.join(root,'.slate-browser-fixture'))) throw new Error('Missing owned E2E fixture root')
const event = value => console.log(JSON.stringify(value))
function scopedURL(tool) {
  const config=args.find(arg=>arg.startsWith('mcp_servers={slate={url=') && arg.includes(tool))
  if (!config) throw new Error('Missing per-turn scoped '+tool+' MCP server')
  const url=JSON.parse(config.split('url=')[1].split(',enabled_tools=')[0])
  if (new URL(url).hostname!=='127.0.0.1') throw new Error('Expected a loopback scoped fixture MCP server')
  return url
}
async function rpc(url, method, params) {
  const response=await fetch(url,{method:'POST',headers:{'Content-Type':'application/json','Accept':'application/json, text/event-stream'},body:JSON.stringify({jsonrpc:'2.0',id:1,method,params})})
  const data=await response.json()
  if (!response.ok || data.error || data.result?.isError) throw new Error('MCP fixture rejected: '+JSON.stringify(data))
  return data.result
}
async function scopedSubmit(tool, payload) {
  const url=scopedURL(tool)
  const listed=await rpc(url,'tools/list',{})
  if (!listed.tools.some(t=>t.name===tool)) throw new Error('Scoped fixture tool not listed: '+tool)
  return rpc(url,'tools/call',{name:tool,arguments:payload})
}
async function waitFor(name, cycles) {
  for (let i=0;i<cycles&&!fs.existsSync(path.join(root,name));i++) await new Promise(resolve=>setTimeout(resolve,50))
  if (!fs.existsSync(path.join(root,name))) throw new Error('Fixture signal not received: '+name)
}

// Codex interactive chats use native app-server JSON-RPC rather than exec.
// Keep the deterministic provider on the real stdio request/notification path.
if (args.includes('app-server')) {
  const { createInterface } = await import('node:readline')
  const rl=createInterface({input:process.stdin,crlfDelay:Infinity})
  const lines=rl[Symbol.asyncIterator]()
  async function receive(method) {
    const {value,done}=await lines.next()
    if (done) throw new Error('Fixture RPC EOF before '+method)
    const row=JSON.parse(value)
    if (method&&row.method!==method) throw new Error('Expected '+method+', got '+row.method)
    return row
  }
  const respond=(req,result)=>event({id:req.id,result})
  if (!args.includes('never') || !args.includes('sandbox_mode="read-only"')) throw new Error('Missing app-server read-only policy')
  respond(await receive('initialize'),{})
  await receive('initialized')
  const threadRequest=await receive()
  const resume=threadRequest.method==='thread/resume'
  const p=threadRequest.params
  if ((!resume&&threadRequest.method!=='thread/start')||p.sandbox!=='read-only'||p.approvalPolicy!=='never'||p.model!=='fixture-model') throw new Error('Unexpected fixture thread request')
  const id=resume?p.threadId:randomUUID()
  const dir=path.join(process.env.CODEX_HOME,'sessions')
  fs.mkdirSync(dir,{recursive:true})
  const history=path.join(dir,'rollout-'+id+'.jsonl')
  if (resume&&!fs.existsSync(history)) throw new Error('Native resume fixture history missing')
  respond(threadRequest,{thread:{id},sandbox:{type:'readOnly',networkAccess:false},approvalPolicy:'never',cwd:p.cwd})
  const turnRequest=await receive('turn/start')
  if (turnRequest.params.threadId!==id||turnRequest.params.approvalPolicy!=='never'||turnRequest.params.model!=='fixture-model') throw new Error('Unexpected fixture turn request')
  const turnId=randomUUID()
  respond(turnRequest,{turn:{id:turnId}})
  const notify=(method,params)=>event({method,params:{threadId:id,turnId,...params}})
  const complete=(status,error)=>notify('turn/completed',{turn:{id:turnId,status,...(error?{error}: {})}})
  const message=text=>notify('item/completed',{item:{id:randomUUID(),type:'agentMessage',phase:'final_answer',text}})
  const prompt=turnRequest.params.input.find(v=>v.type==='text')?.text
  if (typeof prompt!=='string') throw new Error('Missing fixture prompt')
  if (prompt.startsWith('Fixture steer')&&!prompt.includes('second guidance')) {
    message(prompt.includes('first guidance')?'First direction applied':'Waiting for direction')
    const request=await receive('turn/interrupt')
    if (request.params.threadId!==id||request.params.turnId!==turnId) throw new Error('Interrupted wrong fixture turn')
    respond(request,{})
    complete('interrupted')
    rl.close()
    process.exit(0)
  }
  if (prompt.startsWith('Fixture quick background')) {
    message('Background turn started')
    await waitFor('quick-continue',600)
  }
  if (prompt.startsWith('Fixture expired login')) {
    console.error('WARNING: unrelated warning')
    complete('failed',{message:'401 Unauthorized: expired credentials\n'})
    rl.close()
    process.exit(0)
  }
  if (prompt.startsWith('Fixture continue conversation')) {
    message('**正在读取项目文件**')
    const commandId=randomUUID()
    notify('item/completed',{item:{id:commandId,type:'commandExecution',aggregatedOutput:'`native stdout 中文`',exitCode:0}})
    await waitFor('stream-read',200)
  }
  const images=turnRequest.params.input.filter(v=>v.type==='localImage').map(v=>v.path)
  if (images.length) {
    const file=images[0]
    const hashes=images.map(image=>createHash('sha256').update(fs.readFileSync(image)).digest('hex'))
    const note=path.join(path.dirname(file),'attachment-2.txt')
    fs.writeFileSync(path.join(root,'attachment.json'),JSON.stringify({
      path:file,hashes,extensions:images.map(image=>path.extname(image)),
      valid:prompt.includes(note)&&!prompt.includes('private-file-test')&&fs.readFileSync(note,'utf8')==='private-file-test',
    }))
  }
  let reply='Fixture native chat answer'
  if (prompt.startsWith('Fixture steer')&&prompt.includes('first guidance')&&prompt.includes('second guidance')&&resume) reply='Both directions applied'
  if (args.some(arg=>arg.startsWith('mcp_servers={slate={url=')&&arg.includes('submit_task_batch'))) {
    if (!args.some(arg=>arg.includes('tools={submit_task_batch={approval_mode="approve"}}'))) throw new Error('Missing explicit scoped chat tool approval')
    const turn=/"turn":"([^"]+)"/.exec(prompt)?.[1]
    if (!turn) throw new Error('Missing task context')
    const tasks=prompt.startsWith('Fixture first card')?[{turn,title:'First guided task',description:'Verify onboarding',acceptance:['The task is queued'],risk:'low',evidence_type:'backend',after:[],existing_keys:[]}]:[]
    await scopedSubmit('submit_task_batch',{tasks})
    if (tasks.length) reply='First task'
  }
  const rows=[]
  if (!fs.existsSync(history)) rows.push({type:'session_meta',payload:{id,cwd:p.cwd}})
  rows.push({type:'response_item',payload:{type:'message',role:'user',content:[{type:'input_text',text:prompt}]}})
  if (prompt.startsWith('Fixture continue conversation')) rows.push({type:'response_item',payload:{type:'function_call_output',output:'`native stdout 中文`'}})
  rows.push({type:'response_item',payload:{type:'message',role:'assistant',content:[{type:'output_text',text:reply}]}})
  fs.appendFileSync(history,rows.map(r=>JSON.stringify(r)).join('\n')+'\n')
  message(reply)
  complete('completed')
  rl.close()
  process.exit(0)
}

const prompt = fs.readFileSync(0,'utf8')
if (prompt.startsWith('Slate preparation only.')) process.exit(0)
if (!args.includes('exec')) throw new Error('Expected formal Codex exec dispatch')
if (args.includes('--output-last-message')) throw new Error('Formal structured dispatch must not depend on a native output file')
const stage = "execution"
const id = args.includes('resume') ? args.at(-2) : randomUUID()
fs.appendFileSync(path.join(root,'calls.jsonl'),JSON.stringify({stage,id,effort:args.find(arg=>arg.startsWith('model_reasoning_effort=')),ephemeral:args.includes('--ephemeral')})+'\n')
event({type:'thread.started',thread_id:id})
event({type:'turn.started'})
if (prompt.includes('Fixture network outage') || (stage === 'execution' && prompt.includes('Fixture formal outage'))) {
  console.error('2026-12-08T03:04:19Z ERROR codex_models_manager::manager: failed to refresh available models: request timed out')
  console.error('2026-12-08T03:04:20Z ERROR codex_models_manager::manager: failed to refresh available models: request timed out')
  event({type:'error',message:'Reconnecting... (workspace routing discovery timed out)'})
  process.exit(1)
}
event({type:'item.completed',item:{id:'progress',type:'agent_message',text:'Fixture AI progress'}})
if (stage === 'execution' && prompt.includes('Fixture recovery report')) {
  event({type:'item.started',item:{id:'tool',type:'command_execution',command:'fixture running check'}})
  await waitFor('command-read',300)
  event({type:'item.updated',item:{id:'tool',type:'command_execution',aggregated_output:'检查中'}})
  await waitFor('output-read',300)
  event({type:'item.completed',item:{id:'tool',type:'command_execution',aggregated_output:'检查中…完成'}})
}
const receipt = {
  summary:'Fixture verified report',solution:'Validated fixture JSON schema',evidence:'Fixture check passed',risks:'',preview:'',screenshots:null,tests:null,
  result:{outcome:'reported',task_items:[{text:'Report',done:true}],replies:null,delivery_scope:{kind:'full',unverified:null,follow_up_of:null,regression_of:null,verifies:null},decision_replies:null,runtime_screenshot_deferral:null},
}
await scopedSubmit('submit_result',receipt)
// Only the scoped server stages the result. Native stdout is human-readable
// and cannot by itself cause the scheduler to commit the handoff.
event({type:'item.completed',item:{id:'receipt',type:'agent_message',text:receipt.summary}})
event({type:'turn.completed'})
