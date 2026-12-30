import {
  AddDirectory,
  BrowserOpenURL,
  CheckZshrc,
  CleanupDataDir,
  CreateSampleScript,
  ExportBackup,
  GetAppDataInventory,
  GetAppDataPaths,
  GetAutoLaunchEnabled,
  GetBackgroundActivity,
  GetConfig,
  GetModuleSettings,
  GetPreferences,
  GetRetentionPolicy,
  ImportBackup,
  OpenFile,
  PickDirectory,
  PickFile,
  QuitApp,
  SaveAppDataPaths,
  SaveModuleSettings,
  SavePreferences,
  SaveRetentionPolicy,
  SetAutoLaunchEnabled,
} from '../api.js';
import { invalidateRetentionReads, syncTraceRetention } from './ai.js';
import { createKeyedLoader, createPoller } from '../lib/ipc-guard.js';

const defaultPrefs = { defaultTab: 'scripts', closeBehavior: 'smart', showWatermark: false, onboardingDone: false };
const emptyPaths = { traceLogDir: '', skillsDir: '' };

export function settingsState() {
  let autoLaunchRevision = 0;
  let prefsRevision = 0;
  let dataGeneration = 0;
  let inventoryRequest = 0;
  let backgroundPoll;
  let activeQuitRequestID;
  let explicitQuitID = 0;
  let quitConfirmResolve;
  const reads = createKeyedLoader();
  return {
    cfg: { directories: [], exports: [] },
    prefs: { ...defaultPrefs },
    prefsReady: false,
    prefsSaving: false,
    settingsSubTab: 'general',
    settingsTabs: [
      { id: 'general', label: '通用与启动', icon: '⚙' },
      { id: 'modules', label: '模块显示', icon: '▦' },
      { id: 'data', label: '数据与备份', icon: '📦' },
      { id: 'about', label: '快捷键与关于', icon: 'ⓘ' },
    ],
    modules: { workbench: true, ai: true, vpn: true, memo: true, host: true },
    moduleSettingsReady: false,
    modulesSaving: false,
    moduleItems: [
      { tab: 'scripts', label: '工作台', icon: '▦', description: '运行、编辑和调度本机脚本。' },
      { tab: 'ai', label: 'AI', icon: '✦', description: '连接模型服务，管理编码助手及其工具。' },
      { tab: 'vpn', label: 'VPN', icon: '◈', description: '检查 Clash Verge 代理状态，管理节点、规则与订阅。' },
      { tab: 'host', label: '主机', icon: '◉', description: '查看 Mac 的资源用量、网络和设备信息。' },
      { tab: 'memo', label: '备忘录', icon: '✓', description: '记录待办与提醒，积累和复习单词。' },
    ],
    backgroundActivity: null,
    backgroundActivityError: false,
    quitBusy: false,
    startupStatus: null,
    onboarding: { open: false, dismissed: false, busy: false, pending: null },

    openDiscordCommunity() {
      BrowserOpenURL('https://discord.gg/gyRUaqYTyt');
    },

    async loadModules({ init = false } = {}) {
      if (this.modulesSaving) return;
      try {
        const modules = await reads.load('modules', GetModuleSettings);
        if (!this.rootDestroyed && modules) {
          await this.applyModuleSettings(modules, { init });
          this.moduleSettingsReady = true;
        }
      } catch (_) {}
    },

    async applyModuleSettings(modules, { init = false } = {}) {
      this.modules = Object.fromEntries(Object.keys(this.modules).map(key => [key, modules[key] !== false]));
      if (this.palette.open) this.palette.index = 0;
      this.syncServicePolling();
      if (this.moduleOn(this.tab)) return;
      const next = this.visibleTabs[0] || 'scripts';
      if (init) this.tab = next;
      else await this.openTab(next, undefined, { force: true });
    },

    moduleSwitchLocked(tab) {
      return !this.moduleSettingsReady || this.modulesSaving ||
        (this.moduleOn(tab) && this.visibleTabs.length === 1);
    },

    async toggleModule(tab) {
      if (!this.moduleItems.some(item => item.tab === tab) || this.moduleSwitchLocked(tab)) return false;
      const key = tab === 'scripts' ? 'workbench' : tab;
      this.modulesSaving = true;
      reads.invalidate('modules');
      try {
        const saved = await SaveModuleSettings({ ...this.modules, [key]: !this.moduleOn(tab) });
        if (this.rootDestroyed) return false;
        await this.applyModuleSettings(saved);
        return true;
      } catch (e) {
        this.showError(`保存模块显示失败：${e}`);
        return false;
      } finally { this.modulesSaving = false; }
    },

    get defaultTabChoice() {
      return this.visibleTabs.includes(this.prefs.defaultTab) ? this.prefs.defaultTab : (this.visibleTabs[0] || 'scripts');
    },

    async loadPreferences() {
      if (this.prefsSaving) return false;
      const revision = prefsRevision;
      try {
        const prefs = await reads.load('prefs', GetPreferences);
        if (!this.rootDestroyed && revision === prefsRevision && prefs) {
          this.prefs = { ...defaultPrefs, ...prefs };
          this.prefsReady = true;
          return true;
        }
      } catch (e) { this.showError(`读取偏好失败：${e}`); }
      return false;
    },

    async savePreferences(changes, { quiet = false } = {}) {
      if (!this.prefsReady || this.prefsSaving) return false;
      this.prefsSaving = true;
      prefsRevision++;
      reads.invalidate('prefs');
      try {
        const saved = await SavePreferences({ ...this.prefs, ...changes });
        if (this.rootDestroyed) return false;
        // False booleans may be omitted from the Wails response.
        this.prefs = { ...defaultPrefs, ...saved };
        return true;
      } catch (e) {
        if (!quiet) this.showError(`保存偏好失败：${e}`);
        return false;
      } finally { this.prefsSaving = false; }
    },

    settingsPage(sub) {
      return this.settingsTabs.some(page => page.id === sub) ? sub : 'general';
    },

    async settingsGo(sub) {
      this.settingsSubTab = this.settingsPage(sub);
      const activity = this.syncBackgroundActivity();
      if (this.settingsSubTab === 'general') await Promise.all([activity, this.loadAutoLaunch()]);
      if (this.settingsSubTab === 'data') await Promise.all([this.loadDataPaths(), this.loadDataInventory()]);
    },

    refreshSettings() {
      return Promise.all([
        this.loadPreferences(), this.loadAutoLaunch(), this.loadDataPaths(), this.loadDataInventory(),
        this.syncBackgroundActivity({ refresh: true }),
      ]);
    },

    get settingsWriting() {
      return this.retentionSaving || this.dataPathsSaving || this.backupBusy;
    },

    settingsDraftLabels() {
      return [this.retentionDirty && '保留策略', this.dataPathsDirty && '存储位置'].filter(Boolean);
    },

    async settingsCanLeave() {
      if (this.settingsWriting) {
        this.showError('正在保存中，请稍候');
        return false;
      }
      const dirty = this.settingsDraftLabels();
      if (!dirty.length) return true;
      if (!(await this.confirmDiscard(dirty.join('、')))) return false;
      this.discardSettingsDrafts();
      return true;
    },

    discardSettingsDrafts() {
      if (this.retentionDirty) this.retention = JSON.parse(this.retentionSnapshot);
      if (this.dataPathsDirty) this.dataPathsForm = JSON.parse(this.dataPathsSnapshot);
    },

    canPollBackgroundActivity() {
      return !this.rootDestroyed && !globalThis.document?.hidden && this.tab === 'settings' && this.settingsSubTab === 'general';
    },

    syncBackgroundActivity({ refresh = false } = {}) {
      if (!refresh && !this.canPollBackgroundActivity()) return backgroundPoll?.stop();
      backgroundPoll ??= createPoller({
        read: GetBackgroundActivity,
        apply: activity => {
          this.backgroundActivity = activity;
          this.backgroundActivityError = false;
        },
        onError: () => { this.backgroundActivityError = true; },
        delay: () => this.canPollBackgroundActivity() ? 5000 : 0,
      });
      return backgroundPoll.refresh();
    },

    destroySettings() {
      this.expireQuitRequest(activeQuitRequestID);
      backgroundPoll?.stop();
      reads.clear();
    },

    expireQuitRequest(requestID) {
      if (!this.quitBusy || requestID !== activeQuitRequestID) return;
      activeQuitRequestID = undefined;
      this.quitBusy = false;
      // Only dismiss the prompt opened by this quit attempt.
      if (quitConfirmResolve && quitConfirmResolve === this.confirmResolve) this.cancelConfirm();
      quitConfirmResolve = undefined;
    },

    quitWritesPending() {
      const busyMaps = [this.skillSyncBusy, this.skillConflictBusy, this.hookSyncBusy, this.mcpBusy, this.wbChmodBusy];
      return this.memoWritesPending || this.hostAlertSaving || this.hostCleanupApplying || this.hostCaffeinateBusy ||
        this.wbWriting || this.newScript.busy || this.sampleCreating ||
        this.settingsWriting || this.prefsSaving || this.modulesSaving || this.autoLaunchSaving || this.onboarding.busy ||
        this.vpnWriting || this.vpnDraftBusy || this.vpnBackupBusy || this.vpnRestoreBusy || this.vpnModeChanging ||
        this.aiWriting || this.aiDraftBusy || this.aiSaving || this.claudeCodePresetSaving || this.codexPresetSaving ||
        this.antigravityPresetBusy || this.assistantCLIInstalling || this.skillBatchBusy || this.skillImporting ||
        this.mcpProbingAll || busyMaps.some(map => Object.values(map).some(Boolean));
    },

    // Collect every module before asking. Navigation guards may immediately
    // reset a draft, which would lose it if a later module vetoed the quit.
    quitDrafts() {
      const vpn = this.vpnDraftLabels().join('、');
      const settings = this.settingsDraftLabels().join('、');
      const memo = [this.memoTodoDirty && '待办、快速添加或附件', this.vocabDraftDirty && '单词草稿',
        this.memoSettingsDirty && '备忘录存储设置'].filter(Boolean).join('、');
      return [
        [this.wbDraftDirty, '工作台草稿', () => { this.newScript.open = false; this.wbResetDrafts(); }],
        [this.envImportText.trim(), '环境变量导入', () => { this.envImportText = ''; }],
        [this.newDir.path.trim(), '新增脚本目录', () => { this.newDir.path = ''; }],
        ...this.aiDrafts(),
        [vpn, vpn, () => this.discardVPNDrafts()],
        [this.vpnBulk.text.trim(), '批量规则', () => { this.vpnBulk.text = ''; }],
        [memo, memo, () => this.discardMemoDrafts()],
        [this.hostAlertsDirty, '异常通知设置', () => this.hostRestoreAlerts()],
        [settings, settings, () => this.discardSettingsDrafts()],
      ].filter(([dirty]) => dirty);
    },

    async canLeaveForQuit(current = () => !this.rootDestroyed) {
      await this.flushMemoWrites();
      if (!current() || this.confirmDialog.open) return false;
      if (this.quitWritesPending()) {
        this.showError('正在保存中，请稍候');
        return false;
      }
      const labels = drafts => drafts.map(([, label]) => label).join('、');
      const drafts = this.quitDrafts();
      if (!drafts.length) return true;
      const confirmation = this.confirmDiscard(labels(drafts));
      quitConfirmResolve = this.confirmResolve;
      if (!(await confirmation) || !current() || this.quitWritesPending()) return false;
      // A new draft may have appeared while the confirmation was open.
      if (labels(this.quitDrafts()) !== labels(drafts)) return false;
      drafts.forEach(([, , discard]) => discard());
      return true;
    },

    async quitHatch({ native = false, requestID = --explicitQuitID } = {}) {
      if (this.quitBusy) {
        if (!native) return false;
        this.expireQuitRequest(activeQuitRequestID);
      }
      if (this.confirmDialog.open) return false;
      activeQuitRequestID = requestID;
      this.quitBusy = true;
      const current = () => activeQuitRequestID === requestID && !this.rootDestroyed;
      try {
        // Native close already applied the background activity policy.
        const activity = native ? null : await GetBackgroundActivity();
        if (!current()) return;
        if (activity?.hasActive) {
          const confirmation = this.askConfirm(
            `定时任务 ${activity.schedules} 个、待提醒 ${activity.pendingReminders} 条、运行中脚本 ${activity.runningScripts} 个，防休眠${activity.caffeinateActive ? '已开启' : '未开启'}。退出后 Hatch 将停止调度和提醒。`,
            { title: 'Hatch 仍有后台活动', confirmText: '退出 Hatch' },
          );
          quitConfirmResolve = this.confirmResolve;
          if (!(await confirmation) || !current()) return false;
        }
        const approved = await this.canLeaveForQuit(current);
        if (!current()) return;
        if (!approved || this.quitWritesPending()) return false;
        if (native) return true;
        await QuitApp();
      } catch (e) {
        if (!current()) return;
        this.showError(`退出 Hatch 失败：${e}`);
        return false;
      } finally {
        this.expireQuitRequest(requestID);
      }
    },

    maybeOpenOnboarding() {
      const status = this.startupStatus;
      if (!status || status.configReadOnly || status.recoveryRequired || this.onboarding.dismissed) return;
      if (!this.prefs.onboardingDone && !this.scriptDirs.length && !this.aiProviders.length && !this.aiForm.apiKey) {
        this.openOnboarding();
      }
    },

    openOnboarding() {
      if (this.onboarding.open) return;
      this.onboarding.open = true;
      this.onboarding.returnFocus = document.activeElement;
      this.$nextTick(() => this.$refs?.onboardingTitle?.focus());
    },

    async skipOnboarding() {
      if (!this.onboarding.open) return;
      const opener = this.onboarding.returnFocus;
      Object.assign(this.onboarding, { open: false, dismissed: true, pending: null, returnFocus: null });
      this.$nextTick(() => opener?.focus({ preventScroll: true }));
      if (!this.prefs.onboardingDone && !(await this.savePreferences({ onboardingDone: true }, { quiet: true }))) {
        this.showWarning('偏好暂未保存，已为本次会话关闭引导。可前往「设置 → 数据与备份」检查或恢复。');
      }
    },

    async finishOnboarding(action = 'skip') {
      if (action === 'skip') return this.skipOnboarding();
      if (!this.onboarding.open || this.onboarding.busy || this.modulesSaving || this.prefsSaving || !this.prefsReady) return;
      this.onboarding.busy = true;
      try {
        const dir = action === 'directory' && !this.onboarding.pending ? await PickDirectory('选择已有脚本目录', '') : '';
        if (!this.onboarding.open || (action === 'directory' && !this.onboarding.pending && !dir)) return;
        if (!this.moduleOn('scripts') && !(await this.toggleModule('scripts'))) return;
        if (!this.onboarding.open) return;
        if (!this.onboarding.pending) {
          if (action === 'sample') {
            const sample = await CreateSampleScript('');
            if (this.onboarding.open) this.onboarding.pending = { sample };
          } else {
            if (!this.scriptDirs.some(d => d.path === dir)) await AddDirectory(dir, '', true);
            if (this.onboarding.open) this.onboarding.pending = { directory: dir };
          }
        }
        if (!(await this.loadConfig({ basic: true }))) return;
        await this.readScriptList();
        if (!this.onboarding.open || !this.onboarding.pending) return;
        const { sample } = this.onboarding.pending;
        const script = sample && this.allScripts.find(s => s.path === sample);
        if (sample && !script) throw Error('暂未找到示例脚本，请重试');
        if (!(await this.openTab('scripts', 'scripts'))) return;
        if (script && !(await this.wbSelect(script, 'run'))) return;
        if (!script) this.wbEnsureSelection();
        if (this.prefs.onboardingDone || await this.savePreferences({ onboardingDone: true })) {
          this.onboarding.open = false;
          this.onboarding.pending = null;
          this.onboarding.returnFocus = null;
        }
      } catch (e) { this.showError(`无法完成新手引导：${e}`); }
      finally { this.onboarding.busy = false; }
    },

    // v1.3+: data dir inventory & retention
    dataInventory: [],
    dataInventoryLoading: false,
    dataInventoryError: '',
    backupBusy: false,
    backupResult: null,      // ExportBackup result { path, size, numFiles }
    backupImportPath: '',
    retention: { traceRetainDays: 3, runsRetainDays: 14, runsKeepPerName: 50 },
    retentionSaving: false,
    retentionSnapshot: '',

    autoLaunchEnabled: false,
    autoLaunchSaving: false,

    async toggleAutoLaunch() {
      if (this.autoLaunchSaving) return;
      const next = !this.autoLaunchEnabled;
      this.autoLaunchSaving = true;
      autoLaunchRevision++;
      try {
        await SetAutoLaunchEnabled(next);
        this.autoLaunchEnabled = next;
        this.cfg.autoLaunch = next;
        this.showSuccess(next ? '开机自启已开启' : '开机自启已关闭');
      } catch (e) {
        this.showError(`设置开机自启失败: ${e}`);
      } finally {
        this.autoLaunchSaving = false;
      }
    },

    // App data paths config
    dataPaths: {},           // AppDataPaths from Go
    dataPathsForm: { ...emptyPaths },
    dataPathsSnapshot: '',
    dataPathsLoading: false,
    dataPathsSaving: false,
    settingsPickerBusy: false,

    async loadConfig({ basic = false, startup = false } = {}) {
      let loaded = false;
      const generation = dataGeneration;
      const aiRevision = this.aiProviderRevision;
      const retentionRevision = this.retentionRevision;
      const readingDuringWrite = this.aiSaving || this.providerSaving;
      try {
        const config = await GetConfig();
        if (this.rootDestroyed || generation !== dataGeneration) return false;
        this.cfg = config || { directories: [], exports: [] };
        if (startup) this.autoLaunchEnabled = !!this.cfg.autoLaunch;
        if (retentionRevision === this.retentionRevision && !this.aiRetainDaysSaving && !this.retentionSaving) {
          syncTraceRetention(this, this.cfg.ai?.traceRetainDays);
        }
        // A general config read may also carry a pre-switch AI snapshot.
        if (!readingDuringWrite && aiRevision === this.aiProviderRevision) {
          if (startup) {
            this.aiProviders = this.cfg.aiProviders || [];
            this.activeProviderID = this.cfg.activeProviderId || '';
          }
          this.aiForm = {
            enabled: !!this.cfg.ai?.enabled,
            baseUrl: this.cfg.ai?.baseUrl || '',
            apiKey: this.cfg.ai?.apiKey || '',
            model: this.cfg.ai?.model || '',
            traceRetainDays: this.traceRetainBaseline,
          };
        }
        loaded = !!config;
      } catch (e) { this.showError(`加载配置失败: ${e}`);   }
      if (!basic && !this.rootDestroyed) await this.loadConfigExtras();
      return loaded;
    },

    async loadAutoLaunch() {
      const revision = autoLaunchRevision;
      try {
        const enabled = await reads.load('autolaunch', GetAutoLaunchEnabled);
        if (typeof enabled === 'boolean' && !this.rootDestroyed && !this.autoLaunchSaving && revision === autoLaunchRevision) {
          this.autoLaunchEnabled = enabled;
        }
      } catch (_) {}
    },

    async loadConfigExtras() {
      await Promise.allSettled([
        Promise.resolve().then(CheckZshrc).then(info => {
          if (!this.rootDestroyed) this.zshrcInfo = info;
        }),
        this.loadAutoLaunch(),
      ]);
    },

    // v1.3+: data dir inventory + retention
    get retentionDirty() {
      return !!this.retentionSnapshot && JSON.stringify(this.retention) !== this.retentionSnapshot;
    },

    invalidateDataInventory() {
      inventoryRequest++;
      this.dataInventoryLoading = false;
    },

    async loadDataInventory({ afterWrite = false } = {}) {
      if (this.dataInventoryLoading) return;
      const request = ++inventoryRequest;
      const revision = this.retentionRevision;
      const duringWrite = !afterWrite && (this.retentionSaving || this.aiRetainDaysSaving);
      this.dataInventoryLoading = true;
      this.dataInventoryError = '';
      try {
        const [inventory, policy] = await Promise.allSettled([GetAppDataInventory(), GetRetentionPolicy()]);
        if (request !== inventoryRequest || revision !== this.retentionRevision || this.rootDestroyed) return;
        if (inventory.status === 'fulfilled') this.dataInventory = inventory.value || [];
        else this.dataInventoryError = `加载存储清单失败：${inventory.reason}`;

        if (duringWrite || this.aiRetainDaysSaving || (this.retentionSaving && !afterWrite)) return;
        if (policy.status === 'rejected') this.showError(`加载保留策略失败: ${policy.reason}`);
        else if (policy.value) {
          const r = policy.value;
          if (!Number.isSafeInteger(r.traceRetainDays) || r.traceRetainDays < 1) {
            this.dataInventoryError ||= '未读取到有效的日志保留时间';
            return;
          }
          syncTraceRetention(this, r.traceRetainDays);
          if (this.retentionDirty) return;
          this.retention = {
            traceRetainDays: r.traceRetainDays,
            runsRetainDays: r.runsRetainDays || 14,
            runsKeepPerName: r.runsKeepPerName || 50,
          };
          this.retentionSnapshot = JSON.stringify(this.retention);
        }
      } finally { if (request === inventoryRequest) this.dataInventoryLoading = false; }
    },
    async saveRetention() {
      if (this.backupBusy || !this.retentionSnapshot || this.retentionSaving || this.aiRetainDaysSaving || this.dataInventoryLoading) return;
      const policy = { ...this.retention };
      this.retentionSaving = true;
      try {
        const previous = JSON.parse(this.retentionSnapshot);
        const changes = [];
        for (const [key, label, unit, fallback] of [
          ['traceRetainDays', 'AI 调用日志', '天', 3],
          ['runsRetainDays', '脚本运行历史', '天', 14],
          ['runsKeepPerName', '脚本运行历史（每脚本）', '条', 50],
        ]) {
          // GetRetentionPolicy treats non-positive values as defaults.
          const before = previous[key] > 0 ? previous[key] : fallback;
          const next = policy[key];
          if (!Number.isSafeInteger(next) || next < 1) {
            this.showError(`${label}的保留值必须是正整数`);
            return;
          }
          if (next < before) changes.push(`${label} ${before} ${unit} → ${next} ${unit}`);
        }
        if (changes.length && !(await this.askConfirm(
          changes.join('\n') + '\n保存后将立即永久清理超期或超限数据。已开启自动清理的备忘录附件也会按现有策略清理。',
          { title: '缩短保留策略？', confirmText: '保存并清理' },
        ))) return;
        await SaveRetentionPolicy(policy.traceRetainDays, policy.runsRetainDays, policy.runsKeepPerName);
        invalidateRetentionReads(this);
        this.retentionSnapshot = JSON.stringify(policy);
        syncTraceRetention(this, policy.traceRetainDays);
        this.showSuccess('保留策略已保存并立即应用。');
        await this.loadDataInventory({ afterWrite: true });
      } catch (e) { this.showError(`保存失败: ${e}`); }
      finally { this.retentionSaving = false; }
    },
    async cleanupDataDir(d) {
      if (!d.cleanable) return;
      if (!(await this.askConfirm(`确认清空「${d.label}」(${d.fileCount} 个文件, ${this.formatBytes(d.totalBytes)})？此操作不可撤销。`, { title: '确认清空', confirmText: '清空' }))) return;
      try {
        const msg = await CleanupDataDir(d.key);
        if (d.key === 'traces') this.clearAITraceState();
        this.showSuccess(msg || '已清理');
        await this.loadDataInventory();
      } catch (e) { this.showError(`清理失败: ${e}`); }
    },
    async openDataDir(path) {
      try {
        await OpenFile(path);
      } catch (_) {}
    },
    formatTime(unix) {
      if (!unix) return '';
      return new Date(unix * 1000).toLocaleString();
    },

    // ── App data paths ────────────────────────────────────────────────
    get dataPathsDirty() {
      return !!this.dataPathsSnapshot && JSON.stringify(this.dataPathsForm) !== this.dataPathsSnapshot;
    },

    applyDataPaths(paths) {
      this.dataPaths = paths;
      this.dataPathsForm = {
        traceLogDir: paths.traceLogDirIsSet ? paths.traceLogDir : '',
        skillsDir: paths.skillsDirIsSet ? paths.skillsDir : '',
      };
      this.dataPathsSnapshot = JSON.stringify(this.dataPathsForm);
    },

    async loadDataPaths() {
      if (this.dataPathsLoading || this.dataPathsSaving) return;
      const generation = dataGeneration;
      this.dataPathsLoading = true;
      try {
        const paths = await GetAppDataPaths();
        if (generation === dataGeneration && !this.rootDestroyed && !this.dataPathsDirty) this.applyDataPaths(paths);
      } catch (e) {
        if (generation === dataGeneration && !this.rootDestroyed) this.showError(`读取存储位置失败：${e}`);
      } finally { if (generation === dataGeneration) this.dataPathsLoading = false; }
    },

    async pickSettingsPath(field) {
      if (this.settingsPickerBusy) return;
      this.settingsPickerBusy = true;
      try {
        if (field === 'backup') {
          const path = await PickFile('选择 Hatch 备份', '', 'ZIP 备份', '*.zip');
          if (path) this.backupImportPath = path;
        } else {
          const title = field === 'traceLogDir' ? '选择 AI 调用日志目录' : '选择 Skills 主目录';
          const dir = await PickDirectory(title, this.dataPathsForm[field] || this.dataPaths[field] || '');
          if (dir) this.dataPathsForm[field] = dir;
        }
      } catch (e) { this.showError(`选择路径失败：${e}`); }
      finally { this.settingsPickerBusy = false; }
    },

    async saveDataPaths() {
      if (this.backupBusy || !this.dataPathsSnapshot || this.dataPathsSaving || this.dataPathsLoading || this.settingsPickerBusy) return;
      this.dataPathsSaving = true;
      try {
        const traceDir = (this.dataPathsForm.traceLogDir || '').trim();
        const skillsDir = (this.dataPathsForm.skillsDir || '').trim();
        const previous = JSON.parse(this.dataPathsSnapshot);
        await SaveAppDataPaths(traceDir, skillsDir);
        if (traceDir !== previous.traceLogDir) this.clearAITraceState();
        if (skillsDir !== previous.skillsDir) {
          this.clearSkillReads();
          if (this.moduleOn('ai')) this.loadSkills();
        }
        this.applyDataPaths({ ...this.dataPaths,
          traceLogDir: traceDir || this.dataPaths.defaultTraceDir, traceLogDirIsSet: !!traceDir,
          skillsDir: skillsDir || this.dataPaths.defaultSkillsDir, skillsDirIsSet: !!skillsDir,
        });
        this.showSuccess('路径配置已保存');
      } catch (e) {
        this.showError(`保存路径失败: ${e}`);
        return;
      }
      finally { this.dataPathsSaving = false; }
      await Promise.all([this.loadDataPaths(), this.loadDataInventory()]);
    },

    async resetDataPaths() {
      if (!this.dataPathsSnapshot || this.dataPathsSaving || this.dataPathsLoading || this.settingsPickerBusy) return;
      if (!(await this.askConfirm('要将 AI 调用日志与 Skills 的存储路径恢复为默认路径吗？', { title: '恢复默认路径', confirmText: '恢复默认' }))) return;
      this.dataPathsForm = { ...emptyPaths };
      await this.saveDataPaths();
    },

    async exportHatchBackup() {
      if (this.backupBusy) return;
      this.backupBusy = true;
      try {
        this.backupResult = await ExportBackup('');
        this.showSuccess('备份已导出');
      } catch (e) { this.showError(`导出失败: ${e}`); }
      finally { this.backupBusy = false; }
    },

    async importHatchBackup() {
      const path = this.backupImportPath.trim();
      if (!path || this.backupBusy || this.dataPathsSaving || this.retentionSaving || this.settingsPickerBusy) return;
      if (!(await this.askConfirm(`用「${path}」恢复 Hatch 配置、脚本缓存、Skills、备忘录、附件及 MCP 暂存？当前配置、脚本缓存和备忘录记录会先备份。`, { title: '从备份恢复', confirmText: '恢复' }))) return;
      if (this.backupBusy || this.dataPathsSaving || this.retentionSaving || this.settingsPickerBusy ||
          this.aiSaving || this.providerSaving || this.aiRetainDaysSaving) return;
      this.backupBusy = true;
      try {
        const msg = await ImportBackup(path);
        this.invalidateAIProviders();
        dataGeneration++;
        this.dataInventoryLoading = this.dataPathsLoading = false;
        this.retentionSnapshot = this.dataPathsSnapshot = '';
        this.traceRetainBaseline = null;
        invalidateRetentionReads(this);
        this.dataInventory = [];
        this.dataPaths = {};
        this.dataPathsForm = { ...emptyPaths };
        this.clearAITraceState();
        this.clearSkillReads();
        this.clearHookReads();
        this.clearVPNReads();
        this.showSuccess(msg || '已恢复');
        this.backupImportPath = '';
        await Promise.all([this.loadDataInventory(), this.loadDataPaths(), this.loadConfig()]);
        await this.loadAIProviders({ afterWrite: true });
        await this.scanAll();
        this.loadRecentRuns();
        await Promise.all([this.loadPreferences(), this.loadModules()]);
        this.clearMemoReads();
        this.loadMemoModule();
      } catch (e) { this.showError(`恢复失败: ${e}`); }
      finally { this.backupBusy = false; }
    },
  };
}
