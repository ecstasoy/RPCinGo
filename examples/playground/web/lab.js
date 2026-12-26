"use strict";

const algorithms={"round-robin":"轮询",random:"随机","weighted-round-robin":"加权轮询","consistent-hash":"一致性哈希"};
const scenarios={error:"服务报错",slow:"延迟 150 ms",timeout:"超时 650 ms"};
const faultLabel=v=>(v.settings.target?"节点 "+v.settings.target:"全部节点")+" · "+scenarios[v.settings.scenario];
const form=$("params"), fields=form?.elements;
let members=[],session="",samples=[],locked=null,step=3,timer,sourceData={},sourceID="";

function labControls(v) {
  const disabled=!live || !v?.ready || !!pending;
  $("once").hidden=!!v?.running;
  $("once").disabled=disabled || !v?.canConfigure || v.running;
  $("configure").disabled=$("apply").disabled=disabled || !v?.canConfigure;
  $("more").disabled=disabled || !v?.canInject || v.nodes.length===100;
  $("less").disabled=disabled || !v?.canInject || v.nodes.length===1;
  $("size").disabled=disabled||!v?.canInject;
  $("resize").disabled=$("size").disabled || Number($("size").value)===v.nodes.length;
  $("resize").textContent=pending==="resize"?"调整中…":"应用";
  $("victim").disabled=disabled || !!v?.down || v.nodes.length===1;
}
function renderLab(v) {
  if (isReplay) {
    root.querySelector(".client small").textContent=tx(algorithms[v.settings.algorithm]);
    samples=v.traces;
    showTrace();
    return;
  }
  const names=v.nodes.map(n=>n.name);
  if(members.length!==names.length){
    $("size").value=names.length;
    const victim=$("victim").value || "B";
    members=names;
    $("victim").replaceChildren(...[...names].map(n=>new Option(n,n)));
    if(names.includes(victim)) $("victim").value=victim;
    $("settings").close();
  }
  if(v.down) $("victim").value=v.down;
  $("size").title="当前 "+names.length+" 个节点，可输入 1–100";
  $("target-rate").textContent="目标 "+v.settings.rate+" req/s";
  $("policy").textContent=tx(algorithms[v.settings.algorithm]);
  root.querySelector(".client small").textContent=tx(algorithms[v.settings.algorithm]);
  $("scenario").textContent=faultLabel(v);
  $("scenario").dataset.tone=v.fault?"bad":"";
  if(session!==v.session){
    if(session)loadSources();
    $("settings").close();
    session=v.session;
    samples=[];
    locked=null;
    stopReplay();
    $("history").replaceChildren(new Option("跟随最新请求",""));
  }
  for(const t of v.traces||[]){
    if(!samples.length || samples[0].number<t.number) samples.unshift(t);
  }
  samples.length=Math.min(samples.length,200);
  if(samples.length && (!locked || !live)) showTrace();
}
if(!isReplay){
$("size").oninput=()=>labControls(current);
$("scale-form").onsubmit=async e=>{
  e.preventDefault();
  if($("resize").disabled) return;
  const result=await command("resize","scale",{count:Number($("size").value)});
  if(!result && current){
    $("size").value=current.nodes.length;
    labControls(current);
  }
};
$("victim").onchange=()=>{controls();renderMatrix(current)};
$("less").onclick=()=>command("less","scale",{count:current.nodes.length-1});
$("more").onclick=()=>command("more","scale",{count:current.nodes.length+1});
$("once").onclick=async()=>{
  const v=await command("once","once",{send:true});
  if(v) choose(v.traces.at(-1));
};

function populate(o){
  for(const key of ["algorithm","message","rate","key","scenario"]) fields[key].value=o[key];
  fields.target.replaceChildren(new Option("全部节点",""),...[...members].map(n=>new Option("节点 "+n,n)));
  fields.target.value=o.target;
  $("weights").querySelectorAll("label").forEach(el=>el.remove());
  [...members].forEach((n,i)=>{
    const label=document.createElement("label"),input=document.createElement("input");
    Object.assign(input,{type:"number",min:"1",max:"9",required:true,value:o.weights[i]});
    label.append(n,input);
    $("weights").append(label);
  });
  form.dataset.weights=o.weights;
  $("config-error").textContent="";
  updateFields();
}
function updateFields(){
  const hash=fields.algorithm.value==="consistent-hash";
  $("key-field").hidden=!hash;
  fields.key.required=hash;
  $("weights").hidden=fields.algorithm.value!=="weighted-round-robin";
  $("config-tip").textContent=(hash?"候选集不变时，相同的键始终选中同一节点。":"")+
    "应用后会更新所有页面。点击「注入故障」才会启用故障。"+
    (Number(fields.rate.value)<6?"当前速率可能无法在 2 秒内达到熔断所需的 10 次调用。":"");
}
form.oninput=form.onchange=updateFields;
$("configure").onclick=()=>{populate(current.settings);$("settings").showModal()};
$("cancel").onclick=()=>$("settings").close();
$("defaults").onclick=()=>populate({algorithm:"round-robin",message:"Hello RPCinGo",key:"user-42",rate:20,weights:"32"+"1".repeat(98),scenario:"error",target:""});
form.onsubmit=async e=>{
  e.preventDefault();
  const o=Object.fromEntries(new FormData(form));
  o.rate=Number(o.rate);
  o.weights=Array.from($("weights").querySelectorAll("input"),i=>i.value).join("")+form.dataset.weights.slice(members.length);
  if(await command("apply","settings",o)){
    choose(null);
    $("settings").close();
  }else $("config-error").textContent=error||"请等待重连后重试。";
};

}

