"use strict";

// The standalone page uses the document. A site embed owns one shadow tree.
const env = typeof rpcMount === "undefined" ? {} : rpcMount;
const root = env.root || document;
const body = env.body || document.body;
const $ = id => root.getElementById(id);
const isReplay = !!env.root || document.documentElement.dataset.mode === "replay";
const en = env.locale === "en";
const tx = value => env.messages?.[value] ?? value;
const asset = env.asset || (path => path);
const listenerOptions = {signal: env.signal};
const svgNS = "http://www.w3.org/2000/svg";
const clock = new Intl.DateTimeFormat("zh-CN", {
  hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23"
});
const stamp = date => isReplay ? "+"+(date/1000).toFixed(3)+" s" : clock.format(new Date(date));
const pct = ratio => ratio == null ? "—" : Number((ratio * 100).toFixed(1)) + "%";
let current, stream, lastFrame, live = false, pending = "", error = "", eventKey = "";
let generation = 0;

function label(el, text, tone = "") {
  text = tx(text);
  if (el.textContent !== text) el.textContent = text;
  el.dataset.tone = tone;
}

function svg(tag, attrs) {
  const el = document.createElementNS(svgNS, tag);
  for (const [k, v] of Object.entries(attrs)) el.setAttribute(k, v);
  return el;
}

// Animate only routes that are receiving calls. Each dot represents a flow,
// not an individual RPC (the feed contains aggregate counters).
let routes=[], replayNode;
function buildNodes(count) {
  const big=count>5;
  $("matrix").hidden=!big;
  $("nodes").hidden=$("wires").hidden=big;
  if(big){
    if($("cells").childElementCount!==count){
      $("cells").replaceChildren(...Array.from({length:count},(_,i)=>{
        const b=document.createElement("button");
        b.onclick=()=>{
          if(!current)return;
          if(isReplay){
            replayNode=current.nodes[i].name;
            renderMatrix(current);
            return;
          }
          if(current.down)return;
          $("victim").value=current.nodes[i].name;
          $("victim").onchange();
        };
        return b;
      }));
    }
    return;
  }
  if (count === routes.length) return;
  $("nodes").replaceChildren();
  const canvas = $("nodes").closest(".canvas");
  canvas.dataset.count = count;
  $("nodes").style.gridTemplateColumns = "repeat("+count+", minmax(0,1fr))";
  const wires = $("wires").querySelector("svg");
  wires.replaceChildren();
  routes=Array.from({length:count},(_,index)=>{
    const x = (index+.5)*600/count;
    const path=svg("path",{d:"M300 0V37H"+x+"V80"});
    wires.append(path);
    const dot = svg("circle", {class: "packet", r: 4, hidden: ""});
    dot.append(svg("animateMotion", {path: path.getAttribute("d"), dur: "1.7s",
      begin: "-" + (index * .31) + "s", repeatCount: "indefinite"}));
    path.parentElement.append(dot);
    const card = $("card").content.firstElementChild.cloneNode(true);
    for (const name of ["进程", "注册", "候选"]) {
      const status = document.createElement("span");
      const icon = svg("svg", {"aria-hidden": "true"});
      icon.append(svg("use", {href: "#info"}));
      status.append(icon, tx(name));
      card.querySelector(".statuses").append(status);
    }
    $("nodes").append(card);
    return {path, dot, card};
  });
}
function affected(node,v) {return v.fault && (!v.settings.target || v.settings.target===node.name)}
function renderNode(node, index, v) {
  const {card, dot, path} = routes[index];
  const active = (live || isReplay) && v.running && v.breaker.state !== "OPEN" && node.candidate && node.picks > 0;
  const bad = !node.running || (affected(node,v) && v.settings.scenario!=="slow");
  path.setAttribute("class", active ? (bad ? "failed" : "active") : "");
  dot.toggleAttribute("hidden", !active || (isReplay && !player.playing));
  dot.style.fill = bad ? "#e05263" : "";
  card.classList.toggle("down", !node.running);
  card.querySelector("b").textContent = tx("节点 ") + node.name;
  const status = card.querySelector(".node-head span");
  if (!live && !isReplay) label(status, "上次状态");
  else if (!node.running) label(status, "已停止", "bad");
  else if (node.registered == null) label(status, "注册未知", "wait");
  else if (!node.registered || !node.candidate) label(status, "接入中", "wait");
  else if (affected(node,v)) label(status, scenarios[v.settings.scenario], "bad");
  else label(status, "在线", "good");
  card.querySelector("strong").textContent = pct(node.share);
  card.querySelector(".track div").style.width = 100 * (node.share ?? 0) + "%";
  const counts = card.querySelector(".counts");
  counts.textContent = en ? "Picks "+node.picks : "选中 " + node.picks + " 次";
  const success = document.createElement("span");
  success.textContent = en ? "OK "+node.success : "成功 " + node.success + " 次";
  counts.append(success);
  const states = [node.running, node.registered, node.candidate];
  const times = [v.timestamp, v.registryAt, v.pickAt];
  card.querySelectorAll(".statuses span").forEach((el, i) => {
    const ok = states[i];
    const desc = el.textContent + (en ? ": " : "：") + tx(ok == null ? "未知" : ok ? "是" : "否") + " · " + stamp(times[i]);
    el.title = desc;
    el.setAttribute("aria-label", desc);
    el.querySelector("svg").dataset.tone = ok == null ? "wait" : ok ? "good" : "bad";
    el.querySelector("use").setAttribute("href", ok == null ? "#info" : ok ? "#ok" : "#fail");
  });
}

