import {
  ApplyVPNEnhanceEditChecked,
  DeleteVPNBackup,
  ExportVPNBackup,
  GetVPNAppDir,
  GetVPNBroadbandAddress,
  GetVPNConfigFile,
  GetVPNCurrentIP,
  GetVPNEnhanceInfo,
  GetVPNLocalNetwork,
  GetVPNProfileContent,
  GetVPNProfiles,
  GetVPNProxyPorts,
  GetVPNRules,
  GetVPNSettings,
  GetVPNSubscriptionURL,
  GetVPNSubscriptions,
  ImportVPNBackup,
  ListVPNBackups,
  LookupVPNDNS,
  OpenVPNApp,
  OpenVPNBackupDir,
  OpenVPNDir,
  ParseVPNRuleLines,
  PickVPNBackupZip,
  PickVPNDirectory,
  PreviewVPNBackup,
  SaveVPNConfigFile,
  SaveVPNProfileContent,
  SaveVPNRules,
  SaveVPNSettings,
  SuggestVPNEnhanceEdit,
  SuggestVPNRuleChange,
  TestVPNNodeDelay,
  TestVPNRule,
  ValidateVPNSettings,
} from '../api.js';
import { diffText, diffWindow, DIFF_PAGE_SIZE } from '../lib/diff.js';
import { createKeyedLoader } from '../lib/ipc-guard.js';
import { vpnLiveState } from './vpn-live.js';

const advancedRuleFields = ['hosts', 'fakeIpFilter', 'dnsPolicy', 'tunExclude'];
const emptyVPNRuleAI = () => ({ text: '', instructionVersion: 0, busy: false, error: '', preview: null });
const ruleSections = { prepend: 'rules', append: 'rules', rules: 'rules', hosts: 'hosts', fakeip: 'fakeip', dns: 'dns', tun: 'tun' };

