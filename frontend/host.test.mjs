import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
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
    processes.mock.resetCalls();
    const task = host.hostTerminate({ pid: 42, startToken: 'start', name: 'fixture', address: '127.0.0.1:1234' }, fromPort);
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(processes.mock.callCount(), 0);
    assert.equal(ports.mock.callCount(), 0);
    t.mock.timers.tick(499);
    assert.equal(processes.mock.callCount(), 0);
    assert.equal(ports.mock.callCount(), 0);
    t.mock.timers.tick(1);
    await task;
    assert.deepEqual(processes.mock.calls.map(call => call.arguments[0].full), [false, true]);
    assert.equal(ports.mock.callCount(), Number(fromPort));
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

const idleWake = { active: false, helperInstalled: false };
const activeWake = { ...idleWake, active: true, preventDisplay: false, preventLidSleep: true };

function wakeHost(t, app) {
  const host = Object.assign(hostState(), {
    tab: 'host',
    hostProcesses: [],
    hostAlertSettings: {},
    scrollPageTop: () => {},
    canLeaveCurrentView: async () => true,
    showError: t.mock.fn(),
  });
  globalThis.window = { go: { app: { App: app } } };
  globalThis.document = { hidden: false };
  t.after(() => {
    host.hostStopSampling();
    delete globalThis.window;
    delete globalThis.document;
  });
  return host;
}

test('starts with native defaults, hot switches both policies, and stops', async t => {
  let status;
  const start = t.mock.fn(async options => (status = { ...activeWake, ...options }));
  const display = t.mock.fn(async preventDisplay => (status = { ...status, preventDisplay }));
  const lid = t.mock.fn(async preventLidSleep => (status = { ...status, preventLidSleep }));
  const stop = t.mock.fn(async () => ({ ...idleWake, lastEndReason: 'manual' }));
  const host = wakeHost(t, {
    StartHostWake: start, SetHostWakeDisplay: display, SetHostWakeLidSleep: lid, StopHostCaffeinate: stop,
  });

  assert.equal(host.hostCaffeinateLabel, '防休眠 · 未开启');
  await host.hostToggleWakeDisplay();
  await host.hostToggleWakeLidSleep();
  assert.equal(display.mock.callCount(), 0);
  assert.equal(lid.mock.callCount(), 0);
  await host.hostToggleCaffeinate(1);
  assert.deepEqual(start.mock.calls[0].arguments, [{
    durationSec: 0, preventDisplay: false, preventLidSleep: true,
    lowBatteryGuard: true, lowBatteryPercent: 15,
  }]);
  assert.equal(host.hostCaffeinateLabel, '防休眠中 · 持续 · 合盖不休眠 · 允许熄屏');
  assert.equal(host.hostKeepDisplay, false);
  assert.equal(host.hostPreventLidSleep, true);

  await host.hostToggleWakeDisplay(1);
  assert.deepEqual(display.mock.calls[0].arguments, [true]);
  assert.equal(host.hostWakeDisplayLabel, '保持亮屏');
  assert.equal(host.hostKeepDisplay, true);
  assert.equal(host.hostPreventLidSleep, true);
  await host.hostToggleWakeLidSleep(1);
  assert.deepEqual(lid.mock.calls[0].arguments, [false]);
  assert.equal(host.hostWakeLidLabel, '合盖不休眠：关');
  assert.equal(host.hostCaffeinateLabel, '防休眠中 · 持续 · 亮屏');
  assert.equal(host.hostKeepDisplay, true);
  assert.equal(host.hostPreventLidSleep, false);

  await host.hostToggleWakeDisplay(1);
  await host.hostQuickWakeLidSleep(1);
  assert.deepEqual(display.mock.calls[1].arguments, [false]);
  assert.deepEqual(lid.mock.calls[1].arguments, [true]);
  assert.equal(host.hostKeepDisplay, false);
  assert.equal(host.hostPreventLidSleep, true);

  await host.hostToggleCaffeinate(1);
  assert.equal(stop.mock.callCount(), 1);
  assert.equal(host.hostCaffeinateLabel, '已关闭');
});

test('quick lid start mirrors the active lid policy while retaining the other start options', async t => {
  const start = t.mock.fn(async options => ({ ...activeWake, ...options }));
  const host = wakeHost(t, { StartHostWake: start });
  host.hostCaffeinateDuration = 14400;
  host.hostKeepDisplay = true;
  host.hostPreventLidSleep = false;
  host.hostLowBatteryGuard = false;
  assert.equal(host.hostWakeLidLabel, '合盖不休眠');

  await host.hostToggleCaffeinate(1);
  assert.deepEqual(start.mock.calls[0].arguments, [{
    durationSec: 14400, preventDisplay: true, preventLidSleep: false,
    lowBatteryGuard: false, lowBatteryPercent: 15,
  }]);
  host.hostApplyCaffeinate(idleWake);
  await host.hostQuickWakeLidSleep(1);
  assert.deepEqual(start.mock.calls[1].arguments, [{ ...start.mock.calls[0].arguments[0], preventLidSleep: true }]);
  assert.equal(host.hostPreventLidSleep, true);
  assert.equal(host.hostWakeLidLabel, '合盖不休眠：开');
});

