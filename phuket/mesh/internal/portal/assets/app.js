'use strict';

const $=id=>document.getElementById(id);
const all=s=>Array.from(document.querySelectorAll(s));
const text=(id,v)=>{$(id).textContent=v};
const make=(tag,value='',style='')=>{
  const n=document.createElement(tag);
  n.textContent=value;
  if(style)n.className=style;
  return n;
};
const paths={
  plus:'M12 5v14M5 12h14',x:'M6 6l12 12M18 6 6 18',arrow:'M4 12h16m-6-6 6 6-6 6',
  refresh:'M20 10a8 8 0 1 0-.8 6M20 4v6h-6',
  info:'M22 12a10 10 0 1 1-20 0 10 10 0 1 1 20 0ZM12 11v6m0-10v.4',
  file:'M6 3h8l4 4v14H6zM14 3v5h4M9 12h6m-6 4h6',
  laptop:'M4 4h16v13H4zM2 20h20',desktop:'M3 4h18v13H3zM12 17v4m-4 0h8',
  history:'M3 11a9 9 0 1 1 1 6M3 5v6h6m3-4v5l3 2',
  table:'M3 4h18v16H3zM3 9h18m-12 0v11m6-11v11M3 14h18'
};
function decorate(parent,type){
  const svg=document.createElementNS('http://www.w3.org/2000/svg','svg');
  svg.setAttribute('viewBox','0 0 24 24');svg.setAttribute('aria-hidden','true');
  const p=document.createElementNS(svg.namespaceURI,'path');
  p.setAttribute('d',paths[type]);
  svg.append(p);parent.append(svg);return parent;
}
function icon(name){
  const el=make('span');el.dataset.icon=name;
  return decorate(el,name);
}
for(const n of all('[data-icon]'))decorate(n,n.dataset.icon);
const states={queued:'待分配',waiting:'等待设备',paused:'已暂停',offered:'等待接单',running:'执行中',ready:'可审阅',failed:'未通过',cancelled:'已取消'};
const ops={submit:'提交',pause:'暂停',resume:'恢复',cancel:'取消',accept:'接单',finish:'回传'};
const systems={darwin:'macOS',windows:'Windows',linux:'Linux'};
const tools={analyze:'文件统计',hash:'文件校验'};
const button=(label,action,cls='')=>{
  const b=make('button',label,cls);b.type='button';b.onclick=action;return b;
};
const tag=(label,variant='')=>make('span',label,'tag '+variant);
const short=id=>(id||'').slice(0,8);
const date=(ms,full=false)=>ms?new Date(ms).toLocaleTimeString('zh-CN',{hour12:false,hour:'2-digit',minute:'2-digit',...(full?{second:'2-digit'}:{})}):'尚无';
const key=()=>crypto.randomUUID().replaceAll('-','');
const authKey='phuket-mesh-browser';
let state=null,token='',scope=[],file=null,active='',selected='route',detail=null;
let reading=0,nonce='',timer,refreshID=0,submitting=false,controlling=false,checkedOnce=false;
function toast(msg){
  text('toast',msg);$('toast').hidden=false;clearTimeout(timer);
  timer=setTimeout(()=>{$('toast').hidden=true},4300);
}
function lock(){
  token='';sessionStorage.removeItem(authKey);$('app').hidden=true;$('locked').hidden=false;
  if($('dialog').open)$('dialog').close();
  text('lockHint','请在本机运行 phuket-mesh open 重新进入。一次性入口在一分钟内有效，服务重启后需要重新打开。');
}
async function request(body,path='/v1',secret=token){
  const response=await fetch(path,{method:'POST',headers:{'Content-Type':'application/json','X-Phuket-Local':secret},body:JSON.stringify(body)});
  if(response.status===403)lock();
  const result=await response.json();
  if(!response.ok)throw new Error(result.error||'工作台请求失败');
  return result;
}
function modal(label,child){
  text('topic',label);$('contents').replaceChildren(child);
  $('dialog').showModal();
}
function row(...nodes){const n=make('div','','row');n.append(...nodes);return n}
function memory(mib){return mib>=1024?(mib/1024).toFixed(1)+' GiB':mib+' MiB'}
function gauge(name,value,num,total){
  const item=make('div');
  item.append(row(make('small',name),make('b',value)));
  if(total>0){
    const bar=make('progress');bar.max=total;bar.value=num;
    bar.setAttribute('aria-label',name+' '+value);item.append(bar);
  }
  return item;
}
function label(id){
  if(!id)return '等待分配';
  const m=state.members.find(d=>d.audience.device===id);
  if(!m)return short(id);
  const same=state.members.filter(d=>d.label===m.label).length>1;
  return m.label+(same?' · '+short(id):'');
}
function renderMembers(){
  const members=state.members,healthy=members.filter(m=>m.online).length;
  text('online',healthy+' / '+members.length+' 在线');
  text('heartbeat',members.length?'当前核心 '+label(state.core)+'　·　最近同步 '+date(state.last_sync_ms,true):'正在获取设备组和最近一次心跳');
  const wrap=$('devices');wrap.replaceChildren();
  const ordered=[...members].sort((a,b)=>Number(!!b.core)-Number(!!a.core)||a.label.localeCompare(b.label));
  for(const m of ordered){
    const id=m.audience.device,c=m.capability||{},live=m.online&&c.sampled;
    const card=make('article','','device'+(m.core?' core':''));
    const title=make('div','','device-title'),name=make('div');
    name.append(make('b',label(id)),make('small',[systems[c.os]||'系统未知',c.arch,id===state.device?'本机':''].filter(Boolean).join(' · ')));
    title.append(icon(c.os==='darwin'?'laptop':'desktop'),name);
    if(m.core)title.append(tag('核心','core'));
    title.append(make('i','',m.online?'led':'led offline'));
    const meters=make('div','','gauges');
    if(live){
      meters.append(gauge('CPU',(c.cpu_percent||0)+'%',c.cpu_percent||0,100),
        gauge('可用',memory(c.available_mib||0),c.available_mib||0,c.total_mib));
    }else meters.append(make('small',m.online?'读数缺失':'心跳过期'),make('small',date(m.seen_ms,true)));
    const capability=(c.tools||[]).map(k=>tools[k]).join('、')||'仅发起与查看';
    card.append(title,meters,make('div',(m.online?(m.busy?'处理中':'在线'):'离线')+' · '+capability,'devicesub'));
    card.title='设备 '+short(id)+'\n最近心跳 '+date(m.seen_ms,true)+'\n开发工具仅展示可用性，不能远程调用\n'+((c.installed||[]).join(' · ')||'无记录');
    wrap.append(card);
  }
}
function renderHistory(host){
  host.replaceChildren();
  for(const t of state.tasks){
    const card=button('',()=>{if($('dialog').open)$('dialog').close();navigate(t.task)});
    card.setAttribute('aria-current',String(t.task===active));
    card.append(make('b',t.goal),row(tag(states[t.state],t.state),make('small',date(t.updated_ms))));
    host.append(card);
  }
  if(!state.tasks.length)host.append(make('p','暂无已受理的任务'));
}
function renderQueue(){
  text('pending',state.waiting);text('count',state.tasks.length);
  const wrap=$('transfers');wrap.replaceChildren();
  for(const t of state.transfers){
    const name=ops[t.kind]||t.kind;
    wrap.append(button(name+' · '+short(t.task)+'　'+(t.note||(!t.ack_ms?'待发送':'同步中')),()=>navigate(t.task)));
  }
  renderHistory($('jobs'));
}
function renderStatus(){
  text('self',state.label+' · 本机');
  text('fingerprint',short(state.device)+' / '+(state.device===state.core?'固定核心':'协作设备'));
  text('connection',state.online&&!state.warning?'已连接核心':'等待核心');
  $('connection').classList.toggle('offline',!state.online||!!state.warning);
  const note=state.warning||(!state.online?'当前显示最近一次同步。新请求会保存在本机，核心确认后开始处理。':'');
  text('notice',note);$('notice').hidden=!note;
  renderMembers();renderQueue();
  if(!checkedOnce&&state.members.length)loadScope();
  else if(checkedOnce)text('reloadScope',scopeChanged()?'设备已变化 · 更新列表':'更新设备列表');
}
function scopeChanged(){
  return state.members.length!==scope.length||scope.some(x=>!state.members.some(m=>m.audience.device===x.audience.device&&m.audience.grant===x.audience.grant));
}
function dirty(){nonce=''}
function loadScope(){
  const host=$('scope');host.replaceChildren();
  checkedOnce=true;
  const previous=scope;scope=[];
  for(const member of state.members){
    const id=member.audience.device,box=make('input'),wrapper=make('label');
    const before=previous.find(x=>x.audience.device===id&&x.audience.grant===member.audience.grant);
    box.type='checkbox';box.disabled=id===state.device||id===state.core;
    box.checked=box.disabled||(before?before.box.checked:previous.length===0);
    box.onchange=dirty;
    wrapper.append(box,document.createTextNode(label(id)));
    host.append(wrapper);scope.push({box,audience:member.audience});
  }
  text('reloadScope','更新设备列表');
  $('submit').disabled=!scope.length;
  dirty();
}
function choose(data){
  reading++;file=data;dirty();
  text('filename',data?.name||'选择或拖入文件');
  text('filesize',data?data.size+' 字节 · UTF-8':'UTF-8 文本或表格 · 最大 96 KiB');
  text('replace',data?'更换文件':'选择文件');
  $('file').value='';
}
async function pick(f){
  if(!f)return;
  choose(null);
  const rev=++reading;
  if(f.size>96*1024||!/[.](csv|tsv|json|md|log|txt)$/i.test(f.name))return toast('请选择 96 KiB 以内的文本或表格');
  try{
    const body=new TextDecoder('utf-8',{fatal:true,ignoreBOM:true}).decode(await f.arrayBuffer());
    if(body.includes('\u0000'))throw new Error();
    if(rev===reading)choose({name:f.name,body,size:f.size});
  }catch{if(rev===reading)toast('请使用有效的 UTF-8 文本')}
}
function sample(){
  const body='商品,数量,金额\n笔记本,3,22\n钢笔,5,14\n夹子,1,10\n';
  choose({name:'订单样例.csv',body,size:new TextEncoder().encode(body).length});
  $('goal').value='复核订单数量和总金额';
  $('tool').value='analyze';$('platform').value='';$('prefer').checked=true;
  $('goal').focus();
}
async function submit(ev){
  ev.preventDefault();if(submitting)return;
  if(!file)return toast('请选择文件，或使用订单样例。');
  if(!scope.length)return toast('请等待设备组首次同步。');
  if(scopeChanged())return toast('设备已变化。请更新列表并确认接收范围。新增设备默认不选中。');
  if(!nonce)nonce=key();
  const cmd={op:'submit',id:nonce,goal:$('goal').value.trim()||tools[$('tool').value]+' · '+file.name,
    filename:file.name,body:file.body,tool:$('tool').value,platform:$('platform').value,
    paused:$('paused').checked,prefer_other:$('prefer').checked,
    audience:scope.filter(s=>s.box.checked).map(s=>s.audience)};
  submitting=true;$('new').inert=true;
  try{
    const r=await request(cmd);
    for(const field of scope)field.box.defaultChecked=field.box.checked;
    choose(null);$('work').reset();
    loadScope();navigate(r.task);
  }catch(err){toast(err.message)}finally{submitting=false;$('new').inert=false}
}