function renderMatrix(v){
  if(!v || v.nodes.length<=5)return;
  const selected=isReplay ? replayNode||v.traces[0]?.node||v.nodes[0].name : $("victim").value;
  const count=key=>v.nodes.filter(n=>n[key]).length;
  $("membership").textContent=en
    ?"Running "+count("running")+" · Registered "+(v.nodes[0].registered==null?"—":count("registered"))+" · Candidates "+count("candidate")
    :"进程 "+count("running")+" · 注册 "+(v.nodes[0].registered==null?"未知":count("registered"))+" · 候选 "+count("candidate");
  v.nodes.forEach((n,i)=>{
    const b=$("cells").children[i];
    const bad=!n.running||affected(n,v);
    const status=!live&&!isReplay?"上次状态":!n.running?"已停止":bad?scenarios[v.settings.scenario]:!n.registered||!n.candidate?"同步中":n.picks?"有选址":"无选址";
    b.dataset.state=!live&&!isReplay?"idle":bad?"bad":!n.registered||!n.candidate?"wait":n.picks?"hit":"idle";
    if(b.textContent!==n.name)b.textContent=n.name;
    b.title=en?"Node "+n.name+" · "+tx(status)+" · Picks "+n.picks:"节点 "+n.name+" · "+status+" · 选中 "+n.picks+" 次";
    b.setAttribute("aria-label",b.title);
    b.setAttribute("aria-pressed",n.name===selected);
    b.disabled=!isReplay && !!v.down && n.name!==selected;
    if(n.name===selected){
      const yes=x=>en?(x==null?"—":x?"yes":"no"):x==null?"未知":x?"是":"否";
      $("node-info").textContent=en
        ?"Node "+n.name+" · "+tx(status)+" · Registered "+yes(n.registered)+" · Candidate "+yes(n.candidate)+" · Picks "+n.picks+" · Successes "+n.success+" · Share "+pct(n.share)
        :"节点 "+n.name+" · "+status+" · 注册 "+yes(n.registered)+" · 候选 "+yes(n.candidate)+" · 选中 "+n.picks+" 次 · 成功 "+n.success+" 次 · 占比 "+pct(n.share);
    }
  });
}
function renderGauge(b) {
  const rate = b.failureRate;
  const state = b.state;
  label($("state"), state, state === "CLOSED" ? "good" : state === "OPEN" ? "bad" : "wait");
  $("percent").textContent = pct(rate);
  $("rate-label").textContent = tx(state === "OPEN" || !current.running ? "最近失败率" : "失败率");
  $("threshold").textContent = "≥ " + pct(b.threshold);
  $("interval").textContent = b.windowSeconds + (en ? " s" : " 秒");
  $("cooldown").textContent = b.cooldownSeconds + (en ? " s" : " 秒");
  const dial = $("dial");
  if (dial.dataset.rate === String(rate)) return;
  dial.dataset.rate = rate;
  dial.replaceChildren();
  const rotate = x => "rotate(" + (x * 180 - 90) + " 124 122)";
  for (let i = 0; i < 56; i++) {
    const x = (i + .5) / 56;
    const color = x < b.threshold ? (x < rate ? "#15ac87" : "#aae6d3")
      : x < .75 ? (x < rate ? "#eb9a36" : "#f9d596") : (x < rate ? "#e14c62" : "#f5b1b8");
    dial.append(svg("rect", {x:121.9, y:13, width:4.2, height:17, rx:2.1, fill:color, transform:rotate(x)}));
  }
  dial.append(svg("path", {d:"M124 4v30", transform:rotate(b.threshold), stroke:"#ae7021", "stroke-width":2}));
  dial.append(svg("circle", {cx:124,cy:21.5,r:7.5,fill:"var(--ink)",stroke:"var(--paper)","stroke-width":3,transform:rotate(rate)}));
}