test('only accepted active snapshots synchronize wake options and the battery threshold', t => {
  const host = wakeHost(t, {});
  host.hostApplyCaffeinate({
    ...activeWake, revision: 2, preventDisplay: true, preventLidSleep: false,
    lowBatteryGuard: false, lowBatteryPercent: 20,
  });
  assert.equal(host.hostKeepDisplay, true);
  assert.equal(host.hostPreventLidSleep, false);
  assert.equal(host.hostLowBatteryGuard, false);
  assert.equal(host.hostLowBatteryPercent, 20);

  host.hostApplyCaffeinate({ ...activeWake, revision: 1, lowBatteryGuard: true, lowBatteryPercent: 15 });
  assert.equal(host.hostKeepDisplay, true);
  assert.equal(host.hostPreventLidSleep, false);
  assert.equal(host.hostLowBatteryGuard, false);
  assert.equal(host.hostLowBatteryPercent, 20);

  host.hostApplyCaffeinate({ ...activeWake, revision: 3, lowBatteryGuard: true, lowBatteryPercent: 0 });
  assert.equal(host.hostKeepDisplay, false);
  assert.equal(host.hostPreventLidSleep, true);
  assert.equal(host.hostLowBatteryGuard, true);
  assert.equal(host.hostLowBatteryPercent, 20);

  host.hostApplyCaffeinate({
    ...idleWake, revision: 4, preventDisplay: true, preventLidSleep: false,
    lowBatteryGuard: false, lowBatteryPercent: 15,
  });
  assert.equal(host.hostKeepDisplay, false);
  assert.equal(host.hostPreventLidSleep, true);
  assert.equal(host.hostLowBatteryGuard, true);
  assert.equal(host.hostLowBatteryPercent, 20);
});

test('helper installation and removal require confirmation and serialize the prompt with writes', async t => {
  const install = t.mock.fn(async () => ({ ...idleWake, helperInstalled: true }));
  const uninstall = t.mock.fn(async () => ({ ...idleWake, lastEndReason: 'restored' }));
  const host = wakeHost(t, { InstallHostLidSleepHelper: install, UninstallHostLidSleepHelper: uninstall });
  let confirm;
  host.askConfirm = t.mock.fn(() => new Promise(resolve => { confirm = resolve; }));

  const installCanceled = host.hostInstallLidSleepHelper(1);
  await host.hostInstallLidSleepHelper(1);
  await host.hostToggleCaffeinate(1);
  assert.equal(host.hostWakeControlsLocked, true);
  assert.equal(host.askConfirm.mock.callCount(), 1);
  assert.match(host.askConfirm.mock.calls[0].arguments[0], /\/usr\/bin\/pmset -a disablesleep 0.*\/usr\/bin\/pmset -a disablesleep 1.*visudo -cf/);
  confirm(false);
  await installCanceled;
  assert.equal(install.mock.callCount(), 0);
  assert.equal(host.hostWakeControlsLocked, false);

  const installAccepted = host.hostInstallLidSleepHelper(1);
  confirm(true);
  await installAccepted;
  assert.equal(install.mock.callCount(), 1);
  assert.equal(host.hostCaffeinate.helperInstalled, true);
  const removeCanceled = host.hostUninstallLidSleepHelper(1);
  confirm(false);
  await removeCanceled;
  assert.equal(uninstall.mock.callCount(), 0);
  assert.equal(host.hostCaffeinate.helperInstalled, true);
  const removeAccepted = host.hostUninstallLidSleepHelper(1);
  confirm(true);
  await removeAccepted;
  assert.equal(uninstall.mock.callCount(), 1);
  assert.equal(host.hostCaffeinate.helperInstalled, false);
});

test('shows residual sleep as a warning and applies a one-click restore snapshot', async t => {
  const restore = t.mock.fn(async () => ({
    ...idleWake, systemSleepDisabled: false, residualSleepDisabled: false, lastEndReason: 'restored',
  }));
  const host = wakeHost(t, { RestoreHostSystemSleep: restore });
  const residual = { systemSleepDisabled: true, residualSleepDisabled: true };
  host.hostApplyCaffeinate({ ...activeWake, systemSleepDisabled: true, residualSleepDisabled: false });
  assert.equal(host.hostWakeResidualWarning, false);
  host.hostApplyCaffeinate({ ...activeWake, ...residual, preventLidSleep: false });
  assert.equal(host.hostWakeResidualWarning, true);
  host.hostApplyCaffeinate({ ...idleWake, ...residual });
  assert.equal(host.hostCaffeinateLabel, '系统 SleepDisabled=1（残留）');
  await host.hostRestoreSystemSleep(1);
  await host.hostRestoreSystemSleep(2);
  assert.equal(restore.mock.callCount(), 1);
  assert.equal(host.hostCaffeinate.systemSleepDisabled, false);
  assert.equal(host.hostWakeResidualWarning, false);
  assert.equal(host.hostCaffeinateLabel, '已恢复正常休眠');
});

