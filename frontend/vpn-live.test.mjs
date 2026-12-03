import assert from 'node:assert/strict';
import test from 'node:test';
import { vpnLiveState } from './src/modules/vpn-live.js';
import { vpnState } from './src/modules/vpn.js';
import { workbenchState } from './src/modules/workbench.js';

test('group delay preserves built-in targets and nested groups while marking failed nodes', async () => {
  const group = {
    name: 'Proxy',
    type: 'Selector',
    nodes: [
      { name: 'DIRECT', kind: 'builtin', delay: 0 },
      { name: 'REJECT', kind: 'builtin', delay: 0 },
      { name: '自动选择', kind: 'group', delay: 72 },
      { name: '故障转移', kind: 'group', delay: -1 },
      { name: 'Tokyo', kind: 'node', delay: 0 },
      { name: 'Seoul', kind: 'node', delay: 96 },
    ],
  };
  globalThis.window = { go: { app: { App: {
    TestVPNGroupDelay: async () => ({ DIRECT: 20, REJECT: 0, '故障转移': 110, Tokyo: 56 }),
    GetVPNLiveGroups: async () => [group],
    GetVPNStatus: async () => ({}),
  } } } };
  const state = vpnLiveState();
  state.vpnNodes.group = group.name;
  await state.updateVPNNode(group);
  assert.equal(state.vpnNodes.error, '');
  assert.deepEqual(group.nodes.map(node => node.delay), [0, 0, 72, -1, 56, -1]);
  state.vpnNodes.hideTimeout = true;
  assert.deepEqual(state.vpnVisibleNodes().map(node => node.name), [
    'DIRECT', 'REJECT', '自动选择', '故障转移', 'Tokyo',
  ]);
});

test('rule diff reflects new edits while the preview is open', () => {
  const { lineDiff, compactDiff } = workbenchState();
  const state = { ...vpnState(), lineDiff, compactDiff };
  state.vpnRulesDraft = state.vpnDraftShape({});
  state.vpnRulesSnapshot = JSON.stringify(state.vpnRulesDraft);
  state.vpnRulesDraft.prepend.push({ raw: 'DOMAIN,example.test,DIRECT' });
  state.vpnRuleDiffOpen = true;
  assert.ok(state.previewVPNRuleDiff()?.some(line => line.type === 'add' && line.text === 'DOMAIN,example.test,DIRECT'));
  state.vpnRulesDraft.prepend[0].raw = 'DOMAIN,example.test,REJECT';
  const changed = state.previewVPNRuleDiff();
  assert.ok(changed.some(line => line.type === 'add' && line.text === 'DOMAIN,example.test,REJECT'));
  assert.equal(changed.some(line => line.text === 'DOMAIN,example.test,DIRECT'), false);
});
