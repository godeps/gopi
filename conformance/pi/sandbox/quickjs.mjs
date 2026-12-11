// Optional host-side compatibility adapter. This process is provisioned by
// the application; the model never selects the executable, environment or
// working directory. Only QuickJS's restricted tool interface reaches scripts.
import { createInterface } from "node:readline";
import { CodemodeSandbox } from "@earendil-works/pi-codemode";

const lines=createInterface({input:process.stdin,crlfDelay:Infinity})[Symbol.asyncIterator]();
const read=async()=>{const v=await lines.next();if(v.done)throw Error("host disconnected");return JSON.parse(v.value)};
const send=(frame)=>process.stdout.write(JSON.stringify(frame)+"\n");
const request=await read();
if(request.type!=="run"||typeof request.source!=="string"||!Array.isArray(request.tools))throw Error("invalid request");
let index=0, chain=Promise.resolve();
const tools=request.tools.map(name=>({
 name,execute(args){
  const job=chain.then(async()=>{
   const id=++index;
   send({type:"call",id,name,args});
   const receipt=await read();
   if(receipt.type!=="receipt"||receipt.id!==id)throw Error("invalid receipt");
   return receipt.content;
  });
  chain=job.catch(()=>{});
  return job;
 }
}));
const sandbox=new CodemodeSandbox({timeoutMs:30000,memoryLimitBytes:32*1024*1024,tools});
try{
 const result=await sandbox.execute(request.source);
 if(result.ok)send({type:"done",result:{value:result.value??null,output:result.output}});
 else send({type:"error",error:"script_failed"});
}finally{await sandbox.close();process.stdin.destroy()}