const modules={
 "调用与发现":{breaker:"熔断准入",recovery:"探测恢复",call:"客户端调用",chain:"拦截器链",registry:"etcd 注册",discover:"实例缓存",watch:"Watch 更新"},
 "负载均衡":algorithms,
 "网络与处理":{pool:"按地址获取连接",reuse:"连接池复用",send:"发送请求",frame:"请求编码",header:"20 字节帧头",server:"服务端分派",handler:"Ping 处理函数",receive:"响应匹配"},
 "可选能力 · 当前未启用":{retry:"自动重试",limiter:"令牌桶限流",tracing:"OpenTelemetry 追踪",metrics:"Prometheus 指标",protobuf:"Protobuf 编码",gzip:"Gzip 压缩"}
};
const titles=Object.assign({},...Object.values(modules));
const extra={
 retry:"仅对可重试错误执行额外尝试。实验关闭重试，以便观察单次失败。",limiter:"令牌桶用令牌决定是否放行。页面的发流速率由定时器控制，两者作用不同。",
 tracing:"客户端拦截器建立 span，并通过请求元数据传播追踪上下文。",metrics:"指标拦截器记录调用次数和延迟。监控页使用实验自身的滑动窗口。",
 protobuf:"框架还能编码 Protobuf 消息。当前实验使用 JSON。",gzip:"压缩发生在编码之后、组装帧头之前。当前实验未压缩。"
};
for(const [name,group] of Object.entries(modules)){
  const h=document.createElement("h3");
  h.textContent=tx(name);
  $("catalog").append(h);
  for(const key in group){
    const b=document.createElement("button");
    b.textContent=tx(titles[key]);
    b.dataset.ref=key;
    b.onclick=()=>showSource(key);
    $("catalog").append(b);
  }
}

