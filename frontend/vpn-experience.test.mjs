import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import test from 'node:test';
import { vpnState } from './src/modules/vpn.js';

function deferred() {
  let resolve, reject;
  const promise = new Promise((ok, fail) => { resolve = ok; reject = fail; });
  return { promise, resolve, reject };
}

function fixture(t, app = {}) {
  const previous = globalThis.window;
  globalThis.window = { go: { app: { App: app } } };
  t.after(() => { globalThis.window = previous; });
  return Object.assign(vpnState(), {
    tab: 'vpn',
    showError: t.mock.fn(),
    showSuccess: t.mock.fn(),
    showWarning: t.mock.fn(),
    askConfirm: t.mock.fn(async () => true),
  });
}

const read = path => readFile(new URL(path, import.meta.url), 'utf8');

test('VPN rules submit both source identifiers, keep conflicting drafts, and surface save warnings', async t => {
  let profileUid = 'sub-a', sourceVersion = 'version-a', fail = true;
  const submitted = [];
  const state = fixture(t, {
    GetVPNRules: async () => ({ profileUid, sourceVersion, draft: {} }),
    SaveVPNRules: async draft => {
      submitted.push(draft);
      if (fail) throw '当前活跃订阅已切换，为避免覆盖新订阅已中止保存，请重新读取规则后再编辑';
      return { saved: true, warnings: ['MATCH 后的规则可能不会命中'] };
    },
  });
  await state.loadVPNRules();
  const draft = state.vpnRulesDraft;
  draft.prepend.push({ type: 'DOMAIN', value: 'example.test', target: 'DIRECT' });
  state.vpnRulesEdited();
  await state.saveVPNRules();
  assert.equal(submitted[0].profileUid, 'sub-a');
  assert.equal(submitted[0].sourceVersion, 'version-a');
  assert.equal(state.vpnRulesDraft, draft);
  assert.equal(state.vpnRulesDirty(), true);
  assert.equal(state.vpnRulesConflict, true);
  assert.match(state.vpnRulesSaveError, /订阅已切换/);
  await state.saveVPNRules();
  assert.equal(submitted.length, 1);
  state.askConfirm = async () => false;
  await state.loadVPNRules(true);
  assert.equal(state.vpnRulesDraft, draft);
  state.askConfirm = async () => true;
  profileUid = 'sub-b';
  sourceVersion = 'version-b';
  await state.loadVPNRules(true);
  assert.equal(state.vpnRulesConflict, false);
  fail = false;
  await state.saveVPNRules();
  assert.equal(submitted[1].profileUid, 'sub-b');
  assert.equal(submitted[1].sourceVersion, 'version-b');
  assert.deepEqual(state.vpnRulesSaveWarnings, ['MATCH 后的规则可能不会命中']);
  state.reportVPNRulesSaveError('规则或配置文件已在外部被修改，请重新读取后再保存');
  assert.equal(state.vpnRulesConflict, true);
  const html = await read('partials/vpn.html');
  assert.match(html, /role="alert" x-show="vpnRulesSaveError"[\s\S]*重新读取最新规则/);
  assert.match(html, /x-for="\(warning, index\) in vpnRulesSaveWarnings"/);
});

test('VPN rule simulation invalidates verdict and DNS after URL changes, edits, reloads and saves', async t => {
  const staleDNS = deferred();
  const lateTest = deferred();
  let calls = 0;
  const result = { host: 'example.test', target: 'DIRECT', uncertain: ['GEOIP'], note: '真实连接可能先命中其他规则' };
  const state = fixture(t, {
    GetVPNRules: async () => ({ draft: {}, sourceVersion: 'v1', profileUid: 'active' }),
    TestVPNRule: async () => ++calls === 1 ? result : calls === 2 ? lateTest.promise : { ...result, ip: result.host },
    LookupVPNDNS: () => staleDNS.promise,
    SaveVPNRules: async () => ({ saved: true }),
  });
  await state.loadVPNRules();
  state.setVPNRuleTestInput('https://example.test/a');
  const first = state.runVPNRuleTest();
  await Promise.resolve();
  assert.equal(state.vpnRuleTest.result, result);
  assert.equal(state.vpnTestUncertainty(result), result.note);
  assert.equal(state.vpnTestUncertainty({ uncertain: [] }), '');
  state.setVPNRuleTestInput('another.test');
  assert.equal(state.vpnRuleTest.result, null);
  assert.equal(state.vpnRuleTest.stale, true);
  const second = state.runVPNRuleTest();
  staleDNS.resolve({ Answer: ['old'] });
  await first;
  assert.equal(state.vpnRuleTest.busy, true);
  assert.equal(state.vpnRuleTest.dns, null);
  state.vpnRulesDraft.prepend.push({ raw: 'DOMAIN,another.test,REJECT' });
  state.vpnRulesEdited();
  lateTest.resolve(result);
  await second;
  assert.equal(state.vpnRuleTest.result, null);
  assert.equal(state.vpnRuleTest.stale, true);
  await state.runVPNRuleTest();
  assert.ok(state.vpnRuleTest.result);
  await state.loadVPNRules(true);
  assert.equal(state.vpnRuleTest.result, null);
  await state.runVPNRuleTest();
  await state.saveVPNRules();
  assert.equal(state.vpnRuleTest.result, null);
  const html = await read('partials/vpn.html');
  assert.match(html, /规则模拟预测（按当前规则匹配，不含全局\/直连模式或实际连通性）/);
  assert.match(html, /vpnTestUncertainty\(vpnRuleTest.result\)/);
  assert.match(html, /规则或网址已改动，请重新检测/);
});

