import assert from 'node:assert/strict';
import test from 'node:test';
import { hostState } from './src/modules/host.js';

test('opening host keeps previous rates and leaves benchmarks manual', async t => {
  const requestCounts = {};
  t.mock.method(Date, 'now', () => 10_000);
  globalThis.document = { hidden: true, hasFocus: () => false };
  const snapshot = { timestamp: 10000, networks: [{ name: 'en0', received: 200, sent: 80 }] };
  globalThis.window = { go: { app: { App: new Proxy({
    GetHostSnapshot: async () => snapshot,
    GetHostHardware: async () => ({ model: 'fixture' }),
  }, { get(target, key) {
    return (...args) => {
      requestCounts[key] = (requestCounts[key] || 0) + 1;
      return target[key]?.(...args);
    };
  } }) } } };
  t.after(() => { delete globalThis.document; delete globalThis.window; });
  const host = hostState();
  assert.equal(host.hostInterval, 60_000);
  host.tab = 'host';
  host.hostPrevious = { timestamp: snapshot.timestamp - 4 * host.hostInterval, networks: [] };
  host.hostRates = [{ name: 'en0', receive: 23, send: 12 }];
  host.canLeaveCurrentView = async () => true;
  host.scrollPageTop = () => {};
  await host.openHost('hardware');
  await host.openHost('hardware');
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(requestCounts.GetHostHardware, 1);
  assert.equal(requestCounts.GetHostSnapshot, 2);
  assert.equal(requestCounts.RunHostDiskBenchmark, undefined);
  assert.equal(requestCounts.RunHostNetworkBenchmark, undefined);
  assert.deepEqual(host.hostRates, [{ name: 'en0', receive: 23, send: 12 }]);
  assert.equal(host.hostTimer, null);
});

test('canceling a rescan preserves the last report and selection', async t => {
  let rejectScan;
  globalThis.window = { go: { app: { App: {
    ScanHostStorage: () => new Promise((_resolve, reject) => { rejectScan = reject; }),
    CancelHostStorageScan: async () => { rejectScan('context canceled'); },
  } } } };
  t.after(() => { delete globalThis.window; });
  const host = hostState();
  host.showSuccess = () => {};
  host.hostStorage = { id: 'previous' };
  host.hostTrashNeedsRefresh = true;
  host.hostStorageSelection = ['old-candidate'];
  const scan = host.hostAnalyzeStorage();
  assert.equal(host.hostStorage.id, 'previous');
  await host.hostCancelStorage();
  await scan;
  assert.equal(host.hostStorage.id, 'previous');
  assert.deepEqual(host.hostStorageSelection, ['old-candidate']);
  assert.equal(host.hostTrashNeedsRefresh, true);
  assert.equal(host.hostStorageBusy, false);
});

test('visible Host keeps sampling without focus and pauses when hidden', t => {
  globalThis.document = { hidden: false, hasFocus: () => false };
  t.after(() => { delete globalThis.document; });
  const host = hostState();
  host.tab = 'host';
  const refresh = t.mock.method(host, 'refreshHost', () => {});
  host.hostSamplingChanged();
  assert.equal(host.hostCanSample(), true);
  assert.equal(refresh.mock.callCount(), 1);
  document.hidden = true;
  host.hostSamplingChanged();
  assert.equal(host.hostCanSample(), false);
  assert.equal(host.hostSamplingStatus, '窗口隐藏 · 已暂停');
  assert.equal(refresh.mock.callCount(), 1);
});

test('ending a process gives SIGTERM time before refreshing inventory', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  globalThis.window = { go: { app: { App: { KillHostProcess: async () => {} } } } };
  t.after(() => { delete globalThis.window; });
  const host = hostState();
  host.askConfirm = async () => true;
  host.showSuccess = () => {};
  const ports = t.mock.method(host, 'hostLoadPorts', async () => {});
  const processes = t.mock.method(host, 'hostLoadProcesses', async () => {});
  for (const fromPort of [false, true]) {
    const refresh = fromPort ? ports : processes;
    const task = host.hostTerminate({ pid: 42, startToken: 'start', name: 'fixture', address: '127.0.0.1:1234' }, fromPort);
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(refresh.mock.callCount(), 0);
    t.mock.timers.tick(499);
    assert.equal(refresh.mock.callCount(), 0);
    t.mock.timers.tick(1);
    await task;
    assert.equal(refresh.mock.callCount(), 1);
  }
});

test('moving items marks Trash usage stale until a successful scan', async t => {
  const item = { id: 'item', path: '/fixture/cache', bytes: 512 };
  globalThis.window = { go: { app: { App: {
    PreviewHostStorageCleanup: async () => ({ token: 'preview', items: [item] }),
    ApplyHostStorageCleanup: async () => [{ ...item, status: 'moved' }],
    ScanHostStorage: async () => ({ id: 'after', trashBytes: 512, groups: [], candidates: [] }),
  } } } };
  t.after(() => { delete globalThis.window; });
  const host = hostState();
  host.askConfirm = async () => true;
  host.showSuccess = () => {};
  host.refreshHost = () => {};
  host.hostStorage = { id: 'before', trashBytes: 0, groups: [], candidates: [item] };
  await host.hostCleanStorage([item.id]);
  assert.equal(host.hostTrashNeedsRefresh, true);
  await host.hostAnalyzeStorage();
  assert.equal(host.hostTrashNeedsRefresh, false);
  assert.equal(host.hostStorage.trashBytes, 512);
});

