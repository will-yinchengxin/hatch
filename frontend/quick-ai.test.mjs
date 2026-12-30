import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import test from 'node:test';
import { aiState } from './src/modules/ai.js';

test('quick AI stays neutral during loading and read failures even with a cached ready provider', async t => {
  let finishRead;
  const result = new Promise(resolve => { finishRead = resolve; });
  globalThis.window = { go: { app: { App: { GetAIProviders: () => result } } } };
  t.after(() => { delete globalThis.window; });

  const state = aiState();
  assert.equal(state.quickAIActiveLabel, '✦ AI');
  const provider = { id: 'glm', name: 'GLM', model: 'glm-5.4', baseUrl: 'https://api.example.test', apiKey: 'test-key' };
  state.aiProviders = [provider];
  state.activeProviderID = 'glm';
  state.aiForm.enabled = true;
  const loading = state.loadAIProviders();
  assert.equal(state.aiReady, true);
  assert.equal(state.quickAIActiveLabel, '✦ AI');
  assert.equal(state.quickAIStatusBadge, null);
  assert.doesNotMatch(state.quickAITitle, /已停用|未配置/);

  finishRead({ providers: [provider], activeProviderId: 'glm', aiEnabled: true });
  await loading;
  assert.equal(state.quickAIActiveLabel, '✦ AI · glm-5.4');
  assert.deepEqual(state.quickAIStatusBadge, { text: '已就绪', tone: 'ready' });
  assert.match(state.quickAITitle, /Hatch 内置 AI（GLM · glm-5\.4）.*脚本、VPN 规则、主机诊断、单词补全/);

  window.go.app.App.GetAIProviders = async () => { throw new Error('读取失败'); };
  await state.loadAIProviders();
  assert.equal(state.providersStatus, 'error');
  assert.ok(state.activeProvider);
  assert.equal(state.quickAIStatusBadge, null);
  assert.equal(state.quickAIActiveLabel, '✦ AI');
});

test('quick AI distinguishes incomplete, paused and unconfigured providers', () => {
  const state = aiState();
  const provider = { id: 'glm', name: 'GLM', model: 'glm-5.4', baseUrl: 'https://api.example.test', apiKey: 'test-key' };
  state.activeProviderID = 'glm';
  state.providersStatus = 'loaded';
  state.aiForm.enabled = true;
  for (const missing of ['model', 'baseUrl', 'apiKey']) {
    state.aiProviders = [{ ...provider, [missing]: '' }];
    assert.equal(state.aiReady, false, missing);
    assert.equal(state.quickAIActiveLabel, '✦ AI · 待完善', missing);
    assert.deepEqual(state.quickAIStatusBadge, { text: '待完善', tone: 'empty' });
    assert.match(state.quickAITitle, /待完善.*补全/);
  }

  state.aiForm.enabled = false;
  assert.equal(state.quickAIActiveLabel, '✦ AI · 已停用');
  assert.deepEqual(state.quickAIStatusBadge, { text: '已停用', tone: 'paused' });
  assert.match(state.quickAITitle, /已停用.*前往开启/);

  state.activeProviderID = '';
  assert.equal(state.quickAIActiveLabel, '✦ AI · 已停用');
  state.aiForm.enabled = true;
  assert.equal(state.quickAIActiveLabel, '✦ AI · 未配置');
  assert.deepEqual(state.quickAIStatusBadge, { text: '未配置', tone: 'empty' });
  assert.match(state.quickAITitle, /未配置.*前往配置/);
});

test('quick AI capability destinations follow current module visibility', () => {
  const state = aiState();
  const disabled = new Set();
  state.moduleOn = tab => !disabled.has(tab);
  assert.deepEqual(state.quickAICapabilities.map(({ tab, sub, label }) => [tab, sub, label]), [
    ['scripts', undefined, '工作台'],
    ['ai', 'prompts', 'AI 中心'],
    ['vpn', 'rules', 'VPN'],
    ['host', 'overview', '主机'],
    ['memo', 'words', '备忘录'],
  ]);
  for (const tab of ['vpn', 'scripts', 'host', 'memo']) {
    disabled.add(tab);
    assert.equal(state.quickAICapabilities.some(cap => cap.tab === tab), false);
    disabled.delete(tab);
  }
  disabled.add('ai');
  assert.deepEqual(state.quickAICapabilities.map(cap => cap.tab), ['scripts', 'vpn', 'memo']);
});

test('capability navigation closes quick AI only when the destination opens', async () => {
  const state = aiState();
  state.moduleOn = () => true;
  state.quickAIOpen = true;
  const cap = state.quickAICapabilities.find(cap => cap.tab === 'vpn');
  let accepted = false;
  const calls = [];
  state.openTab = async (...args) => {
    calls.push(args);
    return accepted;
  };

  await state.openQuickAICapability(cap);
  assert.equal(state.quickAIOpen, true);
  accepted = true;
  await state.openQuickAICapability(cap);
  assert.equal(state.quickAIOpen, false);
  assert.deepEqual(calls, [['vpn', 'rules'], ['vpn', 'rules']]);
});

test('quick AI renders gated capability buttons and retains model and trace controls', async () => {
  const shell = await readFile(new URL('partials/shell.html', import.meta.url), 'utf8');
  const quickAI = shell.split('<!-- Hatch built-in AI -->')[1].split('<!-- VPN quick-status pill -->')[0];
  assert.doesNotMatch(quickAI, /\sstyle\s*=/);
  assert.match(quickAI, /:aria-expanded="quickAIOpen"\s+aria-controls="quick-ai-popover"\s+:title="quickAITitle"/);
  assert.match(quickAI, /@click\.outside="if \(!\$event.target.closest\('\.confirm-backdrop'\)\) closeQuickAI\(\)"/);
  assert.match(quickAI, /不影响编码助手配置/);
  assert.match(quickAI, /x-model="quickAIActiveID" :disabled="providerWriteBlocked" @change="switchQuickAIProvider\(\)"/);
  assert.match(quickAI, /quick-ai-paused-note" x-show="quickAIStatusBadge\?\.tone === 'paused'"[\s\S]*?if \(await openTab\('ai', 'connect'\)\) closeQuickAI\(\)">去开启/);
  assert.match(quickAI, /x-for="cap in quickAICapabilities" :key="cap.tab"\s*>\s*<button type="button" class="quick-ai-cap-row" @click="openQuickAICapability\(cap\)">/);
  assert.match(quickAI, /\(aiTraces \|\| \[\]\)\.slice\(0, 8\)/);
  assert.match(quickAI, /@click="toggleAITrace\(t.id, true\)"/);
});
