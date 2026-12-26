// Build the browser experiment independently of the recorded RPC traces.
import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { gzipSync } from 'node:zlib';

if (process.argv.length !== 3) throw Error('Usage: node scripts/build-explore.mjs NEW_DIRECTORY');
const out = resolve(process.argv[2]);
process.chdir(fileURLToPath(new URL('../', import.meta.url)));
const { GOROOT, GOVERSION } = JSON.parse(execFileSync('go', ['env', '-json', 'GOROOT', 'GOVERSION']));
const sha = data => createHash('sha256').update(data).digest('hex');
mkdirSync(out);
execFileSync('go', ['build', '-trimpath', '-buildvcs=false', '-ldflags=-s -w', '-o', join(out, 'engine.wasm'),
  './examples/playground/explore/wasm'], {env:{...process.env, GOOS:'js', GOARCH:'wasm'}, stdio:'inherit'});
const wasm = readFileSync(join(out, 'engine.wasm'));
const manifest = {version:1, go:GOVERSION, sha256:{'engine.wasm':sha(wasm)}};
function save(name, data) {
  writeFileSync(join(out, name), data);
  manifest.sha256[name] = sha(data);
}
save('wasm_exec.js', readFileSync(join(GOROOT, 'lib/wasm/wasm_exec.js')));
// Homebrew installs the license above its libexec directory.
const license = join(GOROOT, 'LICENSE');
save('LICENSE.txt', readFileSync(existsSync(license) ? license : join(GOROOT, '../LICENSE')));
save('worker.js', readFileSync('examples/playground/explore/worker.js'));
const paths = ['pkg/loadbalancer/roundrobin.go', 'pkg/loadbalancer/random.go', 'pkg/loadbalancer/weighted.go',
  'pkg/loadbalancer/consistent.go', 'pkg/circuitbreaker/breaker.go', 'pkg/circuitbreaker/window.go',
  'examples/playground/explore/experiment.go'];
save('sources.json', JSON.stringify(Object.fromEntries(paths.map(p => [p,readFileSync(p, 'utf8')]))));
const raw = JSON.stringify(manifest,null,2)+'\n';
writeFileSync(join(out, 'manifest.json'), raw);
console.log(GOVERSION, wasm.length, 'bytes,', gzipSync(wasm).length, 'gzip');
console.log(sha(raw));
