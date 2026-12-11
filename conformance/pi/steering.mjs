// Compare the settled tool-batch steering boundary in the actual upstream
// agentLoop. GoPi labels steering as historical data and preserves receipt IDs.
import {agentLoop} from "@earendil-works/pi-agent-core";
import {createAssistantMessageEventStream} from "@earendil-works/pi-ai";
import {obj,str} from "@earendil-works/pi-schema";
const model={id:"mock",name:"mock",api:"openai-responses",provider:"openai",baseUrl:"https://example.invalid",reasoning:false,input:["text"],cost:{input:0,output:0,cacheRead:0,cacheWrite:0},contextWindow:8192,maxTokens:2048};
const usage={input:0,output:0,cacheRead:0,cacheWrite:0,totalTokens:0,cost:{input:0,output:0,cacheRead:0,cacheWrite:0,total:0}};
let calls=0,delivered=false,seen=false;
const executed=[];
const tool={name:"echo",label:"Echo",description:"Echo",parameters:obj({value:str()}),executionMode:"sequential",async execute(_id,args){executed.push(args.value);return {content:[{type:"text",text:args.value}],details:{}}}};
const config={model,convertToLlm:messages=>messages,getSteeringMessages:async()=>{
 if(executed.length&&!delivered){delivered=true;return [{role:"user",content:"interrupt",timestamp:Date.now()}]}
 return [];
}};
const stream=agentLoop([{role:"user",content:"start",timestamp:Date.now()}],{messages:[],tools:[tool]},config,undefined,(_model,ctx)=>{
 const out=createAssistantMessageEventStream();
 calls++;
 if(calls===2){seen=executed.length===2&&ctx.messages.some(m=>m.role==="user"&&m.content==="interrupt")}
 const content=calls===1?["first","second"].map((value,i)=>({type:"toolCall",id:"call-"+i,name:"echo",arguments:{value}})):[{type:"text",text:"done"}];
 const reason=calls===1?"toolUse":"stop";
 const msg={role:"assistant",content,api:model.api,provider:model.provider,model:model.id,usage,stopReason:reason,timestamp:Date.now()};
 queueMicrotask(()=>out.push({type:"done",reason,message:msg}));
 return out;
});
for await(const event of stream){}
const result=await stream.result();
const last=result.filter(m=>m.role==="assistant").at(-1);
console.log(JSON.stringify({modelCalls:calls,tools:executed,steeringAfterBatch:seen,final:last?.content.filter(x=>x.type==="text").map(x=>x.text).join("")}));
