import {
  ApplyHostStorageCleanup,
  BrowserOpenURL,
  CancelHostStorageScan,
  DiagnoseHostStatus,
  DiagnoseHostAmphetamine, GetHostAmphetamineStatus, StartHostAmphetamine, StopHostAmphetamine,
  SetHostAmphetamineClosedDisplay, SetHostAmphetamineDisplaySleep, OpenHostAmphetamine,
  GetHostAlertSettings,
  GetHostCaffeinateStatus,
  GetHostNetworkSummary,
  GetHostHardware,
  GetHostPortsByProtocol,
  GetHostProcesses,
  GetHostSnapshot,
  KillHostProcess,
  RevealHostPath,
  PreviewHostStorageCleanup,
  RunHostDiskBenchmark,
  RunHostNetworkBenchmark,
  ScanHostStorage,
  SaveHostAlertSettings,
  StartHostCaffeinate,
  StopHostCaffeinate,
  TestHostAlertNotification,
} from '../api.js';

const hostAlertRanges = [
  { key: 'cpuTempThresholdC', label: 'CPU 高温阈值（°C）', min: 60, max: 110, value: 90 },
  { key: 'diskAvailableMinGB', label: '磁盘可用下限（GiB）', min: 1, max: 500, value: 15 },
  { key: 'sustainedSeconds', label: '持续时间（秒）', min: 10, max: 300, value: 30 },
  { key: 'cooldownMinutes', label: '冷却时间（分钟）', min: 1, max: 120, value: 15 },
];