let sourceFailed=false;
function showSource(key){
  sourceID=key;
  const s=sourceData[key];
  $("catalog").querySelectorAll("button").forEach(b=>b.classList.toggle("chosen",b.dataset.ref===key));
  $("source-note").textContent=tx(extra[key]||(isReplay?"查看随回放包导出的 Go 函数。链接仅指向内容和行号均匹配的版本。":"浏览本地工作区的 Go 实现。切换到请求链路，可以结合实际调用逐步查看。"));
  $("source").replaceChildren();
  $("github").hidden=true;
  $("github").removeAttribute("href");
  if(!s){
    $("filepath").textContent=tx(sourceFailed?"源码加载失败，请检查资源文件。":"正在读取源码…");
    return;
  }
  $("filepath").textContent=s.path+(s.line?":"+s.line:"");
  if(/^[a-f0-9]{40}$/.test(s.revision) && s.line && s.code){
    $("github").hidden=false;
    $("github").href="https://github.com/ecstasoy/RPCinGo/blob/"+s.revision+"/"+s.path+"#L"+s.line;
  }
  if(!s.code){$("source").textContent="未找到本地源码，请从 RPCinGo 仓库根目录启动演示。";return}
  s.code.split("\n").forEach((line,i)=>{
    const row=document.createElement("div");
    row.dataset.line=s.line+i;
    for(const [index,value] of line.split(/(\/\/.*|"(?:[^"\\]|\\.)*"|\b(?:func|return|if|else|for|var|nil|defer|go|case|switch|select|range|false|true|make|map)\b)/g).entries()){
      if(index%2===0){row.append(value);continue}
      const tok=document.createElement("span");
      tok.className=value.startsWith("//")?"comment":value.startsWith('"')?"string":"keyword";
      tok.textContent=value;
      row.append(tok);
    }
    $("source").append(row);
  });
  $("source").scrollTo(0,0);
}
function sources(keys){
  if($("source-choice").dataset.list===keys.join() && keys.includes(sourceID))return;
  $("source-choice").dataset.list=keys.join();
  $("source-choice").replaceChildren(...keys.map(key=>new Option(tx(titles[key]),key)));
  showSource(keys[0]);
}
$("source-choice").onchange=e=>showSource(e.target.value);
async function loadSources(){
  try{
    if(isReplay) sourceData=await player.read("data/sources.json");
    else {
      const res=await fetch("api/sources");
      if(!res.ok)throw new Error();
      sourceData=await res.json();
    }
    sourceFailed=false;
    showSource(sourceID||"call");
  }catch{sourceData={};sourceFailed=true;showSource(sourceID||"call");}
}

