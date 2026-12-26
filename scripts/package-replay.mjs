// Serialize the published export as a sorted file map, the same container as Gorder.
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const [, , dir, target, playerDir] = process.argv;
const sha = data => createHash('sha256').update(data).digest('hex');
let raw = readFileSync(join(dir, 'manifest.json'));
const manifest = JSON.parse(raw);
assert.ok(manifest.release === true && manifest.modified === false);
assert.ok([2, 3].includes(manifest.version));
// A player release may use newer UI assets, never newer samples or Go excerpts.
const isPlayer = name => name.startsWith('web/') || ['index.html', 'mount.mjs', 'data/en.json'].includes(name);
if (playerDir) {
  const player = JSON.parse(readFileSync(join(playerDir, 'manifest.json')));
  for (const field of ['version', 'revision', 'recordedAt', 'scenarios']) {
    assert.deepEqual(player[field], manifest[field], field);
  }
  for (const name of Object.keys(manifest.sha256)) {
    if (isPlayer(name)) manifest.sha256[name] = player.sha256[name];
    else if (name !== 'data/sources.json') assert.equal(player.sha256[name], manifest.sha256[name], name);
  }
  raw = Buffer.from(JSON.stringify(manifest));
}
const files = Object.fromEntries(['manifest.json', ...Object.keys(manifest.sha256)].sort().map(name => {
  assert.match(name, /^(?:[a-z]+\/)*[a-zA-Z0-9-]+\.[a-z0-9]+$/);
  const data = name === 'manifest.json' ? raw : readFileSync(join(playerDir && isPlayer(name) ? playerDir : dir, name));
  if (name !== 'manifest.json') assert.equal(sha(data), manifest.sha256[name], name);
  return [name, data.toString('base64')];
}));
const bytes = Buffer.from(JSON.stringify(files));
writeFileSync(target, bytes);
console.log(sha(bytes));