test('residual risk survives unknown reads and clears only on a newer confirmed zero without residuals', t => {
  const host = wakeHost(t, {});
  host.hostApplyCaffeinate({ ...idleWake, revision: 1, systemSleepDisabled: null });
  assert.equal(host.hostWakeResidualWarning, false);
  assert.equal(host.hostWakeShowRestore, true);
  assert.equal(host.hostWakeRestoreLocked, false);
  host.hostApplyCaffeinate({ ...idleWake, revision: 2, systemSleepDisabled: true, residualSleepDisabled: true });
  assert.equal(host.hostCaffeinateLabel, '系统 SleepDisabled=1（残留）');
  host.hostApplyCaffeinate({ ...idleWake, revision: 3, systemSleepDisabled: null, residualSleepDisabled: false });
  assert.equal(host.hostWakeResidualWarning, true);
  assert.equal(host.hostWakeShowRestore, true);
  assert.match(host.hostCaffeinateLabel, /未确认/);
  assert.doesNotMatch(host.hostCaffeinateLabel, /=1/);
  host.hostApplyCaffeinate({ ...idleWake, revision: 2, systemSleepDisabled: false });
  assert.equal(host.hostWakeResidualWarning, true);
  host.hostApplyCaffeinate({ ...activeWake, revision: 4, systemSleepDisabled: true });
  assert.equal(host.hostWakeResidualWarning, true);
  host.hostApplyCaffeinate({ ...idleWake, revision: 5, systemSleepDisabled: false, residualSleepDisabled: true });
  assert.equal(host.hostWakeResidualWarning, true);
  assert.equal(host.hostWakeShowRestore, true);
  host.hostApplyCaffeinate({ ...idleWake, revision: 6, systemSleepDisabled: false, residualSleepDisabled: false });
  assert.equal(host.hostWakeResidualWarning, false);
  assert.equal(host.hostWakeShowRestore, false);
});

test('an idle-only session can restore from the header without ending the session', async t => {
  const session = { ...activeWake, preventLidSleep: false };
  const restore = t.mock.fn(async () => ({ ...session, revision: 2, systemSleepDisabled: false }));
  const host = wakeHost(t, { RestoreHostSystemSleep: restore });
  host.hostApplyCaffeinate({ ...session, revision: 1, residualSleepDisabled: true });
  assert.equal(host.hostWakeResidualWarning, true);
  assert.equal(host.hostWakeRestoreLocked, false);
  await host.hostRestoreSystemSleep(1);
  assert.equal(restore.mock.callCount(), 1);
  assert.equal(host.hostCaffeinate.active, true);
  assert.equal(host.hostWakeResidualWarning, false);
});

test('a failed restore and failed recheck keep the warning and allow a retry while other writes stay locked', async t => {
  const app = {
    RestoreHostSystemSleep: async () => {
      host.hostApplyCaffeinate({ ...idleWake, revision: 2, lastEndReason: 'restored', systemSleepDisabled: null });
      throw Error('管理员取消授权');
    },
    GetHostCaffeinateStatus: async () => { throw Error('无法回读'); },
  };
  const host = wakeHost(t, app);
  host.hostApplyCaffeinate({ ...idleWake, revision: 1, systemSleepDisabled: true, residualSleepDisabled: true });
  await host.hostRestoreSystemSleep();
  assert.match(host.showError.mock.calls[0].arguments[0], /管理员取消授权/);
  assert.equal(host.hostWakeResidualWarning, true);
  assert.equal(host.hostWakeShowRestore, true);
  assert.equal(host.hostWakeControlsLocked, true);
  assert.equal(host.hostWakeRestoreLocked, false);
  assert.notEqual(host.hostCaffeinateEnd, '已恢复正常休眠');
  app.RestoreHostSystemSleep = async () => ({
    ...idleWake, revision: 3, systemSleepDisabled: false, lastEndReason: 'restored',
  });
  await host.hostRestoreSystemSleep();
  assert.equal(host.hostCaffeinateLabel, '已恢复正常休眠');
  assert.equal(host.hostWakeShowRestore, false);
});

