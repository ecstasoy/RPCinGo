"use strict";

// Compare equal prefixes of four independent runs, never the rolling counters.
// The last 30 hash calls are a separate pass after B left the candidate set.
const comparison = (() => {
  let timer, loading = false, selectedKey, defaultKey;
  function selection() {
    if ($("compare-data").hidden || $("compare").hidden) return;
    return {sample: +seek.value, key:selectedKey===defaultKey ? undefined : selectedKey+1};
  }
  const seek = $("compare-seek");
  const nodes = ["A","B","C"];
  const count = 30;
  const element = (tag, text, cls) => {
    const el = document.createElement(tag);
    if (text !== undefined) el.textContent = text;
    if (cls) el.className = cls;
    return el;
  };
  function pause() {
    clearInterval(timer);
    timer = null;
    if (selection()) player.syncLocation();
    $("compare-play").textContent = tx(seek.value===seek.max ? "重播" : "播放");
  }
  async function inspect(name, number) {
    pause();
    await player.select(name,number-1);
    if (env.signal?.aborted) return;
    location.hash = "journey";
    $("player").scrollIntoView({block:"nearest"});
  }
  function buildRow(run, hint) {
    const row = element("div",undefined,"compare-row");
    const label = element("button",tx(algorithms[run.algorithm])+" ↗");
    label.onclick = ()=>inspect(run.name,+seek.value);
    const title = element("div");
    title.append(label,element("small",hint));
    const strip = element("div",undefined,"picks");
    const bar = element("div",undefined,"split-bar");
    const totals = element("div",undefined,"split-counts");
    for(const node of nodes) {
      const part = element("span");
      part.dataset.node = node;
      bar.append(part);
      totals.append(element("span"));
    }
    const split = element("div",undefined,"split");
    split.append(bar,totals);
    row.append(title,strip,split);
    $("compare-rows").append(row);
    return n=>{
      const calls = run.frames.slice(0,n).map(f=>f.call);
      strip.replaceChildren(...calls.slice(-12).map(c=>{
        const cell = element("span",c.node);
        cell.dataset.node = c.node;
        cell.title = "#"+c.number+" → "+c.node;
        return cell;
      }));
      const counts = nodes.map(node=>calls.filter(c=>c.node===node).length);
      nodes.forEach((node,i)=>{
        bar.children[i].style.width = counts[i]*100/n+"%";
        const text = node+" "+counts[i];
        totals.children[i].textContent = text;
        totals.children[i].title = text+" · "+pct(counts[i]/n);
      });
    };
  }

  function drawRing(run, i) {
    selectedKey=i;
    if(selection()) player.syncLocation();
    const graphic = $("ring");
    const before = run.frames[i].call;
    const after = run.frames.at(i-count).call;
    const angle = position=>position/4294967296*2*Math.PI;
    const point = (r,a)=>[130+r*Math.sin(a),130-r*Math.cos(a)];
    const path = (r,a)=>point(r,a).join(" ");
    graphic.replaceChildren();
    for (const [radius,removed] of [[113,false],[89,true]]) {
      const lines = {A:"",B:"",C:""};
      const positions = run.ring.filter(p=>!removed || p.node!=="B");
      const hit = positions.find(p=>p.position>=before.position) || positions[0];
      for(const p of positions) {
        const a = angle(p.position);
        lines[p.node] += "M"+path(radius-6,a)+"L"+path(radius+6,a);
      }
      for(const node of nodes) {
        const ticks = svg("path",{d:lines[node],"data-node":node,"stroke-width":1.45});
        graphic.append(ticks);
      }
      const [cx,cy] = point(radius,angle(hit.position));
      graphic.append(svg("circle",{cx,cy,r:5,"data-node":hit.node,"stroke-width":2}));
    }
    const a = angle(before.position);
    graphic.append(svg("path",{d:"M"+path(67,a)+"L"+path(128,a),stroke:"var(--ink)","stroke-width":1.4}));
    for(const [text,y,cls] of [[before.key,119,"ring-key"],[before.node+" → "+after.node,146,"ring-result"]]) {
      const el=svg("text",{x:130,y,"text-anchor":"middle",class:cls});
      el.textContent=text;
      graphic.append(el);
    }
    for (const [j,el] of [...$("key-grid").children].entries()) el.setAttribute("aria-pressed",i===j);
    const picks = [0,1,2].map(k=>run.frames[i+k*count].call.node).join(" · ");
    $("key-result").textContent = before.key+(en?"   Before  ":"   摘除前  ")+picks+(en?"   After  ":"   摘除后  ")+after.node;
    $("key-before").onclick = ()=>inspect("hash",before.number);
    $("key-after").onclick = ()=>inspect("hash",after.number);
  }
  function buildRing(run) {
    const moved = [];
    for(let i=0;i<count;i++) {
      const c = run.frames[i].call;
      const change = c.node!==run.frames.at(i-count).call.node;
      if(change) moved.push(i);
      const b = element("button",String(i+1).padStart(2,"0"),change?"migrated":"");
      b.setAttribute("aria-label",c.key+" · "+c.node+" → "+run.frames.at(i-count).call.node);
      b.onclick=()=>drawRing(run,i);
      $("key-grid").append(b);
    }
    $("moved").textContent = en ? moved.length+" of 30 keys moved" : "30 个键中有 "+moved.length+" 个迁移";
    $("ring-caption").textContent = en
      ? "Each tick is a virtual node. Follow the key clockwise to the next tick. Removing B leaves only A and C."
      : "每条刻度代表一个虚拟节点。从键的位置顺时针找到第一个刻度，即为选址结果。摘除 B 后，环上只剩 A 和 C。";
    defaultKey=moved[0]??0;
    const key=Number(new URLSearchParams(location.search).get("key"));
    drawRing(run,Number.isInteger(key) && key>=1 && key<=count ? key-1 : defaultKey);
  }
  async function open() {
    if (loading || !$("compare-data").hidden) return;
    loading=true;
    try {
      const runs=await Promise.all(["baseline","random","weighted","hash"].map(player.load));
      if (env.signal?.aborted) return;
      const hints = en ? ["In sequence","Uniform draw","Weights 3 : 2 : 1","30 keys × 3"] : ["依次轮转","等概率抽取","权重 3 : 2 : 1","30 个键 × 3 轮"];
      $("compare-rows").replaceChildren();
      $("key-grid").replaceChildren();
      const rows=runs.map((run,i)=>buildRow(run,hints[i]));
      function paint(n) {
        seek.value=n;
        $("compare-count").textContent=n+" / 90";
        for(const row of rows) row(n);
        if(n===90) pause();
      }
      seek.oninput=()=>{pause();paint(+seek.value)};
      $("compare-play").onclick=()=>{
        if (timer) return pause();
        if (seek.value===seek.max) paint(1);
        $("compare-play").textContent=tx("暂停");
        timer=setInterval(()=>paint(+seek.value+1),110);
      };
      document.addEventListener("visibilitychange",()=>{if(document.hidden)pause()},listenerOptions);
      buildRing(runs[3]);
      const n=Number(new URLSearchParams(location.search).get("sample"));
      paint(Number.isInteger(n) && n>=1 && n<=90 ? n : 90);
      pause();
      $("compare-status").hidden=true;
      $("compare-data").hidden=false;
    } catch {
      $("compare-status").textContent=en?"Comparison unavailable. Check the recordings and retry.":"对比数据不可用，请检查录制文件后重试。";
    } finally {loading=false}
  }
  return {open,pause,selection};
})();
