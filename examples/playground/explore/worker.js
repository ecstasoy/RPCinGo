// One worker per page. Only the Go runtime and the compiled module are fetched.
// The main thread owns the controls, the worker owns the timer and Go state.
'use strict';
const version = self.location.search;
let timer, input;
function stop() {
  clearInterval(timer);
  timer = undefined;
}
function fail() {
  stop();
  postMessage({error:true});
  self.close();
}

function step() {
  const result = self.rpcExplore(JSON.stringify(input));
  if (!result) return fail();
  postMessage(JSON.parse(result));
}

async function start() {
  importScripts('wasm_exec.js' + version);
  const go = new Go();
  const response = await fetch('engine.wasm' + version);
  if (!response.ok) throw Error('WASM download failed');
  const { instance } = response.headers.get('content-type') === 'application/wasm' && WebAssembly.instantiateStreaming
    ? await WebAssembly.instantiateStreaming(response, go.importObject)
    : await WebAssembly.instantiate(await response.arrayBuffer(), go.importObject);
  // The Go entry point registers rpcExplore synchronously, then parks until termination.
  go.run(instance).then(fail, fail);
  if (typeof self.rpcExplore !== 'function') throw Error('WASM startup failed');
  self.onmessage = ({data}) => {
    if (data.reset) {
      stop();
      const names = self.rpcExplore(JSON.stringify({reset:data.reset}));
      if (!names) return fail();
      postMessage({nodes:JSON.parse(names)});
      return;
    }
    const {rate, key, failure, running, once} = data;
    if (!Number.isInteger(rate) || rate < 1 || rate > 60) return fail();
    input = {key, failure};
    stop();
    if (once) step();
    else if (running) timer = setInterval(step, 1000 / rate);
  };
  postMessage({ready:true});
}
start().catch(fail);