test('an unconfirmed restore never reports success even if a previous restored reason persists', async t => {
  const unconfirmed = { ...idleWake, lastEndReason: 'restored', systemSleepDisabled: null };
  const load = t.mock.fn(async () => ({ ...unconfirmed, revision: 3 }));
  const host = wakeHost(t, {
    RestoreHostSystemSleep: async () => ({ ...unconfirmed, revision: 2 }),
    GetHostCaffeinateStatus: load,
  });
  host.hostApplyCaffeinate({ ...unconfirmed, revision: 1, systemSleepDisabled: false });
  assert.equal(host.hostCaffeinateLabel, '已恢复正常休眠');
  await host.hostRestoreSystemSleep();
  assert.equal(load.mock.callCount(), 1);
  assert.match(host.showError.mock.calls[0].arguments[0], /未确认.*SleepDisabled=0/);
  assert.notEqual(host.hostCaffeinateEnd, '已恢复正常休眠');
  assert.equal(host.hostWakeShowRestore, true);
  host.hostApplyCaffeinate({ ...unconfirmed, revision: 4, systemSleepDisabled: true, residualSleepDisabled: true });
  assert.notEqual(host.hostWakeSessionLabel, '已恢复正常休眠');
});

test('an early event with a previous restored reason cannot announce success before a command rejects', async t => {
  const restored = { ...idleWake, lastEndReason: 'restored', systemSleepDisabled: false };
  let rejectRestore;
  const host = wakeHost(t, {
    RestoreHostSystemSleep: () => new Promise((_resolve, reject) => { rejectRestore = reject; }),
    GetHostCaffeinateStatus: async () => ({ ...restored, revision: 3 }),
  });
  host.hostApplyCaffeinate({ ...idleWake, revision: 1, systemSleepDisabled: null });
  const pending = host.hostRestoreSystemSleep();
  host.hostApplyCaffeinate({ ...restored, revision: 2 });
  const labelDuringCommand = host.hostCaffeinateLabel;
  rejectRestore(Error('恢复命令失败'));
  await pending;
  assert.match(host.showError.mock.calls[0].arguments[0], /恢复命令失败/);
  assert.notEqual(labelDuringCommand, '已恢复正常休眠');
  assert.notEqual(host.hostCaffeinateLabel, '已恢复正常休眠');
});

test('backend revisions outrank equal timestamps, clock rollback and late unversioned replies', t => {
  const host = wakeHost(t, {});
  host.hostApplyCaffeinate({ ...idleWake, revision: 10, checkedAt: 500 });
  host.hostApplyCaffeinate({ ...activeWake, revision: 11, checkedAt: 500 });
  assert.equal(host.hostCaffeinate.active, true);
  for (const revision of [10, 11, 0, undefined]) {
    host.hostApplyCaffeinate({ ...idleWake, revision, checkedAt: 900 });
    assert.equal(host.hostCaffeinate.revision, 11);
    assert.equal(host.hostCaffeinate.active, true);
  }
  host.hostApplyCaffeinate({ ...idleWake, revision: 12, checkedAt: 100, lastEndReason: 'manual' });
  assert.equal(host.hostCaffeinateLabel, '已关闭');
  assert.equal(host.hostCaffeinate.revision, 12);
});

test('diagnostic report and status must both win the same revision race', async t => {
  let finish;
  const host = wakeHost(t, { DiagnoseHostWake: () => new Promise(resolve => { finish = resolve; }) });
  const first = { status: { ...idleWake, revision: 2, checkedAt: 400 }, checks: [], rawAssertions: 'first' };
  const initial = host.hostDiagnoseWake();
  finish(first);
  await initial;
  assert.equal(host.hostWakeDebug, first);
  const slow = host.hostDiagnoseWake();
  host.hostApplyCaffeinate({ ...activeWake, revision: 4, checkedAt: 200 });
  finish({ status: { ...idleWake, revision: 3, checkedAt: 500 }, checks: [], rawAssertions: 'late' });
  await slow;
  assert.equal(host.hostWakeDebug, first);
  assert.equal(host.hostCaffeinate.revision, 4);
  const newer = host.hostDiagnoseWake();
  const latest = { status: { ...idleWake, revision: 5, checkedAt: 100 }, checks: [], rawAssertions: 'new' };
  finish(latest);
  await newer;
  assert.equal(host.hostWakeDebug, latest);
  assert.equal(host.hostCaffeinate.revision, 5);
});

