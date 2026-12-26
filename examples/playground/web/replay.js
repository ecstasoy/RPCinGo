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
  const results = {"rpc-error":"请求 B 失败","injected-error":"服务端返回错误",rejected:"客户端本地拒绝"};
  let milestones = [], activeStop;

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
    locked = null;
    current = view(scenario,i);
    render(current);
    seek.value = i;
    seek.setAttribute("aria-valuetext",en ? "Call "+call.number+", "+seconds(f.atUs)+" seconds" : "调用 "+call.number+"，"+seconds(f.atUs)+" 秒");
    $("elapsed").textContent = seconds(f.atUs)+" / "+seconds(end)+" s";
    const active = milestones.findLast(stop=>stop.i<=i);
    if (active!==activeStop) {
      activeStop?.button.removeAttribute("aria-current");
      active?.button.setAttribute("aria-current","step");
      activeStop = active;
    }
    $("call-index").textContent = "#"+call.number+" / "+frames.length;
    label($("call-result"),results[call.outcome] || (en?"Node "+call.node+" replied":"节点 "+call.node+" 响应成功"),
      call.outcome==="success"?"good":"bad");
    $("call-duration").textContent = duration(call);
    $("call-context").textContent = explain(f);
    if (!animation) syncLocation();
    $("run-play").querySelector("span").textContent = tx(animation?"暂停":"播放");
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
    function tick(now) {
      const until = frames[from].atUs + (now-start)*1000;
      let i = index;
      while (frames[i+1]?.atUs <= until) i++;
      if (i === frames.length-1) animation = 0;
      else animation = requestAnimationFrame(tick);
      if (i !== index || !animation) paint(i);
    }
    animation = requestAnimationFrame(tick);
    paint(from);
  }

  // The independent registry poll and client watch can report removal in
  // either order. Derive both the ordering and shared stops from this run.
  function chapters(x, initial) {
    const frames = x.frames, stops = new Map();
    function add(title, predicate) {
      const i = frames.findIndex(predicate);
      if (i<0) return;
      const at = frames[i].atUs;
      const stop = stops.get(at) || {i, labels:[]};
      stop.labels.push(tx(title));
      stops.set(at,stop);
    }
    if (x.name==="failover" || x.name==="hash") {
      const down = frames.findIndex(f=>f.down==="B");
      add("B 宕机",f=>f.down==="B");
      add("移出候选集",f=>!f.nodes[1].candidate);
      if (x.name==="failover") {
        add("首次失败",f=>f.call.outcome==="rpc-error");
        add("注册表移除 B",f=>!f.nodes[1].registered);
        add("B 再次响应",(f,i)=>i>down && f.call.node==="B" && f.call.reply);
      } else {
        // When arriving from the ring, follow the chosen key if it moved.
        const chosen = frames[initial]?.call.key;
        const first = frames.find(f=>f.call.node==="B" && f.call.key===chosen) ||
          frames.find(f=>f.call.node==="B");
        if (first) {
          const key = first.call.key;
          const moved = frames.find(f=>f.call.key===key && f.call.node!=="B");
          add("首次选中 B",f=>f===first);
          add("同键仍选 B",f=>f!==first && f.call.key===key && f.call.node==="B");
          if (moved) add((en?"Key moves to ":"同键改投 ")+moved.call.node,f=>f===moved);
        }
      }
    } else if (x.name==="breaker") {
      add("注入错误",f=>f.fault);
      add("熔断开启",f=>f.breaker.state==="OPEN");
      add("首次拒绝",f=>f.call.outcome==="rejected");
      add("清除故障",f=>!f.fault && f.breaker.state==="OPEN");
      add("半开探测",f=>f.breaker.state==="HALF_OPEN");
      add("恢复放行",f=>f.call.before==="HALF_OPEN" && f.call.after==="CLOSED");
    }
    milestones = [...stops.values()].sort((a,b)=>a.i-b.i);
    const group = $("milestones");
    group.replaceChildren(...milestones.map(stop=>{
      const button = document.createElement("button");
      button.type = "button";
      button.textContent = stop.labels.join(en?" · ":"，");
      button.title = "#"+(stop.i+1)+" · "+seconds(frames[stop.i].atUs)+" s";
      button.setAttribute("aria-label",button.textContent+" · "+button.title);
      button.onclick = ()=>go(stop.i);
      stop.button = button;
      return button;
    }));
    group.dataset.count = milestones.length;
    group.hidden = !milestones.length;
  }

  function explain(f) {
    const c = f.call, b = f.nodes[1];
    if (scenario.name==="breaker") {
      if (c.after==="HALF_OPEN") return tx("第一次探测成功，再成功一次就恢复放行。");
      if (c.after==="OPEN") {
        if (c.before!=="OPEN") return tx("本次调用触发熔断。");
        return tx(f.fault?"请求在客户端被拒绝，没有发出 RPC。":"故障已清除，熔断器仍在等待冷却结束。");
      }
      if (f.fault) return tx("服务端正在返回注入的错误。");
      return tx(index>=milestones.at(-1)?.i?"两次探测均成功，已恢复正常调用。":"熔断器关闭，正常放行。");
    }
    if (scenario.name==="hash") {
      const key = c.key+" · ";
      const original = scenario.frames.find(frame=>frame.call.key===c.key);
      if (original.call.node!==c.node)
        return key+(en?"After B left, this key moved to "+c.node+".":"B 移除后，同一个键从 B 迁移到 "+c.node+"。");
      if (!f.down) {
        if (original!==f) return key+(en?"This key still routes to "+c.node+".":"同一个键仍选中节点 "+c.node+"。");
        return key+(en?"This key routes to "+c.node+".":"该键选中节点 "+c.node+"。");
      }
      if (!b.candidate && !b.registered)
        return key+(en?"B left the candidate list. This key stayed on "+c.node+".":"B 已移出候选集，该键仍由节点 "+c.node+" 处理。");
    } else if (scenario.name!=="failover") return "";
    if (!b.running) {
      if (b.candidate) return tx("B 已退出，客户端的候选列表中仍有 B。");
      return tx(b.registered?"客户端已移除 B，注册表的这次采样里仍有 B。":"客户端和注册表都已移除 B。");
    }
    if (!b.candidate) return tx("B 已重启，等待客户端更新候选列表。");
    return tx(index===milestones.at(-1)?.i?"B 重启后第一次成功响应请求。":"B 正在运行，客户端可以选中它。");
  }

  function failure(text) {
    $("warning").hidden = false;
    $("warning").textContent = tx(text);
    $("call-index").textContent = tx("记录不可用");
  }

  async function select(name, initial=0) {
    const id = ++request;
    pause();
    locked = null;
    current = null;
    samples = [];
    step = 3;
    $("transport").disabled = true;
    $("milestones").hidden = $("raw-data").hidden = $("warning").hidden = true;
    $("milestones").replaceChildren();
    activeStop = undefined;
    body.classList.add("no-record");
    $("call-index").textContent = tx("正在读取实验记录…");
    for (const field of ["call-result","call-duration","call-context"]) $(field).textContent = "";
    strategy.value=buttons.some(b=>b.dataset.run===name)?"":name;
    strategy.classList.toggle("chosen",!!strategy.value);
    for (const b of buttons) b.setAttribute("aria-pressed",b.dataset.run===name);
    try {
      const path = file(name);
      const x = await load(name);
      if (id!==request) return;
      scenario = x;
      seek.max = x.frames.length-1;
      $("raw-data").href = asset(path);
      chapters(x, initial);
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
