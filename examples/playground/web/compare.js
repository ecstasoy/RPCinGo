"use strict";

// Compare equal prefixes of four independent runs, never the rolling counters.
// The final pass of hash calls is recorded after B left the candidate set.
const comparison = (() => {
  let timer, loading = false, selectedKey, defaultKey;
  function selection() {
    if ($("compare-data").hidden || $("compare").hidden) return;
    return {sample: +seek.value, total:+seek.max, key:selectedKey===defaultKey ? undefined : selectedKey+1};
  }
  const seek = $("compare-seek");
  let nodes, count;
  function mark(el, node) {
    el.dataset.node = node;
    const i = nodes.indexOf(node);
    if (i>2) el.style.setProperty("--node","hsl("+Math.round(i*137.508%360)+" 52% 45%)");
    return el;
  }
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
    const many = nodes.length>3;
    if (many) {
      bar.classList.add("histogram");
      totals.classList.add("coverage");
      if (run.weights) title.title=nodes.map((name,i)=>name+" × "+run.weights[i]).join(" · ");
    }
    for(const node of nodes) {
      const part = element("span");
      if (!many) totals.append(element("span"));
      bar.append(mark(part,node));
    }
    const split = element("div",undefined,"split");
    split.append(bar,totals);
    row.append(title,strip,split);
    $("compare-rows").append(row);
    return n=>{
      const calls = run.frames.slice(0,n).map(f=>f.call);
      strip.replaceChildren(...calls.slice(-12).map(c=>{
        const cell = element("span",c.node);
        mark(cell,c.node);
        cell.title = "#"+c.number+" → "+c.node;
        return cell;
      }));
      const counts = Object.fromEntries(nodes.map(node=>[node,0]));
      for (const call of calls) counts[call.node]++;
      const peak = Math.max(...Object.values(counts));
      nodes.forEach((node,i)=>{
        const part=bar.children[i];
        const text=node+" "+counts[node];
        part.title=text+" · "+pct(counts[node]/n);
        if (many) {
          part.style.height=counts[node]*100/peak+"%";
        } else {
          part.style.width=counts[node]*100/n+"%";
          totals.children[i].textContent=text;
          totals.children[i].title=part.title;
        }
      });
      if (many) {
        const covered=nodes.filter(node=>counts[node]>0).length;
        totals.textContent=(en?"Hit ":"覆盖 ")+covered+"/"+nodes.length+(en?" · Max ":" · 最高 ")+peak;
      }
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
    const path = (r,a)=>point(r,a).map(x=>x.toFixed(2)).join(" ");
    graphic.replaceChildren();
    for (const [radius,removed] of [[113,false],[89,true]]) {
      const lines = Object.fromEntries(nodes.map(node=>[node,""]));
      const positions = run.ring.filter(p=>!removed || p.node!=="B");
      const hit = positions.find(p=>p.position>=before.position) || positions[0];
      for(const p of positions) {
        const a = angle(p.position);
        lines[p.node] += "M"+path(radius-6,a)+"L"+path(radius+6,a);
      }
      for(const node of nodes) {
        const ticks = svg("path",{d:lines[node],"data-node":node,"stroke-width":1.45});
        graphic.append(mark(ticks,node));
      }
      const [cx,cy] = point(radius,angle(hit.position));
      graphic.append(mark(svg("circle",{cx,cy,r:5,"stroke-width":2}),hit.node));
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
    $("moved").textContent = en ? moved.length+" of "+count+" keys moved" : count+" 个键中有 "+moved.length+" 个迁移";
    $("ring-caption").textContent = en
      ? "Each tick is a virtual node. Follow the key clockwise to the next tick. Removing B leaves "+(nodes.length-1)+" nodes."
      : "每条刻度代表一个虚拟节点。从键的位置顺时针找到第一个刻度，即为选址结果。摘除 B 后还剩 "+(nodes.length-1)+" 个节点。";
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
      nodes=runs[0].frames[0].nodes.map(node=>node.name);
      const total=runs[0].frames.length;
      count=total/3;
      seek.max=total;
      $("compare-params").textContent=nodes.length+(en?" nodes · ":" 个节点 · ")+total+(en?" calls per policy":" 次调用 / 策略")+" · "+runs[0].rate+" req/s";
      const weights=nodes.length===3?"3 : 2 : 1":nodes.length%3?"3,2,1 … 2":"3,2,1 …";
      const hints=en ? ["In sequence","Uniform draw","Weights "+weights,count+" keys × 3"] : ["依次轮转","等概率抽取","权重 "+weights,count+" 个键 × 3 轮"];
      $("compare-rows").replaceChildren();
      $("key-grid").replaceChildren();
      const rows=runs.map((run,i)=>buildRow(run,hints[i]));
      function paint(n) {
        seek.value=n;
        $("compare-count").textContent=n+" / "+total;
        for(const row of rows) row(n);
        if(n===total) pause();
        else if(!timer) player.syncLocation();
      }
      seek.oninput=()=>{pause();paint(+seek.value)};
      $("compare-play").onclick=()=>{
        if (timer) return pause();
        if (seek.value===seek.max) paint(1);
        $("compare-play").textContent=tx("暂停");
        timer=setInterval(()=>paint(+seek.value+1),Math.min(110,16000/total));
      };
      document.addEventListener("visibilitychange",()=>{if(document.hidden)pause()},listenerOptions);
      buildRing(runs[3]);
      const n=Number(new URLSearchParams(location.search).get("sample"));
      paint(Number.isInteger(n) && n>=1 && n<=total ? n : total);
      pause();
      $("compare-status").hidden=true;
      $("compare-data").hidden=false;
      player.syncLocation();
    } catch {
      $("compare-status").textContent=en?"Comparison unavailable. Check the recordings and retry.":"对比数据不可用，请检查录制文件后重试。";
    } finally {loading=false}
  }
  return {open,pause,selection};
})();