test('diagnostic shortcut opens overview, scrolls after rendering and applies all five checks', async t => {
  const checks = ['ok', 'warn', 'error', 'info', 'ok']
    .map((level, id) => ({ id, level, label: '检查 ' + id, detail: '详情', hint: '提示' }));
  const report = {
    status: { ...activeWake, checkedAt: 102, lidClosed: false, onACPower: false, batteryPercent: 0 },
    checks, rawAssertions: 'pmset output', checkedAt: 102,
  };
  const diagnose = t.mock.fn(async () => report);
  const host = wakeHost(t, { DiagnoseHostWake: diagnose });
  host.hostSubTab = 'network';
  const scroll = t.mock.fn();
  const nextTick = t.mock.fn(callback => {
    assert.equal(host.hostSubTab, 'overview');
    callback();
  });
  host.$nextTick = nextTick;
  document.getElementById = id => id === 'host-wake-card' ? { scrollIntoView: scroll } : null;

  await host.hostQuickDiagnoseWake(1);
  await host.hostQuickDiagnoseWake(2);
  assert.equal(diagnose.mock.callCount(), 1);
  assert.equal(nextTick.mock.callCount(), 1);
  assert.deepEqual(scroll.mock.calls[0].arguments, [{ behavior: 'smooth', block: 'start' }]);
  assert.equal(host.hostWakeDebugOpen, true);
  assert.deepEqual(host.hostWakeDebug, report);
  assert.deepEqual(host.hostCaffeinate, report.status);
  assert.equal(host.hostWakePowerLabel, '开盖 · 电池 0%');
  host.hostApplyCaffeinate({ ...activeWake, checkedAt: 103, lidClosed: true, onACPower: true });
  assert.equal(host.hostWakePowerLabel, '合盖 · 外接电源');

  delete globalThis.document;
  delete host.$nextTick;
  host.hostWakeDebugOpen = false;
  await host.hostQuickDiagnoseWake(1);
  assert.equal(diagnose.mock.callCount(), 2);
  assert.equal(host.hostWakeDebugOpen, true);
  assert.equal(host.hostCaffeinate.checkedAt, 103);
});

test('end reason labels are stable across idle refreshes and take priority over clock inference', t => {
  let now = new Date(2026, 11, 22, 16, 30).getTime();
  t.mock.method(Date, 'now', () => now);
  const host = wakeHost(t, {});
  host.hostPaused = true;
  host.hostApplyCaffeinate({ ...activeWake, expiresAt: now });
  host.hostApplyCaffeinate({ ...idleWake, lastEndReason: 'low_battery' });
  assert.equal(host.hostCaffeinateLabel, '低电量已自动结束');
  host.hostApplyCaffeinate({ ...activeWake, expiresAt: now });
  host.hostApplyCaffeinate({ ...idleWake, lastEndReason: 'expired' });
  assert.equal(host.hostCaffeinateLabel, '已到期 · 16:30');
  now += 60_000;
  host.hostApplyCaffeinate({ ...idleWake, lastEndReason: 'expired' });
  assert.equal(host.hostCaffeinateLabel, '已到期 · 16:30');
});

test('controls drop double clicks and overlapping writes even when a toggle action reverses', async t => {
  let finishStart;
  const start = t.mock.fn(() => new Promise(resolve => { finishStart = resolve; }));
  const stop = t.mock.fn(async () => idleWake);
  const lid = t.mock.fn(async value => ({ ...activeWake, preventLidSleep: value }));
  const host = wakeHost(t, { StartHostWake: start, StopHostCaffeinate: stop, SetHostWakeLidSleep: lid });
  const task = host.hostToggleCaffeinate(1);
  await host.hostQuickWakeLidSleep(1);
  assert.equal(start.mock.callCount(), 1);
  assert.equal(host.hostCaffeinateBusy, true);
  finishStart(activeWake);
  await task;
  await host.hostToggleCaffeinate(2);
  assert.equal(stop.mock.callCount(), 0);
  await host.hostQuickWakeLidSleep(1);
  await host.hostToggleWakeLidSleep(2);
  assert.equal(lid.mock.callCount(), 1);
  assert.equal(host.hostCaffeinate.preventLidSleep, false);
  await host.hostToggleCaffeinate(1);
  await host.hostToggleCaffeinate(2);
  assert.equal(stop.mock.callCount(), 1);
  assert.equal(start.mock.callCount(), 1);
});

test('status refresh blocks all writes until it completes even if an event or diagnostic arrives', async t => {
  let finishLoad;
  const write = t.mock.fn();
  const host = wakeHost(t, {
    GetHostCaffeinateStatus: () => new Promise(resolve => { finishLoad = resolve; }),
    DiagnoseHostWake: async () => ({ status: { ...activeWake, checkedAt: 103 }, checks: [] }),
    StartHostWake: write, StopHostCaffeinate: write, SetHostWakeDisplay: write, SetHostWakeLidSleep: write,
    RestoreHostSystemSleep: write, InstallHostLidSleepHelper: write, UninstallHostLidSleepHelper: write,
  });
  host.askConfirm = t.mock.fn();
  host.hostApplyCaffeinate({ ...activeWake, checkedAt: 101 });
  const refresh = host.hostLoadCaffeinate();
  host.hostApplyCaffeinate({ ...idleWake, checkedAt: 102 });
  assert.equal(host.hostWakeControlsLocked, true);
  await host.hostStartWake();
  await host.hostToggleCaffeinate();
  await host.hostQuickWakeLidSleep();
  await host.hostDiagnoseWake();
  assert.equal(host.hostCaffeinate.checkedAt, 103);
  assert.equal(host.hostWakeControlsLocked, true);
  await host.hostToggleWakeDisplay();
  await host.hostToggleWakeLidSleep();
  await host.hostToggleCaffeinate();
  await host.hostRestoreSystemSleep();
  await host.hostInstallLidSleepHelper();
  await host.hostUninstallLidSleepHelper();
  assert.equal(write.mock.callCount(), 0);
  assert.equal(host.askConfirm.mock.callCount(), 0);

  finishLoad({ ...idleWake, checkedAt: 102 });
  await refresh;
  assert.equal(host.hostCaffeinate.checkedAt, 103);
  assert.equal(host.hostWakeControlsLocked, false);
});

