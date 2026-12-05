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

test('backup restore blocks a second click during preview and unlocks on cancel', async t => {
  let finishPreview;
  let previews = 0;
  globalThis.window = { go: { app: { App: {
    PreviewVPNBackup: () => {
      previews++;
      return new Promise(resolve => { finishPreview = resolve; });
    },
    ImportVPNBackup: async () => assert.fail('A canceled preview must not restore the backup'),
  } } } };
  t.after(() => { delete globalThis.window; });
  const state = vpnState();
  state.askConfirm = async () => false;
  state.showError = message => assert.fail(message);

  const restore = state.previewAndImportVPNBackup('/tmp/hatch-test.zip');
  assert.equal(state.vpnRestoreBusy, true);
  await state.previewAndImportVPNBackup('/tmp/another-test.zip');
  assert.equal(previews, 1);
  finishPreview({ valid: true, numFiles: 1 });
  await restore;
  assert.equal(state.vpnRestoreBusy, false);
});

test('late VPN config successes and errors cannot change the current file editor', async t => {
  const previous = globalThis.window;
  t.after(() => { globalThis.window = previous; });
  for (const fail of [false, true]) {
    let finishOld, finishNew;
    globalThis.window = { go: { app: { App: {
      GetVPNConfigFile: () => new Promise((resolve, reject) => {
        finishOld = () => fail ? reject(new Error('old read failed')) : resolve({ content: 'old' });
      }),
      GetVPNProfileContent: () => new Promise(resolve => { finishNew = resolve; }),
    } } } };
    const state = vpnState();
    const oldRead = state.loadVPNConfig();
    state.vpnConfigFile = 'profile:new.yaml';
    const newRead = state.loadVPNConfig();
    if (fail) {
      finishOld();
      await oldRead;
      assert.equal(state.vpnConfigLoading, true);
    }
    finishNew('new');
    await newRead;
    state.vpnConfigContent = 'new draft';
    if (!fail) finishOld();
    await oldRead;
    assert.equal(state.vpnConfigContent, 'new draft');
    assert.equal(state.vpnConfigSnapshot, 'new');
    assert.equal(state.vpnConfigError, '');
    assert.equal(state.vpnConfigLoading, false);
  }
});

test('rule filters reveal matches in a collapsed Append section', () => {
  const state = vpnState();
  state.vpnRulesDraft = state.vpnDraftShape({
    prepend: [{ raw: 'DOMAIN,before.test,DIRECT' }],
    append: [{ raw: 'DOMAIN,after.test,REJECT' }],
  });
  state.vpnAppendOpen = false;
  state.vpnRuleSearch = 'after';
  assert.equal(state.vpnRulesNoMatches, false);
  assert.equal(state.vpnAppendVisible, true);
  state.vpnRuleRoute = 'direct';
  assert.equal(state.vpnRulesNoMatches, true);
  assert.equal(state.vpnAppendVisible, false);
  state.vpnRuleSearch = '';
  state.vpnRuleRoute = 'reject';
  assert.equal(state.vpnRulesNoMatches, false);
  assert.equal(state.vpnAppendVisible, true);
  state.vpnRuleRoute = '';
  assert.equal(state.vpnAppendVisible, false);
});
