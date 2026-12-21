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

test('Amphetamine quick control covers installation, authorization and session labels', async t => {
  const calls = [];
  const active = { installed: true, running: true, sessionActive: true, closedDisplayEnabled: true, sessionRemainingSec: 0 };
  globalThis.window = { go: { app: { App: {
    OpenHostAmphetamine: async action => calls.push(action),
    StartHostAmphetamine: async options => { calls.push(options); return active; },
    StopHostAmphetamine: async () => ({ ...active, sessionActive: false }),
  } } } };
  t.after(() => { delete globalThis.window; });
  const host = hostState(); host.showSuccess = () => {}; host.showError = assert.fail;
  assert.equal(host.hostAmphetamineLabel, 'Amphetamine 检测中');
  host.hostAmphetamineChanged({ installed: false });
  assert.equal(host.hostAmphetamineLabel, '未安装 Amphetamine');
  assert.equal(host.hostAmphetamineMainLabel, '安装 Amphetamine');
  await host.hostAmphetamineMainAction(); assert.equal(calls[0], 'store');
  host.hostAmphetamineChanged({ installed: true, automationAuthorized: false });
  assert.equal(host.hostAmphetamineLabel, 'Amphetamine · 需自动化权限');
  await host.hostAmphetamineMainAction(); assert.equal(calls[1], 'automation_settings');
  host.hostAmphetamineChanged({ installed: true, sessionActive: false });
  assert.equal(host.hostAmphetamineLabel, '合盖不休眠 · 未开启');
  await host.hostAmphetamineMainAction();
  assert.deepEqual(calls[2], { durationMinutes: 0, allowDisplaySleep: true, closedDisplayMode: true });
  assert.equal(host.hostAmphetamineLabel, '合盖不休眠中 · 持续');
  for (const [seconds, label] of [[3660, '剩 61 分钟'], [-1, 'Trigger'], [-2, '规则会话']]) {
    host.hostAmphetamineChanged({ ...active, sessionRemainingSec: seconds });
    assert.equal(host.hostAmphetamineLabel, '合盖不休眠中 · ' + label);
  }
  for (const sessionActive of [false, true]) {
    host.hostAmphetamineChanged({ ...active, sessionActive, sessionRemainingSec: -3 });
    assert.equal(host.hostAmphetamineLabel, '合盖不休眠 · 未开启');
    assert.equal(host.hostAmphetamine.sessionActive, false);
  }
  host.hostAmphetamineChanged({ ...active, closedDisplayEnabled: false });
  assert.equal(host.hostAmphetamineLabel, 'Amphetamine 活跃 · 未开合盖');
  host.hostAmphetamineChanged(active); await host.hostAmphetamineMainAction();
  assert.equal(host.hostAmphetamine.sessionActive, false);
});

test('Amphetamine toggles, quick diagnostics and event synchronization', async t => {
  const calls = [];
  const status = { installed: true, running: true, sessionActive: true, closedDisplayEnabled: true, displaySleepAllowed: true };
  globalThis.window = { go: { app: { App: {
    SetHostAmphetamineClosedDisplay: async value => { calls.push(['closed', value]); return { ...status, closedDisplayEnabled: value }; },
    SetHostAmphetamineDisplaySleep: async value => { calls.push(['display', value]); return { ...status, displaySleepAllowed: value }; },
    DiagnoseHostAmphetamine: async () => ({ checks: [{ id: 'install', level: 'ok' }] }),
  } } } };
  t.after(() => { delete globalThis.window; delete globalThis.document; });
  const host = hostState(); host.showSuccess = () => {}; host.showError = assert.fail;
  host.hostAmphetamineChanged(status);
  await host.hostToggleAmphetamineClosedDisplay(); await host.hostToggleAmphetamineDisplaySleep();
  assert.deepEqual(calls, [['closed', false], ['display', false]]);
  host.hostSubTab = 'network'; host.canLeaveCurrentView = async () => true; host.scrollPageTop = () => {};
  host.hostProcesses = []; host.hostAlertSettings = {};
  let scrolled = false;
  globalThis.document = { getElementById: id => ({ scrollIntoView: () => { scrolled = id === 'host-amphetamine-card'; } }) };
  await host.hostQuickDiagnoseAmphetamine();
  assert.equal(host.hostSubTab, 'overview'); assert.equal(scrolled, true);
  assert.equal(host.hostAmphetamineDebugOpen, true); assert.equal(host.hostAmphetamineDebug.checks[0].level, 'ok');
  delete globalThis.document; await host.hostQuickDiagnoseAmphetamine();
  host.hostAmphetamineChanged({ ...status, sessionActive: false });
  assert.equal(host.hostAmphetamine.sessionActive, false);
});

