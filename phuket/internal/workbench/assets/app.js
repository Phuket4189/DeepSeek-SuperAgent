'use strict';

const $ = id => document.getElementById(id);
const all = selector => [...document.querySelectorAll(selector)];
const text = (id,value) => { $(id).textContent=value };
const node = (tag,label,cls) => {
  const child=document.createElement(tag);
  child.textContent=label;
  if(cls) child.className=cls;
  return child;
};
const icons={
  plus:'M12 5v14M5 12h14',x:'M6 6l12 12M6 18 18 6',arrow:'M4 12h16m-6-6 6 6-6 6',
  shield:'M12 3 4 6v6q0 6 8 10 8-4 8-10V6zM8 12l3 3 5-6',
  review:'M5 5h14v15H5zM9 4V2h6v4H9zm0 9 2 2 5-5',
  chart:'M4 3v17h17M8 15v-4m5 4V5m5 10V8',spark:'M10 3l2 7 7 2-7 2-2 7-2-7-7-2 7-2zM19 2v5m-2.5-2.5h5',
  upload:'M3 15v5h18v-5M12 16V3m-6 6 6-6 6 6',folder:'M3 5h7l2 3h9v11H3zM3 11h18',
  document:'M6 3h8l4 4v14H6zM14 3v5h4M9 12h6m-6 4h6',
  desktop:'M3 4h18v13H3zM12 17v4m-4 0h8',stack:'M2 7l10-5 10 5-10 5zM2 12l10 5 10-5M2 17l10 5 10-5',
  search:'M17 10a7 7 0 1 1-14 0 7 7 0 1 1 14 0Zm-2 5 6 6',
  lock:'M5 10h14v11H5zM8 10V7a4 4 0 0 1 8 0v3m-4 4v3',
  edit:'M15 5l4 4M4 20l1-5 13-13 4 4-13 13zM13 21h8',
  info:'M22 12a10 10 0 1 1-20 0 10 10 0 1 1 20 0ZM12 11v6m0-10v.4',
  menu:'M3 6h18M3 12h18M3 18h18',
};
for(const host of all('[data-icon]')){
  const svg=document.createElementNS('http://www.w3.org/2000/svg','svg');
  svg.setAttribute('viewBox','0 0 24 24');svg.setAttribute('aria-hidden','true');
  const path=document.createElementNS(svg.namespaceURI,'path');path.setAttribute('d',icons[host.dataset.icon]);
  svg.append(path);host.append(svg);
}

const states={queued:'排队中',active:'处理中',paused:'已暂停',pausing:'暂停中',blocked:'等待配置',
  review:'待审阅',writing:'保存中',done:'已保存',rejected:'已拒绝',cancelled:'已取消',
  revoked:'已撤销',uncertain:'待核实',failed:'未完成'};
const names={plan:'规划步骤',fingerprint:'核对文件摘要',statistics:'统计文件',compose:'生成草稿',verify:'独立校验'};
const modes={analyze:'文件统计',hash:'文件校验',compose:'文字起草'};
const initial={analyze:'例如，统计订单金额，生成一份可核对的报告',hash:'例如，生成这份交接文件的 SHA-256 校验报告',compose:'描述希望模型起草的内容、受众和格式'};
let mode='analyze',scope='all',panel='draft',selection=null,current=null;
let data={tasks:[]},auth='',clientNonce='',timer,active='',cursor=0,watching=false,sequence=0;
let submitPending=false,acting=false,reading=0;

