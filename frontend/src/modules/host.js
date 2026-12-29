import {
  ApplyHostStorageCleanup,
  BrowserOpenURL,
  CancelHostStorageScan,
  DiagnoseHostStatus,
  DiagnoseHostWake,
  GetHostAlertSettings,
  GetHostCaffeinateStatus,
  GetHostNetworkSummary,
  GetHostHardware,
  GetHostPortsByProtocol,
  GetHostProcesses,
  GetHostProcessesTop,
  GetHostSnapshot,
  InstallHostLidSleepHelper,
  KillHostProcess,
  RevealHostPath,
  PreviewHostStorageCleanup,
  RestoreHostSystemSleep,
  RunHostDiskBenchmark,
  RunHostNetworkBenchmark,
  ScanHostStorage,
  SaveHostAlertSettings,
  SetHostWakeDisplay,
  SetHostWakeLidSleep,
  StartHostWake,
  StopHostCaffeinate,
  TestHostAlertNotification,
  UninstallHostLidSleepHelper,
} from '../api.js';
import { createKeyedLoader } from '../lib/ipc-guard.js';

function systemSleepConfirmed(status) {
  return status?.systemSleepDisabled === false && !status.residualSleepDisabled;
}

const hostAlertRanges = [
  { key: 'cpuTempThresholdC', label: 'CPU 高温阈值（°C）', min: 60, max: 110, value: 90 },
  { key: 'diskAvailableMinGB', label: '磁盘可用下限（GiB）', min: 1, max: 500, value: 15 },
  { key: 'sustainedSeconds', label: '持续时间（秒）', min: 10, max: 300, value: 30 },
  { key: 'cooldownMinutes', label: '冷却时间（分钟）', min: 1, max: 120, value: 15 },
];

