// Actual upstream durable FIFO/SQLite close-reopen behavior at v1.9.1.
// Based on the pinned harness-inbox.test.ts common follow-up semantics.
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { BACKGROUND_CONTEXT as context } from "@earendil-works/chord/context";
import { createModels, fauxProvider, fauxAssistantMessage, fauxText } from "@earendil-works/pi-ai";
import { Harness, createRegistry } from "@earendil-works/pi-durable";
import { openNodeSqliteStorage } from "@earendil-works/pi-durable/storage/sqlite/node";

const directory=await mkdtemp(join(tmpdir(),"gopi-pi-"));
let harness;
try{
 const faux=fauxProvider();
 const models=createModels();models.setProvider(faux.provider);
 const registry=createRegistry();
 let reach,release;
 const reached=new Promise(r=>{reach=r});
 const gate=new Promise(r=>{release=r});
 const answer=text=>fauxAssistantMessage([fauxText(text)]);
 faux.setResponses([async()=>{reach();await gate;return answer("first")},answer("second"),answer("third")]);
 const path=join(directory,"pi.db");
 const opts={models,registry,onReport:({error})=>{console.error(error)}};
 const open=async()=>Harness.open(await openNodeSqliteStorage(path),opts,context);
 harness=await open();
 let root=await harness.root(context,{agent:{model:{provider:"faux",modelId:"faux-1"}}});
 const initial=await root.submit({type:"input",content:"a"},context);
 await reached;
 const next=await root.submit({type:"input",content:"b",whenBusy:"followUp"},context);
 const queued=(await next.status(context)).status==="queued";
 release();
 await initial.wait(context);await next.wait(context);
 const stable=root.id;
 await harness.close(context);
 harness=await open();root=await harness.root(context);
 const last=await root.submit({type:"input",content:"c"},context);await last.wait(context);
 const page=await root.entries({},1000,undefined,context);
 const messages=[...page.items].reverse().flatMap(e=>(e.model??[]).filter(m=>m.role==="user"||m.role==="assistant").map(m=>{
  const value=typeof m.content==="string"?m.content:m.content.filter(c=>c.type==="text").map(c=>c.text).join("");
  return m.role+":"+value;
 }));
 console.log(JSON.stringify({queued,stable:root.id===stable,modelCalls:faux.state.callCount,messages},null,2));
}finally{
 if(harness)await harness.close(context);
 await rm(directory,{recursive:true,force:true});
}