test('network metadata maps interfaces and respects the VPN module switch', async t => {
  globalThis.window = { go: { app: { App: {
    GetHostNetworkSummary: async () => ({
      defaultInterface: 'en0', vpnActive: true,
      interfaces: [{ name: 'en0', label: 'Wi-Fi', ipv4: ['192.0.2.5'] }],
      wifi: { redacted: true, rssi: -45 },
    }),
  } } } };
  t.after(() => { delete globalThis.window; });
  const host = hostState();
  host.moduleOn = () => false;
  await host.hostLoadNetworkSummary();
  assert.equal(host.hostDefaultInterface.ipv4[0], '192.0.2.5');
  assert.equal(host.hostInterface('xyz'), undefined);
  assert.match(host.hostWiFiStatus, /隐私保护.*-45 dBm/);
  assert.equal(host.hostCanOpenVPN, false);
  host.moduleOn = module => module === 'vpn';
  assert.equal(host.hostCanOpenVPN, true);
});

test('caffeinate transitions and ignores an older response after the exit event', async t => {
  let resolveStart;
  globalThis.window = { go: { app: { App: {
    StartHostCaffeinate: () => new Promise(resolve => { resolveStart = resolve; }),
    StopHostCaffeinate: async () => ({ active: false }),
  } } } };
  const host = hostState();
  t.after(() => {
    host.hostApplyCaffeinate({ active: false });
    delete globalThis.window;
  });
  const start = host.hostToggleCaffeinate();
  host.hostCaffeinateChanged({ active: false });
  resolveStart({ active: true });
  await start;
  assert.equal(host.hostCaffeinate.active, false);
  host.hostCaffeinateChanged({ active: true });
  assert.match(host.hostCaffeinateLabel, /持续/);
  await host.hostToggleCaffeinate();
  assert.equal(host.hostCaffeinate.active, false);
});

test('alerts validate settings and diagnoses report provider failures', async t => {
  const save = t.mock.fn(async form => form);
  globalThis.window = { go: { app: { App: {
    SaveHostAlertSettings: save,
    DiagnoseHostStatus: async focus => {
      if (focus === '失败') throw Error('连接失败');
      return { status: 'healthy', summary: '正常' };
    },
  } } } };
  t.after(() => { delete globalThis.window; });
  const host = hostState();
  host.aiReady = true;
  host.showSuccess = () => {};
  host.hostAlertDraft.cpuTempThresholdC = 111;
  await host.hostSaveAlerts();
  assert.match(host.hostAlertError, /60–110/);
  assert.equal(save.mock.callCount(), 0);
  host.hostAlertDraft.cpuTempThresholdC = 95;
  await host.hostSaveAlerts();
  assert.equal(save.mock.callCount(), 1);
  await host.hostRunDiagnosis();
  assert.equal(host.hostDiagnosisStatus, '健康');
  host.hostDiagnosisFocus = '失败';
  await host.hostRunDiagnosis();
  assert.match(host.hostDiagnosisError, /连接失败/);
});

test('temperature trend distinguishes readings above 100 °C', () => {
  const host = hostState();
  host.hostHistory = [{ temperature: 101 }, { temperature: 110 }];
  assert.equal(host.hostTrend('temperature'), 'M0.0 4.0 L120.0 2.0');
});

test('double click does not reverse sleep protection and expiry remains visible', async t => {
  const host = hostState();
  const start = t.mock.fn(async (seconds, display) => ({
    active: true, preventDisplay: display, expiresAt: Date.now() + seconds * 1000,
  }));
  const stop = t.mock.fn(async () => ({ active: false }));
  globalThis.window = { go: { app: { App: { StartHostCaffeinate: start, StopHostCaffeinate: stop } } } };
  t.after(() => { host.hostApplyCaffeinate({ active: false }); delete globalThis.window; });
  host.hostCaffeinateDuration = 7200;
  host.hostKeepDisplay = true;
  assert.equal(host.hostCaffeinateEnd, '未开启');
  await host.hostToggleCaffeinate(1);
  await host.hostToggleCaffeinate(2);
  assert.deepEqual(start.mock.calls[0].arguments, [7200, true]);
  assert.equal(stop.mock.callCount(), 0);
  assert.match(host.hostCaffeinateLabel, /120 分钟 .*到期/);
  t.mock.method(Date, 'now', () => host.hostCaffeinate.expiresAt);
  host.hostCaffeinateChanged({ active: false });
  assert.match(host.hostCaffeinateEnd, /已到期/);
});