test('administrator cancellation unlocks busy before rechecking and handles a failed recovery read', async t => {
  let rejectLoad;
  const stop = t.mock.fn(async () => { throw Error('管理员取消授权'); });
  const load = t.mock.fn(() => {
    assert.equal(host.hostCaffeinateBusy, false);
    return new Promise((_resolve, reject) => { rejectLoad = reject; });
  });
  const host = wakeHost(t, { StopHostCaffeinate: stop, GetHostCaffeinateStatus: load });
  host.hostApplyCaffeinate({ ...activeWake, checkedAt: 1 });
  const failed = host.hostToggleCaffeinate(1);
  await new Promise(resolve => setImmediate(resolve));
  assert.match(host.showError.mock.calls[0].arguments[0], /管理员取消授权/);
  assert.equal(load.mock.callCount(), 1);
  assert.equal(host.hostCaffeinateLoading, true);
  rejectLoad(Error('读取失败'));
  await failed;
  assert.equal(host.hostCaffeinateBusy, false);
  assert.equal(host.hostCaffeinateLoading, false);
  assert.equal(host.hostWakeControlsLocked, true);
  assert.equal(host.hostCaffeinateLabel, '防休眠 · 状态未知');
  await host.hostToggleCaffeinate();
  assert.equal(stop.mock.callCount(), 1);

  host.hostApplyCaffeinate({ ...idleWake, checkedAt: 2, lastEndReason: 'manual' });
  assert.equal(host.hostCaffeinateLabel, '已关闭');
  assert.equal(host.hostWakeControlsLocked, false);
});

test('newer events win over stale replies and checkedAt zero works without losing ordering', async t => {
  let finishStart;
  const host = wakeHost(t, { StartHostWake: () => new Promise(resolve => { finishStart = resolve; }) });
  host.hostApplyCaffeinate({ ...idleWake, checkedAt: 100 });
  const older = host.hostToggleCaffeinate();
  host.hostApplyCaffeinate({ ...idleWake, checkedAt: 102, lastEndReason: 'low_battery' });
  finishStart({ ...activeWake, checkedAt: 101 });
  await older;
  host.hostApplyCaffeinate({ ...activeWake, checkedAt: 99 });
  assert.equal(host.hostCaffeinateLabel, '低电量已自动结束');
  assert.equal(host.hostCaffeinate.checkedAt, 102);

  const newer = host.hostToggleCaffeinate();
  host.hostApplyCaffeinate({ ...idleWake, checkedAt: 103 });
  finishStart({ ...activeWake, checkedAt: 104 });
  await newer;
  assert.equal(host.hostCaffeinate.checkedAt, 104);
  host.hostApplyCaffeinate({ ...idleWake, checkedAt: 0 });
  host.hostApplyCaffeinate({ ...activeWake, checkedAt: 103 });
  assert.equal(host.hostCaffeinate.active, false);
  const undated = host.hostToggleCaffeinate();
  host.hostApplyCaffeinate(idleWake);
  finishStart(activeWake);
  await undated;
  assert.equal(host.hostCaffeinate.active, false);
});

test('30-second countdown rechecks expiry once even when the read returns the same active session', async t => {
  t.mock.timers.enable({ apis: ['Date', 'setInterval'], now: 100_000 });
  const timed = { ...activeWake, startedAt: Date.now(), expiresAt: Date.now() + 90_000 };
  const load = t.mock.fn(async () => timed);
  const host = wakeHost(t, { GetHostCaffeinateStatus: load });
  host.hostApplyCaffeinate(timed);
  assert.equal(host.hostWakeSessionLabel, '剩 2 分钟');
  t.mock.timers.tick(30_000);
  assert.equal(host.hostWakeSessionLabel, '剩 1 分钟');
  assert.equal(load.mock.callCount(), 0);
  t.mock.timers.tick(60_000);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(host.hostWakeSessionLabel, '到期待确认');
  assert.equal(host.hostCaffeinateTimer, null);
  assert.equal(load.mock.callCount(), 1);
  t.mock.timers.tick(90_000);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(load.mock.callCount(), 1);
});