function navigate(id){
  if(location.hash==='#'+id)openPage();
  else location.hash=id;
}
async function control(t,action){
  if(active!==t.task||detail?.revision!==t.revision||controlling)return;
  controlling=true;
  try{
    await request({op:'control',id:t.task,revision:t.revision,action});
    toast('操作已在本机排队，等待核心回执。');await refresh();
  }catch(err){toast(err.message)}finally{controlling=false}
}
function download(t){
  if(active!==t.task||t.state!=='ready')return;
  const url=URL.createObjectURL(new Blob([t.report],{type:'text/markdown;charset=utf-8'}));
  const a=make('a');a.href=url;a.download='phuket-'+short(t.task)+'.md';document.body.append(a);
  a.click();a.remove();setTimeout(()=>URL.revokeObjectURL(url),20000);
}
function pane(t){
  for(const el of all('[data-tab]'))el.setAttribute('aria-pressed',String(el.dataset.tab===selected));
  const host=$('pane');host.replaceChildren();
  if(selected==='route'){
    for(const c of t.candidates||[]){
      const item=make('div','','candidate'),picked=t.executor===c.device;
      const right=picked?'获派 · '+(c.score||0)+' 分':c.eligible?(c.score||0)+' 分':'已排除';
      item.append(row(make('b',c.label+' · '+short(c.device)),tag(right,picked?'selected':'')),make('p',c.reason));
      host.append(item);
    }
    if(!t.candidates?.length)host.append(make('p','核心尚未选择执行端。','subtle'));
    else host.append(make('p','分数记录派工时的资源情况。先核对授权、系统、心跳与负载，再从可用设备中选择。','subtle'));
  }else if(selected==='report'){
    if(t.state!=='ready')return host.append(make('p','执行端回传报告，核心使用原快照复算通过后，成果会显示在这里。','subtle'));
    const report=make('pre',t.report);report.id='report';
    host.append(make('p','已通过核心复算。这里展示 Markdown 原文，未改动输入文件。','subtle'),report,button('下载报告',()=>download(t),'solid'));
  }else{
    for(const [label,value] of [['任务编号',t.task],['执行尝试编号',t.attempt],['输入 SHA-256',t.input_sha256],['报告 SHA-256',t.digest]]){
      if(value)host.append(make('small',label),make('pre',value));
    }
    if(t.state==='ready')host.append(make('p','执行端本地计算用时 '+(t.elapsed_ms||'< 1')+' 毫秒。该数值不包含通信和等待时间。','subtle'));
  }
}
function renderTask(t){
  if(t.task!==active)return;
  $('waiting').hidden=true;$('detail').hidden=false;
  $('badge').replaceChildren(tag(states[t.state]||t.state,t.state));
  text('revision','版本 '+t.revision+'　·　'+date(t.updated_ms,true));
  text('title',t.goal);
  text('meta',[t.filename,(t.size||0)+' 字节',tools[t.tool],systems[t.target_os]||'自动匹配',t.prefer_other?'优先其他设备':'按资源评分'].join('　·　'));
  const flow=$('flow');flow.replaceChildren();
  for(const [role,id] of [['发起端',t.origin],['固定核心',state.core],['执行端',t.executor]]){
    if(flow.childElementCount)flow.append(icon('arrow'));
    const cell=make('div');
    cell.append(make('small',role),make('b',id?label(id):'未分配'));flow.append(cell);
  }
  const controls=$('controls');controls.replaceChildren();
  if(t.origin===state.device&&['waiting','queued','offered','running','paused'].includes(t.state)){
    controls.append(button('取消任务',()=>{
      const ask=make('div','取消后，此任务的迟到结果将被拒绝。原文件保持不变。');
      ask.append(button('确定取消',()=>{$('dialog').close();control(t,'cancel')},'danger'));
      modal('确认取消任务？',ask);
    },'danger'));
    const pause=t.state!=='paused';
    controls.append(button(pause?'暂停':'继续派工',()=>control(t,pause?'pause':'resume'),'solid'));
  }
  $('events').replaceChildren();
  for(const e of t.history||[]){
    const entry=make('li',e.note);
    entry.append(make('small',date(e.at_ms,true)+' · 版本 '+e.revision));$('events').append(entry);
  }
  pane(t);
}
function renderPending(){
  const pending=state.transfers.find(t=>t.task===active&&t.kind==='submit');
  $('waiting').hidden=false;$('detail').hidden=true;
  text('waitTitle',pending?.note?'未受理':pending?.ack_ms?'核心已受理':'等待同步');
  text('waitNote',pending?.note||(!pending?'正在获取这项工作的授权记录。请确认它在当前设备的可见范围内。':pending.ack_ms?'等待任务详情同步到本机。':'请求已留在本机。当前核心收到后才会派工。'));
}
async function refresh(){
  if(!token)return;
  const id=++refreshID,target=active;
  try{
    const next=await request({op:'state'});
    if(id!==refreshID||!token)return;
    state=next;
    renderStatus();
    if(!target||target!==active)return;
    const item=state.tasks.find(t=>t.task===target);
    if(item&&detail?.revision===item.revision)return;
    if(!item&&state.transfers.some(t=>t.task===target)){renderPending();return}
    try{
      const task=await request({op:'view',id:target});
      if(target!==active||id!==refreshID)return;
      if(!detail&&task.state==='ready')selected='report';
      detail=task;renderTask(task);
    }catch(err){
      if(id===refreshID&&target===active&&token)renderPending();
    }
  }catch(err){
    if(id!==refreshID||!token)return;
    text('connection','本机中断');$('connection').classList.add('offline');
    $('notice').hidden=false;text('notice','本机服务未响应。稍后会自动再试，如已重启请运行 phuket-mesh open。');
  }
}
function openPage(){
  const id=location.hash.slice(1);
  active=/^[0-9a-f]{32}$/.test(id)?id:'';
  detail=null;selected='route';
  $('new').hidden=!!active;$('waiting').hidden=!active;$('detail').hidden=true;
  $('controls').replaceChildren();
  if(active)renderPending();
  if($('dialog').open)$('dialog').close();
  window.scrollTo(0,0);
  refresh();
}
async function bootstrap(){
  const ticket=new URLSearchParams(location.hash.slice(1)).get('ticket');
  if(ticket)window.history.replaceState(null,'',location.pathname);
  try{
    if(ticket){const res=await request({},'/session',ticket);token=res.session;sessionStorage.setItem(authKey,token)}
    else token=sessionStorage.getItem(authKey)||'';
    if(!token)return lock();
    state=await request({op:'state'});
    $('locked').hidden=true;$('app').hidden=false;
    $('submit').disabled=true;renderStatus();openPage();
    const loop=async()=>{
      if(!token)return;
      if(!document.hidden)await refresh();
      setTimeout(loop,1800);
    };
    setTimeout(loop,1750);
  }catch{lock()}
}
$('info').onclick=()=>modal('协作范围',make('div',[
  '当前版本　'+state.version+'　·　七天测试组',
  '当前设备　'+state.label+' · '+short(state.device),
  '固定核心　'+label(state.core)+' · '+short(state.core),
  '授权截止　'+new Date(state.expires_ms).toLocaleString('zh-CN'),
  '这里仅运行内置的文件统计与校验工具。目标不会触发终端命令、模型调用或原工程写回。',
  '已选择的设备能看到目标、报告和进度。核心会临时保存输入快照。已同步的资料不会因为设备撤销而从该设备上远程抹除。',
  '核心离线时请求保存在本机，待原核心恢复。此版本没有自动核心接管。'
].join('\n\n')));
$('historyBtn').onclick=()=>{
  const list=make('div');list.id='jobList';
  renderHistory(list);
  for(const t of state.transfers)list.prepend(button((ops[t.kind]||t.kind)+' · '+(t.note||'等待同步')+' · '+short(t.task),()=>navigate(t.task)));
  modal('任务记录',list);
};
$('close').onclick=()=>$('dialog').close();
$('create').onclick=$('mobileCreate').onclick=()=>navigate('new');
$('refresh').onclick=refresh;
$('reloadScope').onclick=loadScope;
$('sample').onclick=sample;
$('drop').onclick=()=>$('file').click();
$('file').onchange=e=>pick(e.target.files[0]);
$('drop').ondragover=e=>{e.preventDefault();$('drop').classList.add('drag')};
$('drop').ondragleave=()=>$('drop').classList.remove('drag');
$('drop').ondrop=e=>{e.preventDefault();$('drop').classList.remove('drag');pick(e.dataTransfer.files[0])};
$('work').onsubmit=submit;
$('work').oninput=dirty;
for(const el of all('[data-tab]'))el.onclick=()=>{selected=el.dataset.tab;if(detail)pane(detail)};
window.addEventListener('hashchange',()=>{if(token&&state)openPage()});
document.addEventListener('visibilitychange',()=>{if(!document.hidden&&state)refresh()});
bootstrap();