function describe(v) {
  const b = v.nodes.find(n=>!n.running), state = v.breaker.state;
  let note = en ? tx(algorithms[v.settings.algorithm])+" · "+v.nodes.length+" nodes." : "客户端使用"+algorithms[v.settings.algorithm]+"分配请求，当前有 "+v.nodes.length+" 个候选节点。";
  let flow = ["流量运行中", "good"];
  let breaker = "熔断器关闭，请求正常放行";
  if (!live && !isReplay) {
    note = "当前显示上次收到的数据，连接恢复后将自动更新。";
    flow = ["数据已过期", "wait"];
    breaker = "正在等待新的状态快照";
  } else if (b) {
    note = en ? "Node "+b.name+" stopped. "+(v.canRestart ? "The registry and client have removed it." : "Waiting for lease expiry and the client watch to update.") : b.name+" 已退出，"+(v.canRestart ? "注册和候选列表已移除该节点。" : "正在等待租约过期和 Watch 更新。");
    flow = [en ? "Node "+b.name+" offline" : "节点 "+b.name+" 离线","wait"];
    if(state==="OPEN") breaker="熔断中，等待下一次探测";
  } else if (!v.running) {
    note = "流量已暂停，最近 3 秒的统计将逐步归零。";
    flow = ["已暂停", ""];
    breaker = "等待恢复流量";
  } else if (state === "OPEN") {
    note = v.fault ? "清除故障后，等待下一次半开探测。" : "冷却结束后的下一次调用将触发探测。";
    flow = ["已熔断", "bad"];
    breaker = "请求在本地被拒绝，不再选址";
  } else if (state === "HALF_OPEN") {
    note = "熔断器正在探测服务，连续两次成功后恢复正常流量。";
    flow = ["探测中", "wait"];
    breaker = "半开状态，逐个放行探测请求";
  } else if (v.fault) {
    note = en ? "All nodes return errors. Watch the failure rate and breaker state." : faultLabel(v)+"，观察调用耗时、失败率和熔断状态。";
    flow = ["故障注入中", "bad"];
    breaker = "请求仍在放行，正在统计失败率";
  } else if (v.nodes.some(n => n.registered == null)) {
    note = "暂时无法读取 etcd，候选状态取自客户端最近一次选址。";
    flow = ["注册未知", "wait"];
  } else if (v.nodes.some(n=>!n.registered||!n.candidate) || !v.canConfigure) {
    note = "等待注册表和客户端候选列表同步。";
    flow = ["同步中","wait"];
  } else if (!v.canInject) {
    note = "连续健康运行 2 秒后可调整节点或开始故障实验。";
  }
  if(v.canInject && v.nodes.length===1)note="仅剩一个节点，请先扩容再测试宕机。";
  const hint=!live || (v.canInject && v.nodes.length>1) ? "" : note;
  if($("hint").textContent!==hint)$("hint").textContent=hint;
  label($("flow"), ...flow);
  note = tx(note);
  if ($("explain").textContent !== note) $("explain").textContent = note;
  $("breaker-text").textContent = tx(breaker);
}

const kinds = {config:"实验配置",scale:"节点伸缩",control:"控制操作", traffic:"流量", process:"节点进程", candidates:"客户端选址", registry:"服务注册", breaker:"熔断状态"};
const messages = {started:"集群已就绪，开始发送请求", start:"恢复流量", pause:"暂停流量",
  inject:"开始注入故障",clear:"清除故障",
  OPEN:"OPEN · 熔断器打开，开始本地拒绝",HALF_OPEN:"HALF_OPEN · 放行探测请求",CLOSED:"CLOSED · 探测成功，恢复正常调用"};

function summarize(text){
  const names=text.split(",").filter(Boolean);
  return names.length>8 ? names.length+(en?" nodes":" 个节点") : names.join(en ? ", " : "、");
}
function renderEvents(events) {
  const filter = $("filter").value;
  const key = filter + JSON.stringify(events);
  if (key === eventKey) return;
  eventKey = key;
  const rows = [];
  for (const e of events.slice().reverse()) {
    const kind = ["traffic","scale","config"].includes(e.kind) ? "control" : e.kind;
    if (filter && kind !== filter) continue;
    const li = document.createElement("li");
    const time = document.createElement("time"), tag = document.createElement("span"), msg = document.createElement("div");
    if (!isReplay) time.dateTime = e.timestamp;
    time.textContent = isReplay ? stamp(e.timestamp) : stamp(e.timestamp) + "." + String(new Date(e.timestamp).getMilliseconds()).padStart(3,"0");
    tag.dataset.kind = kind;
    tag.textContent = tx(kinds[kind] || kind);
    msg.textContent = tx(messages[e.message] || e.message);
    if(e.kind==="scale") msg.textContent="节点数量 "+e.message;
    if(e.message.startsWith("ready ")) msg.textContent=tx("注册与候选列表已同步，调用成功 · ")+summarize(e.message.slice(6));
    if(e.message.endsWith(" exited")) msg.textContent=tx("节点 ")+e.message.split(" ")[0]+tx(" 进程已退出");
    if(e.message.startsWith("kill ")) msg.textContent=tx("停止节点 ")+e.message.slice(5);
    if(e.message.startsWith("restart ")) msg.textContent=tx("重启节点 ")+e.message.slice(8);
    if (kind === "registry" || kind === "candidates") {
      msg.textContent = tx(kind === "registry" ? "etcd 注册列表" : "客户端候选列表") +
        (e.message === "unknown" ? "暂不可用" : tx("更新为 ") + (summarize(e.message) || "空"));
    }
    li.append(time,tag,msg);
    rows.push(li);
  }
  if (!rows.length) {
    const empty = document.createElement("li");
    empty.className = "empty";
    empty.textContent = tx("暂无此类事件");
    rows.push(empty);
  }
  $("events").replaceChildren(...rows);
}

