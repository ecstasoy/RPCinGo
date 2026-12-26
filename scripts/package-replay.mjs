// Serialize the published export as a sorted file map, the same container as Gorder.
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const [, , dir, target] = process.argv;
const sha = data => createHash('sha256').update(data).digest('hex');
const raw = readFileSync(join(dir, 'manifest.json'));
const manifest = JSON.parse(raw);
assert.ok(manifest.release === true && manifest.modified === false);
assert.ok([2, 3].includes(manifest.version));
const files = Object.fromEntries(['manifest.json', ...Object.keys(manifest.sha256)].sort().map(name => {
  assert.match(name, /^(?:[a-z]+\/)*[a-zA-Z0-9-]+\.[a-z0-9]+$/);
  const data = name === 'manifest.json' ? raw : readFileSync(join(dir, name));
  if (name !== 'manifest.json') assert.equal(sha(data), manifest.sha256[name], name);
  return [name, data.toString('base64')];
}));
const bytes = Buffer.from(JSON.stringify(files));
writeFileSync(target, bytes);
console.log(sha(bytes));