test('VPN site rule creates an exact domain rule and opens live connections filtered to that domain', async t => {
  const selected = [];
  const state = fixture(t, {
    GetVPNRules: async () => ({ profileUid: 'active', sourceVersion: 'v1', draft: {} }),
    TestVPNRule: async () => ({ host: 'www.example.test', ip: 'www.example.test' }),
    ParseVPNRuleLines: async (host, target) => [{ type: 'DOMAIN-SUFFIX', value: host, target }],
    SaveVPNRules: async draft => { selected.push(draft.prepend[0]); return { saved: true }; },
    GetVPNConnections: async () => [
      { id: 'match', metadata: { host: 'www.example.test' }, chains: ['proxy'], rule: 'Domain' },
      { id: 'other', metadata: { host: 'unrelated.test' }, chains: ['DIRECT'], rule: 'Match' },
    ],
  });
  state.vpnSubTab = 'rules';
  state.vpnConnections.polling = false;
  state.canLeaveCurrentView = ({ targetSub }) => state.vpnCanLeave(targetSub);
  state.scrollPageTop = () => {};
  await state.loadVPNRules();
  state.setVPNRuleTestInput('https://www.example.test/path');
  await state.runVPNRuleTest();
  await state.addVPNTestRule('Proxy');
  await state.saveVPNRules();
  assert.deepEqual(selected, [{ type: 'DOMAIN', value: 'www.example.test', target: 'Proxy' }]);
  assert.equal(state.vpnRulesSaved.host, 'www.example.test');
  state.setVPNConnectionRoute('direct');
  await state.verifyVPNRuleConnection(state.vpnRulesSaved.host);
  await state.pollVPNConnections();
  assert.equal(state.vpnSubTab, 'connections');
  assert.equal(state.vpnConnections.search, 'www.example.test');
  assert.equal(state.vpnConnections.route, '');
  assert.deepEqual(state.vpnConnectionRows().map(row => row.id), ['match']);
  state.stopVPNConnectionPolling();
});

test('VPN enhancement instruction changes invalidate completed and in-flight previews, and apply is checked and exclusive', async t => {
  const obsolete = deferred();
  const apply = deferred();
  const preview = { content: 'new YAML', contentHash: 'old-hash', profileUid: 'active' };
  const requests = [];
  const suggest = t.mock.fn((_file, instruction) => instruction === 'slow' ? obsolete.promise : preview);
  const state = fixture(t, {
    GetVPNEnhanceInfo: async () => ({ scope: 'current', contentHash: 'old-hash', profileUid: 'active' }),
    SuggestVPNEnhanceEdit: suggest,
    ApplyVPNEnhanceEditChecked: request => { requests.push(request); return apply.promise; },
  });
  state.refreshVPNStatus = async () => true;
  state.loadVPNSubscriptions = async () => {};
  await state.openVPNEnhanceAI({ file: 'merge.yaml' }, null);
  state.setVPNEnhanceInstruction('first');
  await state.runVPNEnhanceAI();
  assert.equal(state.vpnEnhAI.preview, preview);
  state.setVPNEnhanceInstruction('slow');
  assert.equal(state.vpnEnhAI.preview, null);
  await state.applyVPNEnhanceAI();
  const generating = state.runVPNEnhanceAI();
  state.setVPNEnhanceInstruction('new');
  await state.runVPNEnhanceAI();
  assert.equal(suggest.mock.callCount(), 2);
  obsolete.resolve(preview);
  await generating;
  assert.equal(state.vpnEnhAI.preview, null);
  assert.deepEqual(requests, []);
  await state.runVPNEnhanceAI();
  const applying = state.applyVPNEnhanceAI();
  await state.runVPNEnhanceAI();
  await state.applyVPNEnhanceAI();
  assert.deepEqual(requests, [{ file: 'merge.yaml', content: 'new YAML', expectedHash: 'old-hash', profileUid: 'active' }]);
  assert.equal(suggest.mock.callCount(), 3);
  apply.resolve({ saved: true, warnings: ['追加规则排在 MATCH 后面', '部分改动需重载'] });
  await applying;
  assert.equal(state.vpnEnhAI, null);
  assert.deepEqual(state.showWarning.mock.calls[0].arguments, ['追加规则排在 MATCH 后面；部分改动需重载']);
});

