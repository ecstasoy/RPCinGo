"use strict";

// Static pages share the Live renderers. Only data observed by the selected
// completion enters the view, even when seeking backwards across a failure.
const player = (() => {
  const buttons = [...root.querySelectorAll("#experiments button")];
  const strategy = $("strategy");
  const runs = new Map();
  const errors = {"rpc-error":"节点 B 已退出，RPC 调用失败", "injected-error":"服务端返回注入的错误", rejected:"熔断器已在本地拒绝本次调用"};
  let manifest, scenario, index = 0, request = 0, animation = 0;
  const seconds = us => (us / 1e6).toFixed(2);
  const seek = $("seek");

  let size = 3;
  const file = name => "data/"+name+(size===3?"":"-"+size)+".json";
  function chooseSize() {
    const sizes = [...new Set(manifest.scenarios.map(s=>s.size))];
    const requested = Number(new URLSearchParams(location.search).get("nodes"));
    if (sizes.includes(requested)) size = requested;
    manifest.scenarios = manifest.scenarios.filter(s=>s.size===size);
    const group = $("replay-sizes");
    for (const n of sizes) {
      const b = document.createElement("button");
      b.textContent = n;
      b.setAttribute("aria-pressed", n===size);
      b.onclick = ()=>{
        if (n===size) return;
        const url = new URL(location.href);
        url.searchParams.set("nodes", n);
        if (scenario) url.searchParams.set("scenario", scenario.name);
        for (const key of ["call","sample","key"]) url.searchParams.delete(key);
        location.assign(url);
      };
      group.append(b);
    }
    group.hidden = false;
  }

  async function read(path) {
    const response = await fetch(asset(path), listenerOptions);
    if (!response.ok) throw new Error(path);
    const data = await response.arrayBuffer();
    if (manifest && crypto.subtle) {
      const sum = await crypto.subtle.digest("SHA-256", data);
      const hex = Array.from(new Uint8Array(sum), b => b.toString(16).padStart(2,"0")).join("");
      if (hex !== manifest.sha256[path]) throw new Error("checksum");
    }
    return JSON.parse(new TextDecoder().decode(data));
  }

  // Share the verified recordings between the comparison and individual timelines.
  async function load(name) {
    if (runs.has(name)) return runs.get(name);
    const entry = manifest.scenarios.find(s=>s.name===name);
    if (!entry) throw new Error(name);
    const pending = read(file(name)).then(x=>{
      if (x.name!==name || (manifest.version===3 && x.size!==size) || !x.frames?.length || x.frames.length!==entry.calls ||
          x.frames.some((f,i)=>f.call?.number!==i+1 || f.nodes?.length!==size || !f.breaker || !f.traffic || !(f.atUs>=0))) throw new Error(name);
      x.events = x.frames.flatMap((f,i)=>(f.events||[]).map(e=>({...e,frame:i,timestamp:e.atUs/1000})));
      return x;
    });
    runs.set(name,pending);
    try {return await pending} catch(e) {runs.delete(name);throw e}
  }

  function view(x, i) {
    const f = x.frames[i], c = f.call;
    const trace = {...c, weights:x.weights, at:c.startUs/1000, algorithm:x.algorithm, error:tx(errors[c.outcome]), rejected:c.outcome==="rejected"};
    const events = x.events.filter(e=>e.frame<=i);
    const synced = f.nodes.every(n=>n.registered===n.running && n.candidate===n.running);
    return {...f, traces:[trace], events, timestamp:f.atUs/1000, registryAt:f.registryAtUs/1000, pickAt:f.pickAtUs/1000,
      settings:{algorithm:x.algorithm,rate:x.rate,scenario:"error",target:""},
      running:true,canRestart:!!f.down && synced,canConfigure:synced,canInject:synced && !f.down && !f.fault};
  }

  function paint(i) {
    index = i;
    const frames = scenario.frames, f = frames[i], call = f.call;
    const end = frames.at(-1).atUs;
    stopReplay();
    locked = null;
    current = view(scenario,i);
    render(current);
    seek.value = i;
    seek.setAttribute("aria-valuetext",en ? "Call "+call.number+", "+seconds(f.atUs)+" seconds" : "调用 "+call.number+"，"+seconds(f.atUs)+" 秒");
    $("back-call").disabled = !i;
    $("next-call").disabled = i===frames.length-1;
    $("elapsed").textContent = seconds(f.atUs)+" / "+seconds(end)+" s";
    $("chapter").textContent = "#"+call.number+" / "+frames.length+" · "+
      (tx(errors[call.outcome]) || (en?"Node "+call.node+" replied":"节点 "+call.node+" 响应成功"))+" · "+duration(call);
    $("jump").value = "";
    if (!animation) syncLocation();
    $("run-play").querySelector("span").textContent = tx(animation?"暂停":i===frames.length-1?"重播":"播放");
    $("run-play").querySelector("use").setAttribute("href",animation?"#pause":"#play");
  }

  function syncLocation() {
    if (scenario && !env.signal?.aborted) env.onNavigate?.(scenario.name, index+1, location.hash, comparison.selection());
  }
  function pause() {
    if (!animation) return;
    cancelAnimationFrame(animation);
    animation = 0;
    paint(index);
  }
  function go(i) {
    pause();
    paint(i);
  }
  function play(from) {
    pause();
    const frames = scenario.frames;
    const start = performance.now();
    const speed = Number($("speed").value);
    function tick(now) {
      const until = frames[from].atUs + (now-start)*1000*speed;
      let i = index;
      while (frames[i+1]?.atUs <= until) i++;
      if (i === frames.length-1) animation = 0;
      else animation = requestAnimationFrame(tick);
      if (i !== index || !animation) paint(i);
    }
    animation = requestAnimationFrame(tick);
    paint(from);
  }

  function chapters(x) {
    const options = [new Option(tx("跳转到关键调用"),"")];
    function add(title, predicate) {
      const i = x.frames.findIndex(predicate);
      if (i>=0) options.push(new Option(tx(title)+" · #"+(i+1),String(i)));
    }
    if (x.name==="failover") {
      add("B 进程退出",f=>f.down==="B");
      add("首次调用失败",f=>f.call.outcome==="rpc-error");
      add("候选集移除 B",f=>!f.nodes[1].candidate);
      add("注册表移除 B",f=>!f.nodes[1].registered);
      const down = x.frames.findIndex(f=>f.down==="B");
      add("B 再次响应",(f,i)=>i>down && f.call.node==="B" && f.call.reply);
    } else if (x.name==="breaker") {
      add("注入错误",f=>f.fault);
      add("进入 OPEN",f=>f.breaker.state==="OPEN");
      add("首次本地拒绝",f=>f.call.outcome==="rejected");
      add("清除故障",f=>!f.fault && f.breaker.state==="OPEN");
      add("半开探测",f=>f.breaker.state==="HALF_OPEN");
      add("恢复放行",f=>f.call.before==="HALF_OPEN" && f.call.after==="CLOSED");
    } else if (x.name==="hash") {
      const keys = manifest.scenarios.find(s=>s.name==="baseline").calls/3;
      add("同键再次选址",f=>f.call.number===keys+1);
      add("B 进程退出",f=>f.down==="B");
      add("候选集移除 B",f=>!f.nodes[1].candidate);
      add(en?"Remap "+keys+" keys":"重新映射 "+keys+" 个键",f=>f.call.number===x.frames.length-keys+1);
    } else if (x.name==="random" || x.name==="weighted") {
      add("前 6 次调用",f=>f.call.number===6);
      add("前 30 次调用",f=>f.call.number===30);
      add(en?"All "+x.frames.length+" calls":"全部 "+x.frames.length+" 次调用",f=>f===x.frames.at(-1));
    } else {
      add("完成首轮选址",f=>f.call.number===size);
      add("轮询结束",f=>f===x.frames.at(-1));
    }
    $("jump").replaceChildren(...options);
    $("jump").hidden = options.length<2;
  }

  function failure(text) {
    $("warning").hidden = false;
    $("warning").textContent = tx(text);
    $("chapter").textContent = tx("记录不可用");
  }

  async function select(name, initial=0) {
    const id = ++request;
    pause();
    stopReplay();
    locked = null;
    current = null;
    samples = [];
    step = 3;
    $("transport").disabled = true;
    $("jump").hidden = $("raw-data").hidden = $("warning").hidden = true;
    body.classList.add("no-record");
    $("parameters").textContent = "";
    $("chapter").textContent = tx("正在读取实验记录…");
    strategy.value=buttons.some(b=>b.dataset.run===name)?"":name;
    strategy.classList.toggle("chosen",!!strategy.value);
    for (const b of buttons) b.setAttribute("aria-pressed",b.dataset.run===name);
    try {
      const path = file(name);
      const x = await load(name);
      if (id!==request) return;
      scenario = x;
      seek.max = x.frames.length-1;
      $("parameters").textContent = x.frames[0].nodes.length+tx(" 个节点 · ")+(strategy.value?"":tx(algorithms[x.algorithm])+tx(" · 目标 "))+x.rate+" req/s";
      $("raw-data").href = asset(path);
      chapters(x);
      paint(Math.min(initial,x.frames.length-1));
      body.classList.remove("no-record");
      $("transport").disabled = $("raw-data").hidden = false;
    } catch {
      if (id===request) failure("场景文件缺失或校验失败。请选择其他场景，或重新导出静态包。");
    }
  }

  async function init() {
    label($("connection"),"实测回放","good");
    body.classList.add("no-record");
    try {
      manifest = await read("manifest.json");
      if (![1,2,3].includes(manifest.version) || !manifest.sha256 || !Array.isArray(manifest.scenarios)) throw new Error("version");
      if (manifest.version===3) chooseSize();
      $("time").textContent = manifest.recordedAt.slice(0,10);
      env.signal?.throwIfAborted();
      loadSources();
      strategy.disabled=false;
      strategy.onchange=()=>select(strategy.value);
      const tab=root.querySelector('a[href="#compare"]');
      if(manifest.version>=2) tab.hidden=false;
      else for(const o of strategy.options) if(o.value && o.value!=="baseline")o.remove();
      showPage();
      for (const b of buttons) {
        b.disabled = false;
        b.onclick = ()=>select(b.dataset.run);
      }
      $("run-play").onclick = ()=>animation?pause():play(index===scenario.frames.length-1?0:index);
      $("rewind").onclick = ()=>play(0);
      $("back-call").onclick = ()=>go(index-1);
      $("next-call").onclick = ()=>go(index+1);
      $("speed").onchange = ()=>{if(animation)play(index)};
      $("jump").onchange = e=>{if(e.target.value!=="")go(Number(e.target.value))};
      seek.oninput = ()=>go(Number(seek.value));
      document.addEventListener("visibilitychange",()=>{if(document.hidden)pause()},listenerOptions);
      $("help").addEventListener("click",pause,listenerOptions);
      const params = new URLSearchParams(location.search);
      const name = manifest.scenarios.find(s=>s.name===params.get("scenario"))?.name;
      const call = Number(params.get("call"));
      await select(name || "baseline", Number.isSafeInteger(call) && call>0 ? call-1 : 0);
    } catch {
      failure("无法打开回放清单。请通过静态 HTTP 服务访问完整的导出目录。");
    }
  }
  function destroy(){request++;cancelAnimationFrame(animation);animation=0}
  return {init,read,load,select,pause,syncLocation,destroy,get playing(){return !!animation}};
})();