function controls() {
  if (isReplay) return;
  const v = current;
  const down = v?.down;
  labControls(v);
  function set(id, icon, text, allowed) {
    const btn = $(id);
    btn.disabled = !live || !v?.ready || !!pending || !allowed;
    btn.querySelector("use").setAttribute("href","#"+icon);
    btn.querySelector("span").textContent = pending === id ? "处理中…" : text;
  }
  set("traffic", v?.running ? "pause" : "play", v?.running ? "暂停流量" : "启动流量", !v?.running || v.canPause);
  set("node", down ? "undo" : "power", down ? "重启节点 "+down : "停止节点 "+$("victim").value, down ? v.canRestart : v?.canInject && v.nodes.length>1);
  set("fault", v?.fault ? "undo" : "bolt", v?.fault ? "清除故障" : "注入故障", v?.fault || v?.canInject);
  const message = !live ? "实时连接中断，正在自动重连。请确认本地 RPC 服务仍在运行。" : error;
  $("warning").hidden = !message;
  if ($("warning").textContent !== message) $("warning").textContent = message;
}

function render(v) {
  if (!isReplay) $("time").textContent = stamp(v.timestamp);
  $("rate").textContent = Number(v.traffic.attemptsPerSecond.toFixed(1));
  for (const key of ["success","failed","rejected"]) $(key).textContent = v.traffic[key];
  buildNodes(v.nodes.length);
  renderLab(v);
  if(v.nodes.length>5)renderMatrix(v);
  else v.nodes.forEach((node,i) => renderNode(node,i,v));
  renderGauge(v.breaker);
  describe(v);
  renderEvents(v.events);
  controls();
}

function stale() {
  if (!live && $("connection").textContent === "重连中") return;
  live = false;
  label($("connection"),"重连中","wait");
  if (current) render(current);
  else controls();
}

function accept(v) {
  if (current && v.seq <= current.seq) return;
  current = v;
  render(v);
}

function connect() {
  lastFrame = performance.now();
  stream = new EventSource("api/events");
  // A restarted server starts its sequence at 1. Ignore responses to old commands.
  stream.onopen = () => { generation++; current = null; };
  stream.onmessage = e => {
    const v = JSON.parse(e.data);
    lastFrame = performance.now();
    live = true;
    label($("connection"),"本地实时","good");
    accept(v);
  };
  stream.onerror = stale;
}
if (!isReplay) setInterval(() => {
  if (performance.now() - lastFrame <= 2000) return;
  stale();
  // Let EventSource handle ordinary retries. Replace a stalled or closed stream.
  if (stream.readyState !== EventSource.CONNECTING) {
    stream.close();
    connect();
  }
}, 250);

async function command(id, path, payload) {
  if (isReplay) return;
  const session = generation;
  pending = id;
  error = "";
  controls();
  try {
    const res = await fetch("api/"+path, {method:"POST", headers:{"Content-Type":"application/json"},
      body:JSON.stringify(payload), signal:AbortSignal.timeout(5000)});
    const v = await res.json();
    if (!res.ok) throw new Error(res.status === 409 ? "操作冲突，请检查节点端口并等待集群稳定后重试。" : "配置无效，请检查参数后重试。");
    if (generation === session) {accept(v);return v;}
  } catch (err) {
    if (generation === session) error = err.name === "Error" ? err.message : "未能确认操作结果，请检查实时状态后再试。";
  } finally {
    pending = "";
    controls();
  }
}
if (!isReplay) {
$("traffic").onclick = () => command("traffic","traffic",{running:!current.running});
$("node").onclick = () => command("node","nodes/"+(current.down || $("victim").value),{running:!!current.down});
$("fault").onclick = () => command("fault","fault",{enabled:!current.fault});
}
$("filter").onchange = () => renderEvents(current?.events || []);
$("help").onclick = () => $("guide").showModal();
$("dismiss").onclick = () => $("guide").close();