test('VPN advanced config rejects save after read failure and accepts an empty file read successfully', async t => {
  let failed = true;
  const save = t.mock.fn();
  const state = fixture(t, {
    GetVPNConfigFile: async () => {
      if (failed) throw new Error('读取权限不足');
      return { content: '' };
    },
    SaveVPNConfigFile: save,
  });
  await state.loadVPNConfig();
  assert.equal(state.vpnConfigLoaded, false);
  assert.match(state.vpnConfigError, /读取权限不足/);
  state.vpnConfigContent = 'unread draft';
  await state.saveVPNConfig();
  assert.equal(save.mock.callCount(), 0);
  failed = false;
  await state.loadVPNConfig();
  assert.equal(state.vpnConfigLoaded, true);
  state.vpnConfigContent = 'replacement';
  await state.saveVPNConfig();
  assert.deepEqual(save.mock.calls[0].arguments, ['verge.yaml', 'replacement']);
  const html = await read('partials/vpn.html');
  assert.match(html, /saveVPNConfig\(\)" [^>]*:disabled="!vpnConfigLoaded/);
  assert.match(html, /x-model="vpnConfigContent" :disabled="!vpnConfigLoaded/);
});

test('VPN group recommendation excludes built-ins and nested groups and confirms REJECT and automatic group retest', async t => {
  const select = t.mock.fn();
  const group = {
    name: 'Main', type: 'URLTest', now: 'Tokyo', fixed: 'Tokyo', nodes: [
      { name: 'Tokyo', kind: 'node', delay: 60 }, { name: 'Osaka', kind: 'node', delay: 0 },
      { name: 'Auto', kind: 'group', delay: 10 }, { name: 'REJECT', kind: 'builtin', delay: 0 },
      { name: 'DIRECT', kind: 'builtin', delay: 0 }, { name: 'Offline', kind: 'node', delay: 0 },
    ],
  };
  const state = fixture(t, {
    GetVPNLiveGroups: async () => [group, { name: 'Auto', type: 'Fallback', nodes: [] }],
    TestVPNGroupDelay: async () => ({ Tokyo: 70, Osaka: 30, Auto: 8, DIRECT: 1, REJECT: 2, Offline: 0 }),
    SelectVPNNode: select,
    GetVPNStatus: async () => ({}),
    GetVPNHealthReport: async () => ({}),
    GetVPNCurrentIP: async () => ({}),
  });
  await state.loadVPNNodes();
  state.vpnNodes.group = 'Main';
  await state.updateVPNNode(group);
  assert.match(state.askConfirm.mock.calls[0].arguments[0], /已手动固定：Tokyo/);
  assert.equal(state.vpnNodeKindLabel(group.nodes[2]), '自动策略组 · 故障自动切换');
  assert.equal(state.vpnNodeDisplayName(group.nodes[4]), '直连');
  assert.deepEqual(state.vpnFastestNode(), { name: 'Osaka', kind: 'node', delay: 30 });
  await state.updateVPNNode(group, state.vpnFastestNode().name);
  assert.deepEqual(select.mock.calls[0].arguments, ['Main', 'Osaka']);
  state.askConfirm = t.mock.fn(async () => false);
  await state.updateVPNNode(group, 'REJECT');
  assert.equal(select.mock.callCount(), 1);
  assert.match(state.askConfirm.mock.calls[0].arguments[0], /拦截/);
  state.askConfirm = async () => true;
  await state.updateVPNNode(group, 'REJECT');
  assert.deepEqual(select.mock.calls[1].arguments, ['Main', 'REJECT']);
});

test('VPN mode change starts a fresh exit IP query and uses the GLOBAL node for display and delay updates', async t => {
  const inFlight = deferred(), fresh = deferred();
  let requests = 0;
  const delay = t.mock.fn(async () => 45);
  const state = fixture(t, {
    GetVPNCurrentIP: () => (++requests === 1 ? inFlight : fresh).promise,
    SetVPNMode: async mode => assert.equal(mode, 'global'),
    GetVPNStatus: async () => ({ mode: 'global', coreOnline: true, currentGroup: 'GLOBAL', currentNode: 'Main', proxyGroups: [{ name: 'Main' }] }),
    GetVPNHealthReport: async () => ({ coreHealth: { status: 'ok' } }),
    TestVPNNodeDelay: delay,
  });
  const old = state.refreshVPNCurrentIP();
  await state.changeVPNMode('global');
  assert.equal(requests, 2);
  assert.equal(state.vpnStatus.currentNode, 'Main');
  fresh.resolve({ ip: '192.0.2.2' });
  await fresh.promise;
  inFlight.reject(new Error('late error'));
  await old;
  assert.equal(state.vpnCurrentIP.ip, '192.0.2.2');
  assert.equal(state.vpnIPLoading, false);
  await state.testVPNNodeDelay();
  assert.deepEqual(delay.mock.calls[0].arguments, ['GLOBAL']);
  assert.equal(state.vpnStatus.nodeDelay, 45);
  assert.equal(state.vpnStatus.proxyGroups[0].delay, undefined);
});

test('VPN subscriptions and backup previews publish only the latest result and keep the ZIP name paired with its contents', async t => {
  const subA = deferred(), subB = deferred(), previewA = deferred(), previewB = deferred();
  let calls = 0;
  const state = fixture(t, {
    GetVPNSubscriptions: () => (++calls === 1 ? subA : subB).promise,
    PreviewVPNBackup: path => (path.endsWith('a.zip') ? previewA : previewB).promise,
    ListVPNBackups: async () => { throw new Error('cannot read backup directory'); },
  });
  const loadA = state.loadVPNSubscriptions();
  const loadB = state.loadVPNSubscriptions();
  const inspectA = state.inspectVPNBackup('/tmp/a.zip');
  const inspectB = state.inspectVPNBackup('/tmp/b.zip');
  subA.resolve({ subscriptions: ['old'] });
  await loadA;
  assert.equal(state.vpnSubsLoading, true);
  assert.equal(state.vpnSubs, null);
  subB.resolve({ subscriptions: ['new'] });
  previewB.resolve({ numFiles: 2 });
  await Promise.all([loadB, inspectB]);
  previewA.reject(new Error('old preview failed'));
  await inspectA;
  assert.deepEqual(state.vpnSubs.subscriptions, ['new']);
  assert.deepEqual(state.vpnBackupPreview, { numFiles: 2 });
  assert.equal(state.vpnBackupBasename(state.vpnBackupPreviewPath), 'b.zip');
  assert.equal(state.showError.mock.callCount(), 0);
  await assert.rejects(state.loadVPNBackups(), /cannot read backup directory/);
  assert.match(state.vpnBackupsError, /cannot read backup directory/);
  assert.equal(state.vpnBackupsLoading, false);
});

test('VPN connection routes share filtering semantics and maintenance locks include confirmation time', async t => {
  const confirm = deferred();
  const close = t.mock.fn();
  const flush = t.mock.fn();
  const state = fixture(t, { CloseVPNConnections: close, FlushVPNFakeIP: flush });
  const rows = [
    { id: 'd', metadata: {}, chains: ['DIRECT', 'Proxy'] },
    { id: 'p', metadata: {}, chains: ['Osaka', 'Proxy'], rule: 'Match' },
    { id: 'r', metadata: {}, chains: ['REJECT-DROP', 'Proxy'] },
    { id: 'reject-by-rule', metadata: {}, rule: 'REJECT' },
    { id: 'u', metadata: {}, chains: [], rule: 'DomainSuffix' },
  ];
  assert.deepEqual(rows.map(row => state.vpnConnectionRouteLabel(state.vpnConnectionRoute(row))), ['直连', '走代理', '拦截', '拦截', '去向未知']);
  state.vpnConnections.rows = rows;
  state.setVPNConnectionRoute('reject');
  assert.equal(state.vpnConnectionView().total, 2);
  await state.closeVPNConnection();
  assert.match(state.askConfirm.mock.calls[0].arguments[0], /整个系统.*包括未筛选显示的连接/);
  assert.deepEqual(close.mock.calls[0].arguments, ['']);
  state.askConfirm = t.mock.fn(() => confirm.promise);
  const flushing = state.flushVPNFakeIP();
  await state.flushVPNFakeIP();
  assert.equal(state.vpnConnections.flushing, true);
  assert.equal(state.askConfirm.mock.callCount(), 1);
  confirm.resolve(true);
  await flushing;
  assert.equal(flush.mock.callCount(), 1);
  assert.equal(state.vpnConnections.flushing, false);
});

test('VPN focus does a light status and subscription refresh only when inputs are clean and writes idle', async t => {
  const ports = t.mock.fn(async () => ({}));
  const rules = t.mock.fn();
  const config = t.mock.fn();
  const state = fixture(t, {
    GetVPNProxyPorts: ports,
    GetVPNProfiles: async () => [{ uid: 'new', isCurrent: true }],
    GetVPNStatus: async () => ({ coreOnline: true, tunEnabled: true }),
    GetVPNHealthReport: async () => ({ coreHealth: { status: 'ok' } }),
    GetVPNSubscriptions: async () => ({ subscriptions: [{ uid: 'new' }] }),
    GetVPNRules: rules,
    GetVPNConfigFile: config,
  });
  await state.refreshVPNOnFocus();
  assert.equal(state.vpnStatus.tunEnabled, true);
  assert.equal(state.vpnCurrentProfile.uid, 'new');
  assert.deepEqual(state.vpnSubs.subscriptions, [{ uid: 'new' }]);
  state.vpnBulk.text = 'example.test';
  await state.refreshVPNOnFocus();
  assert.equal(ports.mock.callCount(), 1);
  state.confirmDiscard = t.mock.fn(async () => false);
  assert.equal(await state.vpnCanLeave('overview-new'), false);
  assert.match(state.confirmDiscard.mock.calls[0].arguments[0], /批量粘贴/);
  assert.equal(state.vpnBulk.text, 'example.test');
  state.vpnBulk.text = '';
  state.vpnRulesDraft = state.vpnDraftShape({ tunExclude: [{ value: '10.0.0.0/8' }] });
  state.vpnRulesSnapshot = JSON.stringify(state.vpnDraftShape({}));
  await state.refreshVPNOnFocus();
  state.vpnRulesDraft = null;
  state.vpnConfigContent = 'draft';
  await state.refreshVPNOnFocus();
  state.vpnConfigContent = '';
  state.vpnRestoreBusy = true;
  await state.refreshVPNOnFocus();
  assert.equal(ports.mock.callCount(), 1);
  assert.equal(rules.mock.callCount(), 0);
  assert.equal(config.mock.callCount(), 0);
  assert.match(await read('src/main.js'), /__hatchModuleReload = async \(\) => \{\s*await this.loadModules\(\);\s*await this.refreshVPNOnFocus\(\)/);
});

test('VPN restore reports disk write separately from recheck and keeps the returned health summary', async t => {
  const state = fixture(t, {
    PreviewVPNBackup: async () => ({ valid: true, numFiles: 1 }),
    ImportVPNBackup: async () => '已创建恢复前备份',
  });
  state.loadVPNOverview = t.mock.fn(async () => {});
  state.refreshVPNStatus = t.mock.fn(async () => {
    state.vpnHealthReport = { summary: '内核已回应' };
    return true;
  });
  await state.previewAndImportVPNBackup('/tmp/restore.zip');
  assert.equal(state.vpnRestoreResult.file, 'restore.zip');
  assert.equal(state.vpnRestoreResult.checkedAt, 0);
  assert.match(state.showSuccess.mock.calls[0].arguments[0], /磁盘.*重载/);
  await state.verifyVPNRestore();
  assert.ok(state.vpnRestoreResult.checkedAt > 0);
  assert.equal(state.vpnRestoreResult.summary, '内核已回应');
  const html = await read('partials/vpn.html');
  assert.match(html, /配置已恢复到磁盘，尚未生效[\s\S]*打开 Clash Verge 重载[\s\S]*重新体检验证/);
  assert.match(html, /恢复前自动快照/);
});

test('VPN overview labels TUN-only, direct mode and failed core health, with endpoint summary on the first card', async t => {
  const state = fixture(t, {
    CheckVPNEndpoints: async () => [{ name: 'GitHub', status: 200 }, { name: 'Google', error: 'timed out' }],
  });
  state.vpnStatus = { coreOnline: true, tunEnabled: true, systemProxyEnabled: false, mode: 'rule' };
  assert.equal(state.vpnHealthPillText(), 'VPN 已接管');
  assert.equal(state.vpnConnState().on, true);
  state.vpnStatus.mode = 'direct';
  assert.equal(state.vpnHealthPillText(), 'VPN 直连中');
  state.vpnStatus.tunEnabled = false;
  assert.equal(state.vpnHealthPillText(), 'VPN 未接管');
  state.vpnHealthReport = { coreHealth: { status: 'warn' } };
  assert.equal(state.vpnHealthPillText(), 'VPN 离线');
  await state.checkVPNEndpoints();
  assert.equal(state.vpnEndpointSummary(), '1/2 可达 · 未连通：Google');
  assert.ok(state.vpnEndpointsCheckedAt > 0);
  const [html, live, shell] = await Promise.all(['partials/vpn.html', 'partials/vpn-live.html', 'partials/shell.html'].map(read));
  const pill = shell.match(/<button[^>]*vpn-hdr-pill[\s\S]*?<\/button>/)[0];
  assert.match(pill, /vpnStatus.tunEnabled/);
  assert.match(pill, /openTab\('vpn', 'overview'\)/);
  assert.match(html, /vpn-overview-status[\s\S]*流量接管[\s\S]*当前分流模式[\s\S]*一键检测常用网站[\s\S]*vpn-egress-card/);
  assert.match(html, /未经过代理（已回退系统网络）/);
  assert.match(html, /vpnAdvancedRulesDirty\(\)[\s\S]*高级网络覆写[\s\S]*x-show="vpnRulesAdvancedOpen"/);
  assert.match(live, /断开内核全部连接 \(' \+ vpnConnections.rows.length/);
  assert.match(live, /最近更新[\s\S]*connection.metadata.destinationPort/);
  assert.doesNotMatch(html + live + pill, /\sstyle\s*=/i);
});

test('VPN directory changes and backup restores discard old-instance config replies even for the same filename', async t => {
  for (const operation of ['switch directory', 'restore backup']) {
    const oldRead = deferred(), newRead = deferred();
    let reads = 0;
    const readConfig = t.mock.fn(() => (++reads === 1 ? oldRead : newRead).promise);
    const saveConfig = t.mock.fn();
    const state = fixture(t, {
      GetVPNConfigFile: readConfig,
      SaveVPNConfigFile: saveConfig,
      ValidateVPNSettings: async () => ({ errors: [] }),
      SaveVPNSettings: async () => {},
      ImportVPNBackup: async () => '已恢复 1 个文件',
    });
    state.vpnSubTab = operation === 'restore backup' ? 'backup' : 'overview';
    state.vpnSubs = { files: [] };
    state.loadVPNSubscriptions = async () => {};
    state.loadVPNOverview = async () => {};
    state.refreshVPNAddresses = () => {};
    state.scrollPageTop = () => {};

    const oldRequest = state.loadVPNConfig();
    assert.equal(state.vpnConfigLoading, true, operation);
    if (operation === 'restore backup') await state.importVPNBackup('/tmp/example.zip');
    else await state.saveVPNSettings({ appDir: '/new-directory', backupDir: '' });
    assert.equal(state.vpnConfigLoaded, false, operation);
    assert.equal(state.vpnConfigLoading, false, operation);
    assert.equal(state.vpnConfigSnapshot, '', operation);
    assert.equal(state.vpnConfigContent, '', operation);

    await state.vpnGo('config', { checked: true });
    assert.deepEqual(readConfig.mock.calls.map(call => call.arguments), [['verge.yaml'], ['verge.yaml']]);
    if (operation === 'switch directory') {
      oldRead.resolve({ content: 'old directory' });
      await oldRequest;
      assert.equal(state.vpnConfigLoaded, false);
      assert.equal(state.vpnConfigLoading, true);
      assert.equal(state.vpnConfigContent, '');
      await state.saveVPNConfig();
      assert.equal(saveConfig.mock.callCount(), 0);
    }
    newRead.resolve({ content: 'current config' });
    await newRead.promise;
    state.vpnConfigContent = 'current draft';
    if (operation === 'restore backup') {
      oldRead.resolve({ content: 'pre-restore config' });
      await oldRequest;
    }
    assert.equal(state.vpnConfigLoaded, true, operation);
    assert.equal(state.vpnConfigLoading, false, operation);
    assert.equal(state.vpnConfigSnapshot, 'current config', operation);
    assert.equal(state.vpnConfigContent, 'current draft', operation);
  }
});

test('VPN delayed node test cannot cancel pending status and health from mode change', async t => {
  const latency = deferred(), status = deferred(), health = deferred(), refreshing = deferred();
  const state = fixture(t, {
    TestVPNNodeDelay: () => latency.promise,
    SetVPNMode: async () => {},
    GetVPNCurrentIP: async () => ({}),
    GetVPNStatus: () => { refreshing.resolve(); return status.promise; },
    GetVPNHealthReport: () => health.promise,
  });
  const previous = { mode: 'rule', currentGroup: 'Proxy', currentNode: 'Old node', nodeDelay: 100 };
  state.vpnStatus = previous;
  const testing = state.testVPNNodeDelay();
  const switching = state.changeVPNMode('global');
  await refreshing.promise;
  latency.resolve(30);
  await testing;
  assert.equal(previous.nodeDelay, 100);
  assert.equal(state.vpnModeChanging, true);

  status.resolve({ mode: 'global', currentGroup: 'GLOBAL', currentNode: 'New node', nodeDelay: 70 });
  health.resolve({ coreHealth: { status: 'ok' } });
  await switching;
  assert.equal(state.vpnStatus.mode, 'global');
  assert.equal(state.vpnStatus.nodeDelay, 70);
  assert.equal(state.vpnHealthReport.coreHealth.status, 'ok');
  assert.equal(state.vpnModeChanging, false);
});

test('VPN rule saves reuse the committed version after concurrent edits or failed read-back', async t => {
  const firstSave = deferred(), readBack = deferred(), reading = deferred();
  const versions = [];
  const state = fixture(t, {
    GetVPNRules: async () => {
      if (!versions.length) return { profileUid: 'active', sourceVersion: 'v1', draft: {} };
      if (versions.length === 2) { reading.resolve(); return readBack.promise; }
      return { profileUid: 'active', sourceVersion: 'v4', draft: { prepend: [{ raw: 'third' }] } };
    },
    SaveVPNRules: draft => {
      versions.push(draft.sourceVersion);
      assert.equal(draft.sourceVersion, 'v' + versions.length);
      return versions.length === 1 ? firstSave.promise : { saved: true, sourceVersion: 'v' + (versions.length + 1) };
    },
  });
  await state.loadVPNRules();
  const draft = state.vpnRulesDraft;
  draft.prepend.push({ raw: 'first' });
  state.vpnRulesEdited();
  const savingFirst = state.saveVPNRules();
  draft.prepend[0].raw = 'second';
  state.vpnRulesEdited();
  firstSave.resolve({ saved: true, sourceVersion: 'v2' });
  await savingFirst;
  assert.equal(state.vpnRulesDraft, draft);
  assert.equal(draft.sourceVersion, 'v2');
  assert.equal(draft.prepend[0].raw, 'second');
  assert.equal(JSON.parse(state.vpnRulesSnapshot).prepend[0].raw, 'first');
  assert.equal(JSON.parse(state.vpnRulesSnapshot).sourceVersion, 'v2');

  const savingSecond = state.saveVPNRules();
  await reading.promise;
  assert.equal(state.vpnRulesDraft.sourceVersion, 'v3');
  assert.equal(JSON.parse(state.vpnRulesSnapshot).sourceVersion, 'v3');
  readBack.reject(new Error('读取失败'));
  await savingSecond;
  assert.match(state.vpnRulesError, /已保存.*读取失败/);
  assert.equal(state.vpnRulesDirty(), false);
  draft.prepend[0].raw = 'third';
  state.vpnRulesEdited();
  await state.saveVPNRules();
  assert.deepEqual(versions, ['v1', 'v2', 'v3']);
  assert.equal(state.vpnRulesDirty(), false);
});

test('VPN focus drops the prior subscription rule test, reloading clean drafts and retaining dirty ones', async t => {
  for (const dirty of [false, true]) {
    let uid = 'old';
    const lateTest = deferred();
    const rules = t.mock.fn(async () => ({ profileUid: uid, sourceVersion: uid + '-version', draft: {} }));
    const status = t.mock.fn(async () => ({}));
    const state = fixture(t, {
      GetVPNProxyPorts: async () => ({}),
      GetVPNProfiles: async () => [{ uid, isCurrent: true }],
      GetVPNStatus: status,
      GetVPNHealthReport: async () => ({}),
      GetVPNSubscriptions: async () => ({}),
      GetVPNRules: rules,
      TestVPNRule: () => lateTest.promise,
    });
    state.vpnSubTab = 'rules';
    state.vpnCurrentProfile = { uid };
    await state.loadVPNRules();
    if (dirty) {
      state.vpnRulesDraft.prepend.push({ raw: 'keep this edit' });
      state.vpnRulesEdited();
    }
    state.setVPNRuleTestInput('old.example');
    const running = state.runVPNRuleTest();
    const priorDraft = state.vpnRulesDraft;
    uid = 'new';
    await state.refreshVPNOnFocus();
    lateTest.resolve({ host: 'old.example' });
    await running;
    assert.equal(state.vpnCurrentProfile.uid, 'new');
    assert.equal(state.vpnRuleTest.result, null);
    assert.equal(state.vpnRuleTest.stale, true);
    if (dirty) {
      assert.equal(rules.mock.callCount(), 1);
      assert.equal(status.mock.callCount(), 0);
      assert.equal(state.vpnRulesDraft, priorDraft);
      assert.equal(state.vpnRulesDraft.prepend[0].raw, 'keep this edit');
      assert.equal(state.vpnRulesConflict, true);
      assert.match(state.vpnRulesSaveError, /活跃订阅已变化/);
    } else {
      assert.equal(rules.mock.callCount(), 2);
      assert.equal(state.vpnRulesDraft.profileUid, 'new');
      assert.equal(state.vpnRulesConflict, false);
    }
  }
});

test('VPN one-line rule AI rejects obsolete instructions and old responses after changing back to the same text', async t => {
  const late = deferred();
  const preview = { draft: { prepend: [{ raw: 'DOMAIN,example.test,DIRECT' }] }, changes: [{ section: 'rules' }] };
  let requests = 0;
  const suggest = t.mock.fn(() => ++requests === 2 ? late.promise : preview);
  const state = fixture(t, { SuggestVPNRuleChange: suggest });
  state.aiReady = true;
  state.vpnRulesDraft = state.vpnDraftShape({ profileUid: 'active', sourceVersion: 'v1' });
  state.setVPNRuleAIInstruction('first instruction');
  await state.runVPNRuleAI();
  assert.equal(state.vpnAI.preview, preview);
  state.setVPNRuleAIInstruction('slow instruction');
  assert.equal(state.vpnAI.preview, null);
  await state.applyVPNRuleAI(false);
  assert.equal(state.vpnRulesDraft.prepend.length, 0);

  const request = state.runVPNRuleAI();
  state.setVPNRuleAIInstruction('example instruction');
  state.setVPNRuleAIInstruction('slow instruction');
  late.resolve(preview);
  await request;
  assert.equal(state.vpnAI.preview, null);
  await state.runVPNRuleAI();
  await state.applyVPNRuleAI(false);
  assert.equal(state.vpnRulesDraft.prepend[0].raw, 'DOMAIN,example.test,DIRECT');
  assert.equal(state.vpnRulesDraft.sourceVersion, 'v1');

  const html = await read('partials/vpn.html');
  assert.match(html, /@input="setVPNRuleAIInstruction\(\$event.target.value\)"/);
  assert.match(html, /@click="setVPNRuleAIInstruction\(ex\)"/);
});

test('VPN distinguishes degraded proxy listing from offline core and shows an unknown global exit', async t => {
  const measure = t.mock.fn();
  const state = fixture(t, { TestVPNNodeDelay: measure });
  state.vpnStatus = { mode: 'global', coreOnline: true, systemProxyEnabled: true, currentGroup: 'Proxy', currentNode: 'Rule node' };
  state.vpnHealthReport = {
    coreHealth: { status: 'warn', detail: '/proxies 读取失败' },
    checks: [{ id: 'core', status: 'ok' }],
  };
  assert.equal(state.vpnCoreOnline(), true);
  assert.equal(state.vpnHealthPillText(), 'VPN 已接管');
  assert.equal(state.vpnGlobalExitUnknown, true);
  await state.testVPNNodeDelay();
  assert.equal(measure.mock.callCount(), 0);
  state.vpnStatus.currentGroup = 'GLOBAL';
  state.vpnStatus.currentNode = '';
  assert.equal(state.vpnGlobalExitUnknown, true);
  state.vpnStatus.currentNode = 'Global node';
  assert.equal(state.vpnGlobalExitUnknown, false);
  state.vpnHealthReport.checks[0].status = 'warn';
  assert.equal(state.vpnCoreOnline(), false);
  assert.equal(state.vpnHealthPillText(), 'VPN 离线');
  const html = await read('partials/vpn.html');
  assert.match(html, /vpnGlobalExitUnknown \? '全局出口未知'/);
  assert.match(html, /x-show="vpnStatus\?\.currentGroup && !vpnGlobalExitUnknown"\s+x-text="[^"]*GLOBAL 全局出口/);
  const advanced = html.match(/<section id="vpn-rules-advanced"[\s\S]*?<\/section>/)[0];
  assert.doesNotMatch(advanced, /<button\b(?![^>]*\btype="button")/);
});