const stages=[
 ["shield","熔断检查"],["chip","客户端调用"],["db","服务发现"],["tree","负载均衡"],
 ["exchange","连接池"],["code","TCP 编帧"],["server","服务端处理"],["ok","响应匹配"]
];
for(const item of stages)item[1]=tx(item[1]);
const cards=stages.map(([icon,name],i)=>{
  const b=document.createElement("button");
  b.className="stage";
  b.innerHTML='<i><svg><use href="#'+icon+'"/></svg></i><span>'+name+'</span><small>—</small><em>0'+(i+1)+'</em>';
  b.onclick=()=>selectStep(i);
  $("stages").append(b);
  return b;
});
const status=t=>tx(t.rejected?"本地拒绝":t.error?"失败":"成功");
const duration=t=>t.micros>=1000?(t.micros/1000).toFixed(2)+" ms":t.micros+" μs";
function lastStep(t){
  if(t.rejected)return 0;
  if(!t.candidates)return 2;
  if(!t.node)return 3;
  if(!t.requestId)return 4;
  if(t.reply || t.outcome==="injected-error" || t.error?.includes("injected error from node"))return 7;
  return 5;
}
function nodeIndex(name){
  // Traces can outlive the currently active set of nodes.
  return [...name].reduce((i,c)=>i*26+c.charCodeAt(0)-64,0)-1;
}
function showTrace(){
  const t=locked||samples[0];
  if(!t)return;
  const last=lastStep(t);
  $("stages").classList.toggle("moving",!!timer||(isReplay?player.playing:!locked && live && current?.running));
  const i=Math.min(step,last);
  const names=(t.candidates||[]).join(" → ");
  const compact=t.candidates?.length>5?t.candidates.length+(en?" candidates":" 个候选节点"):names;
  const policy=tx(algorithms[t.algorithm]);
  const values=[t.rejected?"OPEN · 拒绝":t.before==="CLOSED"?"CLOSED · 放行":"半开探测","Playground.Ping",compact,
    policy+" · "+(t.node||"—"),t.endpoint||(tx("节点 ")+t.node),"ID "+t.requestId+" · JSON",tx("节点 ")+t.node+" · Ping",t.error?"RPC 错误":"ID "+t.responseId+tx(" · 已匹配")];
  if(t.error && last===5)values[5]=t.error.includes("deadline")?"等待响应超时":"传输失败";
  $("attempt").textContent=tx("调用 #")+t.number;
  label($("outcome"),status(t),t.error?"bad":"good");
  $("duration").textContent=stamp(t.at)+" · "+duration(t);
  cards.forEach((b,j)=>{
    b.querySelector("small").textContent=tx(j>last?"未观测到":values[j]||"—");
    b.classList.toggle("selected",i===j);
    b.classList.toggle("failed",!!t.error && j===last);
    b.classList.toggle("future",j>last || (!!timer && j>i));
    b.classList.toggle("end",j>=last);
    b.setAttribute("aria-pressed",j===i);
    b.disabled=j>last;
  });
  if(!isReplay){
    $("replay").disabled=last===0;
    $("prev").disabled=i===0;
    $("next").disabled=i===last;
  }
  $("trace-mode").textContent=tx(timer?"慢放中":isReplay?"实测记录":locked?"已锁定":!live?"数据过期":current?.running?"实时采样":"已暂停");
  $("follow").hidden=isReplay||!locked;
  $("trace-mode").dataset.tone=!isReplay && (locked||!live)?"wait":"";
  const short=s=>s?.length>32?s.slice(0,31)+"…":s;
  $("path-summary").textContent=t.error || "Ping("+JSON.stringify(short(t.request.message))+") → "+tx("节点 ")+t.node+" → "+JSON.stringify(short(t.reply.echo));
  $("path-summary").title=t.error||t.reply.echo;
  $("detail-heading").textContent="0"+(i+1)+"  "+stages[i][1];
  const path=[
    ["熔断器在调用客户端之前检查状态。拒绝时不选址，也不会分配 TCP 请求 ID。",["breaker","recovery"],"调用前",t.before,"调用后",t.after],
    ["Client.Call 创建请求并进入拦截器链。请求尚未写入 TCP，此时还没有传输 ID。",["call","chain"],"方法","Playground.Ping","超时","500 ms"],
    ["客户端优先读取实例缓存，etcd Watch 在后台更新它。这里只展示本次 Pick 收到的真实顺序。",["discover","watch","registry"],"候选顺序",names,"候选数",t.candidates?.length],
    [{random:"随机从实际候选列表抽取一个实例。短时间内各节点的调用次数可能不同。","round-robin":"轮询器先递增计数器，再对候选数量取余。节点重新加入后，列表顺序可能改变。","weighted-round-robin":"根据节点权重展开轮询序列。权重越大，在一轮中占用的位置越多。","consistent-hash":"请求携带哈希键，负载均衡器沿哈希环选择节点。候选和键不变时，目标保持稳定。"}[t.algorithm],[t.algorithm,"pool"],t.key?"哈希键":t.weights?"节点权重":"候选顺序",t.key||(t.weights && [...t.candidates].map(n=>n+" "+t.weights[nodeIndex(n)]).join(" · "))||names,"选址结果",t.endpoint?t.node+" · "+t.endpoint:t.node],
    ["选中节点后，客户端按地址获取连接。有空闲连接时可以复用，否则按池限制创建连接。",["pool","reuse"],t.endpoint?"目标地址":"目标节点",t.endpoint||t.node,"每地址上限","1 个连接"],
    ["传输层为每条连接独立分配 ID。编码器将 JSON 消息体与 20 字节固定头拼接，等待相同 ID 的响应。",["send","frame","header"],"请求 ID",t.requestId,"帧头","0xCAFE · v1 · JSON"],
    ["服务端按服务名和方法名分派请求。Ping 解码参数，检查故障目标，再返回节点名和消息。",["handler","server"],"服务进程",t.node,"结果",t.reply?"已回显":"服务端报错"],
    ["读循环用响应头的 RequestID 查找等待中的调用，唤醒对应的请求方。服务端错误会被客户端转换为 Go 错误。",["receive","send"],"请求 ID",t.requestId,"响应 ID",t.responseId||"错误响应未暴露 ID"]
  ][i];
  $("description").textContent=tx(path[0]);
  $("evidence").replaceChildren();
  for(const j of [2,4]){
    const row=document.createElement("div"),dt=document.createElement("dt"),dd=document.createElement("dd");
    dt.textContent=tx(path[j]);dd.textContent=tx(path[j+1]??"—");row.append(dt,dd);$("evidence").append(row);
  }
  $("request").textContent=t.request?JSON.stringify(t.request,null,2):tx("熔断器已在本地拒绝，未创建 RPC 请求。");
  $("response").textContent=t.error||JSON.stringify(t.reply,null,2);
  if($("library").hidden)sources(path[1]);
}