test('expiry during a control waits for unlock, then rechecks with the end reason', async t => {
  t.mock.timers.enable({ apis: ['Date', 'setInterval'], now: 100_000 });
  const timed = { ...activeWake, expiresAt: Date.now() + 30_000 };
  let finishWrite;
  const load = t.mock.fn(async () => {
    assert.equal(host.hostCaffeinateBusy, false);
    return { ...idleWake, lastEndReason: 'expired' };
  });
  const host = wakeHost(t, {
    GetHostCaffeinateStatus: load,
    SetHostWakeDisplay: () => new Promise(resolve => { finishWrite = resolve; }),
  });
  host.hostApplyCaffeinate(timed);
  const toggle = host.hostToggleWakeDisplay();
  t.mock.timers.tick(30_000);
  assert.equal(host.hostCaffeinateTimer, null);
  assert.equal(load.mock.callCount(), 0);
  finishWrite({ ...timed, preventDisplay: true });
  await toggle;
  assert.equal(load.mock.callCount(), 1);
  assert.equal(host.hostCaffeinateLabel, '已到期 · ' + new Date(timed.expiresAt).toTimeString().slice(0, 5));
});

test('expiry during an older read schedules one fresh read', async t => {
  t.mock.timers.enable({ apis: ['Date', 'setInterval'], now: 100_000 });
  const timed = { ...activeWake, expiresAt: Date.now() + 30_000 };
  let finishLoad;
  const load = t.mock.fn(async () => load.mock.callCount() === 0
    ? new Promise(resolve => { finishLoad = resolve; }) : { ...idleWake, lastEndReason: 'expired' });
  const host = wakeHost(t, { GetHostCaffeinateStatus: load });
  host.hostApplyCaffeinate(timed);
  const oldRead = host.hostLoadCaffeinate();
  t.mock.timers.tick(30_000);
  assert.equal(load.mock.callCount(), 1);
  finishLoad(timed);
  await oldRead;
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(load.mock.callCount(), 2);
  assert.equal(host.hostCaffeinate.active, false);
});

test('countdown clears when hidden, paused or away and resumes from wall time', t => {
  t.mock.timers.enable({ apis: ['Date', 'setInterval'], now: 100_000 });
  const host = wakeHost(t, {});
  t.mock.method(host, 'refreshHost', () => {});
  const timed = { ...activeWake, expiresAt: Date.now() + 180_000 };
  host.hostApplyCaffeinate(timed);
  assert.notEqual(host.hostCaffeinateTimer, null);
  document.hidden = true;
  host.hostSamplingChanged();
  assert.equal(host.hostCaffeinateTimer, null);
  t.mock.timers.tick(60_000);
  document.hidden = false;
  host.hostSamplingChanged();
  assert.equal(host.hostWakeSessionLabel, '剩 2 分钟');
  host.hostPaused = true;
  host.hostSamplingChanged();
  assert.equal(host.hostCaffeinateTimer, null);
  host.hostPaused = false;
  host.hostSamplingChanged();
  assert.notEqual(host.hostCaffeinateTimer, null);
  host.hostStopSampling();
  host.tab = 'ai';
  host.hostApplyCaffeinate(timed);
  assert.equal(host.hostCaffeinateTimer, null);
});

test('automatic samples probe external changes every 60 seconds while visible and idle', async t => {
  let now = 100_000;
  t.mock.method(Date, 'now', () => now);
  const load = t.mock.fn(async () => ({ ...idleWake, systemSleepDisabled: true, residualSleepDisabled: true }));
  const host = wakeHost(t, {
    GetHostCaffeinateStatus: load, GetHostSnapshot: async () => ({ timestamp: now }),
  });
  host.hostSubTab = 'storage';
  host.hostApplyCaffeinate(idleWake);
  now += 59_999;
  await host.refreshHost();
  assert.equal(load.mock.callCount(), 0);
  now++;
  for (const flag of ['hostPaused', 'hostCaffeinateBusy', 'hostCaffeinateLoading']) {
    host[flag] = true;
    await host.refreshHost(true);
    host[flag] = false;
  }
  document.hidden = true;
  await host.refreshHost(true);
  assert.equal(load.mock.callCount(), 0);
  document.hidden = false;
  await host.refreshHost();
  await host.refreshHost();
  assert.equal(load.mock.callCount(), 1);
  assert.equal(host.hostCaffeinateLabel, '系统 SleepDisabled=1（残留）');
  now += 60_000;
  await host.refreshHost();
  assert.equal(load.mock.callCount(), 2);
});

