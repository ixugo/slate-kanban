#!/usr/bin/env node
import fs from 'node:fs'
import path from 'node:path'
import { createHash, randomUUID } from 'node:crypto'

const args = process.argv.slice(2)
if (args[0] === 'debug') {
  console.log(JSON.stringify({models:[{slug:'fixture-model',visibility:'list'}]}))
  process.exit(0)
}
const prompt = fs.readFileSync(0,'utf8')
const root = process.env.SLATE_DESKTOP_E2E_ROOT
const planning = prompt.startsWith('Slate advisory planning only.')
if (!planning && !args.includes('--output-last-message')) {
  const id=args.includes('resume') ? args.at(-2) : randomUUID()
  if (prompt.startsWith('Fixture steer') && !prompt.includes('second guidance')) {
    const text = prompt.includes('first guidance') ? 'First direction applied' : 'Waiting for direction'
    console.log(JSON.stringify({type:'item.completed', item:{type:'agent_message',text}}))
    await new Promise(resolve => setTimeout(resolve,30000))
    process.exit(1)
  }
  if (prompt.startsWith('Fixture quick background')) {
    console.log(JSON.stringify({type:'item.completed', item:{type:'agent_message',text:'Background turn started'}}))
    for (let i=0; i<600 && !fs.existsSync(path.join(root,'quick-continue')); i++) {
      await new Promise(resolve => setTimeout(resolve,50))
    }
    if (!fs.existsSync(path.join(root,'quick-continue'))) process.exit(1)
  }
  if (prompt.startsWith('Fixture expired login')) {
    console.error('WARNING: unrelated warning')
    console.log(JSON.stringify({type:'turn.failed',error:{message:'401 Unauthorized: expired credentials\n'}}))
    process.exit(1)
  }
  if (prompt.startsWith('Fixture continue conversation')) {
    console.log(JSON.stringify({type:'item.completed', item:{type:'agent_message',text:'**正在读取项目文件**'}}))
    console.log(JSON.stringify({type:'item.completed', item:{type:'command_execution',aggregated_output:'`native stdout 中文`'}}))
    for (let i=0; i<200 && !fs.existsSync(path.join(root,'stream-read')); i++) {
      await new Promise(resolve => setTimeout(resolve,50))
    }
    if (!fs.existsSync(path.join(root,'stream-read'))) process.exit(1)
  }
  if (args.includes('--image')) {
    const file = args[args.indexOf('--image') + 1]
    const images = args.flatMap((arg, i) => arg === '--image' ? [args[i+1]] : [])
    const hashes = images.map(image => createHash('sha256').update(fs.readFileSync(image)).digest('hex'))
    const note = path.join(path.dirname(file), 'attachment-2.txt')
    fs.writeFileSync(path.join(root, 'attachment.json'), JSON.stringify({
      path: file, hashes, extensions: images.map(image => path.extname(image)),
      valid: prompt.includes(note) && !prompt.includes('private-file-test') &&
        fs.readFileSync(note, 'utf8') === 'private-file-test',
    }))
  }
  const dir=path.join(process.env.CODEX_HOME,'sessions')
  fs.mkdirSync(dir,{recursive:true})
  const history=path.join(dir,'rollout-'+id+'.jsonl')
  let reply=prompt.includes('Based on our discussion, propose practical Slate task drafts')
    ? JSON.stringify([{title:'Fixture reviewed draft',description:'From local chat',acceptance:['Check result'],risk:'medium'}])
    : 'Fixture native chat answer'
  if (prompt.startsWith('Fixture steer') && prompt.includes('first guidance') && prompt.includes('second guidance') && args.includes('resume')) reply = 'Both directions applied'
  if (prompt.startsWith('Fixture first card')) {
    const turn = /"turn":"([^"]+)"/.exec(prompt)?.[1]
    if (!turn) throw new Error('Missing task context')
    reply = 'First task\n```slate-task\n'+JSON.stringify([{turn,title:'First guided task',description:'Verify onboarding',acceptance:['The task is queued'],risk:'low'}])+'\n```'
  }
  const rows=[]
  if(!fs.existsSync(history)) rows.push({type:'session_meta',payload:{id,cwd:process.cwd()}})
  rows.push({type:'response_item',payload:{type:'message',role:'user',content:[{type:'input_text',text:prompt}]}})
  if (prompt.startsWith('Fixture continue conversation')) {
    rows.push({type:'response_item',payload:{type:'function_call_output',output:'`native stdout 中文`'}})
  }
  rows.push({type:'response_item',payload:{type:'message',role:'assistant',content:[{type:'output_text',text:reply}]}})
  fs.appendFileSync(history,rows.map(r=>JSON.stringify(r)).join('\n')+'\n')
  console.log(JSON.stringify({type:'thread.started',thread_id:id}))
  console.log(JSON.stringify({type:'item.completed',item:{type:'agent_message',text:reply}}))
  process.exit(0)
}
const stage = planning ? 'plan' : prompt.includes('Outcome must be keywords.') ? 'keywords' : prompt.includes('Outcome must be related.') ? 'related' : 'execution'
const id = args.includes('resume') ? args.at(-2) : randomUUID()
fs.appendFileSync(path.join(root,'calls.jsonl'),JSON.stringify({stage,id,effort:args.find(arg=>arg.startsWith('model_reasoning_effort=')),ephemeral:args.includes('--ephemeral')})+'\n')
const event = value => console.log(JSON.stringify(value))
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
  const waitFor = async name => {
    for (let i=0; i<300 && !fs.existsSync(path.join(root,name)); i++) {
      await new Promise(resolve => setTimeout(resolve,50))
    }
    if (!fs.existsSync(path.join(root,name))) process.exit(1)
  }
  event({type:'item.started',item:{id:'tool',type:'command_execution',command:'fixture running check'}})
  await waitFor('command-read')
  event({type:'item.updated',item:{id:'tool',type:'command_execution',aggregated_output:'检查中'}})
  await waitFor('output-read')
  event({type:'item.completed',item:{id:'tool',type:'command_execution',aggregated_output:'检查中…完成'}})
}
if (planning) {
  const url = /url="([^"]+)"/.exec(args.find(a=>a.startsWith('mcp_servers=')) ?? '')?.[1]
  const card_id = Number(/card_id=(\d+)/.exec(prompt)?.[1])
  if (!url || !card_id || args.includes('--output-schema')) throw new Error('Invalid planning capability')
  const res = await fetch(url,{method:'POST',headers:{'Content-Type':'application/json',Accept:'application/json, text/event-stream'},
    body:JSON.stringify({jsonrpc:'2.0',id:1,method:'tools/call',params:{name:'comment_card',arguments:{card_id,body:'Fixture implementation plan'}}})})
  const data=await res.json()
  if (!data.result || data.result.isError) throw new Error('Failed to post plan')
  console.log('No structured receipt')
  process.exit(0)
}
const receipt = stage === 'keywords' ? {outcome:'keywords',summary:'[]',items:''}
  : stage === 'related' ? {outcome:'related',summary:'[]',items:''}
  : {outcome:'reported',summary:'<!-- slate-delivery:result -->\nFixture verified report\n<!-- slate-delivery:solution -->\nValidated fixture JSON schema\n<!-- slate-delivery:evidence -->\nFixture check passed\nSlate scope: {"kind":"full"}',items:'- [x] Report'}
event({type:'item.completed',item:{id:'receipt',type:'agent_message',text:JSON.stringify(receipt)}})
const target = args[args.indexOf('--output-last-message')+1]
fs.writeFileSync(target,JSON.stringify(receipt))
event({type:'turn.completed'})