function message(s){
  text('toast',s);$('toast').hidden=false;clearTimeout(timer);
  timer=setTimeout(()=>{$('toast').hidden=true},4500);
}
function gate(s){
  auth='';sessionStorage.removeItem('phuket-session');
  $('gate').hidden=false;$('shell').hidden=true;$('unlock').hidden=false;
  text('gateMessage',s);
}
async function request(body,token=auth,path='/v1'){
  const response=await fetch(path,{method:'POST',headers:{'Content-Type':'application/json','X-Phuket-Session':token},body:JSON.stringify(body)});
  const reply=await response.json();
  if(!response.ok){
    if(response.status===403) gate('当前入口无效或已过期。');
    throw new Error(reply.error||'本机核心未响应');
  }
  return reply;
}
function modal(title,body,accept=null,fn=null){
  text('dialogTitle',title);text('dialogBody',body);text('ok',accept||'知道了');
  $('back').hidden=!fn;
  $('ok').onclick=()=>{$('dialog').close();if(fn)fn()};
  $('back').onclick=()=>$('dialog').close();
  $('dialog').showModal();
}
function sidebar(open){
  $('shell').classList.toggle('expanded',open);
  $('shade').hidden=!open;
}
function when(ms,detailed=false){
  return new Date(ms).toLocaleString('zh-CN',detailed?{month:'numeric',day:'numeric',hour:'2-digit',minute:'2-digit',second:'2-digit',hour12:false}:{month:'numeric',day:'numeric',hour:'2-digit',minute:'2-digit',hour12:false});
}
function tag(value){return node('span',states[value]||value,'tag '+value)}
function historyList(){
  const container=$('history');container.replaceChildren();
  const f=$('search').value.trim().toLowerCase();
  const tasks=data.tasks.filter(t=>(scope==='all'||t.state===scope)&&(t.goal+' '+t.name).toLowerCase().includes(f));
  for(const item of tasks){
    const b=node('button','');
    b.setAttribute('aria-current',String(item.id===active));
    b.append(node('b',item.goal));
    const row=node('span','','row');row.append(tag(item.state),node('span',when(item.updated)));
    b.append(row);b.onclick=()=>navigate(item.id);container.append(b);
  }
  if(!tasks.length)container.append(node('p',data.tasks.length?'没有匹配的任务':'尚无任务，试试右侧示例'));
  text('matches',f?tasks.length+' 项':data.tasks.length>=150?'最近 150 项':'');
  text('total',data.tasks.length);
  text('pending',data.tasks.filter(t=>t.state==='review').length);
  text('finished',data.tasks.filter(t=>t.state==='done').length);
}
function resetNonce(){
  if(!submitPending)clientNonce='';
}
function chooseFile(file){
  reading++;
  selection=file;
  $('drop').hidden=!!file;$('selected').hidden=!file;
  text('fileName',file?file.name:'');text('fileSize',file?file.size+' 字节 · UTF-8':'');
  $('picker').value='';resetNonce();
}
async function pick(file){
  const version=++reading;
  if(!file)return;
  if(file.size>192*1024||!/[.](csv|tsv|md|txt|json|log)$/i.test(file.name)){
    chooseFile(null);return message('请选择 192 KiB 以内的 UTF-8 文本文件。');
  }
  try{
    const raw=await file.arrayBuffer();
    const body=new TextDecoder('utf-8',{fatal:true,ignoreBOM:true}).decode(raw);
    if(version!==reading)return;
    if(body.includes('\u0000'))throw new Error();
    chooseFile({name:file.name,body,size:file.size});
  }catch{
    if(version===reading){chooseFile(null);message('无法读取该文件，请选择 UTF-8 文本。')}
  }
}
function setMode(value){
  if(value==='compose'&&!data.provider){
    modal('需要配置模型','当前只启用了本机工具。文字起草需要由用户在启动服务前指定模型服务和凭据。文件统计与文件校验无需模型。');
    return;
  }
  mode=value;
  for(const b of all('[data-mode]'))b.setAttribute('aria-pressed',String(b.dataset.mode===mode));
  $('filearea').hidden=mode==='compose';
  $('goal').placeholder=initial[mode];
  $('model').disabled=!data.provider||mode==='compose';
  $('model').checked=mode==='compose';
  explain();resetNonce();
}
function explain(){
  let info='文件在本机处理，原件保持不变。';
  if($('model').checked){
    info=mode==='analyze'?'将发送目标、文件名、列名、统计值或文本摘要给所选模型。不会发送附件原文。':'本次将发送任务目标给所选模型。';
    info+=' 服务为 '+data.provider;
  }else if(!data.provider) info+=' 当前未配置模型。';
  text('notice',info);
}
function example(use){
  const sales=use==='sales';
  setMode(sales?'analyze':'hash');
  const body=sales?'商品,数量,金额\n笔记本,3,22\n钢笔,5,14\n夹子,1,10\n':'本周交接\n已完成统计与复核。\n待本人确认后归档。\n';
  chooseFile({name:sales?'订单样例.csv':'工作交接.txt',body,size:new TextEncoder().encode(body).length});
  $('goal').value=sales?'核对订单数量与金额，生成统计报告':'计算工作交接文件的校验摘要';
  $('pause').checked=false;
  $('goal').focus();
}
function navigate(id){
  sidebar(false);
  if(location.hash==='#'+id)openTask(id);
  else location.hash=id;
}
async function submit(event){
  event.preventDefault();
  if(submitPending)return;
  const file=mode==='compose'?null:selection;
  if(mode!=='compose'&&!file)return message('请先选取一个文件，或点下方的示例。');
  const goal=$('goal').value.trim()||(file?modes[mode]+' · '+file.name:'');
  if(!goal)return message('请写下任务目标。');
  if(!clientNonce)clientNonce=crypto.randomUUID();
  const input={mode,goal,nonce:clientNonce,paused:$('pause').checked,model:$('model').checked,name:file?.name||'',body:file?.body||''};
  submitPending=true;$('editor').inert=true;$('start').disabled=true;
  try{
    const t=await request({op:'submit',submit:input});
    clientNonce='';$('goal').value='';$('pause').checked=false;
    chooseFile(null);setMode('analyze');setScope('all');$('search').value='';navigate(t.id);
  }catch(err){message(err.message)}finally{submitPending=false;$('editor').inert=false;$('start').disabled=false}
}
function setScope(next){
  scope=next;
  for(const b of all('[data-scope]'))b.setAttribute('aria-pressed',String(b.dataset.scope===scope));
  historyList();
}
function actionButton(title,action,cls=''){
  const b=node('button',title,cls);
  const displayed=current;
  b.onclick=()=>{
    const fn=()=>control(action,displayed);
    if(action==='revoke')modal('撤销这项授权？','停止后续处理并从任务中移除输入快照和草稿。源文件保留，已发出的模型请求可能产生用量。','撤销授权',fn);
    else if(action==='confirm_retry')modal('重新请求模型？','上次调用结果不明，继续可能会产生一笔新的模型费用。','确认重试',fn);
    else if(action==='download')download(displayed);
    else if(action==='new')navigate('new');
    else fn();
  };
  $('buttons').append(b);
}
async function control(action,t){
  if(acting||active!==t.id||current?.revision!==t.revision)return;
  acting=true;
  try{
    const next=await request({op:'control',control:{id:t.id,revision:t.revision,action,digest:t.digest||''}});
    if(next.id===active&&(!current||next.revision>=current.revision)){current=next;render()}
    await refresh();
  }catch(err){message(err.message);await refresh().catch(()=>{})}finally{acting=false}
}
async function download(t){
  try{
    const file=await request({op:'download',id:t.id});
    const url=URL.createObjectURL(new Blob([file.body],{type:'text/markdown;charset=utf-8'}));
    const a=document.createElement('a');a.href=url;a.download=file.name;
    document.body.append(a);a.click();a.remove();setTimeout(()=>URL.revokeObjectURL(url),20000);
  }catch(err){message(err.message)}
}
// Render an intentionally small Markdown subset. Never trust HTML from user files or models.
function draftView(host,body){
  const rows=body.split('\n');
  for(let i=0;i<rows.length;i++){
    const line=rows[i];
    if(!line.trim())continue;
    if(line.startsWith('|')&&rows[i+1]?.startsWith('| ---')){
      const table=node('table',''),wrap=node('div','','twrap');
      const addRow=(row,heading)=>{
        const tr=node('tr','');
        for(const cell of row.slice(1,-1).split('|'))tr.append(node(heading?'th':'td',cell.trim()));
        table.append(tr);
      };
      addRow(line,true);i++;
      while(i+1<rows.length&&rows[i+1].startsWith('|')){i++;addRow(rows[i],false)}
      wrap.append(table);host.append(wrap);
    }else if(line.startsWith('SHA-256 ')){
      host.append(node('pre',line.replaceAll('`','')));
    }else if(line.startsWith('# '))host.append(node('h2',line.slice(2)));
    else if(line.startsWith('## '))host.append(node('h3',line.slice(3)));
    else host.append(node('p',line.replaceAll('**','')));
  }
}
function render(){
  const t=current;if(!t||t.id!==active)return;
  $('detail').hidden=false;
  const badge=$('badge');badge.replaceChildren(tag(t.state));
  text('taskDate',when(t.created,true));
  text('taskTitle',t.goal);text('crumb',t.goal);
  text('taskMeta',[modes[t.mode],t.name,t.name?t.size+' 字节':'',t.model?'已授权模型':'仅本机'].filter(Boolean).join('  ·  '));
  const n=t.steps.filter(x=>x.status==='done').length;
  text('progressText',n+' / '+t.steps.length);
  $('progress').max=t.steps.length;$('progress').value=n;
  const steps=$('steps');steps.replaceChildren();
  t.steps.forEach((s,i)=>{
    const li=node('li','',s.status);
    li.append(node('i',s.status==='done'?'✓':s.status==='active'?'…':String(i+1)));
    const txt=node('span',names[s.tool]||s.tool);
    if(s.summary)txt.append(node('small',s.summary));
    li.append(txt);steps.append(li);
  });
  text('source',t.model?(t.provider+' · '+t.model_attempts+' 次请求 · '+(t.unknown_usage?'部分用量未知':t.tokens+' tokens')):'本机工具 · 未请求模型');
  for(const b of all('[data-panel]')){
    b.setAttribute('aria-pressed',String(b.dataset.panel===panel));
    if(b.dataset.panel==='draft')b.textContent=t.state==='done'?'成果预览':'成果草稿';
  }
  const host=$('content');host.replaceChildren();
  if(panel==='events'){
    const list=node('ol','');host.append(list);
    for(const ev of t.history||[]){
      const li=node('li','','done'),v=node('span',ev.note);
      v.append(node('small',when(ev.at,true)+' · 版本 '+ev.revision));
      li.append(node('i','·'),v);list.append(li);
    }
  }else if(panel==='proof'){
    host.append(node('h3','任务编号'),node('pre',t.id));
    if(t.input_sha256)host.append(node('h3','输入 SHA-256'),node('pre',t.input_sha256));
    if(t.digest)host.append(node('h3','草稿 SHA-256'),node('pre',t.digest));
    if(t.output)host.append(node('h3','已保存文件'),node('pre','outputs/'+t.output));
    host.append(node('p','快照与草稿通过独立的完整性检查后才会进入审阅。模型生成的结论仍应由你判断。','muted'));
  }else if(t.draft&&['review','writing','done','rejected'].includes(t.state)){
    if(panel==='raw')host.append(node('pre',t.draft));
    else draftView(host,t.draft);
  }
  else{
    const hint={paused:'已经暂停。继续后将从上一次确认的步骤开始。',queued:'正在等待本机核心。',active:'当前步骤完成后会自动更新。',pausing:'当前步骤结束后将暂停。',revoked:'已撤销授权，输入快照和草稿已移除。',cancelled:'任务已取消。'};
    host.append(node('h2',states[t.state]),node('p',t.error||hint[t.state]||'等待处理。'));
  }
  const buttons=$('buttons');buttons.replaceChildren();
  let note=t.error||'你可以离开页面，任务仍在本机核心中处理。';
  if(t.state==='review'){
    note='确认仅保存这份 Markdown 报告，原文件不变。';
    actionButton('撤销授权','revoke','negative');actionButton('拒绝','reject');actionButton('确认并保存','approve','primary');
  }else if(t.state==='done'){
    note='已保存至本机专用目录，可下载副本。';
    actionButton('新建任务','new');actionButton('下载报告','download','primary');
  }else if(['active','queued','paused','pausing','uncertain','blocked'].includes(t.state)){
    actionButton('撤销授权','revoke','negative');actionButton('取消任务','cancel');
    if(['paused','blocked'].includes(t.state)){note=t.error||'本机保留已确认的进度。';actionButton('继续处理','resume','primary')}
    if(t.state==='uncertain')actionButton('核实后重试','confirm_retry','primary');
    if(['queued','active'].includes(t.state))actionButton('暂停','pause','primary');
  }else if(t.state!=='writing'){
    note=t.error||'本次任务没有写入成果目录。';
    if(t.state==='failed')actionButton('撤销授权','revoke','negative');
    actionButton('新建任务','new','primary');
  }
  text('decision',states[t.state]);text('decisionNote',note);
}
async function refresh(){
  const seq=++sequence,taskID=active;
  const [state,t,history]=await Promise.all([
    request({op:'state'}),
    taskID?request({op:'task',id:taskID}):null,
    taskID?request({op:'history',id:taskID}):null
  ]);
  if(seq!==sequence||taskID!==active||!auth)return;
  data=state;
  text('device',data.device.slice(0,8)+' · '+(data.provider?'模型已配置':'本地模式'));
  text('network','已连接');$('network').classList.remove('lost');
  historyList();
  if(taskID){if(current&&current.revision>t.revision)return;t.history=history;current=t;render()}
  else explain();
}
async function openTask(id){
  active=/^[a-f0-9]{32}$/.test(id)?id:'';
  panel='draft';current=null;
  const requested=active;
  $('editor').hidden=!!active;$('detail').hidden=true;
  $('buttons').replaceChildren();
  text('crumb',active?'加载任务':'新建任务');
  window.scrollTo(0,0);
  try{await refresh()}catch(err){
    if(active!==requested)return;
    message(err.message);
    if(active&&auth)navigate('new');
  }
}
async function watch(){
  if(watching)return;
  watching=true;
  while(auth){
    try{
      const events=await request({op:'watch',after:cursor});
      if(events.length||$('network').classList.contains('lost'))await refresh();
      if(events.length)cursor=events.at(-1).seq;
    }catch(err){
      text('network','连接中断');$('network').classList.add('lost');
      if(auth)await new Promise(resolve=>setTimeout(resolve,2200));
    }
  }
  watching=false;
}
async function boot(){
  const pair=new URLSearchParams(location.hash.slice(1)).get('ticket');
  if(pair)history.replaceState(null,'',location.pathname);
  try{
    if(pair){
      const r=await request({},pair,'/session');auth=r.session;sessionStorage.setItem('phuket-session',auth);
    }else auth=sessionStorage.getItem('phuket-session')||'';
    if(!auth)return gate('需要从本机授权进入工作台。');
    data=await request({op:'state'});
    $('gate').hidden=true;$('shell').hidden=false;
    setMode('analyze');await openTask(location.hash.slice(1));watch();
  }catch(err){gate(err.message||'请确认本机核心正在运行。')}
}
$('new').onclick=$('home').onclick=()=>navigate('new');
$('toggle').onclick=()=>sidebar(true);$('shade').onclick=()=>sidebar(false);
$('search').oninput=historyList;
$('goal').oninput=$('pause').onchange=resetNonce;
$('model').onchange=()=>{explain();resetNonce()};
$('drop').onclick=()=>$('picker').click();
$('picker').onchange=e=>pick(e.target.files[0]);
$('drop').ondragover=e=>{e.preventDefault();$('drop').classList.add('drag')};
$('drop').ondragleave=()=>$('drop').classList.remove('drag');
$('drop').ondrop=e=>{e.preventDefault();$('drop').classList.remove('drag');pick(e.dataTransfer.files[0])};
$('clear').onclick=()=>chooseFile(null);
$('composer').onsubmit=submit;
$('about').onclick=()=>modal('隐私与运行信息',[
  '当前版本　'+data.version,
  '设备编号　'+data.device.slice(0,8),
  '模型服务　'+(data.provider||'未配置'),
  '本机保存任务快照与历史。只有这次任务选择了模型，才向该服务发送目标和必要的统计摘要。请留意文件名、列名和统计值中可能含有的个人信息。',
  '批准后在本机专用目录保存一份报告。任务不会修改原件、执行任意命令或自动发布报告。'
].join('\n\n'));
for(const b of all('[data-mode]'))b.onclick=()=>setMode(b.dataset.mode);
for(const b of all('[data-panel]'))b.onclick=()=>{panel=b.dataset.panel;render()};
for(const b of all('[data-scope]'))b.onclick=()=>setScope(b.dataset.scope);
for(const b of all('[data-example]'))b.onclick=()=>example(b.dataset.example);
window.addEventListener('hashchange',()=>{if(auth)openTask(location.hash.slice(1))});
window.addEventListener('keydown',e=>{
  if(e.key==='Escape')sidebar(false);
  if((e.metaKey||e.ctrlKey)&&e.key.toLowerCase()==='k'&&auth){
    e.preventDefault();navigate('new');$('goal').focus();
  }
});
if(!/Mac/i.test(navigator.platform))text('shortcut','Ctrl K');
boot();
