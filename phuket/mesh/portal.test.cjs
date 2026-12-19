// Test the embedded UI with the repository's pinned jsdom, no browser service.
const {createRequire}=require("node:module");
const {readFileSync}=require("node:fs");
const {join}=require("node:path");
const test=require("node:test");
const assert=require("node:assert/strict");
const {JSDOM}=createRequire(join(__dirname,"../../tests/web/package.json"))("jsdom");
const source=file=>readFileSync(join(__dirname,"internal/portal/assets",file),"utf8");
const flush=async()=>{for(let n=0;n<3;n++)await new Promise(r=>setImmediate(r))};
function member(n,label){
  return {audience:{device:String(n).repeat(64),grant:String(n).repeat(32)},label,online:true,core:n===1,
    capability:{os:"darwin",arch:"arm64",sampled:true,available_mib:1000,total_mib:4096,tools:["analyze"]}};
}
async function fixture(t){
  const dom=new JSDOM(source("index.html"),{url:"http://127.0.0.1:13023/#ticket=sample",runScripts:"outside-only"});
  t.after(()=>dom.window.close());
  const w=dom.window,doc=w.document,$=id=>doc.getElementById(id);
  const a=member(1,"Core"),b=member(2,"Me"),c=member(3,"Worker");
  const status={device:b.audience.device,core:a.audience.device,members:[a,b,c],label:"Me",tasks:[],transfers:[],online:true,waiting:0};
  const submissions=[];
  w.TextEncoder=TextEncoder;w.scrollTo=()=>{};
  w.fetch=async(path,init)=>{
    const body=JSON.parse(init.body);
    let payload;
    if(path==="/session")payload={session:"session"};
    else if(body.op==="state")payload=structuredClone(status);
    else if(body.op==="submit"){
      submissions.push(body);payload={task:body.id,local:true};
      status.transfers=[{kind:"submit",task:body.id}];
    }else throw new Error("unexpected UI command");
    return {status:200,ok:true,json:async()=>payload};
  };
  w.eval(source("app.js"));
  await flush();
  return {doc,$,status,submissions};
}
test("new grants require refresh and remain unchecked, existing selections survive a form reset",async t=>{
  const {doc,$,status,submissions}=await fixture(t);
  const checks=()=>[...doc.querySelectorAll("#scope input")].map(n=>n.checked);
  assert.deepEqual(checks(),[true,true,true]);
  $("sample").click();
  status.members.push(member(4,"Extra"));
  $("refresh").click();await flush();
  $("submit").click();await flush();
  assert.equal(submissions.length,0);
  $("reloadScope").click();
  assert.deepEqual(checks(),[true,true,true,false]);
  $("submit").click();await flush();
  assert.equal(submissions.length,1);
  assert.equal(submissions[0].audience.length,3);
  assert.deepEqual(checks(),[true,true,true,false]);
  $("create").click();await flush();
  doc.querySelectorAll("#scope input")[2].click();
  $("sample").click();$("submit").click();await flush();
  assert.equal(submissions[1].audience.length,2);
  assert.deepEqual(checks(),[true,true,false,false]);
  assert.notEqual(submissions[0].id,submissions[1].id);
});
test("re-enrolling the same device never revives the previous selection",async t=>{
  const {doc,$,status}=await fixture(t);
  status.members[2].audience.grant="f".repeat(32);
  $("refresh").click();await flush();
  $("reloadScope").click();
  assert.equal(doc.querySelectorAll("#scope input")[2].checked,false);
});
