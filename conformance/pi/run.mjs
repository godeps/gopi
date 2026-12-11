// Compare actual upstream agentLoop, not a locally reimplemented Pi loop.
// Reference: earendil-works/pi v1.9.1, commit 85d8aa1104042064da11f68c1f77cbd931dbb769.
// Source scenarios: packages/agent/test/agent-loop.test.ts.
import fs from "node:fs";
import { performance } from "node:perf_hooks";
import { agentLoop } from "@earendil-works/pi-agent-core";
import { createAssistantMessageEventStream } from "@earendil-works/pi-ai";
import { obj, str } from "@earendil-works/pi-schema";

const fixtures = JSON.parse(fs.readFileSync(new URL("./fixtures.json", import.meta.url)));
const model = {id:"mock",name:"mock",api:"openai-responses",provider:"openai",baseUrl:"https://example.invalid",reasoning:false,input:["text"],cost:{input:0,output:0,cacheRead:0,cacheWrite:0},contextWindow:8192,maxTokens:2048};
const usage = {input:0,output:0,cacheRead:0,cacheWrite:0,totalTokens:0,cost:{input:0,output:0,cacheRead:0,cacheWrite:0,total:0}};
const traces = [];
for (const fixture of fixtures) {
  let modelCalls = 0, active=0, maxConcurrent=0;
  const toolCalls=[];
  const tool={name:"echo",label:"Echo",description:"Echo text",parameters:obj({value:str()}),executionMode:fixture.mode === "parallel" ? "parallel" : "sequential",
    async execute(_id, args) {
      active++;maxConcurrent=Math.max(maxConcurrent,active);toolCalls.push(args.value);
      await new Promise(resolve=>setTimeout(resolve, args.value==="first"?20:5));
      active--;
      if(fixture.variant==="failed-tool") throw Error("confirmed fixture failure");
      return {content:[{type:"text",text:args.value}],details:{}};
    }
  };
  const start=performance.now();
  const stream=agentLoop([{role:"user",content:"fixture",timestamp:Date.now()}],{messages:[],tools:[tool]},
    {model,convertToLlm:messages=>messages,beforeToolCall:async()=>fixture.variant==="blocked-tool"?{block:true,reason:"denied"}:undefined},undefined,()=>{
      const out=createAssistantMessageEventStream();
      const round=fixture.rounds[modelCalls++];
      if(!round) throw new Error("Unexpected model request");
      const content=round.length ? round.map((value,i)=>({type:"toolCall",id:"call-"+modelCalls+"-"+i,name:fixture.variant==="unknown-tool"?"missing":"echo",arguments:{value:fixture.variant==="invalid-args"?{nested:true}:value}})) : [{type:"text",text:fixture.final}];
      const reason=round.length?"toolUse":"stop";
      const message={role:"assistant",content,api:model.api,provider:model.provider,model:model.id,usage,stopReason:reason,timestamp:Date.now()};
      queueMicrotask(()=>out.push({type:"done",reason,message}));
      return out;
    });
  for await(const event of stream) { /* consume the actual upstream event stream */ }
  const result=await stream.result();
  const receipts=result.filter(m=>m.role==="toolResult").map(m=>m.isError?"<error>":m.content.filter(c=>c.type==="text").map(c=>c.text).join(""));
  const last=result.filter(m=>m.role==="assistant").at(-1);
  traces.push({id:fixture.id,modelCalls,toolCalls:toolCalls.slice().sort(),receipts,final:last?.content.filter(c=>c.type==="text").map(c=>c.text).join(""),parallel:maxConcurrent>1,elapsedMS:performance.now()-start});
}
console.log(JSON.stringify(traces,null,2));
