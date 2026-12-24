// Windows 桌面闭环：主任务与复核断流重试 → 首次复核失败 → 修复中强杀 → 重启继续 → 第二轮通过。
import {spawn,spawnSync} from 'node:child_process';
import {mkdtemp,mkdir,writeFile,readFile,readdir,rm} from 'node:fs/promises';
import {createServer} from 'node:http';
import {tmpdir} from 'node:os';
import {join,resolve} from 'node:path';
import {setTimeout as sleep} from 'node:timers/promises';
import assert from 'node:assert/strict';
const dir=await mkdtemp(join(tmpdir(),'felix-loop-')),home=join(dir,'Felix'),store=join(home,'loop');
await mkdir(home);
let exe,plans=0,reviews=0,main=0,paused=false,passed=false;
let writerAttempts=0,reviewAttempts=0,commands=0;
function disconnect(res){
 res.writeHead(200,{'Content-Type':'text/event-stream'});
 res.end('data: {"choices":[{"delta":{"reasoning_content":"thinking"}}]}\n\n');
}
const api=createServer(async(req,res)=>{
 let body=''; for await(const b of req)body+=b;
 if(req.url==='/log'){console.log(body.slice(-400));passed=body.includes('全部通过')&&body.includes('第 2 轮');res.writeHead(204).end();return}
 if(!req.url.includes('chat/completions'))return res.writeHead(404).end();
 const payload=JSON.parse(body),msg=payload.messages.at(-1).content;
 // 验收请求的提示词是「系统提示词 + 空行 + 阶段数据 JSON」，只取最后一段解析。
 const data=msg.slice(msg.lastIndexOf('\n\n')+2);
 let content;
 if(payload.model==='judge'){
  if(payload.messages.at(-1).role==='tool'){
   assert.match(msg,/V1/);assert.match(msg,/loop-check-ok/);
   if(++reviewAttempts===1)return disconnect(res);
   reviews++;
   content=[{id:1,status:reviews===1?'FAIL':'PASS',detail:reviews===1?'fix-answer':'correct',source:'answer'},
    {id:2,status:'PASS',detail:'command verified',source:'V1'}];
  }else if(JSON.parse(data).phase==='plan'){
   plans++;content=['答复：回复 OK','实证：验证命令输出'];
  }else{
   const name=payload.tools.map(t=>t.function.name).find(n=>['pwsh','powershell','cmd','sh'].includes(n));
   assert.ok(name,'验收未获得命令工具');
   commands++;
   const tool_calls=[{index:0,id:'check',type:'function',function:{name,arguments:JSON.stringify({command:'echo loop-check-ok'})}}];
   res.writeHead(200,{'Content-Type':'text/event-stream'});
   return res.end(`data: ${JSON.stringify({choices:[{index:0,delta:{tool_calls},finish_reason:'tool_calls'}]})}\n\ndata: [DONE]\n\n`);
  }
  content=JSON.stringify(content);
 }else{
  assert.ok(!body.includes('loop-check-ok'),'验收过程串入主对话');
  if(++writerAttempts===1)return disconnect(res);
  main++; if(main===2){paused=body.includes('fix-answer');return}
  content=main===1?'wrong':'OK';
 }
 console.log(payload.model,content);
 res.writeHead(200,{'Content-Type':'text/event-stream'});
 res.end(`data: ${JSON.stringify({choices:[{index:0,delta:{content},finish_reason:'stop'}],usage:{prompt_tokens:12,completion_tokens:5}})}\n\ndata: [DONE]\n\n`);
});
await new Promise(r=>api.listen(0,'127.0.0.1',r));
const base=`http://127.0.0.1:${api.address().port}`;
function launch(resume){
 const js=`(async()=>{
 const wait=ms=>new Promise(r=>setTimeout(r,ms));const log=()=>fetch('${base}/log',{method:'POST',body:document.body.innerText});await wait(2500);
 if(${resume}){document.querySelector('.msg-interrupt-btn.primary')?.click();await wait(4000);log();return}
 const toggle=document.querySelector('input[aria-label="Loop"]');
 const level=document.querySelector('select[aria-label="Loop 验收等级"]');
 level.value='严格';level.dispatchEvent(new Event('change',{bubbles:true}));await wait(500);
 if(toggle.checked || level.value!=='严格')throw Error('Loop preset');
 toggle.click();await wait(200);
 const t=document.querySelector('textarea');Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype,'value').set.call(t,'验证命令输出并只回复 OK');t.dispatchEvent(new Event('input',{bubbles:true}));await wait(300);document.querySelector('[aria-label="发送消息"]').click();await wait(3000);log();
 })()`;
 exe=spawn(resolve('build/bin/felix.exe'),[],{env:{...process.env,APPDATA:dir,FELIX_SELFTEST_JS:js},stdio:'ignore'});
}
function kill(){if(exe?.pid&&exe.exitCode===null)spawnSync('taskkill',['/pid',String(exe.pid),'/t','/f']);exe=null}
async function until(fn){for(let i=0;i<100;i++){if(fn())return;await sleep(250)}throw Error(`超时 ${plans}/${main}/${reviews}`)}
try{
 await writeFile(join(home,'settings.json'),JSON.stringify({apiServer:base+'/v1',apiKey:'mock',models:['writer','judge'],defaultModel:'writer',loopModel:'judge',startMode:'last'}));
 launch(false);await until(()=>paused);await sleep(800);kill();await sleep(800);
 const [file]=await readdir(store);assert.equal(JSON.parse(await readFile(join(store,file),'utf8')).round,1);
 launch(true);await until(()=>passed);assert.deepEqual([plans,main,reviews],[1,3,2]);
 assert.deepEqual([writerAttempts,reviewAttempts,commands],[4,3,2],'断流应重发模型请求，不重复执行命令');assert.equal((await readdir(store)).length,0);console.log('Loop E2E PASS');
}finally{kill();api.close();api.closeAllConnections();await sleep(600);await rm(dir,{recursive:true,force:true,maxRetries:3})}