test('Amphetamine rejects stale loads and duplicate controls, and resets busy on failure', async t => {
  let resolveLoad, resolveStart; let starts = 0;
  globalThis.window = { go: { app: { App: {
    GetHostAmphetamineStatus: () => new Promise(resolve => { resolveLoad = resolve; }),
    StartHostAmphetamine: () => { starts++; return new Promise(resolve => { resolveStart = resolve; }); },
    StopHostAmphetamine: async () => { throw Error('failure'); },
  } } } };
  t.after(() => { delete globalThis.window; });
  const host = hostState(); const errors = []; host.showError = error => errors.push(error); host.showSuccess = () => {};
  const old = host.hostLoadAmphetamine();
  host.hostAmphetamineChanged({ installed: true, sessionActive: true });
  resolveLoad({ installed: false }); await old;
  assert.equal(host.hostAmphetamine.installed, true);
  const load = host.hostLoadAmphetamine();
  await host.hostStartAmphetamine();
  assert.equal(starts, 0);
  resolveLoad({ installed: true, sessionActive: false }); await load;
  assert.equal(host.hostAmphetamine.installed, true);
  const start = host.hostStartAmphetamine(); host.hostStartAmphetamine();
  assert.equal(starts, 1);
  host.hostAmphetamineChanged({ installed: true, sessionActive: false });
  resolveStart({ installed: true, sessionActive: true }); await start;
  assert.equal(host.hostAmphetamine.sessionActive, false);
  const stop = host.hostStopAmphetamine();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(host.hostAmphetamineBusy, false);
  assert.equal(host.hostAmphetamineLoading, true);
  resolveLoad({ installed: true, automationAuthorized: false });
  await stop;
  assert.match(errors[0], /未生效/);
  assert.match(errors[1], /failure/);
  assert.equal(host.hostAmphetamineMainLabel, '自动化授权');
});

