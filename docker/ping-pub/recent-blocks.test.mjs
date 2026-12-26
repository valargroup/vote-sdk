import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { stripTypeScriptTypes } from 'node:module';
import test from 'node:test';

// Keep the upstream actions and default window size. Stub Pinia and Vite so
// the tests can call the actions without loading a browser or wallet.
const source = readFileSync(process.env.STORE_PATH, 'utf8')
  .replace(/^import .*$/gm, '')
  .replaceAll('import.meta.env', '({})');
const code = 'const defineStore = (_, options) => options;\n' + stripTypeScriptTypes(source);
const { useBaseStore } = await import('data:text/javascript,' + encodeURIComponent(code));

function block(height, chain = 'svote') {
  return { block: { header: { height: String(height), chain_id: chain } } };
}

function explorer() {
  const requests = [];
  const rpc = {
    getBaseBlockAt(height) {
      requests.push(Number(height));
      return block(height);
    },
  };
  const store = { ...useBaseStore.actions, hasRpc: true, blockchain: { rpc }, recents: [] };
  return {
    rpc,
    requests,
    poll(height, chain) {
      rpc.getBaseBlockLatest = () => block(height, chain);
      return store.fetchLatest();
    },
    heights: () => store.recents.map(b => Number(b.block.header.height)),
  };
}

test('fills skipped heights and ignores repeated or older tips', async () => {
  const view = explorer();
  for (const tip of [100, 104, 104, 103]) await view.poll(tip);
  assert.deepEqual(view.requests, [101, 102, 103]);
  assert.deepEqual(view.heights(), [100, 101, 102, 103, 104]);
});

test('a sleeping tab only fetches the visible window', async () => {
  const view = explorer();
  await view.poll(1);
  await view.poll(10000);
  const expected = Array.from({ length: 50 }, (_, i) => 9951 + i);
  assert.deepEqual(view.requests, expected.slice(0, -1));
  assert.deepEqual(view.heights(), expected);
});

for (const [reason, response] of [
  ['missing block', {}],
  ['wrong height', block(99)],
  ['wrong chain', block(12, 'other')],
]) {
  test('retries from the first gap after a ' + reason, async () => {
    const view = explorer();
    await view.poll(10);
    const read = view.rpc.getBaseBlockAt;
    view.rpc.getBaseBlockAt = h => Number(h) === 12 ? response : read(h);
    await view.poll(14);
    assert.deepEqual(view.heights(), [10, 11]);
    view.rpc.getBaseBlockAt = read;
    await view.poll(14);
    assert.deepEqual(view.requests, [11, 12, 13]);
    assert.deepEqual(view.heights(), [10, 11, 12, 13, 14]);
  });
}

test('a slow poll cannot overwrite a newer result', async () => {
  const view = explorer();
  await view.poll(10);
  const started = Promise.withResolvers();
  const delayed = Promise.withResolvers();
  const read = view.rpc.getBaseBlockAt;
  view.rpc.getBaseBlockAt = () => {
    started.resolve();
    return delayed.promise;
  };
  const slow = view.poll(12);
  await started.promise;
  view.rpc.getBaseBlockAt = read;
  await view.poll(14);
  delayed.resolve(block(11));
  await slow;
  assert.deepEqual(view.heights(), [10, 11, 12, 13, 14]);
  await view.poll(2, 'other');
  assert.deepEqual(view.heights(), [2]);
});
