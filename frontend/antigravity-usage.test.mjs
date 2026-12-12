import test from 'node:test';
import assert from 'node:assert/strict';
import { assistantsState } from './src/modules/assistants.js';

const groups = [{ name: 'Gemini', windows: [{ label: '5h', available: true, usedPercent: 12 }] }];

function fixture() {
  const cache = new Map();
  globalThis.localStorage = {
    getItem: k => cache.get(k), setItem: (k, v) => cache.set(k, v), removeItem: k => cache.delete(k),
  };
  const api = { GetAntigravityUsage: async () => groups };
  globalThis.window = { go: { app: { App: api } } };
  return api;
}

test('quota starts before version detection completes and coalesces with startup', async () => {
  const api = fixture();
  const state = assistantsState();
  let finish, calls = 0;
  api.GetAntigravityStatus = () => new Promise(resolve => { finish = resolve; });
  api.GetAntigravityUsage = async () => { calls++; return groups; };
  const status = state.loadAntigravityStatus();
  assert.equal(calls, 1);
  await state.loadAntigravityUsage();
  assert.equal(calls, 1);
  finish({ installed: true });
  await status;
  assert.deepEqual(state.antigravityUsage, groups);
});

test('reuse fresh quota, show recent snapshot during revalidation and discard on logout', async () => {
  const api = fixture();
  const state = assistantsState();
  await state.loadAntigravityUsage();
  let calls = 0;
  api.GetAntigravityUsage = async () => { calls++; throw Error('offline'); };
  await state.loadAntigravityUsage();
  assert.equal(calls, 0);
  const reopened = assistantsState();
  const refresh = reopened.loadAntigravityUsage();
  assert.deepEqual(reopened.antigravityUsage, groups);
  await refresh;
  assert.equal(calls, 1);
  assert.match(reopened.antigravityUsageError, /offline/);
  assert.deepEqual(reopened.antigravityUsage, groups);
  api.GetAntigravityUsage = async () => { throw Error('请先在终端运行 agy 登录，再刷新用量'); };
  await state.loadAntigravityUsage(true);
  assert.deepEqual(state.antigravityUsage, []);
  const next = assistantsState();
  await next.loadAntigravityUsage();
  assert.deepEqual(next.antigravityUsage, []);
});

test('expired snapshots and windows past reset are never reused', async () => {
  const api = fixture();
  for (const expired of [true, false]) {
    const state = assistantsState();
    api.GetAntigravityUsage = async () => expired ? groups :
      [{ name: 'Gemini', windows: [{ label: '5h', resetAt: '2020-01-01 12:00:00' }] }];
    await state.loadAntigravityUsage();
    if (expired) state.antigravityUsageAt -= 16 * 60_000;
    api.GetAntigravityUsage = async () => { throw Error('offline'); };
    await state.loadAntigravityUsage();
    assert.deepEqual(state.antigravityUsage, []);
  }
});