function updateHistory(){
  const list=$("history");
  historySnapshot=samples.slice();
  const options=[new Option("跟随最新请求","")];
  const seen=new Set();
  for(const t of [locked,samples.find(t=>t.error&&!t.rejected),samples.find(t=>t.rejected),...samples.slice(0,40)]){
    if(!t || seen.has(t.number))continue;
    seen.add(t.number);
    options.push(new Option("#"+t.number+" · "+(t.node||"本地")+" · "+status(t)+" · "+duration(t),String(t.number)));
  }
  list.replaceChildren(...options);
  list.value=locked?String(locked.number):"";
}
function stopReplay(){
  if(!timer)return;
  clearInterval(timer);
  timer=null;
  $("replay").querySelector("span").textContent="逐步回放";
}
function choose(t){
  stopReplay();
  locked=t;
  if(!isReplay)updateHistory();
  showTrace();
}
function selectStep(i){
  if(isReplay)player.pause();
  step=i;
  choose(locked||samples[0]);
}
$("follow").onclick=()=>choose(null);
if(!isReplay){
  $("history").onpointerdown=updateHistory;
  $("history").onfocus=updateHistory;
  $("history").onchange=e=>{
    const id=Number(e.target.value);
    choose(id?historySnapshot.find(t=>t.number===id)||samples.find(t=>t.number===id)||locked:null);
  };
  $("prev").onclick=()=>selectStep(Math.min(step,lastStep(locked||samples[0]))-1);
  $("next").onclick=()=>selectStep(step+1);
  $("replay").onclick=()=>{
    if(timer){stopReplay();showTrace();return}
    selectStep(0);
    if(!lastStep(locked))return;
    $("replay").querySelector("span").textContent="停止回放";
    timer=setInterval(()=>{
      if(++step>=lastStep(locked))stopReplay();
      showTrace();
    },1350);
    showTrace();
  };
}

function showPage(){
  stopReplay();
  const tabs=[...root.querySelectorAll("#pages a")];
  const active=tabs.find(a=>!a.hidden && a.hash===location.hash)||tabs[0];
  for(const a of tabs){
    $(a.hash.slice(1)).hidden=a!==active;
    a.setAttribute("aria-current",a===active?"page":"false");
  }
  $("subtitle").textContent={
    "#journey":"跟随一次 Ping，从客户端选址到服务端响应，逐步查看数据和 Go 源码。",
    "#monitor":"调整集群规模，观察服务注册、流量分配与熔断恢复。",
    "#library":"从框架源码了解服务发现、负载均衡和 TCP 请求处理。"
  }[active.hash];
  const lib=!$("library").hidden;
  const comparing=active.hash==="#compare";
  body.classList.toggle("comparing",comparing);
  if(isReplay){
    if (comparing || lib) player.pause();
    if (comparing) {
      $("subtitle").textContent="对照四种策略的真实选址，观察流量分布和节点摘除后的变化。";
      comparison.open();
    } else comparison.pause();
    if (!lib && !comparing) $("subtitle").textContent=active.hash==="#monitor"
      ?"回看集群的服务注册、流量分配与熔断恢复。"
      :"从一次真实的 Ping 出发，对照请求、响应与 Go 源码。";
  }
  $("subtitle").textContent=tx($("subtitle").textContent);
  body.classList.toggle("reading",lib);
  $(lib?"library-slot":"snippet-slot").append($("snippet"));
  $("source-choice").hidden=lib;
  if(!lib) $("source-choice").dataset.list="";
  if(lib)showSource(sourceID||"call");
  else if(samples.length)showTrace();
  if(!env.root) window.scrollTo(0,0);
  else player.syncLocation();
}
let historySnapshot=[];
window.addEventListener("hashchange",showPage,listenerOptions);
showPage();
if(isReplay) {
  env.signal?.addEventListener("abort",()=>{comparison.pause();player.destroy()},{once:true});
  env.ready=player.init();
}
else {
  $("live-json").href="api/state";
  loadSources();
  connect();
}
