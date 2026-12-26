// Browser regression check for a statically hosted export. See the Playground README.
const assert = require("node:assert/strict");
const {chromium} = require("playwright-core");
const base = new URL(process.argv[2]);

async function check(browser) {
  const page = await browser.newPage({viewport:{width:1280,height:920}});
  page.setDefaultTimeout(4000);
  const errors = [], requests = [];
  page.on("pageerror", e => errors.push(e.message));
  await page.route("**/*", route => {
    const r = route.request();
    requests.push(r.url());
    if (!r.url().startsWith(base.href) || r.method()!=="GET" || r.url().includes("/api/")) {
      errors.push(r.method()+" "+r.url());
      return route.abort();
    }
    return route.continue();
  });
  const click = sel => page.locator(sel).click();
  const text = sel => page.locator(sel).textContent();
  const run = async name => {
    if (["failover","breaker"].includes(name)) await click('[data-run="'+name+'"]');
    else await page.selectOption("#strategy",name);
    await page.locator('#raw-data[href="data/'+name+'.json"]:visible').waitFor();
  };
  const stops = page.locator("#milestones button");
  const jump = async label => {
    const button = stops.filter({hasText:label});
    await button.click();
    assert.equal(await button.getAttribute("aria-current"), "step");
    assert.equal(await text("#run-play span"), "播放");
    assert.ok((await text("#chapter")).startsWith((await button.getAttribute("title")).split(" · ")[0]+" /"));
  };
  const seek = i => page.locator("#seek").evaluate((el,i)=>{
    el.value=i;
    el.dispatchEvent(new Event("input"));
  },i);

  await page.goto(base.href);
  await page.locator("#run-play:enabled").waitFor();
  assert.equal(await text("#attempt"), "调用 #1");
  assert.equal(await stops.count(),0);
  assert.equal(await page.locator("#jump").count(),0);
  assert.doesNotMatch(await page.locator("body").innerText(), /本地预览|录制时有未提交改动|流量按最近 3 秒统计/);
  assert.equal(await page.locator("#configure").isVisible(), false);
  assert.equal(await page.locator("#back-call,#next-call,#rewind,#speed,#parameters").count(),0);
  assert.equal(await page.locator("#replay:visible,.arrows:visible").count(),0);
  assert.equal(requests.some(x=>/(random|weighted|hash|failover|breaker)\.json/.test(x)), false);
  await page.locator("#source div").first().waitFor();
  assert.match(await page.locator("#github").getAttribute("href"), /blob\/[a-f0-9]{40}\/pkg\/loadbalancer\/roundrobin.go#L\d+$/);
  await seek(1);
  assert.equal(await text("#attempt"),"调用 #2");
  await seek(0);
  assert.equal(await text("#attempt"),"调用 #1");
  await click("#run-play");
  await page.waitForFunction(()=>Number(document.getElementById("seek").value)>3);
  await click("#run-play");
  const paused = await text("#attempt");
  await page.waitForTimeout(180);
  assert.equal(await text("#attempt"),paused);
  await seek(89);
  assert.equal(await text("#run-play span"),"播放");
  await click("#run-play");
  await page.waitForFunction(()=>Number(document.getElementById("seek").value)<89);
  await click("#stages button:nth-child(2)");
  assert.equal(await text("#run-play span"),"播放");
  assert.match(await text("#filepath"),/client.go/);

  await click('a[href="#compare"]');
  await page.locator("#compare-data:visible").waitFor();
  const rows=page.locator(".compare-row");
  assert.equal(await rows.count(),4);
  const split=i=>rows.nth(i).locator(".split-counts span").allTextContents();
  assert.deepEqual(await split(0),["A 30","B 30","C 30"]);
  assert.deepEqual(await split(2),["A 45","B 30","C 15"]);
  assert.equal(await page.locator("#key-grid button").count(),30);
  const moved=page.locator("#key-grid .migrated");
  assert.ok(await moved.count()>0);
  await moved.first().click();
  assert.match(await text(".ring-result"),/^B → [AC]$/);
  const key=await text(".ring-key");
  await click("#key-after");
  await page.locator("#journey:visible").waitFor();
  assert.equal(await page.locator("#strategy").inputValue(),"hash");
  assert.ok((await text("#evidence")).includes(key));
  assert.equal(await stops.count(),5);
  await jump("首次选中 B");
  assert.ok((await text("#evidence")).includes(key));
  await jump("同键改投");
  assert.ok((await text("#call-context")).includes(key));
  assert.match(await text("#filepath"),/consistent.go/);
  await click('a[href="#compare"]');
  await click("#compare-play");
  await page.waitForFunction(()=>+document.querySelector("#compare-seek").value>2);
  await click("#compare-play");
  await page.locator("#compare-seek").evaluate(el=>{el.value=6;el.dispatchEvent(new Event("input"))});
  assert.deepEqual(await split(2),["A 3","B 2","C 1"]);
  await rows.nth(2).locator("button").click();
  await page.locator("#journey:visible").waitFor();
  assert.equal(await text("#attempt"),"调用 #6");
  assert.match(await text("#evidence"),/A 3.*B 2.*C 1/);
  assert.match(await text("#filepath"),/weighted.go/);
  assert.equal(await stops.count(),0);
  await run("random");
  assert.equal(await stops.count(),0);
  assert.match(await text("#filepath"),/random.go/);
  await run("failover");
  assert.equal(await stops.count(),4);
  await click("#run-play");
  await jump("B 宕机，首次失败");
  const failed = await text("#chapter");
  await page.waitForTimeout(120);
  assert.equal(await text("#chapter"),failed);
  assert.equal(await text("#outcome"),"失败");
  await click('a[href="#monitor"]');
  assert.match(await text("#nodes"),/已停止/);
  await jump("B 再次响应");
  assert.doesNotMatch(await text("#nodes"),/已停止/);
  await seek(0);
  assert.equal(await page.locator("#events li").count(),1);
  assert.doesNotMatch(await text("#events"),/退出|重启/);
  await run("breaker");
  assert.equal(await stops.count(),6);
  await jump("首次拒绝");
  await page.locator("#seek").press("ArrowLeft");
  assert.equal(await text("#milestones [aria-current=step]"),"熔断开启");
  await page.locator("#seek").press("ArrowRight");
  assert.equal(await text("#milestones [aria-current=step]"),"首次拒绝");
  assert.equal(await text("#state"),"OPEN");
  await click('a[href="#journey"]');
  assert.equal(await text("#outcome"),"本地拒绝");
  assert.equal(await page.locator("#stages button:enabled").count(),1);
  assert.match(await text("#request"),/未创建/);
  await jump("半开探测");
  assert.equal(await text("#state"),"HALF_OPEN");
  await page.locator("#seek").press("ArrowRight");
  assert.equal(await text("#state"),"CLOSED");
  assert.equal(await text("#milestones [aria-current=step]"),"恢复放行");
  await seek(0);
  assert.equal(await page.locator("#milestones [aria-current]").count(),0);
  assert.equal(await text("#rejected"),"0");
  assert.equal(await text("#failed"),"0");
  assert.equal(await text("#outcome"),"成功");
  assert.equal(await page.locator("#events li").count(),1);
  await page.setViewportSize({width:390,height:844});
  for(const tab of ["journey","compare","monitor","library"]){
    await click('a[href="#'+tab+'"]');
    assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true,tab);
  }

  await click('a[href="#journey"]');
  // Mount over an existing document with identical IDs. The host owns its
  // navigation, language, and theme. Remounting must stop the old player.
  const embedded = await page.evaluate(async () => {
    const {mount} = await import("./mount.mjs");
    const container = document.body.appendChild(document.createElement("div"));
    container.dataset.theme = "dark";
    const first = mount(container, {locale:"en"});
    await first.ready;
    const root = container.firstChild.shadowRoot;
    const labels = [
      root.querySelector("#connection").textContent,
      root.querySelector(".rpc-root").dataset.theme,
      root.querySelectorAll("header, footer, .live-only").length
    ];
    root.querySelector("#run-play").click();
    const second = mount(container, {locale:"zh"});
    await second.ready;
    labels.push(container.childElementCount, container.firstChild.shadowRoot.querySelector("#connection").textContent);
    second.unmount();
    second.unmount();
    labels.push(container.childElementCount);
    container.remove();
    return labels;
  });
  assert.deepEqual(embedded, ["Recorded run","dark",0,1,"实测回放",0]);
  await page.reload();
  await page.locator("#run-play:enabled").waitFor();
  await page.route("**/data/failover.json",route=>route.fulfill({body:'{"frames":[]}'}));
  await click('[data-run="failover"]');
  await page.locator("#warning:visible").waitFor();
  assert.equal(await page.locator("#journey").isVisible(),false);
  await run("baseline");
  await page.route("**/data/sources.json",route=>route.fulfill({status:404,body:""}));
  await page.reload();
  await page.locator("#run-play:enabled").waitFor();
  await page.locator("#filepath").filter({hasText:"源码加载失败"}).waitFor();
  await seek(1);
  assert.equal(await text("#attempt"),"调用 #2");
  assert.deepEqual(errors,[]);
  console.log("Replay verified under "+base.pathname+" without Live, API or external requests.");
}

(async()=>{
  const browser = await chromium.launch({executablePath:process.env.CHROMIUM_PATH});
  try { await check(browser); }
  finally { await browser.close(); }
})().catch(err=>{console.error(err);process.exitCode=1});