export function hostState() {
  const processReads = createKeyedLoader();
  let processLoads = 0;
  let processView, portView;
  let processesSettling = false;
  return {
    hostSubTab: 'overview',
    hostTabs: [
      { id: 'overview', label: '概览与进程', icon: '◉' },
      { id: 'storage', label: '存储与清理', icon: '▤' },
      { id: 'network', label: '网络与端口', icon: '↕' },
      { id: 'hardware', label: '设备详情', icon: '▣' },
    ],
    hostPaused: false,
    hostPageHidden: false,
    hostInterval: 60000,
    hostSnapshot: null,
    hostHardwareBusy: false,
    hostHardwareError: '',
    hostHistory: [],
    hostHardware: null,
    hostPrevious: null,
    hostRates: [],
    hostShowIdleNet: false,   // idle (0 B/s) interfaces are folded behind a toggle
    hostDiskResult: null,
    hostNetworkResult: null,
    hostDiskAt: null,
    hostNetworkAt: null,
    hostDiskBusy: false,
    hostNetworkBusy: false,
    hostStorageBusy: false,
    hostStorageCanceling: false,
    hostStorageProgress: null,
    hostStorage: null,
    hostTrashNeedsRefresh: false,
    hostCleanupBusy: false,
    hostCleanupApplying: false,
    hostStorageSelection: [],
    hostCleanupResults: [],
    hostPorts: null,
    hostPortsBusy: false,
    hostPortsError: '',
    hostIncludeUDP: false,
    hostPortSearch: '',
    hostProcesses: null,
    hostAllProcesses: null,
    hostProcessSort: 'cpu',
    hostProcessSearch: '',
    hostProcessBusy: false,
    hostProcessAt: 0,
    hostProcessError: '',
    hostEndingProcess: false,
    hostLoading: false,
    hostError: '',
    hostTimer: null,
    hostNetworkSummary: null,
    hostNetworkSummaryBusy: false,
    hostNetworkSummaryError: '',
    hostCaffeinate: { active: false },
    hostWakeEndReason: '',
    hostWakeEndedAt: 0,
    hostCaffeinateDuration: 0,
    hostKeepDisplay: false,
    hostPreventLidSleep: true,
    hostLowBatteryGuard: true,
    hostLowBatteryPercent: 15,
    hostCaffeinateBusy: false,
    hostCaffeinateLoading: false,
    hostCaffeinateError: '',
    hostCaffeinateGeneration: 0,
    hostCaffeinateCheckedAt: 0,
    hostCaffeinateRefreshedAt: 0,
    hostCaffeinateClock: 0,
    hostCaffeinateTimer: null,
    hostCaffeinateExpiryCheckedAt: 0,
    hostWakeResidualWarning: false,
    hostWakeRestoreUnconfirmed: false,
    hostWakeDebug: null,
    hostWakeDebugBusy: false,
    hostWakeDebugOpen: false,
    hostWakeAdvancedOpen: false,
    hostAlertRanges,
    hostAlertDraft: {
      enabled: false, memoryPressureAlert: false,
      ...Object.fromEntries(hostAlertRanges.map(field => [field.key, field.value])),
    },
    hostAlertSettings: null,
    hostAlertLoading: false,
    hostAlertSaving: false,
    hostAlertTesting: false,
    hostAlertError: '',
    hostDiagnosisFocus: '',
    hostDiagnosisBusy: false,
    hostDiagnosisError: '',
    hostDiagnosis: null,

    hostNetActive(n) { return n.receive == null || (n.receive + n.send) > 0; },
    get hostVisibleRates() {
      return this.hostShowIdleNet ? this.hostRates : this.hostRates.filter(n => this.hostNetActive(n));
    },
    get hostIdleNetCount() {
      return this.hostRates.filter(n => !this.hostNetActive(n)).length;
    },

    async openHost(sub = this.hostSubTab, options) {
      if (!(await this.hostGo(sub, options))) return;
      this.hostPageHidden = !!globalThis.document?.hidden;
      this.hostLoadHardware();
      this.hostLoadCaffeinate();
      this.refreshHost(true);
    },

    async hostGo(sub, { checked = false } = {}) {
      if (!this.hostTabs.some(tab => tab.id === sub)) return false;
      if (!checked && !(await this.canLeaveCurrentView({ targetTab: 'host', targetSub: sub }))) return false;
      if (sub !== this.hostSubTab) this.scrollPageTop();
      this.hostSubTab = sub;
      if (sub === 'overview') {
        if (!this.hostProcesses) this.hostLoadProcesses();
        if (!this.hostAlertSettings) this.hostLoadAlerts();
      }
      if (sub === 'network') {
        this.hostLoadNetworkSummary();
        if (!this.hostPorts) this.hostLoadPorts();
      }
      return true;
    },

    async hostLoadHardware(force = false) {
      if (this.hostHardwareBusy || (this.hostHardware && !force)) return;
      this.hostHardwareBusy = true;
      this.hostHardwareError = '';
      try { this.hostHardware = await GetHostHardware(); }
      catch (error) { this.hostHardwareError = '硬件信息获取失败：' + error; }
      finally { this.hostHardwareBusy = false; }
    },

    hostCanSample() {
      return !this.rootDestroyed && this.tab === 'host' && !this.hostPaused && !globalThis.document?.hidden;
    },

    get hostSamplingStatus() {
      if (this.hostPageHidden) return '窗口隐藏 · 已暂停';
      if (this.hostPaused) return '已暂停';
      return this.hostLoading ? '正在采样' : '实时采样';
    },

    hostStopSampling() {
      clearTimeout(this.hostTimer);
      this.hostTimer = null;
      this.hostStopCaffeinateClock();
    },

    hostSamplingChanged() {
      this.hostPageHidden = !!globalThis.document?.hidden;
      this.hostStopSampling();
      if (this.hostCanSample()) {
        this.hostSyncCaffeinateClock();
        this.refreshHost();
      }
    },

    async refreshHostPage() {
      const fxGeneration = this.moduleEggFxGeneration;
      this.hostLoadHardware(true);
      this.hostLoadCaffeinate();
      const sample = this.refreshHost(true);
      if (this.hostSubTab === 'overview') {
        this.hostLoadProcesses();
        if (!this.hostAlertsDirty) this.hostLoadAlerts();
      }
      if (this.hostSubTab === 'network') {
        this.hostLoadNetworkSummary();
        this.hostLoadPorts();
      }
      const sampled = await sample;
      if (sampled && !this.hostError && fxGeneration === this.moduleEggFxGeneration) {
        this.triggerModuleEggFx?.('host', 240);
      }
    },

    async hostLoadNetworkSummary() {
      if (this.hostNetworkSummaryBusy) return;
      this.hostNetworkSummaryBusy = true;
      this.hostNetworkSummaryError = '';
      try { this.hostNetworkSummary = await GetHostNetworkSummary(); }
      catch (error) { this.hostNetworkSummaryError = '读取网络环境失败：' + error; }
      finally { this.hostNetworkSummaryBusy = false; }
    },

    hostInterface(name) {
      return this.hostNetworkSummary?.interfaces?.find(row => row.name === name);
    },
    get hostDefaultInterface() {
      return this.hostInterface(this.hostNetworkSummary?.defaultInterface);
    },
    get hostLANIPv4() {
      const physical = row => row?.up && ['wifi', 'ethernet', 'bridge'].includes(row.kind) && row.ipv4?.length;
      const row = physical(this.hostDefaultInterface) ? this.hostDefaultInterface
        : this.hostNetworkSummary?.interfaces?.find(physical) || this.hostDefaultInterface;
      return row?.ipv4 || [];
    },
    get hostWiFiStatus() {
      const wifi = this.hostNetworkSummary?.wifi;
      if (!wifi) return this.hostNetworkSummary ? '未连接或暂无数据' : '—';
      const name = wifi.redacted ? '已连接 · 名称受系统隐私保护' : wifi.ssid || '已连接';
      return [name, wifi.phyMode, wifi.channel && '信道 ' + wifi.channel, wifi.rssi != null && wifi.rssi + ' dBm']
        .filter(Boolean).join(' · ');
    },
    get hostCanOpenVPN() {
      return this.moduleOn('vpn') && !!(this.hostNetworkSummary?.vpnActive || this.vpnStatus?.tunEnabled);
    },

    get hostWakeControlsLocked() {
      return this.hostWakeRestoreLocked || !!this.hostCaffeinateError;
    },
    get hostWakeRestoreLocked() {
      return this.hostCaffeinateBusy || this.hostCaffeinateLoading;
    },
    get hostWakeSleepDisabled() {
      return this.hostCaffeinateError ? null : this.hostCaffeinate.systemSleepDisabled;
    },
    get hostWakeShowRestore() {
      return this.hostWakeSleepDisabled !== false || this.hostWakeResidualWarning;
    },
    get hostCaffeinateEnd() {
      switch (this.hostWakeEndReason) {
        case 'expired': return '已到期 · ' + new Date(this.hostWakeEndedAt).toTimeString().slice(0, 5);
        case 'low_battery': return '低电量已自动结束';
        case 'manual': return '已关闭';
        case 'restored':
          if (this.hostWakeRestoreUnconfirmed || this.hostWakeShowRestore) return '';
          return '已恢复正常休眠';
        default: return '';
      }
    },
    get hostWakeSessionLabel() {
      const status = this.hostCaffeinate;
      if (!status.active) return this.hostCaffeinateEnd || '未开启';
      if (!status.expiresAt) return '持续';
      const minutes = Math.ceil((status.expiresAt - this.hostCaffeinateClock) / 60000);
      return minutes > 0 ? '剩 ' + minutes + ' 分钟' : '到期待确认';
    },
    get hostWakeDisplayLabel() {
      return this.hostCaffeinate.preventDisplay ? '保持亮屏' : '允许熄屏';
    },
    get hostWakeLidLabel() {
      const status = this.hostCaffeinate;
      if (!status.active) return '合盖不休眠';
      return '合盖不休眠：' + (status.preventLidSleep ? '开' : '关');
    },
    get hostWakePowerLabel() {
      const { lidClosed, onACPower, batteryPercent } = this.hostCaffeinate;
      const lid = lidClosed == null ? '盖子未知' : lidClosed ? '合盖' : '开盖';
      const power = onACPower == null ? '电源未知' : onACPower ? '外接电源' : '电池';
      const battery = onACPower === false && batteryPercent != null ? ' ' + batteryPercent + '%' : '';
      return lid + ' · ' + power + battery;
    },
    get hostCaffeinateLabel() {
      const status = this.hostCaffeinate;
      if (this.hostWakeResidualWarning) {
        return this.hostWakeSleepDisabled === true ? '系统 SleepDisabled=1（残留）' : '休眠残留未确认清除';
      }
      if (this.hostCaffeinateError) return '防休眠 · 状态未知';
      if (!status.active) return this.hostCaffeinateEnd || '防休眠 · 未开启';
      return ['防休眠中', this.hostWakeSessionLabel, status.preventLidSleep && '合盖不休眠',
        status.preventDisplay ? '亮屏' : '允许熄屏'].filter(Boolean).join(' · ');
    },

    hostStopCaffeinateClock() {
      clearInterval(this.hostCaffeinateTimer);
      this.hostCaffeinateTimer = null;
    },
    hostSyncCaffeinateClock() {
      const { active, expiresAt } = this.hostCaffeinate;
      this.hostCaffeinateClock = Date.now();
      if (!this.hostCanSample() || !active || !expiresAt || this.hostCaffeinateClock >= expiresAt) {
        this.hostStopCaffeinateClock();
        return this.hostCheckCaffeinateExpiry();
      }
      if (this.hostCaffeinateTimer == null) {
        this.hostCaffeinateTimer = setInterval(() => this.hostSyncCaffeinateClock(), 30000);
      }
    },
    hostCheckCaffeinateExpiry() {
      const { active, expiresAt } = this.hostCaffeinate;
      if (!active || !expiresAt || expiresAt > Date.now() || expiresAt === this.hostCaffeinateExpiryCheckedAt ||
          this.hostCaffeinateBusy || this.hostCaffeinateLoading || !this.hostCanSample()) return;
      this.hostCaffeinateExpiryCheckedAt = expiresAt;
      return this.hostLoadCaffeinate();
    },
    hostApplyCaffeinate(status, generation = this.hostCaffeinateGeneration) {
      if (typeof status?.active !== 'boolean') return false;
      const previous = this.hostCaffeinate;
      const checkedAt = status.checkedAt || 0;
      if (previous.revision > 0) {
        if (!(status.revision > previous.revision)) return false;
      } else if (!(status.revision > 0)) {
        // Legacy snapshots lack a backend revision. Guard undated replies against intervening events.
        const latest = this.hostCaffeinateCheckedAt;
        if (checkedAt && checkedAt < latest) return false;
        if (generation !== this.hostCaffeinateGeneration && checkedAt <= latest) return false;
        this.hostCaffeinateCheckedAt = Math.max(latest, checkedAt);
      }
      if (systemSleepConfirmed(status)) {
        this.hostWakeResidualWarning = false;
      } else if (status.residualSleepDisabled || (status.systemSleepDisabled === true && !status.preventLidSleep)) {
        this.hostWakeResidualWarning = true;
      }
      const now = Date.now();
      if (status.active) {
        this.hostKeepDisplay = Boolean(status.preventDisplay);
        this.hostPreventLidSleep = Boolean(status.preventLidSleep);
        this.hostLowBatteryGuard = Boolean(status.lowBatteryGuard);
        if (status.lowBatteryPercent) this.hostLowBatteryPercent = status.lowBatteryPercent;
        this.hostWakeEndReason = '';
      } else if (status.lastEndReason || previous.active) {
        const expired = previous.expiresAt && previous.expiresAt <= now;
        const reason = status.lastEndReason || (expired ? 'expired' : 'manual');
        // Idle snapshots omit expiresAt. Repeated reads must preserve the first end time.
        if (reason === 'expired' && this.hostWakeEndReason !== 'expired') {
          this.hostWakeEndedAt = previous.expiresAt || checkedAt || now;
        }
        this.hostWakeEndReason = reason;
      }
      if (!status.active || status.expiresAt !== previous.expiresAt || status.startedAt !== previous.startedAt) {
        this.hostCaffeinateExpiryCheckedAt = 0;
      }
      this.hostCaffeinate = status;
      this.hostCaffeinateGeneration++;
      this.hostCaffeinateError = '';
      this.hostCaffeinateRefreshedAt = now;
      this.hostSyncCaffeinateClock();
      return true;
    },
    async hostLoadCaffeinate() {
      if (this.hostCaffeinateBusy || this.hostCaffeinateLoading) return;
      const generation = this.hostCaffeinateGeneration;
      const startedAt = Date.now();
      this.hostCaffeinateLoading = true;
      this.hostCaffeinateRefreshedAt = startedAt;
      try {
        this.hostApplyCaffeinate(await GetHostCaffeinateStatus(), generation);
      } catch (error) {
        if (generation === this.hostCaffeinateGeneration) {
          this.hostCaffeinateError = '读取防休眠状态失败：' + error;
          this.showError(this.hostCaffeinateError);
        }
      } finally {
        const { active, expiresAt } = this.hostCaffeinate;
        // A read started after this deadline already counts as its recheck.
        if (active && expiresAt && expiresAt <= startedAt) this.hostCaffeinateExpiryCheckedAt = expiresAt;
        this.hostCaffeinateLoading = false;
        this.hostSyncCaffeinateClock();
      }
    },

    async hostWakeControl(clicks, operation, { restoring = false } = {}) {
      if (clicks > 1 || (restoring ? this.hostWakeRestoreLocked : this.hostWakeControlsLocked)) return;
      this.hostCaffeinateBusy = true;
      const generation = this.hostCaffeinateGeneration;
      let failed = false;
      try {
        // A Wails event may carry an earlier "restored" reason before the command resolves.
        if (restoring) this.hostWakeRestoreUnconfirmed = true;
        const status = await operation();
        this.hostApplyCaffeinate(status, generation);
        if (restoring && !systemSleepConfirmed(status)) {
          throw Error('未确认 SleepDisabled=0，请重试恢复正常休眠');
        }
        if (systemSleepConfirmed(status)) this.hostWakeRestoreUnconfirmed = false;
      } catch (error) {
        failed = true;
        this.showError('防休眠操作失败：' + error);
      } finally {
        this.hostCaffeinateBusy = false;
      }
      if (failed) await this.hostLoadCaffeinate();
      else await this.hostCheckCaffeinateExpiry();
    },
    hostStartWake(clicks = 1, preventLidSleep = this.hostPreventLidSleep) {
      if (this.hostCaffeinate.active) return;
      return this.hostWakeControl(clicks, () => StartHostWake({
        durationSec: this.hostCaffeinateDuration,
        preventDisplay: this.hostKeepDisplay,
        preventLidSleep,
        lowBatteryGuard: this.hostLowBatteryGuard,
        lowBatteryPercent: this.hostLowBatteryPercent,
      }));
    },
    hostToggleCaffeinate(clicks = 1) {
      return this.hostCaffeinate.active
        ? this.hostWakeControl(clicks, StopHostCaffeinate) : this.hostStartWake(clicks);
    },
    hostQuickWakeLidSleep(clicks = 1) {
      return this.hostCaffeinate.active ? this.hostToggleWakeLidSleep(clicks) : this.hostStartWake(clicks, true);
    },
    hostToggleWakeLidSleep(clicks = 1) {
      if (!this.hostCaffeinate.active) return;
      return this.hostWakeControl(clicks, () => SetHostWakeLidSleep(!this.hostCaffeinate.preventLidSleep));
    },
    hostToggleWakeDisplay(clicks = 1) {
      if (!this.hostCaffeinate.active) return;
      return this.hostWakeControl(clicks, () => SetHostWakeDisplay(!this.hostCaffeinate.preventDisplay));
    },
    hostRestoreSystemSleep(clicks = 1) {
      return this.hostWakeControl(clicks, RestoreHostSystemSleep, { restoring: true });
    },
    hostInstallLidSleepHelper(clicks = 1) {
      return this.hostWakeControl(clicks, async () => {
        const confirmed = await this.askConfirm(
          '仅免密授权 /usr/bin/pmset -a disablesleep 0 和 /usr/bin/pmset -a disablesleep 1 两条命令。规则经 visudo -cf 校验后安装。',
          { title: '配置免密授权', confirmText: '配置' },
        );
        if (confirmed && !this.hostCaffeinate.helperInstalled) return InstallHostLidSleepHelper();
      });
    },
    hostUninstallLidSleepHelper(clicks = 1) {
      return this.hostWakeControl(clicks, async () => {
        const confirmed = await this.askConfirm(
          '卸载 Hatch 的免密规则并恢复正常合盖休眠。下次启用合盖不休眠时会按需请求管理员授权。',
          { title: '卸载免密授权', confirmText: '卸载' },
        );
        if (confirmed && this.hostCaffeinate.helperInstalled) return UninstallHostLidSleepHelper();
      });
    },
    hostToggleWakeAdvanced(details) {
      if (!details.open && this.hostWakeResidualWarning) {
        details.open = true;
        return;
      }
      if (!details.open) {
        this.hostWakeAdvancedOpen = false;
        this.hostWakeDebugOpen = false;
      } else if (!this.hostWakeResidualWarning && !this.hostWakeDebugOpen) {
        this.hostWakeAdvancedOpen = true;
      }
    },

    async hostDiagnoseWake(clicks = 1) {
      if (clicks > 1 || this.hostWakeDebugBusy || this.hostCaffeinateBusy) return;
      this.hostWakeDebugBusy = true;
      this.hostWakeDebugOpen = true;
      const generation = this.hostCaffeinateGeneration;
      try {
        const report = await DiagnoseHostWake();
        if (this.hostApplyCaffeinate(report.status, generation)) this.hostWakeDebug = report;
      } catch (error) {
        this.showError('防休眠自检失败：' + error);
      } finally {
        this.hostWakeDebugBusy = false;
      }
    },
    async hostQuickDiagnoseWake(clicks = 1) {
      if (clicks > 1 || this.hostWakeDebugBusy || this.hostCaffeinateBusy || !(await this.hostGo('overview'))) return;
      const task = this.hostDiagnoseWake();
      const scroll = () => globalThis.document?.getElementById?.('host-wake-card')
        ?.scrollIntoView?.({ behavior: 'smooth', block: 'start' });
      if (typeof this.$nextTick === 'function') this.$nextTick(scroll);
      else scroll();
      await task;
    },

    get hostAlertsDirty() {
      return !!this.hostAlertSettings && Object.keys(this.hostAlertDraft)
        .some(key => this.hostAlertDraft[key] !== this.hostAlertSettings[key]);
    },
    hostApplyAlertSettings(settings) {
      this.hostAlertSettings = settings;
      this.hostAlertDraft = { ...this.hostAlertDraft, ...settings };
    },
    hostRestoreAlerts() {
      if (this.hostAlertSettings) this.hostApplyAlertSettings(this.hostAlertSettings);
      this.hostAlertError = '';
    },
    async hostLoadAlerts() {
      if (this.hostAlertLoading || this.hostAlertSaving) return;
      this.hostAlertLoading = true;
      this.hostAlertError = '';
      try {
        const settings = await GetHostAlertSettings();
        if (settings) this.hostApplyAlertSettings(settings);
      } catch (error) { this.hostAlertError = '读取异常通知设置失败：' + error; }
      finally { this.hostAlertLoading = false; }
    },
    async hostSaveAlerts() {
      if (this.hostAlertLoading || this.hostAlertSaving) return;
      this.hostAlertError = '';
      for (const { key, label, min, max } of this.hostAlertRanges) {
        const value = this.hostAlertDraft[key];
        if (!Number.isInteger(value) || value < min || value > max) {
          this.hostAlertError = label + '须为 ' + min + '–' + max + ' 的整数';
          return;
        }
      }
      this.hostAlertSaving = true;
      try {
        this.hostApplyAlertSettings(await SaveHostAlertSettings({ ...this.hostAlertDraft }));
        this.showSuccess('异常通知设置已保存');
      } catch (error) { this.hostAlertError = '保存异常通知设置失败：' + error; }
      finally { this.hostAlertSaving = false; }
    },
    async hostTestAlert() {
      if (this.hostAlertTesting) return;
      this.hostAlertTesting = true;
      this.hostAlertError = '';
      try {
        await TestHostAlertNotification();
        this.showSuccess('已发送测试通知，请查看 macOS 通知中心');
      } catch (error) { this.hostAlertError = '发送测试通知失败：' + error; }
      finally { this.hostAlertTesting = false; }
    },

    get hostDiagnosisStatus() {
      return ({ healthy: '健康', attention: '需关注', warning: '异常' })[this.hostDiagnosis?.status] || '';
    },
    async hostRunDiagnosis() {
      if (!this.aiReady || this.hostDiagnosisBusy) return;
      this.hostDiagnosisBusy = true;
      this.hostDiagnosisError = '';
      try {
        const focus = Array.from(this.hostDiagnosisFocus.trim()).slice(0, 300).join('');
        this.hostDiagnosis = await DiagnoseHostStatus(focus);
      } catch (error) { this.hostDiagnosisError = 'AI 诊断失败：' + error; }
      finally { this.hostDiagnosisBusy = false; }
    },

    async refreshHost(force = false) {
      if (this.rootDestroyed || this.hostLoading || (!force && !this.hostCanSample())) return;
      clearTimeout(this.hostTimer);
      this.hostTimer = null;
      if (this.hostCanSample() && !this.hostCaffeinateBusy && !this.hostCaffeinateLoading &&
          Date.now() - this.hostCaffeinateRefreshedAt >= 60000) this.hostLoadCaffeinate();
      this.hostLoading = true;
      try {
        const snapshot = await GetHostSnapshot();
        const previous = this.hostPrevious;
        const elapsed = previous ? snapshot.timestamp - previous.timestamp : 0;
        const seconds = elapsed > 0 && elapsed <= this.hostInterval * 3 ? elapsed / 1000 : 0;
        if (seconds || !this.hostRates.length) {
          const oldNetworks = new Map((previous?.networks || []).map(item => [item.name, item]));
          this.hostRates = (snapshot.networks || []).map(network => {
            const old = oldNetworks.get(network.name);
            return {
              name: network.name,
              receive: old && seconds && network.received >= old.received ? (network.received - old.received) / seconds : null,
              send: old && seconds && network.sent >= old.sent ? (network.sent - old.sent) / seconds : null,
            };
          }).sort((left, right) => (right.receive || 0) + (right.send || 0) - (left.receive || 0) - (left.send || 0));
        }
        this.hostPrevious = snapshot;
        this.hostSnapshot = snapshot;
        this.hostHistory = [...this.hostHistory.slice(-59), {
          cpu: snapshot.cpuPercent,
          memory: snapshot.memoryTotal > 0 && snapshot.memoryUsed != null ? snapshot.memoryUsed * 100 / snapshot.memoryTotal : null,
          disk: snapshot.diskTotal > 0 ? snapshot.diskAvailable * 100 / snapshot.diskTotal : null,
          temperature: snapshot.cpuTemperature,
          networks: seconds ? this.hostRates : [],
        }];
        this.hostError = (snapshot.errors || []).join('；');
        if (this.hostCanSample() && this.hostSubTab === 'overview' && Date.now() - this.hostProcessAt >= 5000) {
          this.hostLoadProcesses();
        }
        return true;
      } catch (error) { this.hostError = '采集失败：' + error; }
      finally {
        this.hostLoading = false;
        if (this.hostCanSample()) this.hostTimer = setTimeout(() => this.refreshHost(), this.hostInterval);
      }
    },

    hostTrend(metric, network = '') {
      const values = this.hostHistory.map(sample => network
        ? sample.networks.find(row => row.name === network)?.[metric]
        : sample[metric]);
      const finite = values.filter(Number.isFinite);
      if (finite.length < 2) return '';
      const maxVal = Math.max(...finite);
      const scale = network ? Math.max(1, maxVal) : metric === 'temperature' ? Math.max(100, maxVal) : 100;
      let drawing = false;
      return values.map((value, i) => {
        if (!Number.isFinite(value)) {
          drawing = false;
          return '';
        }
        const x = 120 * i / Math.max(values.length - 1, 1);
        const y = 26 - Math.min(1, Math.max(0, value / scale)) * 24;
        const point = (drawing ? 'L' : 'M') + x.toFixed(1) + ' ' + y.toFixed(1);
        drawing = true;
        return point;
      }).join(' ');
    },

    hostUptime(seconds) {
      if (seconds == null) return '—';
      const days = Math.floor(seconds / 86400);
      const hours = Math.floor(seconds / 3600) % 24;
      const minutes = Math.floor(seconds / 60) % 60;
      return (days ? days + ' 天 ' : '') + hours + ' 小时 ' + minutes + ' 分钟';
    },

    hostBytes(value) {
      if (value == null || !Number.isFinite(Number(value))) return '—';
      const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB'];
      let amount = Number(value), unit = 0;
      while (amount >= 1024 && unit < units.length - 1) { amount /= 1024; unit++; }
      return amount.toFixed(unit ? 1 : 0) + ' ' + units[unit];
    },
    async hostDiskTest() {
      if (this.hostDiskBusy) return;
      this.hostDiskBusy = true;
      try {
        this.hostDiskResult = await RunHostDiskBenchmark();
        this.hostDiskAt = Date.now();
      }
      catch (error) { this.showError('磁盘测速失败：' + error); }
      finally { this.hostDiskBusy = false; }
    },
    async hostAnalyzeStorage() {
      if (this.hostStorageBusy || this.hostCleanupBusy) return;
      this.hostStorageBusy = true;
      this.hostStorageCanceling = false;
      this.hostStorageProgress = null;
      try {
        this.hostStorage = await ScanHostStorage();
        this.hostTrashNeedsRefresh = false;
        this.hostStorageSelection = [];
        this.hostCleanupResults = [];
      } catch (error) {
        if (String(error).includes('context canceled')) this.showSuccess('已取消存储分析');
        else this.showError('磁盘分析失败：' + error);
      } finally {
        this.hostStorageBusy = false;
        this.hostStorageCanceling = false;
      }
    },

    async hostCancelStorage() {
      if (!this.hostStorageBusy || this.hostStorageCanceling) return;
      this.hostStorageCanceling = true;
      try { await CancelHostStorageScan(); }
      catch (error) {
        this.hostStorageCanceling = false;
        this.showError('取消失败：' + error);
      }
    },

    async hostRevealPath(path) {
      try { await RevealHostPath(path); }
      catch (error) { this.showError('Finder 打开失败：' + error); }
    },

    get hostSelectedStorageBytes() {
      return (this.hostStorage?.candidates || []).reduce(
        (total, item) => total + (this.hostStorageSelection.includes(item.id) ? item.bytes : 0), 0);
    },
    hostSelectStorage(id, selected) {
      if (this.hostCleanupBusy) return;
      this.hostStorageSelection = this.hostStorage.candidates
        .filter(item => item.id === id ? selected : this.hostStorageSelection.includes(item.id))
        .map(item => item.id);
    },
    hostSelectAllStorage(mode) {
      if (this.hostCleanupBusy) return;
      const ids = this.hostStorage.candidates.map(item => item.id);
      this.hostStorageSelection = mode === 'all' ? ids
        : mode === 'invert' ? ids.filter(id => !this.hostStorageSelection.includes(id)) : [];
    },
    async hostCleanStorage(ids = this.hostStorageSelection) {
      if (this.hostStorageBusy || this.hostCleanupBusy || !ids.length) return;
      this.hostCleanupBusy = true;
      try {
        const preview = await PreviewHostStorageCleanup(this.hostStorage.id, [...ids]);
        const bytes = preview.items.reduce((total, item) => total + item.bytes, 0);
        const paths = preview.items.map(item => item.path + ' · ' + this.hostBytes(item.bytes)).join('\n');
        const note = preview.items.some(item => item.userFile)
          ? '请确认这些下载文件已不再需要。' : '请先结束相关安装和构建。';
        const message = '将以下 ' + preview.items.length + ' 项移到废纸篓，占用约 ' + this.hostBytes(bytes) +
          '。' + note + '\n\n' + paths +
          '\n\n如需恢复，可按原路径手动移回。空间通常在清空废纸篓后释放。';
        if (!(await this.askConfirm(message, { title: '清理所选项目？', confirmText: '移到废纸篓' }))) return;

        this.hostCleanupApplying = true;
        const results = await ApplyHostStorageCleanup(preview.token);
        this.hostCleanupResults = results;
        const movedCount = results.filter(item => item.status === 'moved').length;
        const reviewCount = results.filter(item => item.status === 'review').length;
        if (movedCount || reviewCount) this.hostTrashNeedsRefresh = true;
        const summary = '已移到废纸篓 ' + movedCount + ' 项 · 跳过 ' +
          (results.length - movedCount - reviewCount) + ' 项 · 待检查 ' + reviewCount + ' 项';
        if (reviewCount) this.showError(summary);
        else this.showSuccess(summary);
        this.refreshHost(true);
        this.hostStorageSelection = this.hostStorageSelection.filter(id => !ids.includes(id));
        const resolved = new Set(results.filter(item => item.status !== 'skipped').map(item => item.id));
        const moved = new Set(results.filter(item => item.status === 'moved').map(item => item.path));
        const changedPaths = results.filter(item => resolved.has(item.id)).map(item => item.path);
        this.hostStorage.candidates = this.hostStorage.candidates.filter(item => !resolved.has(item.id));
        for (const group of this.hostStorage.groups) {
          group.entries = group.entries.filter(entry => !moved.has(entry.path));
          for (const entry of group.entries) {
            if (changedPaths.some(path => path === entry.path || path.startsWith(entry.path + '/'))) {
              entry.stale = true;
              entry.cleanupId = '';
            }
          }
        }
      } catch (error) {
        this.showError('清理失败：' + error);
      } finally {
        this.hostCleanupApplying = false;
        this.hostCleanupBusy = false;
      }
    },
    async hostLoadPorts() {
      if (this.hostPortsBusy) return;
      this.hostPortsBusy = true;
      this.hostPortsError = '';
      try { this.hostPorts = (await GetHostPortsByProtocol(this.hostIncludeUDP)) || []; }
      catch (error) { this.hostPortsError = '端口读取失败：' + error; }
      finally { this.hostPortsBusy = false; }
    },
    async hostNetworkTest() {
      if (this.hostNetworkBusy) return;
      this.hostNetworkBusy = true;
      try {
        this.hostNetworkResult = await RunHostNetworkBenchmark();
        this.hostNetworkAt = Date.now();
      }
      catch (error) { this.showError('网络测速失败：' + error); }
      finally { this.hostNetworkBusy = false; }
    },
    get hostFilteredPorts() {
      const query = this.hostPortSearch.toLowerCase().trim();
      const { hostPorts: rows, hostIncludeUDP: udp } = this;
      if (!portView || portView.rows !== rows || portView.query !== query || portView.udp !== udp) {
        const filtered = (rows || []).filter(port =>
          (udp || port.protocol === 'TCP') && [port.address, port.process, port.pid, port.service, port.protocol]
            .some(value => String(value || '').toLowerCase().includes(query)));
        portView = { rows, query, udp, filtered };
      }
      return portView.filtered;
    },

    hostOpenPort(port) {
      if (port.localUrl) BrowserOpenURL(port.localUrl);
    },

    get hostUsesFullProcesses() {
      return !!this.hostProcessSearch.trim() || this.hostProcessSort !== 'cpu';
    },

    clearHostProcessReads() { processReads.clear(); },

    async hostLoadProcesses({ full = this.hostUsesFullProcesses } = {}) {
      if (this.rootDestroyed || processesSettling) return;
      const key = full ? 'full' : 'top';
      this.hostProcessBusy = ++processLoads > 0;
      this.hostProcessAt = Date.now();
      try {
        const rows = await processReads.load(key, () => full ? GetHostProcesses() : GetHostProcessesTop(30));
        if (rows === undefined) return;
        if (full) this.hostAllProcesses = rows || [];
        else this.hostProcesses = rows || [];
        this.hostProcessError = '';
      } catch (error) {
        this.hostProcessError = '读取进程失败：' + error;
      } finally {
        this.hostProcessBusy = --processLoads > 0;
      }
    },

    hostProcessFiltersChanged() {
      if (this.hostUsesFullProcesses && !this.hostAllProcesses) return this.hostLoadProcesses({ full: true });
    },

    get hostFilteredProcesses() {
      const query = this.hostProcessSearch.toLowerCase().trim();
      const key = this.hostProcessSort;
      const rows = this.hostUsesFullProcesses ? this.hostAllProcesses : this.hostProcesses;
      if (!processView || processView.rows !== rows || processView.query !== query || processView.sort !== key) {
        const filtered = (rows || []).filter(row =>
          [row.name, row.command, row.pid].some(value => String(value || '').toLowerCase().includes(query)))
          .sort((a, b) => b[key] - a[key] || a.pid - b.pid).slice(0, 30);
        processView = { rows, query, sort: key, filtered };
      }
      return processView.filtered;
    },

    async hostTerminate(row, port = false) {
      if (!row.startToken || this.hostEndingProcess) return;
      const pid = row.pid;
      const token = row.startToken;
      const description = (row.name || row.process) + '（PID ' + pid + '）';
      this.hostEndingProcess = true;
      try {
        const message = port ? '向 ' + description + ' 发送结束请求以释放 ' + row.address + '？该进程的其他端口也可能关闭。'
          : '向 ' + description + ' 发送结束请求？进程内未保存的更改可能丢失。';
        if (!(await this.askConfirm(message, { title: '结束进程', confirmText: '发送结束请求' }))) return;
        await KillHostProcess(pid, token);
        processesSettling = true;
        this.clearHostProcessReads();
        if (this.hostProcesses) this.hostProcesses = this.hostProcesses.filter(process => process.pid !== pid);
        if (this.hostAllProcesses) this.hostAllProcesses = this.hostAllProcesses.filter(process => process.pid !== pid);
        this.showSuccess('已向 ' + description + ' 发送结束请求');
        await new Promise(resolve => setTimeout(resolve, 500));
        processesSettling = false;
        if (this.rootDestroyed) return;
        await Promise.all([
          this.hostLoadProcesses({ full: false }),
          this.hostLoadProcesses({ full: true }),
          port && this.hostLoadPorts(),
        ]);
      } catch (error) {
        this.showError('结束进程失败：' + error);
      } finally {
        processesSettling = false;
        this.hostEndingProcess = false;
      }
    },
  };
}