test('Amphetamine event listener is removed before registration', async () => {
  const { readFile } = await import('node:fs/promises');
  const source = await readFile(new URL('./src/main.js', import.meta.url), 'utf8');
  const setup = source.slice(source.indexOf('    setupEvents() {'));
  assert.ok(setup.indexOf("'host:amphetamine:changed'") < setup.indexOf("EventsOn('host:amphetamine:changed'"));
  assert.match(setup, /EventsOff\([^;]*'host:amphetamine:changed'/);
  assert.match(setup, /EventsOn\('host:amphetamine:changed', status => this\.hostAmphetamineChanged\(status\)\)/);
});

const activeSession = {
  installed: true, running: true, sessionActive: true, sessionRemainingSec: 0,
  closedDisplayEnabled: true, displaySleepAllowed: true, automationAuthorized: true,
};

function amphetamineHost(t, app) {
  const host = hostState();
  globalThis.window = { go: { app: { App: app } } };
  host.showSuccess = t.mock.fn();
  host.showError = t.mock.fn();
  t.after(() => {
    host.hostStopSampling();
    delete globalThis.window;
    delete globalThis.document;
  });
  return host;
}

test('refresh keeps header and overview controls locked until the newer probe finishes', async t => {
  let finishLoad;
  const write = t.mock.fn();
  const host = amphetamineHost(t, {
    GetHostAmphetamineStatus: () => new Promise(resolve => { finishLoad = resolve; }),
    DiagnoseHostAmphetamine: async () => ({ status: { ...activeSession, checkedAt: 100001 } }),
    StartHostAmphetamine: write, StopHostAmphetamine: write,
    SetHostAmphetamineClosedDisplay: write, SetHostAmphetamineDisplaySleep: write,
  });
  host.hostAmphetamineChanged({ ...activeSession, checkedAt: 100000 });
  const load = host.hostLoadAmphetamine();
  assert.equal(host.hostAmphetamineMainDisabled, true);
  await host.hostDiagnoseAmphetamine();
  assert.equal(host.hostAmphetamine.checkedAt, 100001);
  assert.equal(host.hostAmphetamineLoading, true);
  assert.equal(host.hostAmphetamineMainDisabled, true);
  assert.equal(host.hostAmphetamineControlDisabled, true);
  await host.hostAmphetamineMainAction();
  await host.hostStartAmphetamine();
  await host.hostStopAmphetamine();
  await host.hostToggleAmphetamineClosedDisplay();
  await host.hostToggleAmphetamineDisplaySleep();
  assert.equal(write.mock.callCount(), 0);
  finishLoad({ ...activeSession, checkedAt: 100002, sessionActive: false });
  await load;
  assert.equal(host.hostAmphetamine.checkedAt, 100002);
  assert.equal(host.hostAmphetamineMainLabel, '开启合盖不休眠');
  assert.equal(host.hostAmphetamineLoading, false);
  assert.equal(host.hostAmphetamineMainDisabled, false);
  assert.equal(host.hostAmphetamineControlDisabled, false);
});

test('a control timeout retries once after unlocking and a failed probe blocks cached actions until recovery', async t => {
  const load = t.mock.fn(async () => {
    assert.equal(host.hostAmphetamineBusy, false);
    throw Error('AppleScript 解析失败');
  });
  const stop = t.mock.fn(async () => { throw Error('控制超时'); });
  const open = t.mock.fn();
  const app = { StopHostAmphetamine: stop, GetHostAmphetamineStatus: load, OpenHostAmphetamine: open };
  const host = amphetamineHost(t, app);
  host.hostAmphetamineChanged({ ...activeSession, checkedAt: 100 });
  await host.hostAmphetamineMainAction();
  assert.equal(load.mock.callCount(), 1);
  assert.equal(host.hostAmphetamineUnknown, true);
  assert.match(host.hostAmphetamineError, /解析失败/);
  assert.equal(host.hostAmphetamineLabel, 'Amphetamine · 状态未知');
  assert.equal(host.hostAmphetamineMainDisabled, true);
  assert.equal(host.hostAmphetamineControlDisabled, true);
  assert.equal(host.hostAmphetamineLoading, false);
  await host.hostAmphetamineMainAction();
  await host.hostStopAmphetamine();
  assert.equal(stop.mock.callCount(), 1);
  await host.hostOpenAmphetamine('app');
  await host.hostOpenAmphetamine('automation_settings');
  assert.deepEqual(open.mock.calls.map(call => call.arguments), [['app'], ['automation_settings']]);
  host.hostAmphetamineChanged({ installed: false, checkedAt: 99 });
  assert.equal(host.hostAmphetamineUnknown, true);
  app.GetHostAmphetamineStatus = async () => ({ ...activeSession, checkedAt: 101 });
  await host.hostLoadAmphetamine();
  assert.equal(host.hostAmphetamineUnknown, false);
  assert.equal(host.hostAmphetamineError, '');
  assert.equal(host.hostAmphetamineMainDisabled, false);
});

test('first probe failure and incomplete diagnostics remain unknown until a definite event or diagnosis', async t => {
  const app = { GetHostAmphetamineStatus: async () => { throw Error('AppleScript 超时'); } };
  const host = amphetamineHost(t, app);
  await host.hostLoadAmphetamine();
  assert.equal(host.hostAmphetamineLabel, 'Amphetamine · 状态未知');
  assert.equal(host.hostAmphetamineMainDisabled, true);
  assert.equal(host.hostAmphetamineControlDisabled, true);
  app.DiagnoseHostAmphetamine = async () => ({
    status: { installed: true, running: false, checkedAt: 100 },
    checks: [{ id: 'process', level: 'warn', detail: '进程状态未知' }],
  });
  await host.hostDiagnoseAmphetamine();
  assert.equal(host.hostAmphetamineUnknown, true);
  assert.match(host.hostAmphetamineError, /进程状态未知/);
  host.hostAmphetamineChanged({ ...activeSession, checkedAt: 99 });
  assert.equal(host.hostAmphetamineUnknown, true);
  host.hostAmphetamineChanged({ ...activeSession, checkedAt: 101 });
  assert.equal(host.hostAmphetamineUnknown, false);
  assert.equal(host.hostAmphetamineError, '');
  app.DiagnoseHostAmphetamine = async () => ({
    status: { installed: true, running: true, automationError: '查询超时', sessionActive: false, checkedAt: 102 },
  });
  await host.hostDiagnoseAmphetamine();
  assert.equal(host.hostAmphetamineLabel, 'Amphetamine · 状态未知');
  app.DiagnoseHostAmphetamine = async () => ({ status: { installed: true, running: false, checkedAt: 103 } });
  await host.hostDiagnoseAmphetamine();
  assert.equal(host.hostAmphetamineUnknown, false);
  assert.equal(host.hostAmphetamineError, '');
  assert.equal(host.hostAmphetamineLabel, '合盖不休眠 · 未开启');
});

test('only definite events during a failed control suppress its recovery probe', async t => {
  for (const [event, retries] of [
    [{ installed: false, checkedAt: 200 }, 0],
    [{ installed: true, running: false, checkedAt: 200 }, 0],
    [{ ...activeSession, automationAuthorized: false, checkedAt: 200 }, 0],
    [{ ...activeSession, sessionActive: false, checkedAt: 201 }, 0],
    [{ ...activeSession, checkedAt: 200 }, 1],
    [{ ...activeSession, checkedAt: 0 }, 1],
    [{ installed: true, running: true, automationError: '超时', checkedAt: 201 }, 1],
    [{ installed: true, running: true, checkedAt: 201 }, 1],
  ]) {
    const load = t.mock.fn(async () => ({ ...activeSession, checkedAt: 300 }));
    const host = amphetamineHost(t, {
      GetHostAmphetamineStatus: load,
      StopHostAmphetamine: async () => {
        host.hostAmphetamineChanged(event);
        throw Error('控制失败');
      },
    });
    host.hostAmphetamineChanged({ ...activeSession, checkedAt: 200 });
    await host.hostStopAmphetamine();
    assert.equal(load.mock.callCount(), retries, JSON.stringify(event));
    assert.equal(host.hostAmphetamineUnknown, false);
    if (retries) assert.equal(host.hostAmphetamine.checkedAt, 300);
  }
});

test('an expired control response rechecks once after unlocking and never claims success', async t => {
  t.mock.timers.enable({ apis: ['Date'], now: 100000 });
  const expired = { ...activeSession, checkedAt: 80000, sessionRemainingSec: 20 };
  const load = t.mock.fn(async () => {
    assert.equal(host.hostAmphetamineBusy, false);
    return { ...activeSession, sessionActive: false, sessionRemainingSec: -3, checkedAt: 100001 };
  });
  const host = amphetamineHost(t, {
    StartHostAmphetamine: async () => expired,
    GetHostAmphetamineStatus: load,
  });
  host.tab = 'host';
  globalThis.document = { hidden: false };
  host.hostAmphetamineChanged({ installed: true, running: false, checkedAt: 70000 });
  await host.hostStartAmphetamine();
  assert.equal(load.mock.callCount(), 1);
  assert.equal(host.showSuccess.mock.callCount(), 0);
  assert.match(host.showError.mock.calls[0].arguments[0], /待确认/);
  assert.equal(host.hostAmphetamineLabel, '合盖不休眠 · 未开启');
  assert.equal(host.hostAmphetamineTimer, null);
  assert.equal(host.hostAmphetamineControlDisabled, false);
});

test('quick enable preserves timed and Trigger sessions and only ends them on explicit stop', async t => {
  const start = t.mock.fn();
  const stop = t.mock.fn(async () => ({ ...activeSession, sessionActive: false, sessionRemainingSec: -3 }));
  const closed = t.mock.fn(async enabled => ({ ...host.hostAmphetamine, closedDisplayEnabled: enabled }));
  const host = amphetamineHost(t, {
    StartHostAmphetamine: start, StopHostAmphetamine: stop, SetHostAmphetamineClosedDisplay: closed,
  });
  for (const seconds of [3660, -1]) {
    host.hostAmphetamineChanged({ ...activeSession, sessionRemainingSec: seconds,
      sessionIsTrigger: seconds === -1, closedDisplayEnabled: false });
    assert.equal(host.hostAmphetamineMainLabel, '开启合盖不休眠');
    await host.hostAmphetamineMainAction(1);
    assert.equal(host.hostAmphetamine.sessionRemainingSec, seconds);
    assert.equal(host.hostAmphetamine.sessionIsTrigger, seconds === -1);
    assert.equal(host.hostAmphetamineMainLabel, '结束会话');
    await host.hostAmphetamineMainAction(2);
    assert.equal(host.hostAmphetamine.sessionActive, true);
    await host.hostAmphetamineMainAction(1);
    assert.equal(host.hostAmphetamine.sessionActive, false);
  }
  assert.deepEqual(closed.mock.calls.map(call => call.arguments), [[true], [true]]);
  assert.equal(start.mock.callCount(), 0);
  assert.equal(stop.mock.callCount(), 2);
  assert.equal(host.showError.mock.callCount(), 0);
});

test('Automation denial locks controls and inactive sessions cannot change global defaults', async t => {
  const write = t.mock.fn();
  const host = amphetamineHost(t, {
    StartHostAmphetamine: write, StopHostAmphetamine: write,
    SetHostAmphetamineClosedDisplay: write, SetHostAmphetamineDisplaySleep: write,
  });
  for (const [patch, title] of [
    [{ running: false }, /启动/], [{ sessionActive: false }, /开启会话/],
    [{ automationAuthorized: false }, /自动化/],
  ]) {
    host.hostAmphetamineChanged({ ...activeSession, ...patch });
    assert.match(host.hostAmphetamineToggleTitle, title);
    await host.hostToggleAmphetamineClosedDisplay();
    await host.hostToggleAmphetamineDisplaySleep();
  }
  assert.equal(host.hostAmphetamineControlDisabled, true);
  await host.hostStartAmphetamine();
  await host.hostStopAmphetamine();
  host.hostAmphetamineChanged(activeSession);
  assert.equal(host.hostAmphetamineControlDisabled, false);
  assert.equal(host.hostAmphetamineToggleTitle, '');
  await host.hostStartAmphetamine(2);
  await host.hostStopAmphetamine(2);
  await host.hostToggleAmphetamineClosedDisplay(2);
  await host.hostToggleAmphetamineDisplaySleep(2);
  assert.equal(write.mock.callCount(), 0);
});

test('failed control reloads once after unlocking unless a current status event arrived', async t => {
  const denied = { ...activeSession, automationAuthorized: false, checkedAt: 300 };
  const load = t.mock.fn(async () => {
    assert.equal(host.hostAmphetamineBusy, false);
    return denied;
  });
  const host = amphetamineHost(t, {
    GetHostAmphetamineStatus: load,
    StartHostAmphetamine: async () => {
      host.hostAmphetamineChanged({ ...activeSession, checkedAt: 100 });
      throw Error('-1743');
    },
    StopHostAmphetamine: async () => {
      host.hostAmphetamineChanged({ ...denied, checkedAt: 500 });
      throw Error('-1743');
    },
  });
  host.hostAmphetamineChanged({ installed: true, running: false, checkedAt: 200 });
  await host.hostStartAmphetamine();
  assert.equal(host.hostAmphetamineMainLabel, '自动化授权');
  assert.equal(load.mock.callCount(), 1);
  host.hostAmphetamineChanged({ ...activeSession, checkedAt: 400 });
  await host.hostStopAmphetamine();
  assert.equal(host.hostAmphetamine.checkedAt, 500);
  assert.equal(host.hostAmphetamineBusy, false);
  assert.equal(host.showError.mock.callCount(), 2);
  assert.equal(load.mock.callCount(), 1);
});

test('control feedback reports an ineffective start and a Trigger restart', async t => {
  const host = amphetamineHost(t, {
    StartHostAmphetamine: async () => ({ ...activeSession, closedDisplayEnabled: false }),
    StopHostAmphetamine: async () => ({ ...activeSession, sessionIsTrigger: true, sessionRemainingSec: -1 }),
  });
  await host.hostStartAmphetamine();
  await host.hostStopAmphetamine();
  assert.match(host.showError.mock.calls[0].arguments[0], /合盖不休眠未生效/);
  assert.match(host.showError.mock.calls[1].arguments[0], /Trigger.*重启/);
  assert.equal(host.showSuccess.mock.callCount(), 0);
});

test('a newer control response wins over an intermediate event, but not a later snapshot', async t => {
  const host = amphetamineHost(t, {
    StartHostAmphetamine: async () => {
      host.hostAmphetamineChanged({ ...activeSession, sessionActive: false, checkedAt: 100 });
      return { ...activeSession, checkedAt: 200 };
    },
    StopHostAmphetamine: async () => {
      host.hostAmphetamineChanged({ ...activeSession, sessionIsTrigger: true, checkedAt: 400 });
      return { ...activeSession, sessionActive: false, checkedAt: 300 };
    },
  });
  await host.hostStartAmphetamine();
  assert.equal(host.hostAmphetamine.checkedAt, 200);
  assert.equal(host.showSuccess.mock.callCount(), 1);
  await host.hostStopAmphetamine();
  assert.equal(host.hostAmphetamine.checkedAt, 400);
  assert.match(host.showError.mock.calls[0].arguments[0], /Trigger/);
});

test('diagnostic status supersedes a slow probe and ignores older events and reports', async t => {
  let finishLoad;
  const report = { status: { ...activeSession, checkedAt: 200 }, checks: [] };
  const host = amphetamineHost(t, {
    GetHostAmphetamineStatus: () => new Promise(resolve => { finishLoad = resolve; }),
    DiagnoseHostAmphetamine: async () => report,
  });
  const load = host.hostLoadAmphetamine();
  await host.hostDiagnoseAmphetamine();
  assert.equal(host.hostAmphetamineLabel, '合盖不休眠中 · 持续');
  finishLoad({ installed: false, checkedAt: 100 });
  await load;
  host.hostAmphetamineChanged({ installed: false, checkedAt: 150 });
  assert.equal(host.hostAmphetamine.checkedAt, 200);
  assert.equal(host.hostAmphetamineLoading, false);
  host.hostAmphetamineChanged({ ...activeSession, sessionActive: false, checkedAt: 300 });
  await host.hostDiagnoseAmphetamine();
  assert.equal(host.hostAmphetamine.checkedAt, 300);
  assert.equal(host.hostAmphetamine.sessionActive, false);
});

test('timed sessions count down from checkedAt across fast samples and recheck expiry only once', async t => {
  t.mock.timers.enable({ apis: ['Date', 'setInterval', 'setTimeout'], now: 100000 });
  const timed = { ...activeSession, checkedAt: 70000, sessionRemainingSec: 120 };
  const load = t.mock.fn(async () => timed);
  const host = amphetamineHost(t, {
    GetHostAmphetamineStatus: load, GetHostSnapshot: async () => ({ timestamp: Date.now() }),
  });
  globalThis.document = { hidden: false };
  host.tab = 'host';
  host.hostSubTab = 'storage';
  // Drive samples explicitly so the one-minute probe cannot mask or duplicate the expiry check.
  host.hostInterval = 300000;
  host.hostAmphetamineChanged(timed);
  assert.equal(host.hostAmphetamineLabel, '合盖不休眠中 · 剩 2 分钟');
  for (let i = 0; i < 29; i++) {
    t.mock.timers.tick(1000);
    await host.refreshHost();
  }
  t.mock.timers.tick(1000);
  assert.equal(host.hostAmphetamineLabel, '合盖不休眠中 · 剩 1 分钟');
  assert.equal(load.mock.callCount(), 0);
  t.mock.timers.tick(60000);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(load.mock.callCount(), 1);
  assert.match(host.hostAmphetamineLabel, /待确认/);
  assert.equal(host.hostAmphetamineTimer, null);
  t.mock.timers.tick(90000);
  assert.equal(load.mock.callCount(), 1);
});

test('Amphetamine clock stops while hidden, paused or away and resumes with elapsed time', t => {
  t.mock.timers.enable({ apis: ['Date', 'setInterval'], now: 100000 });
  const host = amphetamineHost(t, {});
  globalThis.document = { hidden: false };
  host.tab = 'host';
  t.mock.method(host, 'refreshHost', () => {});
  const timed = { ...activeSession, sessionRemainingSec: 180, checkedAt: Date.now() };
  host.hostAmphetamineChanged(timed);
  assert.notEqual(host.hostAmphetamineTimer, null);
  document.hidden = true;
  host.hostSamplingChanged();
  assert.equal(host.hostAmphetamineTimer, null);
  t.mock.timers.tick(60000);
  document.hidden = false;
  host.hostSamplingChanged();
  assert.equal(host.hostAmphetamineLabel, '合盖不休眠中 · 剩 2 分钟');
  host.hostPaused = true;
  host.hostSamplingChanged();
  assert.equal(host.hostAmphetamineTimer, null);
  host.hostPaused = false;
  host.hostSamplingChanged();
  assert.notEqual(host.hostAmphetamineTimer, null);
  host.hostStopSampling();
  host.tab = 'ai';
  host.hostAmphetamineChanged(timed);
  assert.equal(host.hostAmphetamineTimer, null);
});

test('an expired diagnostic snapshot prompts a single probe even when the probe returns the same data', async t => {
  const expired = { ...activeSession, checkedAt: Date.now() - 60000, sessionRemainingSec: 10 };
  const load = t.mock.fn(async () => expired);
  const host = amphetamineHost(t, {
    GetHostAmphetamineStatus: load, DiagnoseHostAmphetamine: async () => ({ status: expired }),
  });
  host.tab = 'host';
  globalThis.document = { hidden: false };
  await host.hostDiagnoseAmphetamine();
  assert.equal(load.mock.callCount(), 1);
  assert.equal(host.hostAmphetamineTimer, null);
  assert.equal(host.hostAmphetamineLoading, false);
  assert.match(host.hostAmphetamineLabel, /待确认/);
});

test('sampling probes external changes at most once per minute while visible and idle', async t => {
  let now = 100000;
  t.mock.method(Date, 'now', () => now);
  const load = t.mock.fn(async () => activeSession);
  const host = amphetamineHost(t, {
    GetHostAmphetamineStatus: load, GetHostSnapshot: async () => ({ timestamp: now }),
  });
  host.tab = 'host';
  host.hostSubTab = 'storage';
  globalThis.document = { hidden: false };
  host.hostAmphetamineChanged({ installed: true, sessionActive: false });
  now += 59999;
  await host.refreshHost();
  assert.equal(load.mock.callCount(), 0);
  now++;
  for (const field of ['hostPaused', 'hostAmphetamineBusy', 'hostAmphetamineLoading']) {
    host[field] = true;
    await host.refreshHost(true);
    host[field] = false;
  }
  document.hidden = true;
  await host.refreshHost(true);
  assert.equal(load.mock.callCount(), 0);
  document.hidden = false;
  await host.refreshHost();
  await host.refreshHost();
  assert.equal(load.mock.callCount(), 1);
  assert.equal(host.hostAmphetamineLabel, '合盖不休眠中 · 持续');
});