export function hostState() {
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
    hostIncludeUDP: false,
    hostPortSearch: '',
    hostProcesses: null,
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
    hostCaffeinateEnd: '未开启',
    hostCaffeinateDuration: 1800,
    hostKeepDisplay: false,
    hostCaffeinateBusy: false,
    hostCaffeinateRevision: 0,
    hostCaffeinateClock: 0,
    hostCaffeinateTimer: null,
    hostAmphetamineLoaded: false,
    hostAmphetamine: null,
    hostAmphetamineBusy: false,
    hostAmphetamineLoading: false,
    hostAmphetamineUnknown: false,
    hostAmphetamineError: '',
    hostAmphetamineRevision: 0,
    hostAmphetamineCheckedAt: 0,
    hostAmphetamineRefreshedAt: 0,
    hostAmphetamineClock: 0,
    hostAmphetamineTimer: null,
    hostAmphetamineExpiresAt: 0,
    hostAmphetamineDuration: 0,
    hostAmphetamineAllowDisplaySleep: true,
    hostAmphetamineDebug: null,
    hostAmphetamineDebugBusy: false,
    hostAmphetamineDebugOpen: false,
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
      this.hostPageHidden = document.hidden;
      this.hostLoadHardware();
      this.hostLoadCaffeinate();
      this.hostLoadAmphetamine();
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
      return this.tab === 'host' && !this.hostPaused && !document.hidden;
    },

    get hostSamplingStatus() {
      if (this.hostPageHidden) return '窗口隐藏 · 已暂停';
      if (this.hostPaused) return '已暂停';
      return this.hostLoading ? '正在采样' : '实时采样';
    },

    hostStopSampling() {
      clearTimeout(this.hostTimer);
      this.hostTimer = null;
      this.hostStopAmphetamineClock();
    },

    hostSamplingChanged() {
      this.hostPageHidden = document.hidden;
      this.hostStopSampling();
      if (this.hostCanSample()) {
        this.hostStartAmphetamineClock();
        this.refreshHost();
      }
    },

    refreshHostPage() {
      this.hostLoadHardware(true);
      this.hostLoadCaffeinate();
      this.hostLoadAmphetamine();
      this.refreshHost(true);
      if (this.hostSubTab === 'overview') {
        this.hostLoadProcesses();
        if (!this.hostAlertsDirty) this.hostLoadAlerts();
      }
      if (this.hostSubTab === 'network') {
        this.hostLoadNetworkSummary();
        this.hostLoadPorts();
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

    get hostAmphetamineLabel() {
      const s = this.hostAmphetamine;
      if (this.hostAmphetamineUnknown) return 'Amphetamine · 状态未知';
      if (!this.hostAmphetamineLoaded || !s) return 'Amphetamine 检测中';
      if (!s.installed) return '未安装 Amphetamine';
      if (s.automationAuthorized === false) return 'Amphetamine · 需自动化权限';
      if (!s.sessionActive) return '合盖不休眠 · 未开启';
      const seconds = s.sessionRemainingSec;
      const remaining = this.hostAmphetamineExpiresAt - this.hostAmphetamineClock;
      if (seconds === -3 || this.hostAmphetamineExpired) return 'Amphetamine · 会话待确认';
      if (!s.closedDisplayEnabled) return 'Amphetamine 活跃 · 未开合盖';
      const duration = s.sessionIsTrigger || seconds === -1 ? 'Trigger' : seconds === -2 ? '规则会话'
        : seconds === 0 ? '持续' : seconds > 0 ? '剩 ' + Math.ceil(remaining / 60000) + ' 分钟' : '状态待确认';
      return '合盖不休眠中 · ' + duration;
    },
    get hostAmphetamineMainLabel() {
      const s = this.hostAmphetamine;
      if (this.hostAmphetamineUnknown || this.hostAmphetamineExpired) return '会话待确认';
      if (!this.hostAmphetamineLoaded || !s) return '检测中';
      if (!s.installed) return '安装 Amphetamine';
      if (s.automationAuthorized === false) return '自动化授权';
      return s.sessionActive && s.closedDisplayEnabled ? '结束会话' : '开启合盖不休眠';
    },
    async hostAmphetamineMainAction(clickCount = 1) {
      if (clickCount > 1 || this.hostAmphetamineMainDisabled) return;
      const s = this.hostAmphetamine;
      if (!s.installed) return this.hostOpenAmphetamine('store');
      if (s.automationAuthorized === false) return this.hostOpenAmphetamine('automation_settings');
      if (!s.sessionActive) return this.hostStartAmphetamine();
      return s.closedDisplayEnabled ? this.hostStopAmphetamine() : this.hostToggleAmphetamineClosedDisplay();
    },
    hostStopAmphetamineClock() {
      clearInterval(this.hostAmphetamineTimer);
      this.hostAmphetamineTimer = null;
    },
    get hostAmphetamineExpired() {
      return this.hostAmphetamineExpiresAt > 0 && this.hostAmphetamineClock >= this.hostAmphetamineExpiresAt;
    },
    hostStartAmphetamineClock() {
      if (!this.hostAmphetamineExpiresAt || this.hostAmphetamineTimer != null || !this.hostCanSample()) return;
      const tick = () => {
        this.hostAmphetamineClock = Date.now();
        if (this.hostAmphetamineClock < this.hostAmphetamineExpiresAt) return;
        this.hostStopAmphetamineClock();
        if (!this.hostAmphetamineBusy && this.hostCanSample()) this.hostLoadAmphetamine();
      };
      tick();
      if (this.hostAmphetamineClock < this.hostAmphetamineExpiresAt) {
        this.hostAmphetamineTimer = setInterval(tick, 30000);
      }
    },
    hostAmphetamineChanged(status) {
      this.hostApplyAmphetamine(status);
    },
    hostMarkAmphetamineUnknown(error) {
      this.hostStopAmphetamineClock();
      this.hostAmphetamineExpiresAt = 0;
      this.hostAmphetamineUnknown = true;
      this.hostAmphetamineError = String(error);
    },
    hostApplyAmphetamine(status, { fromProbe = false, revision = this.hostAmphetamineRevision, checks } = {}) {
      if (!status) return;
      const checkedAt = this.hostAmphetamineCheckedAt;
      if (status.checkedAt > 0 && status.checkedAt < checkedAt) return;
      // Concurrent reads are ordered by their snapshot time. Undated replies need an unchanged revision.
      if (revision !== this.hostAmphetamineRevision && !(status.checkedAt > checkedAt)) return;
      // Even an inconclusive diagnostic must not be replaced by an older read.
      if (status.checkedAt > 0) this.hostAmphetamineCheckedAt = status.checkedAt;
      const processError = checks?.find(check => check.id === 'process' && check.level === 'warn');
      const unavailable = status.installed === false || status.running === false || status.automationAuthorized === false;
      if (processError || (!unavailable && (status.automationError || typeof status.sessionActive !== 'boolean'))) {
        this.hostMarkAmphetamineUnknown(processError?.detail || status.automationError || '无法确认 Amphetamine 会话状态');
        return;
      }
      this.hostStopAmphetamineClock();
      this.hostAmphetamineRevision++;
      this.hostAmphetamineUnknown = false;
      this.hostAmphetamineError = '';
      this.hostAmphetamine = status.sessionRemainingSec === -3 && status.sessionActive
        ? { ...status, sessionActive: false } : status;
      this.hostAmphetamineLoaded = true;
      const now = Date.now();
      this.hostAmphetamineRefreshedAt = now;
      this.hostAmphetamineClock = now;
      this.hostAmphetamineExpiresAt = status.sessionActive && status.sessionRemainingSec > 0
        ? (status.checkedAt > 0 ? status.checkedAt : now) + status.sessionRemainingSec * 1000 : 0;
      // A probe can itself return an expired snapshot. Never re-probe it recursively.
      if (!this.hostAmphetamineExpired || (!fromProbe && !this.hostAmphetamineBusy)) this.hostStartAmphetamineClock();
    },
    async hostLoadAmphetamine() {
      if (this.hostAmphetamineBusy || this.hostAmphetamineLoading) return;
      const revision = this.hostAmphetamineRevision;
      this.hostAmphetamineLoading = true;
      this.hostAmphetamineRefreshedAt = Date.now();
      try {
        const status = await GetHostAmphetamineStatus();
        if (!this.hostAmphetamineBusy) this.hostApplyAmphetamine(status, { fromProbe: true, revision });
      } catch (error) {
        if (revision === this.hostAmphetamineRevision) {
          this.hostMarkAmphetamineUnknown(error);
          this.showError('读取 Amphetamine 状态失败：' + error);
        }
      } finally {
        this.hostAmphetamineLoading = false;
      }
    },
    get hostAmphetamineLocked() {
      return this.hostAmphetamineBusy || this.hostAmphetamineLoading || this.hostAmphetamineUnknown || this.hostAmphetamineExpired;
    },
    get hostAmphetamineMainDisabled() {
      return !this.hostAmphetamineLoaded || this.hostAmphetamineLocked;
    },
    get hostAmphetamineControlDisabled() {
      return this.hostAmphetamineLocked || this.hostAmphetamine?.automationAuthorized === false;
    },
    get hostAmphetamineToggleTitle() {
      const s = this.hostAmphetamine;
      if (this.hostAmphetamineLoading) return '正在刷新 Amphetamine 状态';
      if (this.hostAmphetamineUnknown || this.hostAmphetamineExpired) return '请先重新检测会话状态';
      if (s?.automationAuthorized === false) return '请先允许 Hatch 自动化控制 Amphetamine';
      if (!s?.running) return '请先启动 Amphetamine';
      if (!s.sessionActive) return '请先开启会话，避免修改 Amphetamine 默认偏好';
      return '';
    },
    async hostAmphetamineControl(clicks, operation, message, warning) {
      if (clicks > 1 || this.hostAmphetamineControlDisabled) return;
      this.hostAmphetamineBusy = true;
      const beforeCheckedAt = this.hostAmphetamineCheckedAt;
      const revision = ++this.hostAmphetamineRevision;
      let recheck = false;
      try {
        const status = await operation();
        this.hostApplyAmphetamine(status, { revision });
        recheck = this.hostAmphetamineExpired || this.hostAmphetamineUnknown || revision === this.hostAmphetamineRevision;
        const problem = recheck ? 'Amphetamine 会话状态待确认，正在重新检测' : warning(this.hostAmphetamine);
        if (problem) this.showError(problem);
        else this.showSuccess(message);
      } catch (error) {
        // While busy, only a change event can have applied a snapshot.
        const current = this.hostAmphetamine;
        const confirmed = revision !== this.hostAmphetamineRevision && !this.hostAmphetamineUnknown &&
          (current.installed === false || current.running === false || current.automationAuthorized === false ||
           current.checkedAt > beforeCheckedAt);
        recheck = !confirmed || this.hostAmphetamineExpired;
        this.showError('Amphetamine 操作失败：' + error);
      } finally {
        this.hostAmphetamineBusy = false;
      }
      if (recheck) await this.hostLoadAmphetamine();
    },
    hostStartAmphetamine(clicks = 1) {
      return this.hostAmphetamineControl(clicks, () => StartHostAmphetamine({
        durationMinutes: Number(this.hostAmphetamineDuration),
        allowDisplaySleep: this.hostAmphetamineAllowDisplaySleep,
        closedDisplayMode: true,
      }), '已开启合盖不休眠', s => !s.sessionActive || !s.closedDisplayEnabled ? '合盖不休眠未生效，请自检会话状态' : '');
    },
    hostStopAmphetamine(clicks = 1) {
      return this.hostAmphetamineControl(clicks, StopHostAmphetamine, '已结束 Amphetamine 会话', s => {
        if (!s.sessionActive) return '';
        return s.sessionIsTrigger || s.sessionRemainingSec === -1
          ? 'Trigger 可能已重启会话，请检查 Amphetamine 触发规则' : 'Amphetamine 会话仍在运行';
      });
    },
    hostToggleAmphetamineClosedDisplay(clicks = 1) {
      if (this.hostAmphetamineToggleTitle) return;
      const enabled = !this.hostAmphetamine.closedDisplayEnabled;
      return this.hostAmphetamineControl(clicks, () => SetHostAmphetamineClosedDisplay(enabled),
        enabled ? '已开启合盖不休眠' : '已关闭合盖不休眠',
        s => !s.sessionActive || s.closedDisplayEnabled !== enabled ? '合盖模式切换未生效，请检查会话状态' : '');
    },
    hostToggleAmphetamineDisplaySleep(clicks = 1) {
      if (this.hostAmphetamineToggleTitle) return;
      const allowed = !this.hostAmphetamine.displaySleepAllowed;
      return this.hostAmphetamineControl(clicks, () => SetHostAmphetamineDisplaySleep(allowed), '已更新屏幕休眠设置',
        s => !s.sessionActive || s.displaySleepAllowed !== allowed ? '屏幕休眠设置未生效，请检查会话状态' : '');
    },
    async hostOpenAmphetamine(action) {
      try { await OpenHostAmphetamine(action); }
      catch (error) { this.showError('打开 Amphetamine 快捷操作失败：' + error); }
    },
    async hostDiagnoseAmphetamine() {
      if (this.hostAmphetamineDebugBusy) return;
      this.hostAmphetamineDebugBusy = true;
      this.hostAmphetamineDebugOpen = true;
      const revision = this.hostAmphetamineRevision;
      try {
        const report = await DiagnoseHostAmphetamine();
        this.hostAmphetamineDebug = report;
        if (report?.status && !this.hostAmphetamineBusy) {
          this.hostApplyAmphetamine(report.status, { revision, checks: report.checks });
        }
      }
      catch (error) { this.showError('Amphetamine 自检失败：' + error); }
      finally { this.hostAmphetamineDebugBusy = false; }
    },
    async hostQuickDiagnoseAmphetamine() {
      if (!(await this.hostGo('overview'))) return;
      const task = this.hostDiagnoseAmphetamine();
      if (typeof document !== 'undefined') {
        const scroll = () => document.getElementById?.('host-amphetamine-card')?.scrollIntoView?.({ behavior: 'smooth', block: 'start' });
        if (typeof this.$nextTick === 'function') this.$nextTick(scroll); else scroll();
      }
      await task;
    },

    async hostLoadCaffeinate() {
      if (this.hostCaffeinateBusy) return;
      const revision = this.hostCaffeinateRevision;
      try {
        const status = await GetHostCaffeinateStatus();
        if (status && revision === this.hostCaffeinateRevision && !this.hostCaffeinateBusy) this.hostApplyCaffeinate(status);
      } catch (error) { this.showError('读取防休眠状态失败：' + error); }
    },
    hostCaffeinateChanged(status) {
      this.hostCaffeinateRevision++;
      this.hostApplyCaffeinate(status);
    },
    hostApplyCaffeinate(status) {
      clearInterval(this.hostCaffeinateTimer);
      this.hostCaffeinateTimer = null;
      const previous = this.hostCaffeinate;
      if (previous.active && !status.active) {
        this.hostCaffeinateEnd = previous.expiresAt && Date.now() >= previous.expiresAt
          ? '已到期 · ' + new Date(previous.expiresAt).toTimeString().slice(0, 5)
          : '已关闭';
      }
      this.hostCaffeinate = status;
      this.hostCaffeinateClock = Date.now();
      if (status.active && status.expiresAt) {
        this.hostCaffeinateTimer = setInterval(() => { this.hostCaffeinateClock = Date.now(); }, 30000);
      }
    },
    get hostCaffeinateLabel() {
      if (!this.hostCaffeinate.expiresAt) return '防休眠中 · 持续';
      const minutes = Math.max(0, Math.ceil((this.hostCaffeinate.expiresAt - this.hostCaffeinateClock) / 60000));
      const end = new Date(this.hostCaffeinate.expiresAt).toTimeString().slice(0, 5);
      return minutes ? '防休眠中 · 剩余 ' + minutes + ' 分钟 · ' + end + ' 到期' : '防休眠即将结束';
    },
    async hostToggleCaffeinate(clickCount = 1) {
      // A double click targets the same button even after its action reverses.
      if (clickCount > 1 || this.hostCaffeinateBusy) return;
      this.hostCaffeinateBusy = true;
      const revision = ++this.hostCaffeinateRevision;
      try {
        const status = this.hostCaffeinate.active ? await StopHostCaffeinate()
          : await StartHostCaffeinate(this.hostCaffeinateDuration, this.hostKeepDisplay);
        if (revision === this.hostCaffeinateRevision) this.hostApplyCaffeinate(status);
      } catch (error) { this.showError('防休眠操作失败：' + error); }
      finally { this.hostCaffeinateBusy = false; }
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
      if (this.hostLoading || (!force && !this.hostCanSample())) return;
      clearTimeout(this.hostTimer);
      this.hostTimer = null;
      if (this.hostCanSample() && !this.hostAmphetamineBusy && !this.hostAmphetamineLoading &&
          Date.now() - this.hostAmphetamineRefreshedAt >= 60000) this.hostLoadAmphetamine();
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
      try { this.hostPorts = (await GetHostPortsByProtocol(this.hostIncludeUDP)) || []; }
      catch (error) { this.showError('端口读取失败：' + error); }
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
      return (this.hostPorts || []).filter(port =>
        (this.hostIncludeUDP || port.protocol === 'TCP') && [port.address, port.process, port.pid, port.service, port.protocol]
          .some(value => String(value || '').toLowerCase().includes(query)));
    },

    hostOpenPort(port) {
      if (port.localUrl) BrowserOpenURL(port.localUrl);
    },

    async hostLoadProcesses() {
      if (this.hostProcessBusy) return;
      this.hostProcessBusy = true;
      this.hostProcessAt = Date.now();
      try {
        this.hostProcesses = (await GetHostProcesses()) || [];
        this.hostProcessError = '';
      } catch (error) {
        this.hostProcessError = '读取进程失败：' + error;
      } finally {
        this.hostProcessBusy = false;
      }
    },

    get hostFilteredProcesses() {
      const query = this.hostProcessSearch.toLowerCase().trim();
      const key = this.hostProcessSort;
      return (this.hostProcesses || []).filter(row =>
        [row.name, row.command, row.pid].some(value => String(value || '').toLowerCase().includes(query)))
        .sort((a, b) => b[key] - a[key] || a.pid - b.pid).slice(0, 30);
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
        this.showSuccess('已向 ' + description + ' 发送结束请求');
        await new Promise(resolve => setTimeout(resolve, 500));
        if (port) await this.hostLoadPorts();
        else await this.hostLoadProcesses();
      } catch (error) {
        this.showError('结束进程失败：' + error);
      } finally {
        this.hostEndingProcess = false;
      }
    },
  };
}