test('setupEvents removes the previous listener and registers only the unified wake event', () => {
  const source = readFileSync(new URL('./src/main.js', import.meta.url), 'utf8');
  const setup = source.slice(source.indexOf('    setupEvents(enable = true) {'));
  const calls = [];
  const EventsOff = (...events) => calls.push(['off', ...events]);
  const EventsOn = (event, listener) => calls.push(['on', event, listener]);
  const handler = Function('EventsOff', 'EventsOn', 'enable', setup.slice(setup.indexOf('{') + 1, setup.indexOf('\n    },')));
  const host = hostState();
  handler.call(host, EventsOff, EventsOn, true);
  const registrations = calls.filter(([, event]) => event?.startsWith('host:') && event.endsWith(':changed'));
  assert.deepEqual(registrations.map(([action, event]) => [action, event]), [['on', 'host:caffeinate:changed']]);
  assert.equal(calls[0][0], 'off');
  assert.ok(calls[0].includes('host:caffeinate:changed'));
  assert.equal(calls[0].filter(event => event.startsWith('host:') && event.endsWith(':changed')).length, 1);
  registrations[0][2]({ ...activeWake, checkedAt: 10 });
  registrations[0][2]({ ...idleWake, checkedAt: 9 });
  assert.equal(host.hostCaffeinate.active, true);
  const originalOff = calls[0];
  calls.length = 0;
  handler.call(host, EventsOff, EventsOn, false);
  assert.deepEqual(calls, [originalOff]);
});

test('header and overview control buttons bind click counts and render the diagnostic report', () => {
  const read = name => readFileSync(new URL('./partials/' + name + '.html', import.meta.url), 'utf8');
  const header = read('host');
  const overview = read('host-overview');
  assert.match(header, /class="host-control-group host-wake-quick"/);
  assert.match(header, /class="btn-sm host-wake-restore" x-show="hostWakeResidualWarning"\s+:disabled="hostWakeRestoreLocked"/);
  assert.match(header, /☕ 开启防休眠/);
  assert.match(header, /按概览中的当前选项启动/);
  assert.match(header, /本次启动时开启合盖不休眠/);
  for (const action of ['hostRestoreSystemSleep', 'hostToggleCaffeinate', 'hostQuickWakeLidSleep', 'hostQuickDiagnoseWake']) {
    assert.ok(header.includes('@click="' + action + '($event.detail)"'));
  }
  assert.match(overview, /id="host-wake-card"/);
  assert.match(overview, /class="host-wake-residual" role="status" x-show="hostWakeResidualWarning"/);
  assert.match(overview, /x-show="hostWakeShowRestore"\s+:disabled="hostWakeRestoreLocked"/);
  for (const action of ['hostRestoreSystemSleep', 'hostToggleCaffeinate', 'hostToggleWakeLidSleep', 'hostToggleWakeDisplay',
    'hostDiagnoseWake', 'hostInstallLidSleepHelper', 'hostUninstallLidSleepHelper']) {
    assert.ok(overview.includes('@click="' + action + '($event.detail)"'));
  }
  assert.match(overview, /<details class="host-wake-debug" :open="hostWakeDebugOpen"/);
  assert.match(overview, /x-for="check in hostWakeDebug.checks"/);
  assert.match(overview, /<pre x-text="hostWakeDebug.rawAssertions"/);
});

test('wake card separates setup and runtime controls and explains what happens on lid close', () => {
  const overview = readFileSync(new URL('./partials/host-overview.html', import.meta.url), 'utf8');
  const setup = overview.match(/<div class="host-row-actions host-wake-controls" x-show="!hostCaffeinate\.active">([\s\S]*?)<\/div>/)?.[1];
  assert.ok(setup, 'wake setup is shown only while idle');
  assert.match(setup, /x-model\.number="hostCaffeinateDuration"/);
  for (const option of ['hostKeepDisplay', 'hostPreventLidSleep', 'hostLowBatteryGuard']) {
    assert.ok(setup.includes('x-model="' + option + '"'));
  }
  assert.match(setup, /<input\b[^>]*x-model="hostKeepDisplay"[^>]*title="[^"]*物理合盖时内置屏幕会熄灭[^"]*"/);

  const toggles = [...overview.matchAll(/<button\b[^>]*@click="hostToggleWake(?:LidSleep|Display)\(\$event\.detail\)"[^>]*>/g)]
    .map(([button]) => button);
  assert.equal(toggles.length, 2);
  for (const [index, property, label] of [[0, 'preventLidSleep', '合盖不休眠'], [1, 'preventDisplay', '保持亮屏']]) {
    assert.ok(toggles[index].includes('x-show="hostCaffeinate.active"'));
    assert.ok(toggles[index].includes(':class="{ active: hostCaffeinate.' + property + ' }"'));
    assert.ok(toggles[index].includes(":aria-pressed=\"hostCaffeinate." + property + " ? 'true' : 'false'\""));
    assert.ok(toggles[index].includes("x-text=\"'" + label + "：' + (hostCaffeinate." + property + " ? '已开启' : '已关闭')\""));
    assert.ok(toggles[index].includes(':title="hostCaffeinate.' + property + ' ?'));
  }
  assert.ok(toggles[1].includes('物理合盖时内置屏幕会熄灭'));
  assert.ok(overview.includes('<p class="host-muted">「保持亮屏」用于开盖或外接显示器防熄屏；物理合盖时内置屏幕会按 macOS 硬件机制熄灭，开启「合盖不休眠」后系统与后台任务会持续运行。</p>'));
});
