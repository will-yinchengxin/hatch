import {
  ApplyVPNEnhanceEdit,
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

export function vpnState() {
  const reads = createKeyedLoader();
  let overviewVersion = 0;
  let ruleDiff;
  let forcedOverview;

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
    vpnConfigSaving: false,
    vpnConfigError: '',
    vpnBackups: [],
    vpnBackupDir: '',
    vpnBackupPreview: null,
    vpnExternalZipPath: '',
    vpnBackupBusy: false,
    vpnRestoreBusy: false,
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
    vpnRulesSection: 'rules', // rules | hosts | fakeip | dns | tun
    vpnRuleTypeHelpOpen: false,
    vpnAppendOpen: false,
    vpnAI: { text: '', busy: false, error: '', preview: null },  // 一句话改规则 (SuggestVPNRuleChange)
    vpnEnhAI: null,          // { row, sub, info, text, busy, error, preview, applying } — AI edit of one enhancement file
    vpnBulk: { open: false, text: '', target: 'DIRECT', busy: false },
    vpnRuleTest: { input: '', busy: false, result: null, error: '', dns: null, dnsError: '' },
    vpnRuleTarget: 'DIRECT',
    vpnRuleSearch: '',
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
      if (this.vpnDirMissing) return '尚未找到 Clash Verge Rev 数据目录 — 点击配置 VPN';
      const warning = this.vpnSubscriptionAlert();
      if (warning) return warning + ' — 点击打开 VPN';
      if (this.vpnHealthReport && this.vpnHealthReport.summary) {
        return this.vpnHealthReport.summary + ' — 点击打开 VPN 体检';
      }
      const s = this.vpnStatus;
      if (!s) return 'VPN 状态 — 点击打开配置中心';
      const sp = s.systemProxyEnabled ? '开' : '关';
      const tun = s.tunEnabled ? '开' : '关';
      const ip = (this.vpnCurrentIP && !this.vpnCurrentIP.error)
        ? (this.vpnCurrentIP.country || this.vpnCurrentIP.ip || '—')
        : '—';
      return `系统代理: ${sp} · TUN: ${tun} · 出口: ${ip} — 点击打开配置中心`;
    },

    // ── VPN ───────────────────────────────────────────────────────────────

    async refreshVPNStatus() {
      this.refreshVPNAddresses(true);
      this.refreshVPNLocalNetwork();
      this.vpnStatusRefreshing = true;
      try {
        await this.forceVPNStatusSnapshot();
        await Promise.all([
          this.loadVPNStatus({ reportError: true }),
          this.loadVPNHealth(),
        ]);
      } catch (e) {
        this.showError('刷新失败: ' + e);
      } finally {
        this.vpnStatusRefreshing = false;
      }
    },

    clearVPNReads() {
      reads.clear();
      overviewVersion++;
      this.vpnRulesLoadSeq++;
      this.vpnRulesLoading = false;
      this.vpnHealthLoading = false;
    },

    async loadVPNBackups() {
      if (this.rootDestroyed) return;
      reads.invalidate('backups');
      const backups = await reads.load('backups', ListVPNBackups);
      if (backups !== undefined) this.vpnBackups = backups || [];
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
        this.vpnProfiles = profiles || [];
        this.vpnCurrentProfile = this.vpnProfiles.find(p => p.isCurrent) || null;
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
      if (this.vpnIPLoading || (!force && Date.now() - this.vpnIPCheckedAt < 60_000)) return;
      this.vpnIPLoading = true;
      try {
        this.vpnCurrentIP = await GetVPNCurrentIP();
      } catch (e) {
        this.vpnCurrentIP = { error: String(e) };
      } finally {
        this.vpnIPCheckedAt = Date.now();
        this.vpnIPLoading = false;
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
      return this.vpnConfigSaving || this.vpnRulesSaving || this.vpnSettingsSaving || this.vpnEnhAI?.applying;
    },

    get vpnDraftBusy() {
      return this.vpnEnhAI?.busy || this.vpnAI.busy;
    },

    vpnDraftLabels() {
      return [
        [this.vpnConfigDirty(), '高级配置'],
        [this.vpnRulesDirty() || !!this.vpnAI.preview, '自定义规则'],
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
        this.vpnRulesEditedDuringSave = false;
        this.vpnRulesDraftVersion++;
      }
      this.vpnRulesIssues = [];
      this.vpnRuleDiffOpen = false;
      this.vpnAI.preview = null;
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
      const reqId = ++this._vpnConfigReqId;
      const file = this.vpnConfigFile;
      const isCurrent = () => reqId === this._vpnConfigReqId && file === this.vpnConfigFile;
      this.vpnConfigLoading = true;
      this.vpnConfigContent = '';
      this.vpnConfigSnapshot = '';
      this.vpnConfigError = '';
      try {
        const content = file.startsWith('profile:')
          ? await GetVPNProfileContent(file.slice(8))
          : (await GetVPNConfigFile(file)).content;
        if (isCurrent()) this.vpnConfigContent = this.vpnConfigSnapshot = content || '';
      } catch (e) {
        if (isCurrent()) this.vpnConfigError = String(e);
      } finally {
        if (isCurrent()) this.vpnConfigLoading = false;
      }
    },

    async saveVPNConfig() {
      if (this.vpnConfigSaving || this.vpnConfigLoading || !this.vpnConfigDirty()) return;
      this.vpnConfigSaving = true;
      this.vpnConfigError = '';
      try {
        const f = this.vpnConfigFile;
        if (f.startsWith('profile:')) await SaveVPNProfileContent(f.slice(8), this.vpnConfigContent);
        else await SaveVPNConfigFile(f, this.vpnConfigContent);
        this.invalidateVPNOverviewReads();
        this.vpnConfigSnapshot = this.vpnConfigContent;
        this.showSuccess('已保存 ' + f.replace(/^profile:/, ''));

      } catch (e) {
        this.vpnConfigError = String(e);
      } finally {
        this.vpnConfigSaving = false;
      }
    },

    async exportVPNBackup() {
      if (this.vpnBackupBusy) return;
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
      this.vpnBackupPreview = null;
      try {
        this.vpnBackupPreview = await PreviewVPNBackup(zipPath);
        document.getElementById('vpn-backup-preview')?.scrollIntoView({ block: 'nearest' });
      } catch (e) {
        this.showError('备份预览失败: ' + e);
      }
    },

    async previewAndImportVPNBackup(zipPath) {
      if (this.vpnRestoreBusy) return;
      const target = (zipPath || '').trim();
      if (!target) {
        this.showError('请输入备份 zip 路径');
        return;
      }
      this.vpnRestoreBusy = true;
      this.vpnBackupPreview = null;
      try {
        const preview = await PreviewVPNBackup(target);
        this.vpnBackupPreview = preview;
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
        this.clearVPNReads();
        this.showSuccess('恢复成功: ' + msg);
        await this.loadVPNOverview();
      } catch (e) {
        this.showError('恢复失败: ' + e);
        try { await this.loadVPNBackups(); } catch (_) { /* retain list */ }
      }
    },

    vpnBackupBasename(path) {
      return path.split('/').pop();
    },

    async deleteVPNBackup(zipPath) {
      if (!(await this.askConfirm(`确认删除备份？\n${this.vpnBackupBasename(zipPath)}\n\n此操作不可撤销。`))) return;
      try {
        await DeleteVPNBackup(zipPath);
        this.invalidateVPNOverviewReads();
        await this.loadVPNBackups();
        this.showSuccess('已删除备份');

      } catch (e) {
        this.showError('删除失败: ' + e);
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
      if (this.vpnDirMissing) return 'VPN 未配置';
      if (this.vpnSubscriptionAlert()) return 'VPN 订阅提醒';
      const overall = this.vpnHealthReport && this.vpnHealthReport.overall;
      if (overall) return 'VPN ' + this.vpnHealthLabel(overall);
      if (this.vpnStatus && (this.vpnStatus.systemProxyEnabled || this.vpnStatus.tunEnabled)) return 'VPN 正常';
      return 'VPN 体检';
    },

    async vpnHealthGo(action) {
      if (!action?.tab || !(await this.vpnGo(action.tab))) return;
      if (action.anchor) this.$nextTick(() => {
        document.getElementById(action.anchor)?.scrollIntoView({ block: 'start' });
      });
    },

    // ── VPN hero dashboard ──────────────────────────────────────────────────
    vpnConnState() {
      const s = this.vpnStatus;
      if (!s) return { text: '读取中…', on: false, cls: '' };
      if (!s.coreOnline) return { text: '内核未运行', on: false, cls: 'is-off' };
      if (s.tunEnabled || s.systemProxyEnabled) return { text: '已连接', on: true, cls: 'is-on' };
      return { text: '未接管流量', on: false, cls: 'is-warn' };
    },

    vpnModeLabel(mode) {
      return { rule: '规则分流', global: '全局代理', direct: '全部直连' }[mode] || mode || '';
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
      if (!s || !s.currentGroup || this.vpnDelayTesting) return;
      this.vpnDelayTesting = true;
      try {
        const ms = await TestVPNNodeDelay(s.currentGroup);
        this.invalidateVPNOverviewReads();
        s.nodeDelay = ms;
        if (s.proxyGroups && s.proxyGroups[0]) s.proxyGroups[0].delay = ms;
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
      this.vpnSubsLoading = true;
      this.vpnSubsError = '';
      try {
        this.vpnSubs = await GetVPNSubscriptions();
      } catch (e) {
        this.vpnSubsError = String(e);
      } finally {
        this.vpnSubsLoading = false;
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
    },

    vpnRulesDirty() {
      return !!this.vpnRulesDraft && (this.vpnRulesEditedDuringSave || JSON.stringify(this.vpnRulesDraft) !== this.vpnRulesSnapshot);
    },

    async loadVPNRules(force = false) {
      if (this.vpnRulesSaving) return;
      if (this.vpnRulesDirty() || this.vpnAI.preview) {
        if (!force) return;
        if (!(await this.askConfirm('放弃尚未保存的规则修改，重新读取？', { title: '重新读取', confirmText: '放弃修改' }))) return;
      }
      await this.fetchVPNRules();
    },

    async fetchVPNRules({ afterSave = false } = {}) {
      if (this.vpnRulesSaving && !afterSave) return;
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
        this.vpnRules = state;
        this.vpnRulesEdited();
        this.vpnRulesDraft = this.vpnDraftShape(JSON.parse(JSON.stringify(state.draft || {})));
        this.vpnRulesSnapshot = JSON.stringify(this.vpnRulesDraft);
        this.vpnRulesIssues = [];
        this.vpnRuleDiffOpen = false;
        this.vpnAppendOpen = this.vpnRulesDraft.append.length > 0;
        this.vpnBulk.target = 'DIRECT';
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
      if (!this.vpnRulesDraft || this.vpnRulesSaving || this.vpnRulesLoading) return;
      const submittedVersion = this.vpnRulesDraftVersion;
      const snapshot = JSON.stringify(this.vpnRulesDraft);
      this.vpnRulesSaving = true;
      try {
        const res = await SaveVPNRules(JSON.parse(snapshot));
        const changed = submittedVersion !== this.vpnRulesDraftVersion || snapshot !== JSON.stringify(this.vpnRulesDraft);
        if (changed && res.issues?.length) {
          this.showError(res.message || '提交的规则未通过校验，请检查当前草稿后重试');
          return;
        }
        this.vpnRulesIssues = res.issues || [];
        if (this.vpnRulesIssues.length) {
          const first = this.vpnRulesIssues[0].section;
          this.vpnRulesSection = { prepend: 'rules', append: 'rules', hosts: 'hosts', fakeip: 'fakeip', dns: 'dns', tun: 'tun' }[first] || 'rules';
          if (first === 'append') this.vpnAppendOpen = true;
          this.showError(res.message || '有内容需要修改');
          return;
        }
        if (res.saved === false) {
          this.showError(res.message || '规则未保存');
          return;
        }
        this.invalidateVPNOverviewReads();
        this.vpnRulesSnapshot = snapshot;
        if (this.vpnRules) this.vpnRules.draft = JSON.parse(snapshot);
        this.vpnRulesEditedDuringSave = changed;
        if (!changed) {
          this.vpnRuleDiffOpen = false;
          await this.fetchVPNRules({ afterSave: true });
        }
        const warn = (res.warnings || []).length ? '（' + res.warnings.join('；') + '）' : '';
        this.showSuccess((res.message || '已保存') + warn + (this.vpnRulesDirty() ? '，仍有新的编辑未保存' : ''));
      } catch (e) {
        this.showError('保存失败：' + e);
      } finally {
        this.vpnRulesSaving = false;
      }
    },

    vpnIssue(section, index) {
      const hit = this.vpnRulesIssues.find(x => x.section === section && x.index === index);
      return hit ? hit.message : '';
    },

    vpnRuleSections() {
      const d = this.vpnRulesDraft || {};
      const issues = (secs) => this.vpnRulesIssues.some(x => secs.includes(x.section));
      return [
        { id: 'rules', title: '分流规则', desc: '网站走代理、直连还是拦截', count: (d.prepend || []).length + (d.append || []).length, issues: issues(['prepend', 'append']) },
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
      this.vpnRuleSearch = '';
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
      if (!this.vpnBulk.text.trim()) return;
      const loadSeq = this.vpnRulesLoadSeq;
      this.vpnBulk.busy = true;
      try {
        const rules = await ParseVPNRuleLines(this.vpnBulk.text, this.vpnBulk.target);
        if (this.vpnRulesLoading || loadSeq !== this.vpnRulesLoadSeq) return;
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

    async runVPNRuleAI() {
      const st = this.vpnAI;
      if (!this.aiReady || !st.text.trim() || st.busy) return;
      st.busy = true;
      st.error = '';
      st.preview = null;
      try {
        const version = this.vpnRulesDraftVersion;
        const preview = await SuggestVPNRuleChange(st.text, this.vpnRulesDraft);
        if (!this.vpnRulesLoading && version === this.vpnRulesDraftVersion) st.preview = preview;
      } catch (e) {
        st.error = 'AI 没能给出有效修改：' + e;
      } finally {
        st.busy = false;
      }
    },

    async applyVPNRuleAI(saveNow) {
      const p = this.vpnAI.preview;
      if (!p || this.vpnRulesLoading || this.vpnRulesSaving) return;
      this.vpnRulesEdited();
      this.vpnRulesDraft = this.vpnDraftShape(p.draft);
      const first = (p.changes[0] || {}).section || 'rules';
      this.vpnRulesSection = first;
      this.vpnAI = { text: '', busy: false, error: '', preview: null };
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
      this.vpnEnhAI = { row, sub, info: null, text: '', busy: false, error: '', preview: null, applying: false };
      try {
        const info = await GetVPNEnhanceInfo(row.file);
        if (this.vpnEnhAI && this.vpnEnhAI.row === row) this.vpnEnhAI.info = info;
      } catch (e) {
        if (this.vpnEnhAI) this.vpnEnhAI.error = String(e);
      }
    },

    async closeVPNEnhanceAI() {
      if (this.vpnEnhAI?.busy || this.vpnEnhAI?.applying) return false;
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

    async runVPNEnhanceAI() {
      const st = this.vpnEnhAI;
      if (!st || !st.text.trim() || st.busy) return;
      st.busy = true;
      st.error = '';
      st.preview = null;
      st.diffLimit = DIFF_PAGE_SIZE;
      try {
        st.preview = await SuggestVPNEnhanceEdit(st.row.file, st.text);
      } catch (e) {
        st.error = 'AI 没能给出有效修改：' + e;
      } finally {
        st.busy = false;
      }
    },

    vpnEnhanceDiffView() {
      const { preview, diffLimit } = this.vpnEnhAI;
      return diffWindow({ rows: preview.diff || [] }, diffLimit);
    },

    async applyVPNEnhanceAI() {
      const st = this.vpnEnhAI;
      if (!st || !st.preview) return;
      st.applying = true;
      st.error = '';
      try {
        const res = await ApplyVPNEnhanceEdit(st.row.file, st.preview.content);
        this.vpnEnhAI = null;
        this.showSuccess(res.message || '已保存');
        await this.loadVPNSubscriptions();
        this.clearVPNReads();
        if (this.vpnRules && !this.vpnRulesDirty()) this.fetchVPNRules();
        this.refreshVPNStatus();
      } catch (e) {
        st.error = '应用失败：' + e;
      } finally {
        if (this.vpnEnhAI) this.vpnEnhAI.applying = false;
      }
    },

    get vpnRuleFiltering() {
      return this.vpnRulesSection !== 'tun' &&
        !!(this.vpnRuleSearch.trim() || (this.vpnRulesSection === 'rules' && this.vpnRuleRoute));
    },

    get vpnAppendFilterCount() {
      if (this.vpnRulesSection !== 'rules' || !this.vpnRuleFiltering || !this.vpnRulesDraft) return 0;
      return this.vpnRulesDraft.append.filter(row => this.vpnRuleRowVisible(row, true)).length;
    },

    get vpnAppendVisible() {
      return this.vpnAppendOpen || this.vpnAppendFilterCount > 0;
    },

    get vpnRulesNoMatches() {
      const draft = this.vpnRulesDraft;
      if (!draft || !this.vpnRuleFiltering) return false;
      switch (this.vpnRulesSection) {
        case 'rules':
          return !draft.prepend.some(row => this.vpnRuleRowVisible(row, true)) &&
            this.vpnAppendFilterCount === 0;
        case 'hosts': return !draft.hosts.some(row => this.vpnRuleRowVisible(row));
        case 'fakeip': return !draft.fakeIpFilter.some(row => this.vpnRuleRowVisible(row));
        case 'dns': return !draft.dnsPolicy.some(row => this.vpnRuleRowVisible(row));
        default: return false;
      }
    },

    vpnRuleRowVisible(row, isRule = false) {
      const query = this.vpnRuleSearch.trim().toLowerCase();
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
      this.vpnRuleTest.input = this.vpnRuleProbeInput(rule);
      document.getElementById('vpn-rule-tester')?.scrollIntoView({ block: 'start' });
      await this.runVPNRuleTest();
    },

    async startVPNConnectionRule(connection) {
      const input = connection.metadata.host || connection.metadata.destinationIP;
      if (!(await this.vpnGo('rules')) || !this.vpnRulesDraft) return;
      this.vpnRuleTest.input = input;
      this.$nextTick(() => document.getElementById('vpn-rule-tester')?.scrollIntoView({ block: 'start' }));
      await this.runVPNRuleTest();
    },

    async addVPNTestRule(target = this.vpnRuleTarget) {
      const result = this.vpnRuleTest.result;
      if (!result?.host || !this.vpnRulesDraft || this.vpnRulesSaving) return;
      const draft = this.vpnRulesDraft;
      try {
        const [row] = await ParseVPNRuleLines(result.host, target);
        if (!row || draft !== this.vpnRulesDraft || this.vpnRulesSaving || this.vpnRulesLoading) return;
        this.vpnRulesEdited();
        if (row.type === 'DOMAIN-SUFFIX') row.type = 'DOMAIN';
        row.target = target;
        const list = draft.prepend;
        const existing = list.findIndex(r => this.vpnRuleToString(r) === this.vpnRuleToString(row));
        if (existing >= 0) row.note = list.splice(existing, 1)[0].note;
        list.unshift(row);
        this.vpnRuleSearch = '';
        this.vpnRuleRoute = '';
        this.vpnRulesSection = 'rules';
        this.showSuccess('已放到草稿首位');
      } catch (e) {
        this.showError('添加规则失败：' + e);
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
    async runVPNRuleTest() {
      const t = this.vpnRuleTest;
      if (!t.input.trim() || t.busy) return;
      const input = t.input.trim();
      t.busy = true;
      t.error = '';
      t.result = null;
      t.dns = null;
      t.dnsError = '';
      try {
        t.result = await TestVPNRule(input, this.vpnRulesDraft);
        this.vpnRuleTarget = 'DIRECT';
        if (t.result.host && t.result.host !== t.result.ip && !t.result.host.includes(':')) {
          try { t.dns = await LookupVPNDNS(t.result.host); }
          catch (e) { t.dnsError = String(e); }
        }
      } catch (e) {
        t.error = String(e);
      } finally {
        t.busy = false;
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

    vpnTestNotes(r) {
      const notes = [];
      if (r.hostsValue) notes.push(`Hosts：${r.host} 固定解析到 ${r.hostsValue}`);
      if (r.fakeIpBypass) notes.push(`Fake-IP 过滤命中「${r.fakeIpBypass}」，会解析出真实 IP`);
      if (r.dnsServer) notes.push(`DNS 分流：由 ${r.dnsServer} 解析`);
      if (r.tunBypass) notes.push(`该 IP 在 TUN 排除网段 ${r.tunBypass} 内：TUN 模式下完全不经过 Clash，以上规则对它不生效`);
      if (r.uncertainCount) notes.push(`在它之前有 ${r.uncertainCount} 条规则要在真实连接时才能判断（如 ${r.uncertain[0]}），实际可能先命中它们`);
      return notes;
    },
  };
}