export function vpnState() {
  const reads = createKeyedLoader();
  let overviewVersion = 0;
  let profilesGeneration = 0;
  let ruleDiff;
  let forcedOverview;
  let ipGeneration = 0;
  let subscriptionsGeneration = 0;
  let backupPreviewGeneration = 0;
  let ruleTestGeneration = 0;

  return {
    ...vpnLiveState(reads),
    // VPN module
    vpnSubTab: 'overview',   // 'overview' | 'subs' | 'rules' | 'backup' | 'config'
    vpnProfiles: [],
    vpnCurrentProfile: null,
    vpnAppDir: '',
    vpnStatus: null,
    vpnCurrentIP: null,
    vpnBroadbandAddress: null,
    vpnBroadbandLoading: false,
    vpnLocalNetwork: null,
    vpnLocalNetworkLoading: false,
    vpnIPLoading: false,
    vpnIPCheckedAt: 0,
    vpnBroadbandCheckedAt: 0,
    vpnHealthReport: null,
    vpnHealthLoading: false,
    vpnSettings: null,
    vpnSettingsForm: { appDir: '', backupDir: '' },
    vpnPathValidation: null,
    vpnSettingsSaving: false,
    vpnDirectoryPicking: false,
    vpnConfigFile: 'verge.yaml',
    _vpnConfigReqId: 0,
    vpnConfigContent: '',
    vpnConfigSnapshot: '',
    vpnConfigLoading: false,
    vpnConfigLoaded: false,
    vpnConfigSaving: false,
    vpnConfigError: '',
    vpnBackups: [],
    vpnBackupsLoading: false,
    vpnBackupsError: '',
    vpnBackupDir: '',
    vpnBackupPreview: null,
    vpnBackupPreviewPath: '',
    vpnBackupPreviewLoading: false,
    vpnExternalZipPath: '',
    vpnBackupBusy: false,
    vpnRestoreBusy: false,
    vpnRestoreResult: null,
    vpnRestoreChecking: false,
    vpnStatusRefreshing: false,
    vpnDelayTesting: false,
    // 订阅 (subscriptions overview)
    vpnSubs: null,           // { subscriptions, global, files }
    vpnSubsLoading: false,
    vpnSubsError: '',
    // 自定义规则 (visual editor over the current subscription's rules/merge files)
    vpnRules: null,          // RulesState from GetVPNRules
    vpnRulesDraft: null,     // editable copy of vpnRules.draft
    vpnRulesSnapshot: '',    // JSON of the last loaded draft, for dirty tracking
    vpnRulesLoading: false,
    vpnRulesLoadSeq: 0,
    vpnRulesDraftVersion: 0,
    vpnRulesEditedDuringSave: false,
    vpnRulesSaving: false,
    vpnRulesError: '',
    vpnRulesIssues: [],      // [{section, index, message}] from SaveVPNRules
    vpnRulesSaveError: '',
    vpnRulesConflict: false,
    vpnRulesSaveWarnings: [],
    vpnRulesSaved: null,
    vpnRuleAddedHost: '',
    vpnRulesSection: 'rules', // rules | hosts | fakeip | dns | tun
    vpnRulesAdvancedOpen: false,
    vpnRuleTypeHelpOpen: false,
    vpnAppendOpen: false,
    vpnAI: emptyVPNRuleAI(),
    vpnEnhAI: null,          // AI edit of one enhancement file
    vpnBulk: { open: false, text: '', target: 'DIRECT', busy: false },
    vpnRuleTest: { input: '', busy: false, adding: false, stale: false, result: null, error: '', dns: null, dnsError: '' },
    vpnRuleTarget: 'DIRECT',
    vpnRuleSearch: '',
    vpnAdvancedRuleSearch: '',
    vpnRuleRoute: '',
    vpnRuleDiffOpen: false,
    vpnRuleDiffLimit: DIFF_PAGE_SIZE,
    vpnDiffPageSize: DIFF_PAGE_SIZE,
    vpnPresetTarget: '',

    get vpnDirMissing() {
      return !this.vpnStatus?.coreOnline &&
        !!this.vpnHealthReport?.checks?.some(check => check.id === 'app-dir' && check.status !== 'ok');
    },

    vpnSubscriptionAlert() {
      const s = this.vpnStatus;
      if (!s) return '';
      const low = s.total > 0 && (s.total - s.upload - s.download) / s.total < 0.1;
      const expiresSoon = s.expireAt > 0 && s.expireAt * 1000 - Date.now() <= 7 * 86_400_000;
      return [low && '订阅流量剩余不足 10%', expiresSoon && this.vpnExpireText(s.expireAt)].filter(Boolean).join(' · ');
    },

    vpnPillTitle() {
      const s = this.vpnStatus;
      return [
        this.vpnHealthPillText(),
        s && `系统代理 ${s.systemProxyEnabled ? '已开' : '未开'} · TUN ${s.tunEnabled ? '已开' : '未开'}`,
        this.vpnSubscriptionAlert(),
        this.vpnHealthReport?.coreHealth?.status !== 'ok' && this.vpnHealthReport?.coreHealth?.detail,
        '点击打开 VPN 体检',
      ].filter(Boolean).join(' · ');
    },

    // ── VPN ───────────────────────────────────────────────────────────────

    async refreshVPNStatus() {
      if (this.vpnStatusRefreshing) return false;
      this.refreshVPNAddresses(true);
      this.refreshVPNLocalNetwork();
      this.vpnStatusRefreshing = true;
      try {
        await this.forceVPNStatusSnapshot();
        await Promise.all([
          this.loadVPNStatus({ reportError: true }),
          this.loadVPNHealth(),
        ]);
        return true;
      } catch (e) {
        this.showError('刷新失败: ' + e);
        return false;
      } finally {
        this.vpnStatusRefreshing = false;
      }
    },

    clearVPNReads() {
      reads.clear();
      overviewVersion++;
      profilesGeneration++;
      subscriptionsGeneration++;
      this.vpnSubsLoading = false;
      this.vpnRulesLoadSeq++;
      this.vpnRulesLoading = false;
      this.vpnHealthLoading = false;
      this.vpnBackupsLoading = false;
      this._vpnConfigReqId++;
      this.vpnConfigLoading = this.vpnConfigLoaded = false;
      this.vpnConfigContent = this.vpnConfigSnapshot = this.vpnConfigError = '';
    },

    async loadVPNBackups() {
      if (this.rootDestroyed) return;
      reads.invalidate('backups');
      this.vpnBackupsLoading = true;
      this.vpnBackupsError = '';
      try {
        const backups = await reads.load('backups', async () => (await ListVPNBackups()) || []);
        if (backups === undefined) return;
        this.vpnBackups = backups;
        this.vpnBackupsLoading = false;
      } catch (e) {
        this.vpnBackupsError = String(e);
        this.vpnBackupsLoading = false;
        throw e;
      }
    },

    async refreshVPNOnFocus() {
      const active = () => !this.rootDestroyed && this.tab === 'vpn' && this.modules?.vpn !== false && !this.vpnWriting;
      const clean = () => !this.vpnDraftBusy && !this.vpnDraftLabels().length;
      if (!active() || (!clean() && !this.vpnRulesDraft?.profileUid)) return;
      const generation = ++profilesGeneration;
      if (clean()) await (forcedOverview || this.forceVPNStatusSnapshot());
      if (!active() || generation !== profilesGeneration) return;
      const profiles = async () => {
        const result = await GetVPNProfiles();
        if (!active() || generation !== profilesGeneration) return;
        const previousUid = this.vpnCurrentProfile?.uid ?? this.vpnRulesDraft?.profileUid;
        this.vpnProfiles = result || [];
        this.vpnCurrentProfile = this.vpnProfiles.find(p => p.isCurrent) || null;
        const uid = this.vpnCurrentProfile?.uid;
        const draftUid = this.vpnRulesDraft?.profileUid;
        if (!draftUid || uid === previousUid || uid === draftUid) return;
        const reload = clean();
        this.vpnRulesLoadSeq++;
        this.vpnRulesLoading = false;
        this.invalidateVPNRuleTest();
        this.vpnAI.preview = null;
        this.vpnRulesConflict = true;
        this.vpnRulesSaveError = '活跃订阅已变化。请重新读取最新规则。';
        if (reload) await this.loadVPNRules();
      };
      const requests = [profiles()];
      if (clean()) requests.push(this.loadVPNStatus(), this.loadVPNHealth(), this.loadVPNSubscriptions());
      await Promise.allSettled(requests);
    },

    forceVPNStatusSnapshot() {
      this.invalidateVPNOverviewReads();
      // The port read forces one fresh batch before Status and Health read it.
      const request = Promise.resolve().then(GetVPNProxyPorts)
        .catch(() => { /* Offline status still has local fallback data. */ })
        .finally(() => {
          if (forcedOverview !== request) return;
          this.invalidateVPNOverviewReads();
          forcedOverview = undefined;
        });
      forcedOverview = request;
      return request;
    },

    async loadVPNOverview({ force = false } = {}) {
      if (this.rootDestroyed) return;
      const version = ++overviewVersion;
      const profilesVersion = ++profilesGeneration;
      this.refreshVPNAddresses();
      this.refreshVPNLocalNetwork();
      try {
        this.vpnHealthLoading = true;
        if (force) await this.forceVPNStatusSnapshot();
        else if (forcedOverview) await forcedOverview;
        if (version !== overviewVersion) return;
        const [profilesRes, dirRes, settingsRes, reportRes] = await Promise.allSettled([
          GetVPNProfiles(),
          GetVPNAppDir(),
          GetVPNSettings(),
          this.loadVPNHealth(),
          this.loadVPNStatus(),
          this.loadVPNBackups(),
        ]);
        if (version !== overviewVersion) return;
        if (profilesRes.status === 'rejected' && reportRes.status === 'rejected') {
          throw profilesRes.reason;
        }
        const profiles = profilesRes.status === 'fulfilled' ? profilesRes.value : [];
        const settings = settingsRes.status === 'fulfilled' ? settingsRes.value : null;
        if (profilesVersion === profilesGeneration) {
          this.vpnProfiles = profiles || [];
          this.vpnCurrentProfile = this.vpnProfiles.find(p => p.isCurrent) || null;
        }
        this.vpnAppDir = dirRes.status === 'fulfilled' ? (dirRes.value || '') : '';
        const settingsDirty = this.vpnSettingsDirty;
        this.vpnSettings = settings || this.vpnSettings;
        if (settings) {
          if (!settingsDirty || this.vpnSettingsSaving) {
            this.vpnSettingsForm = { appDir: settings.appDir, backupDir: settings.backupDir };
          }
          this.vpnBackupDir = settings.backupDir;
        }
      } catch (e) {
        if (version === overviewVersion) this.showError('加载失败: ' + e);
      } finally {
        if (version === overviewVersion) this.vpnHealthLoading = false;
      }
    },

    async restoreVPNAutoDetection() {
      if (this.vpnSettingsSaving || this.vpnDirectoryPicking || this.vpnHealthLoading) return;
      if (!(await this.askConfirm('清空自定义 Clash Verge 数据目录并恢复自动检测？备份目录保持原设置，未保存的目录修改将丢弃。',
        { title: '恢复自动检测', confirmText: '恢复自动检测' }))) return;
      await this.saveVPNSettings({ appDir: '', backupDir: this.vpnSettings.backupDir }, { resetAppDir: true });
    },

    async saveVPNSettings({ appDir, backupDir } = this.vpnSettingsForm, { resetAppDir = false } = {}) {
      if (this.vpnSettingsSaving) return;
      this.vpnSettingsSaving = true;
      this.vpnPathValidation = null;
      try {
        const settings = this.vpnSettings;
        if (settings && !(settings.backupIsSet ?? settings.backupDirIsSet) && backupDir === settings.backupDir) backupDir = '';
        // ValidatePaths resolves an empty path to the old (possibly broken) override.
        const validation = resetAppDir ? null : await ValidateVPNSettings(appDir, backupDir);
        this.vpnPathValidation = validation;
        if (validation && validation.errors && validation.errors.length) {
          this.showError('目录设置未保存: ' + validation.errors.join('；'));
          return;
        }
        await SaveVPNSettings(appDir, backupDir);
        this.clearVPNReads();
        this.refreshVPNAddresses(true);
        await this.loadVPNOverview({ force: true });
        this.showSuccess('目录设置已保存');

      } catch (e) {
        this.showError('保存失败: ' + e);
      } finally {
        this.vpnSettingsSaving = false;
      }
    },

    async pickVPNDirectoryAndApply() {
      if (this.vpnDirectoryPicking || this.vpnSettingsSaving || this.vpnHealthLoading) return;
      this.vpnDirectoryPicking = true;
      try {
        const appDir = await PickVPNDirectory();
        if (!appDir) return;
        const settings = this.vpnSettings || await GetVPNSettings();
        // Keep an unsaved directory draft behind the usual discard prompt.
        if (!(await this.vpnCanLeave(null))) return;
        const customBackup = settings.backupIsSet ?? settings.backupDirIsSet;
        await this.saveVPNSettings({ appDir, backupDir: customBackup ? settings.backupDir : '' });
      } catch (e) { this.showError('选择 Clash Verge 目录失败: ' + e); }
      finally { this.vpnDirectoryPicking = false; }
    },

    async vpnHideUnconfigured() {
      if (!this.vpnDirMissing || !this.moduleOn('vpn') || this.moduleSwitchLocked('vpn') ||
          !(await this.vpnCanLeave(null))) return;
      if (this.moduleOn('vpn')) await this.toggleModule('vpn');
    },

    async vpnRedetectDirectory() {
      if (this.vpnHealthLoading) return;
      await this.loadVPNOverview({ force: true });
    },

    async pickVPNPath(field) {
      try {
        const path = field === 'zip' ? await PickVPNBackupZip() : await PickVPNDirectory();
        if (!path) return;
        if (field === 'zip') this.vpnExternalZipPath = path;
        else this.vpnSettingsForm[field] = path;
      } catch (e) {
        this.showError('选择位置失败: ' + e);
      }
    },

    async openVPNDir() {
      try { await OpenVPNDir(); } catch (e) { this.showError('打开失败: ' + e); }
    },

    async openVPNBackupDir() {
      try { await OpenVPNBackupDir(); } catch (e) { this.showError('打开失败: ' + e); }
    },

    vpnFormatBytes(bytes) {
      if (!bytes) return '—';
      const gb = bytes / 1024 / 1024 / 1024;
      return gb >= 1 ? gb.toFixed(2) + ' GB' : (bytes / 1024 / 1024).toFixed(0) + ' MB';
    },

    refreshVPNAddresses(force = false) {
      this.refreshVPNCurrentIP(force);
      this.refreshVPNBroadbandAddress(force);
    },

    async refreshVPNCurrentIP(force = false) {
      if (this.rootDestroyed || (!force && (this.vpnIPLoading || Date.now() - this.vpnIPCheckedAt < 60_000))) return;
      const generation = ++ipGeneration;
      this.vpnIPLoading = true;
      try {
        const result = await GetVPNCurrentIP();
        if (generation === ipGeneration && !this.rootDestroyed) this.vpnCurrentIP = result;
      } catch (e) {
        if (generation === ipGeneration && !this.rootDestroyed) this.vpnCurrentIP = { error: String(e) };
      } finally {
        if (generation === ipGeneration && !this.rootDestroyed) {
          this.vpnIPCheckedAt = Date.now();
          this.vpnIPLoading = false;
        }
      }
    },

    async refreshVPNBroadbandAddress(force = false) {
      if (this.vpnBroadbandLoading || (!force && Date.now() - this.vpnBroadbandCheckedAt < 60_000)) return;
      this.vpnBroadbandLoading = true;
      try {
        this.vpnBroadbandAddress = await GetVPNBroadbandAddress();
      } catch (_) {
        this.vpnBroadbandAddress = { error: '宽带检测暂不可用' };
      } finally {
        this.vpnBroadbandCheckedAt = Date.now();
        this.vpnBroadbandLoading = false;
      }
    },

    async refreshVPNLocalNetwork() {
      if (this.vpnLocalNetworkLoading) return;
      this.vpnLocalNetworkLoading = true;
      try {
        this.vpnLocalNetwork = await GetVPNLocalNetwork();
      } catch (_) {
        this.vpnLocalNetwork = { error: '无法读取本机网络' };
      } finally {
        this.vpnLocalNetworkLoading = false;
      }
    },

    get vpnNetworkRows() {
      const network = this.vpnLocalNetwork;
      if (!network || network.error) return [];
      const labels = { lan: '局域网地址', vm: '虚拟机网络', clash: 'Clash 虚拟网卡', vpn: 'VPN 虚拟地址', other: '其他接口' };
      const order = ['lan', 'vm', 'clash', 'vpn', 'other'];
      const rows = (network.addresses || []).map(item => ({
        ...item,
        key: item.interface + '/' + item.ip,
        label: labels[item.kind] || labels.other,
        primary: item.interface === network.defaultInterface,
        detail: item.interface + (item.kind === 'clash' ? ' · TUN 模式' : ''),
      })).sort((a, b) => order.indexOf(a.kind) - order.indexOf(b.kind) || Number(b.primary) - Number(a.primary));
      if (network.gateway || rows.length) {
        rows.splice(rows[0]?.kind === 'lan' ? 1 : 0, 0, {
          key: 'gateway',
          label: '默认网关',
          ip: network.gateway || '—',
          detail: network.gateway ? network.defaultInterface : '未读取到 IPv4 网关',
        });
      }
      return rows;
    },

    vpnConfigDirty() {
      return this.vpnConfigContent !== this.vpnConfigSnapshot;
    },

    vpnPageTitles: {
      overview: '体检', subs: '订阅', rules: '自定义规则', nodes: '策略组与节点',
      connections: '实时连接', backup: '备份恢复', config: '高级配置',
    },

    get vpnSettingsDirty() {
      return !!this.vpnSettings && ['appDir', 'backupDir']
        .some(key => this.vpnSettingsForm[key] !== this.vpnSettings[key]);
    },

    get vpnEnhanceDirty() {
      return !!(this.vpnEnhAI?.text.trim() || this.vpnEnhAI?.preview);
    },

    get vpnWriting() {
      return !!(this.vpnConfigSaving || this.vpnRulesSaving || this.vpnSettingsSaving || this.vpnEnhAI?.operation === 'apply' ||
        this.vpnBackupBusy || this.vpnRestoreBusy || this.vpnModeChanging || this.vpnNodes.changing ||
        this.vpnConnections.acting || this.vpnConnections.flushing);
    },

    get vpnDraftBusy() {
      return !!(this.vpnEnhAI?.operation === 'generate' || this.vpnAI.busy || this.vpnBulk.busy || this.vpnRuleTest.adding);
    },

    vpnDraftLabels() {
      return [
        [this.vpnConfigDirty(), '高级配置'],
        [this.vpnRulesDirty() || !!(this.vpnAI.text.trim() || this.vpnAI.preview), '自定义规则'],
        [this.vpnBulk.text.trim(), '批量粘贴草稿'],
        [this.vpnSettingsDirty, '目录设置'],
        [this.vpnEnhanceDirty, '订阅增强草稿'],
      ].filter(([dirty]) => dirty).map(([, label]) => label);
    },

    async vpnCanLeave(destination) {
      if (destination === this.vpnSubTab) return true;
      if (this.vpnWriting) {
        this.showError('正在保存中，请稍候');
        return false;
      }
      if (this.vpnDraftBusy) return false;
      const labels = this.vpnDraftLabels();
      if (labels.length && !(await this.confirmDiscard(labels.join('、')))) return false;
      this.discardVPNDrafts();
      return true;
    },

    discardVPNDrafts() {
      this.vpnConfigContent = this.vpnConfigSnapshot;
      if (this.vpnRulesDirty()) {
        this.vpnRulesDraft = JSON.parse(this.vpnRulesSnapshot);
        this.vpnRulesEdited();
      }
      this.vpnRulesIssues = [];
      this.vpnRuleDiffOpen = false;
      this.vpnAI = emptyVPNRuleAI();
      this.vpnBulk = { open: false, text: '', target: 'DIRECT', busy: false };
      this.vpnRuleAddedHost = '';
      this.vpnEnhAI = null;
      if (this.vpnSettingsDirty) {
        const { appDir, backupDir } = this.vpnSettings;
        this.vpnSettingsForm = { appDir, backupDir };
        this.vpnPathValidation = null;
      }
    },

    async discardVPNConfig() {
      if (!this.vpnConfigDirty()) return true;
      if (!(await this.askConfirm('放弃原始配置中未保存的修改？', { title: '放弃修改', confirmText: '放弃' }))) return false;
      this.vpnConfigContent = this.vpnConfigSnapshot;
      return true;
    },

    async changeVPNConfig(event) {
      const file = event.target.value;
      event.target.value = this.vpnConfigFile;
      if (file === this.vpnConfigFile || this.vpnConfigSaving || this.vpnConfigLoading) return;
      if (!(await this.discardVPNConfig())) return;
      this.vpnConfigFile = file;
      await this.loadVPNConfig();
    },

    async loadVPNConfig() {
      if (this.vpnConfigSaving) return;
      const reqId = ++this._vpnConfigReqId;
      const file = this.vpnConfigFile;
      const isCurrent = () => reqId === this._vpnConfigReqId && file === this.vpnConfigFile;
      this.vpnConfigLoading = true;
      this.vpnConfigLoaded = false;
      this.vpnConfigContent = '';
      this.vpnConfigSnapshot = '';
      this.vpnConfigError = '';
      try {
        const content = file.startsWith('profile:')
          ? await GetVPNProfileContent(file.slice(8))
          : (await GetVPNConfigFile(file)).content;
        if (isCurrent()) {
          if (typeof content !== 'string') throw new Error('未读到配置文件内容');
          this.vpnConfigContent = this.vpnConfigSnapshot = content;
          this.vpnConfigLoaded = true;
        }
      } catch (e) {
        if (isCurrent()) this.vpnConfigError = String(e);
      } finally {
        if (isCurrent()) this.vpnConfigLoading = false;
      }
    },

    async saveVPNConfig() {
      if (!this.vpnConfigLoaded || this.vpnConfigSaving || this.vpnConfigLoading ||
          this.vpnSettingsSaving || this.vpnRestoreBusy || !this.vpnConfigDirty()) return;
      this.vpnConfigSaving = true;
      this.vpnConfigError = '';
      try {
        const f = this.vpnConfigFile;
        const content = this.vpnConfigContent;
        if (f.startsWith('profile:')) await SaveVPNProfileContent(f.slice(8), content);
        else await SaveVPNConfigFile(f, content);
        this.invalidateVPNOverviewReads();
        this.vpnConfigSnapshot = content;
        this.showSuccess('已保存 ' + f.replace(/^profile:/, ''));

      } catch (e) {
        this.vpnConfigError = String(e);
      } finally {
        this.vpnConfigSaving = false;
      }
    },

    async exportVPNBackup() {
      if (this.vpnBackupBusy || this.vpnRestoreBusy) return;
      this.vpnBackupBusy = true;
      try {
        let r;
        try {
          r = await ExportVPNBackup();
        } catch (e) {
          this.showError('备份失败: ' + e);
          return;
        }
        this.invalidateVPNOverviewReads();
        this.showSuccess(`备份成功: ${r.path} (${r.numFiles} 个文件)`);
        const [backups, health] = await Promise.allSettled([this.loadVPNBackups(), this.loadVPNHealth()]);
        if (backups.status === 'rejected') this.showError('刷新 VPN 备份列表失败: ' + backups.reason);
        if (health.status === 'rejected') this.showError('刷新 VPN 体检失败: ' + health.reason);
      } finally {
        this.vpnBackupBusy = false;
      }
    },

    async inspectVPNBackup(zipPath) {
      if (this.vpnRestoreBusy || !zipPath) return;
      try {
        if (await this.readVPNBackupPreview(zipPath)) {
          globalThis.document?.getElementById('vpn-backup-preview')?.scrollIntoView({ block: 'nearest' });
        }
      } catch (e) {
        this.showError('备份预览失败: ' + e);
      }
    },

    async readVPNBackupPreview(zipPath) {
      const generation = ++backupPreviewGeneration;
      this.vpnBackupPreview = null;
      this.vpnBackupPreviewPath = zipPath;
      this.vpnBackupPreviewLoading = true;
      try {
        const preview = await PreviewVPNBackup(zipPath);
        if (generation !== backupPreviewGeneration || this.rootDestroyed) return;
        this.vpnBackupPreview = preview;
        return preview;
      } catch (e) {
        if (generation === backupPreviewGeneration && !this.rootDestroyed) throw e;
      } finally {
        if (generation === backupPreviewGeneration) this.vpnBackupPreviewLoading = false;
      }
    },

    async previewAndImportVPNBackup(zipPath) {
      if (this.vpnRestoreBusy || this.vpnBackupBusy) return;
      const target = (zipPath || '').trim();
      if (!target) {
        this.showError('请输入备份 zip 路径');
        return;
      }
      this.vpnRestoreBusy = true;
      try {
        const preview = await this.readVPNBackupPreview(target);
        if (!preview) return;
        const keyFiles = preview.keyFiles && preview.keyFiles.length ? preview.keyFiles.join(', ') : '未发现关键配置文件';
        const warnings = preview.warnings && preview.warnings.length ? '\n\n提醒：\n' + preview.warnings.join('\n') : '';
        if (!preview.valid) {
          this.showError('备份预览失败: 这不像 Clash Verge Rev 配置备份');
          return;
        }
        if (!(await this.askConfirm(`确认恢复这个备份？\n${target}\n\n包含 ${preview.numFiles} 个文件\n关键文件：${keyFiles}\n\n恢复前 Hatch 会自动创建当前配置备份。建议先关闭 Clash Verge Rev。${warnings}`, { title: '恢复 VPN 备份', confirmText: '恢复' }))) return;
        await this.importVPNBackup(target);
      } catch (e) {
        this.showError('备份预览失败: ' + e);
      } finally {
        this.vpnRestoreBusy = false;
      }
    },

    async importVPNBackup(zipPath) {
      try {
        const msg = await ImportVPNBackup(zipPath);
        this.vpnRestoreResult = { file: this.vpnBackupBasename(zipPath), message: msg, checkedAt: 0, summary: '' };
        this.clearVPNReads();
        this.vpnSubs = null;
        this.showSuccess('配置已恢复到磁盘，请在 Clash Verge 重载');
        await this.loadVPNOverview();
      } catch (e) {
        this.showError('恢复失败: ' + e);
        try { await this.loadVPNBackups(); } catch (_) { /* retain list */ }
      }
    },

    async verifyVPNRestore() {
      const restored = this.vpnRestoreResult;
      if (!restored || this.vpnRestoreChecking || this.vpnRestoreBusy) return;
      this.vpnRestoreChecking = true;
      try {
        if (!(await this.refreshVPNStatus()) || restored !== this.vpnRestoreResult) return;
        restored.checkedAt = Date.now();
        restored.summary = this.vpnHealthReport?.summary || '';
      } finally {
        this.vpnRestoreChecking = false;
      }
    },

    vpnBackupBasename(path) {
      return path.split('/').pop();
    },

    async deleteVPNBackup(zipPath) {
      if (this.vpnBackupBusy || this.vpnRestoreBusy) return;
      this.vpnBackupBusy = true;
      try {
        if (!(await this.askConfirm(`确认删除备份？\n${this.vpnBackupBasename(zipPath)}\n\n此操作不可撤销。`))) return;
        await DeleteVPNBackup(zipPath);
        if (zipPath === this.vpnBackupPreviewPath) {
          backupPreviewGeneration++;
          this.vpnBackupPreview = null;
          this.vpnBackupPreviewLoading = false;
        }
        this.invalidateVPNOverviewReads();
        this.showSuccess('已删除备份');
        await this.loadVPNBackups().catch(e => this.showError('刷新 VPN 备份列表失败: ' + e));
      } catch (e) {
        this.showError('删除失败: ' + e);
      } finally {
        this.vpnBackupBusy = false;
      }
    },

    vpnProfileTypeBadge(type) {
      const map = { remote: '订阅', merge: '合并', script: '脚本', rules: '规则', proxies: '节点', groups: '分组' };
      return map[type] || type;
    },

    vpnFormatTs(ts) {
      if (!ts) return '—';
      return new Date(ts * 1000).toLocaleString('zh-CN', { dateStyle: 'short', timeStyle: 'short' });
    },

    vpnHealthClass(status) {
      return {
        ok: 'vpn-health-ok',
        warn: 'vpn-health-warn',
        error: 'vpn-health-error',
      }[status] || 'vpn-health-warn';
    },

    vpnHealthLabel(status) {
      return {
        ok: '正常',
        warn: '需检查',
        error: '需处理',
      }[status] || '未知';
    },

    vpnHealthPillText() {
      return this.vpnConnState().text;
    },

    async vpnHealthGo(action) {
      if (!action?.tab || !(await this.vpnGo(action.tab))) return;
      if (action.anchor) this.$nextTick(() => {
        document.getElementById(action.anchor)?.scrollIntoView({ block: 'start' });
      });
    },

    // ── VPN hero dashboard ──────────────────────────────────────────────────
    vpnCoreOnline() {
      const health = this.vpnHealthReport?.coreHealth;
      if (!health?.status) return !!this.vpnStatus?.coreOnline;
      if (health.status !== 'warn') return health.status === 'ok';
      const core = this.vpnHealthReport.checks?.find(check => check.id === 'core');
      return core ? core.status === 'ok' : !!(this.vpnStatus?.coreOnline && health.detail?.startsWith('/proxies '));
    },

    get vpnGlobalExitUnknown() {
      const s = this.vpnStatus;
      return s?.mode === 'global' && (s.currentGroup !== 'GLOBAL' || !s.currentNode);
    },

    vpnConnState() {
      const s = this.vpnStatus;
      if (!s && !this.vpnHealthReport?.coreHealth?.status) return { text: 'VPN 状态读取中…', on: false, cls: '' };
      if (!this.vpnCoreOnline()) return { text: 'VPN 离线', on: false, cls: 'is-off' };
      if (!s) return { text: 'VPN 状态读取中…', on: false, cls: '' };
      if (s.tunEnabled || s.systemProxyEnabled) {
        return { text: s.mode === 'direct' ? 'VPN 直连中' : 'VPN 已接管', on: true, cls: 'is-on' };
      }
      return { text: 'VPN 未接管', on: false, cls: 'is-warn' };
    },

    vpnModeLabel(mode) {
      return { rule: '智能分流', global: '全局代理', direct: '全部直连' }[mode] || mode || '';
    },

    vpnModeDescription() {
      return {
        rule: '按规则决定怎么走，通常是国内直连、海外走代理。',
        global: '接管的流量统一交给全局出口节点。',
        direct: '接管的流量直接上网，系统代理和 TUN 开关保持原样。',
      }[this.vpnStatus?.mode] || '模式在 Clash Verge 内核在线时可切换。';
    },

    vpnClock(time) {
      return new Date(time).toLocaleTimeString('zh-CN', { hour12: false });
    },

    vpnTunBypassText() {
      const n = ((this.vpnStatus && this.vpnStatus.tunExcludedCidrs) || []).length;
      return n ? `${n} 个网段绕过 VPN` : '没有绕过的网段';
    },

    vpnFlag(code) {
      if (!/^[A-Za-z]{2}$/.test(code || '')) return '🌐';
      return String.fromCodePoint(...code.toUpperCase().split('').map(c => 0x1F1E6 + c.charCodeAt(0) - 65));
    },

    vpnIPPlace(ip) {
      let country = ip.country || '';
      try {
        if (/^[A-Za-z]{2}$/.test(country)) country = new Intl.DisplayNames(['zh-CN'], { type: 'region' }).of(country.toUpperCase());
      } catch (_) { /* keep the code */ }
      return [country, ip.city].filter(Boolean).join(' · ') || '未知位置';
    },

    vpnIPOrg(org) {
      return (org || '').replace(/^AS\d+\s+/, '');
    },

    vpnDelayText(ms) {
      if (ms > 0) return ms + ' ms';
      if (ms < 0) return '超时';
      return '未测速';
    },

    vpnDelayClass(ms) {
      if (!ms) return '';
      if (ms < 0) return 'is-bad';
      return ms < 200 ? 'is-good' : ms < 500 ? 'is-mid' : 'is-bad';
    },

    async testVPNNodeDelay() {
      const s = this.vpnStatus;
      if (!s || !s.currentGroup || this.vpnGlobalExitUnknown || this.vpnDelayTesting || this.vpnModeChanging) return;
      const { currentGroup, currentNode } = s;
      this.vpnDelayTesting = true;
      try {
        const ms = await TestVPNNodeDelay(currentGroup);
        const current = this.vpnStatus;
        if (this.rootDestroyed || this.vpnModeChanging || current?.currentGroup !== currentGroup || current.currentNode !== currentNode) return;
        current.nodeDelay = ms;
        const group = current.proxyGroups?.find(group => group.name === currentGroup);
        if (group) group.delay = ms;
      } catch (e) {
        this.showError('测速失败：' + e);
      } finally {
        this.vpnDelayTesting = false;
      }
    },

    // ── VPN navigation ──────────────────────────────────────────────────────
    async vpnGo(tab, { entering = false, refresh = false, checked = false } = {}) {
      if (!checked && !(await this.canLeaveCurrentView({ targetTab: 'vpn', targetSub: tab }))) return false;
      if (tab !== 'connections') this.stopVPNConnectionPolling();
      const changed = tab !== this.vpnSubTab;
      if (changed) this.scrollPageTop();
      this.vpnSubTab = tab;
      if (entering || tab === 'overview' || tab === 'backup') this.loadVPNOverview();
      if (tab === 'subs') this.loadVPNSubscriptions();
      else if (tab === 'rules') await this.loadVPNRules();
      else if (tab === 'config' && (entering || refresh || changed)) {
        if (!this.vpnSubs) this.loadVPNSubscriptions();
        if (!this.vpnConfigDirty() && !this.vpnConfigSaving && !this.vpnConfigLoading) this.loadVPNConfig();
      } else if (tab === 'nodes') this.loadVPNNodes();
      else if (tab === 'connections') this.pollVPNConnections();
      return true;
    },

    // ── 订阅 ────────────────────────────────────────────────────────────────
    async loadVPNSubscriptions() {
      if (this.rootDestroyed) return;
      const generation = ++subscriptionsGeneration;
      this.vpnSubsLoading = true;
      this.vpnSubsError = '';
      try {
        const subs = await GetVPNSubscriptions();
        if (generation === subscriptionsGeneration && !this.rootDestroyed) this.vpnSubs = subs;
      } catch (e) {
        if (generation === subscriptionsGeneration && !this.rootDestroyed) this.vpnSubsError = String(e);
      } finally {
        if (generation === subscriptionsGeneration && !this.rootDestroyed) this.vpnSubsLoading = false;
      }
    },

    async copyVPNSubURL(s) {
      try {
        const url = await GetVPNSubscriptionURL(s.uid);
        await this.copyToClipboard(url, '订阅链接');
      } catch (e) {
        this.showError('复制失败: ' + e);
      }
    },

    async openVPNApp() {
      try { await OpenVPNApp(); } catch (e) { this.showError('打开 Clash Verge 失败: ' + e); }
    },

    async openVPNRawFile(file) {
      if (!(await this.vpnCanLeave('config'))) return;
      if (!this.vpnSubs) await this.loadVPNSubscriptions();
      this.vpnConfigFile = 'profile:' + file;
      this.vpnSubTab = 'config';
      await this.loadVPNConfig();
    },

    vpnConfigRemoteFile() {
      const f = this.vpnConfigFile;
      if (!f.startsWith('profile:') || !this.vpnSubs) return null;
      return (this.vpnSubs.files || []).find(x => x.file === f.slice(8) && x.remote) || null;
    },

    vpnExpireText(expire) {
      if (!expire) return '长期有效';
      const days = Math.floor((expire * 1000 - Date.now()) / 86400000);
      const date = new Date(expire * 1000).toLocaleDateString('zh-CN');
      if (days < 0) return `已于 ${date} 到期`;
      return `${date} 到期 · 剩 ${days} 天`;
    },

    vpnExpireClass(expire) {
      if (!expire) return '';
      const days = (expire * 1000 - Date.now()) / 86400000;
      return days < 0 ? 'vpn-text-error' : days < 15 ? 'vpn-text-warn' : '';
    },

    vpnRelTime(ts) {
      if (!ts) return '—';
      const diff = Date.now() / 1000 - ts;
      if (diff < 60) return '刚刚';
      if (diff < 3600) return Math.floor(diff / 60) + ' 分钟前';
      if (diff < 86400) return Math.floor(diff / 3600) + ' 小时前';
      if (diff < 86400 * 30) return Math.floor(diff / 86400) + ' 天前';
      return this.vpnFormatTs(ts);
    },

    vpnIntervalText(min) {
      if (!min) return '';
      if (min === 1440) return '天';
      if (min % 1440 === 0) return ` ${min / 1440} 天`;
      if (min % 60 === 0) return ` ${min / 60} 小时`;
      return ` ${min} 分钟`;
    },

    vpnGroupTypeLabel(type) {
      return { select: '手动选择', 'url-test': '自动测速', fallback: '故障转移', 'load-balance': '负载均衡', relay: '链式代理' }[type] || type || '分组';
    },

    vpnEnhanceLabel(e) {
      return { rules: '分流规则', merge: 'Hosts / DNS 覆写', script: '脚本', proxies: '额外节点', groups: '额外策略组' }[e.kind] || e.label;
    },

    // ── 自定义规则 ──────────────────────────────────────────────────────────
    vpnRulesEdited() {
      this.vpnRulesDraftVersion++;
      this.vpnRulesEditedDuringSave = false;
      this.vpnAI.preview = null;
      this.vpnRulesSaved = null;
      this.invalidateVPNRuleTest();
    },

    vpnRulesDirty() {
      return !!this.vpnRulesDraft && (this.vpnRulesEditedDuringSave || JSON.stringify(this.vpnRulesDraft) !== this.vpnRulesSnapshot);
    },

    async loadVPNRules(force = false) {
      if (this.vpnRulesSaving) return;
      if (this.vpnRulesDirty() || this.vpnAI.preview || this.vpnBulk.text.trim()) {
        if (!force) return;
        if (!(await this.askConfirm('放弃尚未保存的规则修改，重新读取？', { title: '重新读取', confirmText: '放弃修改' }))) return;
      }
      await this.fetchVPNRules();
    },

    async fetchVPNRules({ afterSave = false, committedVersion } = {}) {
      if (this.vpnRulesSaving && !afterSave) return;
      this.invalidateVPNRuleTest();
      const seq = ++this.vpnRulesLoadSeq;
      const version = this.vpnRulesDraftVersion;
      const snapshot = JSON.stringify(this.vpnRulesDraft);
      // An explicit reload locks editing. The post-save read is only for server normalization.
      this.vpnRulesLoading = !afterSave;
      this.vpnRulesError = '';
      try {
        const state = await GetVPNRules();
        if (seq !== this.vpnRulesLoadSeq) return;
        if (version !== this.vpnRulesDraftVersion || snapshot !== JSON.stringify(this.vpnRulesDraft)) {
          if (afterSave) this.vpnRulesEditedDuringSave = true;
          return;
        }
        if (committedVersion && (state.sourceVersion ?? state.draft?.sourceVersion) !== committedVersion) {
          this.vpnRulesError = '规则已保存，重新读取时发现规则来源已变化。';
          return;
        }
        this.vpnRules = state;
        this.vpnRulesEdited();
        const draft = JSON.parse(JSON.stringify(state.draft || {}));
        this.vpnRulesDraft = this.vpnDraftShape({
          ...draft, profileUid: state.profileUid ?? draft.profileUid, sourceVersion: state.sourceVersion ?? draft.sourceVersion,
        });
        this.vpnRulesSnapshot = JSON.stringify(this.vpnRulesDraft);
        this.vpnRulesIssues = [];
        this.vpnRulesConflict = false;
        this.vpnRulesSaveError = '';
        if (!afterSave) this.vpnRulesSaveWarnings = [];
        this.vpnRuleDiffOpen = false;
        this.vpnAppendOpen = this.vpnRulesDraft.append.length > 0;
        if (!afterSave) this.vpnBulk = { open: false, text: '', target: 'DIRECT', busy: false };
        this.vpnRuleAddedHost = '';
      } catch (e) {
        if (seq === this.vpnRulesLoadSeq) this.vpnRulesError = (afterSave ? '规则已保存，重新读取失败：' : '') + String(e);
      } finally {
        if (seq === this.vpnRulesLoadSeq) this.vpnRulesLoading = false;
      }
    },

    async discardVPNRules() {
      if (!(await this.askConfirm('放弃所有未保存的修改？', { title: '放弃修改', confirmText: '放弃' }))) return;
      await this.fetchVPNRules();
    },

    async saveVPNRules() {
      if (!this.vpnRulesDraft || this.vpnRulesSaving || this.vpnRulesLoading || this.vpnRulesConflict || this.vpnBulk.busy) return;
      const submittedVersion = this.vpnRulesDraftVersion;
      const snapshot = JSON.stringify(this.vpnRulesDraft);
      const draft = JSON.parse(snapshot);
      const host = this.vpnRuleAddedHost && draft.prepend.some(row => this.vpnRuleProbeInput(row) === this.vpnRuleAddedHost)
        ? this.vpnRuleAddedHost : '';
      this.invalidateVPNRuleTest();
      this.vpnRulesSaved = null;
      this.vpnRulesSaveError = '';
      this.vpnRulesSaveWarnings = [];
      this.vpnRulesSaving = true;
      try {
        const res = await SaveVPNRules(draft);
        this.vpnRulesSaveWarnings = res.warnings || [];
        const changed = submittedVersion !== this.vpnRulesDraftVersion || snapshot !== JSON.stringify(this.vpnRulesDraft);
        if (changed && res.issues?.length) {
          this.showError(res.message || '提交的规则未通过校验，请检查当前草稿后重试');
          return;
        }
        this.vpnRulesIssues = res.issues || [];
        if (this.vpnRulesIssues.length) {
          const first = this.vpnRulesIssues[0].section;
          this.selectVPNRuleSection(first);
          if (first === 'append') this.vpnAppendOpen = true;
          this.showError(res.message || '有内容需要修改');
          return;
        }
        if (res.saved === false) {
          this.reportVPNRulesSaveError(res.message || '规则未保存');
          return;
        }
        this.invalidateVPNOverviewReads();
        const savedDraft = res.sourceVersion ? { ...draft, sourceVersion: res.sourceVersion } : draft;
        if (res.sourceVersion) {
          this.vpnRulesDraft.sourceVersion = res.sourceVersion;
          if (this.vpnRules) this.vpnRules.sourceVersion = res.sourceVersion;
        }
        this.vpnRulesSnapshot = JSON.stringify(savedDraft);
        if (this.vpnRules) this.vpnRules.draft = savedDraft;
        this.vpnRulesEditedDuringSave = changed;
        if (!changed) {
          this.vpnRuleDiffOpen = false;
          await this.fetchVPNRules({ afterSave: true, committedVersion: res.sourceVersion });
        }
        const message = (res.message || '已保存') + (this.vpnRulesDirty() ? '，仍有新的编辑未保存' : '');
        this.vpnRulesSaved = { message, host };
        this.showSuccess(message);
      } catch (e) {
        this.reportVPNRulesSaveError(e);
      } finally {
        this.vpnRulesSaving = false;
      }
    },

    reportVPNRulesSaveError(error) {
      this.vpnRulesSaveError = '保存失败：' + error;
      this.vpnRulesConflict = /订阅已切换|已在外部被修改/.test(String(error));
      this.showError(this.vpnRulesSaveError);
    },

    async verifyVPNRuleConnection(host) {
      if (!host || !(await this.vpnGo('connections'))) return;
      this.setVPNConnectionRoute('');
      this.setVPNConnectionSearch(host, { immediate: true });
    },

    selectVPNRuleSection(section) {
      this.vpnRulesSection = ruleSections[section] || 'rules';
      if (this.vpnRulesSection !== 'rules') this.vpnRulesAdvancedOpen = true;
    },

    async editVPNTunExclusions() {
      if (!(await this.vpnGo('rules'))) return;
      this.selectVPNRuleSection('tun');
      this.$nextTick(() => document.getElementById('vpn-rules-advanced')?.scrollIntoView({ block: 'start' }));
    },

    vpnAdvancedRulesDirty() {
      if (!this.vpnRulesDraft || !this.vpnRulesSnapshot) return false;
      const saved = JSON.parse(this.vpnRulesSnapshot);
      return advancedRuleFields.some(key => JSON.stringify(this.vpnRulesDraft[key]) !== JSON.stringify(saved[key]));
    },

    vpnIssue(section, index) {
      const hit = this.vpnRulesIssues.find(x => x.section === section && x.index === index);
      return hit ? hit.message : '';
    },

    vpnAdvancedRuleSections() {
      const d = this.vpnRulesDraft || {};
      const issues = (secs) => this.vpnRulesIssues.some(x => secs.includes(x.section));
      return [
        { id: 'hosts', title: 'Hosts', desc: '域名固定解析到指定 IP', count: (d.hosts || []).length, issues: issues(['hosts']) },
        { id: 'fakeip', title: 'Fake-IP 过滤', desc: '内网 / 通话 / 游戏用真实 IP', count: (d.fakeIpFilter || []).length, issues: issues(['fakeip']) },
        { id: 'dns', title: 'DNS 分流', desc: '指定域名用指定 DNS', count: (d.dnsPolicy || []).length, issues: issues(['dns']) },
        { id: 'tun', title: 'TUN 绕过', desc: '这些网段完全不走 VPN', count: (d.tunExclude || []).length, issues: issues(['tun']) },
      ];
    },

    vpnRuleTypeInfo(type) {
      return ((this.vpnRules && this.vpnRules.ruleTypes) || []).find(t => t.type === type) || null;
    },

    vpnRuleTypeOptions(current) {
      const types = (this.vpnRules && this.vpnRules.ruleTypes) || [];
      const basic = types.filter(t => !t.advanced || t.type === current);
      return { basic, advanced: types.filter(t => t.advanced && t.type !== current) };
    },

    vpnRuleToString(r) {
      if (r.raw && r.raw.trim()) return r.raw.trim();
      const info = this.vpnRuleTypeInfo(r.type);
      let s = `${r.type},${(r.value || '').trim()},${(r.target || '').trim()}`;
      if (info && info.noResolve && r.noResolve) s += ',no-resolve';
      return s;
    },

    vpnSetRuleType(r, type) {
      this.vpnRulesEdited();
      if (type === '__raw') {
        r.raw = this.vpnRuleToString(r);
        return;
      }
      const info = this.vpnRuleTypeInfo(type);
      r.type = type;
      if (info && info.noResolve && /^IP-|GEOIP/.test(type)) r.noResolve = true;
    },

    // Raw → form editing when the rule has the simple TYPE,value,target[,no-resolve] shape.
    vpnRuleToSimple(r) {
      const parts = (r.raw || '').split(',').map(x => x.trim());
      const type = (parts[0] || '').toUpperCase();
      const info = this.vpnRuleTypeInfo(type);
      const nr = parts.length === 4 && parts[3].toLowerCase() === 'no-resolve' && info && info.noResolve;
      if (!info || !(parts.length === 3 || nr)) {
        this.showError('这条规则包含高级语法，只能原样编辑');
        return;
      }
      this.vpnRulesEdited();
      Object.assign(r, { type, value: parts[1], target: parts[2], noResolve: !!nr, raw: '' });
    },

    vpnTargetOptions(current, proxyOnly = false) {
      const groups = (this.vpnRules && this.vpnRules.groups) || [];
      const opts = proxyOnly ? [] : [
        { value: 'DIRECT', label: '直连（不走代理）' },
        { value: 'REJECT', label: '拦截（禁止访问）' },
      ];
      groups.forEach(g => opts.push({ value: g, label: '代理 · ' + g }));
      if (current && !opts.some(o => o.value === current)) opts.push({ value: current, label: current });
      return opts;
    },

    vpnTargetClass(target) {
      if (!target) return '';
      if (target === 'DIRECT') return 'vpn-target-direct';
      if (/^REJECT/.test(target)) return 'vpn-target-reject';
      return 'vpn-target-proxy';
    },

    vpnDefaultTarget() {
      const groups = (this.vpnRules && this.vpnRules.groups) || [];
      return groups[0] || 'DIRECT';
    },

    vpnAddRule(list) {
      this.vpnRulesEdited();
      this.vpnRuleSearch = '';
      this.vpnRuleRoute = '';
      list.push({ type: 'DOMAIN-SUFFIX', value: '', target: this.vpnDefaultTarget(), noResolve: false, raw: '', note: '' });
      this.$nextTick(() => {
        const rows = document.querySelectorAll('.vpn-rule-list-' + (list === this.vpnRulesDraft.append ? 'append' : 'prepend') + ' .vpn-rule-value');
        if (rows.length) rows[rows.length - 1].focus();
      });
    },

    vpnAddRow(section) {
      this.vpnRulesEdited();
      this.vpnAdvancedRuleSearch = '';
      const d = this.vpnRulesDraft;
      if (section === 'hosts') d.hosts.push({ domain: '', value: '', note: '' });
      else if (section === 'fakeip') d.fakeIpFilter.push({ value: '', note: '' });
      else if (section === 'dns') d.dnsPolicy.push({ domain: '', server: '', note: '' });
      else if (section === 'tun') d.tunExclude.push({ value: '' });
      this.$nextTick(() => {
        const inputs = document.querySelectorAll('.vpn-kv-list-' + section + ' .vpn-kv-first');
        if (inputs.length) inputs[inputs.length - 1].focus();
      });
    },

    vpnMoveRow(list, i, delta) {
      if (this.vpnRuleFiltering) return;
      const j = i + delta;
      if (j < 0 || j >= list.length) return;
      this.vpnRulesEdited();
      const [item] = list.splice(i, 1);
      list.splice(j, 0, item);
    },

    async vpnBulkAdd() {
      if (!this.vpnBulk.text.trim() || this.vpnBulk.busy || this.vpnRulesLoading || this.vpnRulesSaving) return;
      const { text, target } = this.vpnBulk;
      const loadSeq = this.vpnRulesLoadSeq;
      this.vpnBulk.busy = true;
      try {
        const rules = await ParseVPNRuleLines(text, target);
        if (this.vpnRulesLoading || loadSeq !== this.vpnRulesLoadSeq || text !== this.vpnBulk.text || target !== this.vpnBulk.target) return;
        const n = this.vpnMergeDraft({ prepend: rules || [] });
        this.vpnBulk = { open: false, text: '', target: this.vpnBulk.target, busy: false };
        this.showSuccess(`已添加 ${n} 条规则，确认无误后点「保存并生效」`);
      } catch (e) {
        this.showError('解析失败：' + e);
      } finally {
        this.vpnBulk.busy = false;
      }
    },

    // Appends template / bulk output to the draft, skipping exact duplicates.
    vpnMergeDraft(add) {
      const d = this.vpnRulesDraft;
      let n = 0;
      const ruleKeys = new Set([...d.prepend, ...d.append].map(r => this.vpnRuleToString(r)));
      (add.prepend || []).forEach(r => {
        const k = this.vpnRuleToString(r);
        if (!ruleKeys.has(k)) { ruleKeys.add(k); d.prepend.push(r); n++; }
      });
      (add.hosts || []).forEach(h => {
        const cur = d.hosts.find(x => x.domain === h.domain);
        if (cur) { if (cur.value !== h.value) { cur.value = h.value; n++; } } else { d.hosts.push(h); n++; }
      });
      (add.fakeIpFilter || []).forEach(f => {
        if (!d.fakeIpFilter.some(x => x.value === f.value)) { d.fakeIpFilter.push(f); n++; }
      });
      (add.dnsPolicy || []).forEach(p => {
        const cur = d.dnsPolicy.find(x => x.domain === p.domain);
        if (cur) { if (cur.server !== p.server) { cur.server = p.server; n++; } } else { d.dnsPolicy.push(p); n++; }
      });
      if (n) this.vpnRulesEdited();
      return n;
    },

    vpnRestoreFakeIP(mode) {
      this.vpnRulesEdited();
      const sub = (this.vpnRules && this.vpnRules.subscriptionFakeIp) || [];
      if (mode === 'reset') {
        this.vpnRulesDraft.fakeIpFilter = sub.map(v => ({ value: v, note: '' }));
        return;
      }
      const have = new Set(this.vpnRulesDraft.fakeIpFilter.map(f => f.value));
      sub.filter(v => !have.has(v)).forEach(v => this.vpnRulesDraft.fakeIpFilter.push({ value: v, note: '订阅默认' }));
    },

    vpnMissingFakeIP() {
      const sub = (this.vpnRules && this.vpnRules.subscriptionFakeIp) || [];
      const have = new Set(((this.vpnRulesDraft && this.vpnRulesDraft.fakeIpFilter) || []).map(f => f.value));
      return sub.filter(v => !have.has(v));
    },

    vpnDraftShape(d) {
      d = d || {};
      return {
        profileUid: d.profileUid, sourceVersion: d.sourceVersion,
        prepend: d.prepend || [], append: d.append || [], hosts: d.hosts || [],
        fakeIpFilter: d.fakeIpFilter || [], dnsPolicy: d.dnsPolicy || [], tunExclude: d.tunExclude || [],
      };
    },

    vpnSectionLabel(section) {
      return { rules: '分流', hosts: 'Hosts', fakeip: 'Fake-IP', dns: 'DNS', tun: 'TUN 绕过' }[section] || section;
    },

    vpnCIDRHint(v) {
      const m = /\/(\d+)$/.exec((v || '').trim());
      if (!m) return '';
      const bits = Number(m[1]);
      if ((v || '').includes(':')) return bits >= 128 ? '单个 IP' : '';
      return bits >= 32 ? '单个 IP' : `约 ${Math.pow(2, 32 - bits).toLocaleString()} 个地址`;
    },

    vpnAddCommonTun() {
      this.vpnRulesEdited();
      const have = new Set(this.vpnRulesDraft.tunExclude.map(c => c.value));
      ['10.0.0.0/8', '172.16.0.0/12', '192.168.0.0/16', '127.0.0.0/8'].forEach(v => {
        if (!have.has(v)) this.vpnRulesDraft.tunExclude.push({ value: v });
      });
    },

    // ── AI：一句话改规则 ──
    vpnAIExamples() {
      return ['让 notion.so 和 figma.com 走代理', '公司 corp.example.com 直连，用 10.0.0.53 解析', '屏蔽 doubleclick.net', '让 192.168.50.0/24 不经过 VPN'];
    },

    setVPNRuleAIInstruction(text) {
      const st = this.vpnAI;
      if (st.text === text) return;
      st.text = text;
      st.instructionVersion++;
      st.preview = null;
      st.error = '';
    },

    async runVPNRuleAI() {
      const st = this.vpnAI;
      if (!this.aiReady || !st.text.trim() || st.busy || this.vpnRulesConflict) return;
      const { text, instructionVersion } = st;
      const version = this.vpnRulesDraftVersion;
      const current = () => !this.rootDestroyed && this.vpnAI === st && st.text === text && st.instructionVersion === instructionVersion &&
        version === this.vpnRulesDraftVersion && !this.vpnRulesLoading && !this.vpnRulesConflict;
      st.busy = true;
      st.error = '';
      st.preview = null;
      try {
        const preview = await SuggestVPNRuleChange(text, this.vpnRulesDraft);
        if (current()) {
          st.preview = preview;
          st.previewInstruction = text;
        }
      } catch (e) {
        if (current()) st.error = 'AI 没能给出有效修改：' + e;
      } finally {
        st.busy = false;
      }
    },

    async applyVPNRuleAI(saveNow) {
      const p = this.vpnAI.preview;
      if (!p || this.vpnAI.previewInstruction !== this.vpnAI.text || this.vpnRulesLoading ||
          this.vpnRulesSaving || this.vpnRulesConflict || (saveNow && this.vpnBulk.busy)) return;
      this.vpnRulesEdited();
      const { profileUid, sourceVersion } = this.vpnRulesDraft;
      this.vpnRulesDraft = this.vpnDraftShape({ ...p.draft, profileUid, sourceVersion });
      this.selectVPNRuleSection(p.changes[0]?.section);
      this.vpnAI = emptyVPNRuleAI();
      if (saveNow) await this.saveVPNRules();
      else this.showSuccess('已放进下方列表，确认无误后点「保存并生效」');
    },

    vpnTestTargetLabel(expect, t) {
      if (expect === 'BYPASS') return '绕过 TUN';
      if (expect === 'DIRECT') return '直连';
      if (/^REJECT/.test(expect)) return '拦截';
      return expect || t.actual;
    },

    // ── AI 修改增强文件（订阅页） ──
    async openVPNEnhanceAI(row, sub) {
      if (this.vpnEnhAI) return;
      this.vpnEnhAI = { row, sub, info: null, text: '', operation: '', error: '', preview: null, instructionVersion: 0 };
      const state = this.vpnEnhAI;
      try {
        const info = await GetVPNEnhanceInfo(row.file);
        if (this.vpnEnhAI === state) state.info = info;
      } catch (e) {
        if (this.vpnEnhAI === state) state.error = String(e);
      }
    },

    async closeVPNEnhanceAI() {
      if (this.vpnEnhAI?.operation) return false;
      if (this.vpnEnhanceDirty && !(await this.confirmDiscard('订阅增强草稿'))) return false;
      this.vpnEnhAI = null;
      return true;
    },

    vpnEnhAIScope() {
      const st = this.vpnEnhAI;
      if (!st) return '';
      const scope = st.info ? st.info.scope : (st.sub ? (st.sub.isCurrent ? 'current' : 'other') : 'global');
      if (scope === 'global') return '所有订阅（全局）';
      if (scope === 'current') return '当前正在使用的订阅，应用后立即生效';
      return '未在使用的订阅「' + (st.sub ? st.sub.name : '') + '」，切换到它后生效';
    },

    setVPNEnhanceInstruction(text) {
      const state = this.vpnEnhAI;
      if (!state || state.operation === 'apply' || state.text === text) return;
      state.text = text;
      state.instructionVersion++;
      state.preview = null;
      state.error = '';
    },

    async runVPNEnhanceAI() {
      const st = this.vpnEnhAI;
      if (!st || !st.text.trim() || st.operation) return;
      const { text, instructionVersion } = st;
      const current = () => this.vpnEnhAI === st && st.text === text && st.instructionVersion === instructionVersion;
      st.operation = 'generate';
      st.error = '';
      st.preview = null;
      st.diffLimit = DIFF_PAGE_SIZE;
      try {
        const preview = await SuggestVPNEnhanceEdit(st.row.file, text.trim());
        if (!current()) return;
        if (!preview?.contentHash) throw new Error('预览缺少文件版本，请重新生成');
        st.preview = preview;
        st.previewInstruction = text;
      } catch (e) {
        if (current()) st.error = 'AI 没能给出有效修改：' + e;
      } finally {
        st.operation = '';
      }
    },

    vpnEnhanceDiffView() {
      const { preview, diffLimit } = this.vpnEnhAI;
      return diffWindow({ rows: preview.diff || [] }, diffLimit);
    },

    async applyVPNEnhanceAI() {
      const st = this.vpnEnhAI;
      if (!st?.preview?.contentHash || st.operation || st.previewInstruction !== st.text) return;
      const { content, contentHash, profileUid } = st.preview;
      st.operation = 'apply';
      st.error = '';
      try {
        const res = await ApplyVPNEnhanceEditChecked({ file: st.row.file, content, expectedHash: contentHash, profileUid });
        this.showSuccess(res.message || '已保存');
        if (res.warnings?.length) this.showWarning(res.warnings.join('；'));
        this.clearVPNReads();
        await Promise.all([this.loadVPNSubscriptions(), this.refreshVPNStatus()]);
        this.vpnEnhAI = null;
      } catch (e) {
        st.preview = null;
        st.error = '应用失败，请重新生成预览：' + e;
      } finally {
        st.operation = '';
      }
    },

    get vpnRuleFiltering() {
      return !!(this.vpnRuleSearch.trim() || this.vpnRuleRoute);
    },

    get vpnAppendFilterCount() {
      if (!this.vpnRuleFiltering || !this.vpnRulesDraft) return 0;
      return this.vpnRulesDraft.append.filter(row => this.vpnRuleRowVisible(row, true)).length;
    },

    get vpnAppendVisible() {
      return this.vpnAppendOpen || this.vpnAppendFilterCount > 0;
    },

    get vpnRulesNoMatches() {
      const draft = this.vpnRulesDraft;
      return !!draft && this.vpnRuleFiltering && this.vpnAppendFilterCount === 0 &&
        !draft.prepend.some(row => this.vpnRuleRowVisible(row, true));
    },

    get vpnAdvancedRulesNoMatches() {
      const field = { rules: 'hosts', hosts: 'hosts', fakeip: 'fakeIpFilter', dns: 'dnsPolicy' }[this.vpnRulesSection];
      const rows = this.vpnRulesDraft?.[field];
      return !!(rows && this.vpnAdvancedRuleSearch.trim()) && !rows.some(row => this.vpnRuleRowVisible(row));
    },

    vpnRuleRowVisible(row, isRule = false) {
      const query = (isRule ? this.vpnRuleSearch : this.vpnAdvancedRuleSearch).trim().toLowerCase();
      if (query && !Object.values(row).some(value => typeof value === 'string' && value.toLowerCase().includes(query))) return false;
      if (!isRule || !this.vpnRuleRoute) return true;
      const rawTarget = row.raw?.match(/,([^,]+?)(?:,no-resolve)?$/i)?.[1]?.trim();
      const target = rawTarget || row.target;
      const route = target === 'DIRECT' ? 'direct' : /^REJECT/.test(target) ? 'reject' : 'proxy';
      return route === this.vpnRuleRoute;
    },

    vpnRuleProbeInput(rule) {
      const type = rule.raw ? rule.raw.split(',')[0]?.trim().toUpperCase() : rule.type;
      const value = rule.raw ? rule.raw.split(',')[1]?.trim() : rule.value?.trim();
      if (['DOMAIN', 'DOMAIN-SUFFIX'].includes(type)) return value || '';
      if (['IP-CIDR', 'IP-CIDR6'].includes(type)) return value?.split('/')[0] || '';
      return '';
    },

    async quickVPNRuleTest(rule) {
      this.setVPNRuleTestInput(this.vpnRuleProbeInput(rule));
      document.getElementById('vpn-rule-tester')?.scrollIntoView({ block: 'start' });
      await this.runVPNRuleTest();
    },

    async startVPNConnectionRule(connection) {
      const input = connection.metadata.host || connection.metadata.destinationIP;
      if (!(await this.vpnGo('rules')) || !this.vpnRulesDraft) return;
      this.setVPNRuleTestInput(input);
      this.$nextTick(() => document.getElementById('vpn-rule-tester')?.scrollIntoView({ block: 'start' }));
      await this.runVPNRuleTest();
    },

    async addVPNTestRule(target = this.vpnRuleTarget) {
      const test = this.vpnRuleTest;
      const result = test.result;
      if (!result?.host || test.adding || !this.vpnRulesDraft || this.vpnRulesSaving || this.vpnRulesLoading) return;
      const draft = this.vpnRulesDraft;
      const generation = ruleTestGeneration;
      test.adding = true;
      try {
        const [row] = await ParseVPNRuleLines(result.host, target);
        if (!row || generation !== ruleTestGeneration || draft !== this.vpnRulesDraft || this.vpnRulesSaving || this.vpnRulesLoading) return;
        this.vpnRulesEdited();
        if (row.type === 'DOMAIN-SUFFIX') row.type = 'DOMAIN';
        row.target = target;
        const list = draft.prepend;
        const existing = list.findIndex(r => this.vpnRuleToString(r) === this.vpnRuleToString(row));
        if (existing >= 0) row.note = list.splice(existing, 1)[0].note;
        list.unshift(row);
        this.vpnRuleSearch = '';
        this.vpnRuleRoute = '';
        this.selectVPNRuleSection('rules');
        this.vpnRuleAddedHost = result.host;
        this.showSuccess('已放到草稿首位');
      } catch (e) {
        this.showError('添加规则失败：' + e);
      } finally {
        test.adding = false;
      }
    },

    vpnApplyRulePreset(preset) {
      const rules = (type, hosts, target) => hosts.map(value => ({ type, value, target }));
      const target = this.vpnPresetTarget || this.vpnRules.groups[0];
      const presets = {
        ai: { prepend: rules('DOMAIN-SUFFIX', ['openai.com', 'chatgpt.com', 'anthropic.com', 'claude.ai'], target) },
        dev: { prepend: rules('DOMAIN-SUFFIX', ['github.com', 'githubusercontent.com', 'npmjs.org', 'pypi.org'], target) },
        lan: { prepend: rules('DOMAIN-SUFFIX', ['lan', 'local'], 'DIRECT'), dnsPolicy: [{ domain: '+.lan', server: 'system' }, { domain: '+.local', server: 'system' }] },
        fakeip: { fakeIpFilter: ['+.lan', '+.local', 'localhost'].map(value => ({ value })) },
      };
      const selected = presets[preset];
      if ((preset === 'ai' || preset === 'dev') && !target) return;
      if (selected.dnsPolicy) {
        selected.dnsPolicy = selected.dnsPolicy.filter(p => !this.vpnRulesDraft.dnsPolicy.some(row => row.domain === p.domain));
      }
      const added = this.vpnMergeDraft(selected);
      this.showSuccess(added ? '草稿已更新 ' + added + ' 项' : '草稿已有这些配置');
    },

    openVPNRuleDiff() {
      this.vpnRuleDiffLimit = DIFF_PAGE_SIZE;
      this.vpnRuleDiffOpen = true;
    },

    vpnRuleDiffSource() {
      const labels = { prepend: '优先规则', append: '追加规则', hosts: 'Hosts', fakeIpFilter: 'Fake-IP 过滤', dnsPolicy: 'DNS 分流', tunExclude: 'TUN 绕过' };
      const lines = draft => Object.entries(labels).flatMap(([section, label]) => [
        '【' + label + '】',
        ...draft[section].map(row => {
          const text = section === 'prepend' || section === 'append' ? this.vpnRuleToString(row)
            : row.domain ? row.domain + ' → ' + (row.server ?? row.value) : row.value;
          return row.note ? text + '  # ' + row.note : text;
        }),
      ]).join('\n');
      const snapshot = this.vpnRulesSnapshot;
      const draft = lines(this.vpnRulesDraft);
      if (ruleDiff?.snapshot !== snapshot || ruleDiff.draft !== draft) {
        ruleDiff = { snapshot, draft, diff: diffText(lines(JSON.parse(snapshot)), draft) };
      }
      return ruleDiff.diff;
    },

    previewVPNRuleDiff() { return this.vpnRuleDiffSource().rows; },

    vpnRuleDiffView() {
      const diff = this.vpnRuleDiffSource();
      return { diff, ...diffWindow(diff, this.vpnRuleDiffLimit) };
    },

    // ── Rule tester ──
    invalidateVPNRuleTest() {
      const t = this.vpnRuleTest;
      ruleTestGeneration++;
      if (t.busy || t.result || t.error) t.stale = true;
      t.busy = false;
      t.result = t.dns = null;
      t.error = t.dnsError = '';
    },

    setVPNRuleTestInput(input) {
      if (input === this.vpnRuleTest.input) return;
      this.vpnRuleTest.input = input;
      this.invalidateVPNRuleTest();
    },

    async runVPNRuleTest() {
      const t = this.vpnRuleTest;
      if (!t.input.trim() || t.busy || t.adding || this.vpnRulesLoading || this.vpnRulesSaving || this.vpnRulesConflict) return;
      const input = t.input.trim();
      const generation = ++ruleTestGeneration;
      const current = () => generation === ruleTestGeneration && input === t.input.trim() && !this.rootDestroyed;
      t.busy = true;
      t.stale = false;
      t.error = '';
      t.result = null;
      t.dns = null;
      t.dnsError = '';
      try {
        const result = await TestVPNRule(input, this.vpnRulesDraft);
        if (!current()) return;
        t.result = result;
        this.vpnRuleTarget = 'DIRECT';
        if (result.host && result.host !== result.ip && !result.host.includes(':')) {
          try {
            const dns = await LookupVPNDNS(result.host);
            if (current()) t.dns = dns;
          } catch (e) {
            if (current()) t.dnsError = String(e);
          }
        }
      } catch (e) {
        if (current()) t.error = String(e);
      } finally {
        if (generation === ruleTestGeneration) t.busy = false;
      }
    },

    vpnTestVerdict(r) {
      if (!r.matched) return '没有规则能确定结果';
      if (r.target === 'DIRECT') return '✅ 直连，不走代理';
      if (/^REJECT/.test(r.target)) return '⛔ 被拦截，无法访问';
      return '🌐 走代理：' + r.target;
    },

    vpnTestSource(r) {
      if (!r.matched) return '';
      if (r.source === 'custom') return `命中你的第 ${r.position} 条自定义规则`;
      if (r.source === 'append') return `命中第 ${r.position} 条追加规则`;
      return `命中订阅自带的第 ${r.position} 条规则`;
    },

    vpnTestUncertainty(result) {
      const uncertain = Array.isArray(result.uncertain) ? result.uncertain.length : result.uncertain;
      return uncertain || result.uncertainCount ? result.note || '实际连接可能命中需要实时判断的规则。' : '';
    },

    vpnTestNotes(r) {
      const notes = [];
      if (r.hostsValue) notes.push(`Hosts：${r.host} 固定解析到 ${r.hostsValue}`);
      if (r.fakeIpBypass) notes.push(`Fake-IP 过滤命中「${r.fakeIpBypass}」，会解析出真实 IP`);
      if (r.dnsServer) notes.push(`DNS 分流：由 ${r.dnsServer} 解析`);
      if (r.tunBypass) notes.push(`该 IP 在 TUN 排除网段 ${r.tunBypass} 内：TUN 模式下完全不经过 Clash，以上规则对它不生效`);
      return notes;
    },
  };
}
