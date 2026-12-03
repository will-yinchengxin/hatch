import {
  ApplyVPNEnhanceEdit,
  DeleteVPNBackup,
  ExportVPNBackup,
  GetVPNAppDir,
  GetVPNBroadbandAddress,
  GetVPNConfigFile,
  GetVPNCurrentIP,
  GetVPNEnhanceInfo,
  GetVPNHealthReport,
  GetVPNLocalNetwork,
  GetVPNProfileContent,
  GetVPNProfiles,
  GetVPNRules,
  GetVPNSettings,
  GetVPNStatus,
  GetVPNSubscriptionURL,
  GetVPNSubscriptions,
  ImportVPNBackup,
  ListVPNBackups,
  OpenVPNApp,
  OpenVPNBackupDir,
  OpenVPNDir,
  ParseVPNRuleLines,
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

export function vpnState() {
  return {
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
    vpnHealthReport: null,
    vpnHealthLoading: false,
    vpnSettings: null,
    vpnSettingsForm: { appDir: '', backupDir: '' },
    vpnPathValidation: null,
    vpnSettingsSaving: false,
    vpnConfigFile: 'verge.yaml',
    vpnConfigContent: '',
    vpnConfigSaving: false,
    vpnConfigError: '',
    vpnBackups: [],
    vpnBackupDir: '',
    vpnBackupPreview: null,
    vpnExternalZipPath: '',
    vpnBackupBusy: false,
    vpnRestoreBusy: false,
    vpnMsg: '',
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
    vpnRulesSaving: false,
    vpnRulesError: '',
    vpnRulesIssues: [],      // [{section, index, message}] from SaveVPNRules
    vpnRulesSection: 'rules', // rules | hosts | fakeip | dns | tun
    vpnRuleTypeHelpOpen: false,
    vpnAppendOpen: false,
    vpnAI: { text: '', busy: false, error: '', preview: null },  // 一句话改规则 (SuggestVPNRuleChange)
    vpnEnhAI: null,          // { row, sub, info, text, busy, error, preview, applying } — AI edit of one enhancement file
    vpnBulk: { open: false, text: '', target: 'DIRECT', busy: false },
    vpnRuleTest: { input: '', busy: false, result: null, error: '' },

    vpnPillTitle() {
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
      this.refreshVPNAddresses();
      this.refreshVPNLocalNetwork();
      this.vpnStatusRefreshing = true;
      try {
        const [status, report] = await Promise.all([
          GetVPNStatus(),
          GetVPNHealthReport(),
        ]);
        this.vpnStatus = status;
        this.vpnHealthReport = report;
      } catch (e) {
        this.vpnMsg = '刷新失败: ' + e;
      } finally {
        this.vpnStatusRefreshing = false;
      }
    },

    async loadVPNOverview() {
      this.refreshVPNAddresses();
      this.refreshVPNLocalNetwork();
      try {
        this.vpnHealthLoading = true;
        const [profilesRes, dirRes, backupsRes, statusRes, settingsRes, reportRes] = await Promise.allSettled([
          GetVPNProfiles(),
          GetVPNAppDir(),
          ListVPNBackups(),
          GetVPNStatus(),
          GetVPNSettings(),
          GetVPNHealthReport(),
        ]);
        if (profilesRes.status === 'rejected' && reportRes.status === 'rejected') {
          throw profilesRes.reason;
        }
        const profiles = profilesRes.status === 'fulfilled' ? profilesRes.value : [];
        const settings = settingsRes.status === 'fulfilled' ? settingsRes.value : null;
        this.vpnProfiles = profiles || [];
        this.vpnCurrentProfile = this.vpnProfiles.find(p => p.isCurrent) || null;
        this.vpnAppDir = dirRes.status === 'fulfilled' ? (dirRes.value || '') : '';
        this.vpnBackups = backupsRes.status === 'fulfilled' ? (backupsRes.value || []) : [];
        this.vpnStatus = statusRes.status === 'fulfilled' ? (statusRes.value || null) : null;
        this.vpnSettings = settings || null;
        this.vpnHealthReport = reportRes.status === 'fulfilled' ? (reportRes.value || null) : null;
        if (settings) {
          this.vpnSettingsForm = { appDir: settings.appDir, backupDir: settings.backupDir };
          this.vpnBackupDir = settings.backupDir;
        }
      } catch (e) {
        this.vpnMsg = '加载失败: ' + e;
      } finally {
        this.vpnHealthLoading = false;
      }
    },

    async saveVPNSettings() {
      this.vpnSettingsSaving = true;
      this.vpnPathValidation = null;
      try {
        const validation = await ValidateVPNSettings(this.vpnSettingsForm.appDir, this.vpnSettingsForm.backupDir);
        this.vpnPathValidation = validation;
        if (validation && validation.errors && validation.errors.length) {
          this.vpnMsg = '目录设置未保存: ' + validation.errors.join('；');
          return;
        }
        await SaveVPNSettings(this.vpnSettingsForm.appDir, this.vpnSettingsForm.backupDir);
        await this.loadVPNOverview();
        this.vpnMsg = '目录设置已保存';
        setTimeout(() => { this.vpnMsg = ''; }, 3000);
      } catch (e) {
        this.vpnMsg = '保存失败: ' + e;
      } finally {
        this.vpnSettingsSaving = false;
      }
    },

    async openVPNDir() {
      try { await OpenVPNDir(); } catch (e) { this.vpnMsg = '打开失败: ' + e; }
    },

    async openVPNBackupDir() {
      try { await OpenVPNBackupDir(); } catch (e) { this.vpnMsg = '打开失败: ' + e; }
    },

    vpnFormatBytes(bytes) {
      if (!bytes) return '—';
      const gb = bytes / 1024 / 1024 / 1024;
      return gb >= 1 ? gb.toFixed(2) + ' GB' : (bytes / 1024 / 1024).toFixed(0) + ' MB';
    },

    refreshVPNAddresses() {
      this.refreshVPNCurrentIP();
      this.refreshVPNBroadbandAddress();
    },

    async refreshVPNCurrentIP() {
      if (this.vpnIPLoading) return;
      this.vpnIPLoading = true;
      try {
        this.vpnCurrentIP = await GetVPNCurrentIP();
      } catch (e) {
        this.vpnCurrentIP = { error: String(e) };
      } finally {
        this.vpnIPLoading = false;
      }
    },

    async refreshVPNBroadbandAddress() {
      if (this.vpnBroadbandLoading) return;
      this.vpnBroadbandLoading = true;
      try {
        this.vpnBroadbandAddress = await GetVPNBroadbandAddress();
      } catch (_) {
        this.vpnBroadbandAddress = { error: '宽带检测暂不可用' };
      } finally {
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

    async loadVPNConfig() {
      this.vpnConfigContent = '';
      this.vpnConfigError = '';
      try {
        const f = this.vpnConfigFile;
        if (f.startsWith('profile:')) {
          this.vpnConfigContent = await GetVPNProfileContent(f.slice(8)) || '';
        } else {
          const r = await GetVPNConfigFile(f);
          this.vpnConfigContent = r.content || '';
        }
      } catch (e) {
        this.vpnConfigError = String(e);
      }
    },

    async saveVPNConfig() {
      this.vpnConfigSaving = true;
      this.vpnConfigError = '';
      try {
        const f = this.vpnConfigFile;
        if (f.startsWith('profile:')) await SaveVPNProfileContent(f.slice(8), this.vpnConfigContent);
        else await SaveVPNConfigFile(f, this.vpnConfigContent);
        this.vpnMsg = '已保存 ' + f.replace(/^profile:/, '');
        setTimeout(() => { this.vpnMsg = ''; }, 3000);
      } catch (e) {
        this.vpnConfigError = String(e);
      } finally {
        this.vpnConfigSaving = false;
      }
    },

    async exportVPNBackup() {
      this.vpnBackupBusy = true;
      this.vpnMsg = '';
      try {
        const r = await ExportVPNBackup();
        this.vpnMsg = `备份成功: ${r.path} (${r.numFiles} 个文件)`;
        this.vpnBackups = (await ListVPNBackups()) || [];   // Go nil slice → null
        this.vpnHealthReport = await GetVPNHealthReport();
      } catch (e) {
        this.vpnMsg = '备份失败: ' + e;
      } finally {
        this.vpnBackupBusy = false;
      }
    },

    async previewAndImportVPNBackup(zipPath) {
      const target = (zipPath || '').trim();
      if (!target) {
        this.vpnMsg = '请输入备份 zip 路径';
        return;
      }
      this.vpnBackupPreview = null;
      try {
        const preview = await PreviewVPNBackup(target);
        this.vpnBackupPreview = preview;
        const keyFiles = preview.keyFiles && preview.keyFiles.length ? preview.keyFiles.join(', ') : '未发现关键配置文件';
        const warnings = preview.warnings && preview.warnings.length ? '\n\n提醒：\n' + preview.warnings.join('\n') : '';
        if (!preview.valid) {
          this.vpnMsg = '备份预览失败: 这不像 Clash Verge Rev 配置备份';
          return;
        }
        if (!(await this.askConfirm(`确认恢复这个备份？\n${target}\n\n包含 ${preview.numFiles} 个文件\n关键文件：${keyFiles}\n\n恢复前 Hatch 会自动创建当前配置备份。建议先关闭 Clash Verge Rev。${warnings}`, { title: '恢复 VPN 备份', confirmText: '恢复' }))) return;
      } catch (e) {
        this.vpnMsg = '备份预览失败: ' + e;
        return;
      }
      await this.importVPNBackup(target);
    },

    async importVPNBackup(zipPath) {
      this.vpnRestoreBusy = true;
      this.vpnMsg = '';
      try {
        const msg = await ImportVPNBackup(zipPath);
        this.vpnMsg = '恢复成功: ' + msg;
        this.vpnBackups = (await ListVPNBackups()) || [];   // Go nil slice → null
        await this.loadVPNOverview();
      } catch (e) {
        this.vpnMsg = '恢复失败: ' + e;
      } finally {
        this.vpnRestoreBusy = false;
      }
    },

    vpnBackupBasename(path) {
      return path.split('/').pop();
    },

    async deleteVPNBackup(zipPath) {
      if (!(await this.askConfirm(`确认删除备份？\n${this.vpnBackupBasename(zipPath)}\n\n此操作不可撤销。`))) return;
      try {
        await DeleteVPNBackup(zipPath);
        this.vpnBackups = (await ListVPNBackups()) || [];   // Go nil slice → null
        this.vpnMsg = '已删除备份';
        setTimeout(() => { this.vpnMsg = ''; }, 3000);
      } catch (e) {
        this.vpnMsg = '删除失败: ' + e;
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
      const overall = this.vpnHealthReport && this.vpnHealthReport.overall;
      if (overall) return 'VPN ' + this.vpnHealthLabel(overall);
      if (this.vpnStatus && (this.vpnStatus.systemProxyEnabled || this.vpnStatus.tunEnabled)) return 'VPN 正常';
      return 'VPN 体检';
    },

    vpnHealthGo(action) {
      if (!action || !action.tab) return;
      this.vpnGo(action.tab === 'advanced' ? 'config' : action.tab);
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
        s.nodeDelay = ms;
        if (s.proxyGroups && s.proxyGroups[0]) s.proxyGroups[0].delay = ms;
      } catch (e) {
        this.showError('测速失败：' + e);
      } finally {
        this.vpnDelayTesting = false;
      }
    },

    // ── VPN navigation ──────────────────────────────────────────────────────
    vpnGo(tab) {
      this.vpnSubTab = tab;
      if (tab === 'overview') this.loadVPNOverview();
      else if (tab === 'subs') this.loadVPNSubscriptions();
      else if (tab === 'rules') this.loadVPNRules();
      else if (tab === 'backup') this.loadVPNOverview();
      else if (tab === 'config') { if (!this.vpnSubs) this.loadVPNSubscriptions(); this.loadVPNConfig(); }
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
        this.vpnMsg = '复制失败: ' + e;
      }
    },

    async openVPNApp() {
      try { await OpenVPNApp(); } catch (e) { this.vpnMsg = '打开 Clash Verge 失败: ' + e; }
    },

    async openVPNRawFile(file) {
      if (!this.vpnSubs) await this.loadVPNSubscriptions();
      this.vpnConfigFile = 'profile:' + file;
      this.vpnSubTab = 'config';
      this.loadVPNConfig();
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
    vpnRulesDirty() {
      return !!this.vpnRulesDraft && JSON.stringify(this.vpnRulesDraft) !== this.vpnRulesSnapshot;
    },

    async loadVPNRules(force = false) {
      if (this.vpnRulesDirty()) {
        if (!force) return;
        if (!(await this.askConfirm('放弃尚未保存的规则修改，重新读取？', { title: '重新读取', confirmText: '放弃修改' }))) return;
      }
      await this.fetchVPNRules();
    },

    async fetchVPNRules() {
      this.vpnRulesLoading = true;
      this.vpnRulesError = '';
      try {
        const state = await GetVPNRules();
        this.vpnRules = state;
        this.vpnRulesDraft = this.vpnDraftShape(state.draft);
        this.vpnRulesSnapshot = JSON.stringify(this.vpnRulesDraft);
        this.vpnRulesIssues = [];
        this.vpnAppendOpen = this.vpnRulesDraft.append.length > 0;
        this.vpnBulk.target = 'DIRECT';
      } catch (e) {
        this.vpnRulesError = String(e);
      } finally {
        this.vpnRulesLoading = false;
      }
    },

    async discardVPNRules() {
      if (!(await this.askConfirm('放弃所有未保存的修改？', { title: '放弃修改', confirmText: '放弃' }))) return;
      await this.fetchVPNRules();
    },

    async saveVPNRules() {
      this.vpnRulesSaving = true;
      try {
        const res = await SaveVPNRules(this.vpnRulesDraft);
        this.vpnRulesIssues = res.issues || [];
        if (this.vpnRulesIssues.length) {
          const first = this.vpnRulesIssues[0].section;
          this.vpnRulesSection = { prepend: 'rules', append: 'rules', hosts: 'hosts', fakeip: 'fakeip', dns: 'dns', tun: 'tun' }[first] || 'rules';
          if (first === 'append') this.vpnAppendOpen = true;
          this.showError(res.message || '有内容需要修改');
          return;
        }
        await this.fetchVPNRules();
        const warn = (res.warnings || []).length ? '（' + res.warnings.join('；') + '）' : '';
        this.showSuccess((res.message || '已保存') + warn);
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
      list.push({ type: 'DOMAIN-SUFFIX', value: '', target: this.vpnDefaultTarget(), noResolve: false, raw: '', note: '' });
      this.$nextTick(() => {
        const rows = document.querySelectorAll('.vpn-rule-list-' + (list === this.vpnRulesDraft.append ? 'append' : 'prepend') + ' .vpn-rule-value');
        if (rows.length) rows[rows.length - 1].focus();
      });
    },

    vpnAddRow(section) {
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
      const j = i + delta;
      if (j < 0 || j >= list.length) return;
      const [item] = list.splice(i, 1);
      list.splice(j, 0, item);
    },

    async vpnBulkAdd() {
      if (!this.vpnBulk.text.trim()) return;
      this.vpnBulk.busy = true;
      try {
        const rules = await ParseVPNRuleLines(this.vpnBulk.text, this.vpnBulk.target);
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
      return n;
    },

    vpnRestoreFakeIP(mode) {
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
      if (!st.text.trim() || st.busy) return;
      st.busy = true;
      st.error = '';
      st.preview = null;
      try {
        st.preview = await SuggestVPNRuleChange(st.text, this.vpnRulesDraft);
      } catch (e) {
        st.error = 'AI 没能给出有效修改：' + e;
      } finally {
        st.busy = false;
      }
    },

    async applyVPNRuleAI(saveNow) {
      const p = this.vpnAI.preview;
      if (!p) return;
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

    closeVPNEnhanceAI() {
      if (this.vpnEnhAI && (this.vpnEnhAI.busy || this.vpnEnhAI.applying)) return;
      this.vpnEnhAI = null;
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
      try {
        st.preview = await SuggestVPNEnhanceEdit(st.row.file, st.text);
      } catch (e) {
        st.error = 'AI 没能给出有效修改：' + e;
      } finally {
        st.busy = false;
      }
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
        if (this.vpnRules && !this.vpnRulesDirty()) this.fetchVPNRules();
        this.refreshVPNStatus();
      } catch (e) {
        st.error = '应用失败：' + e;
      } finally {
        if (this.vpnEnhAI) this.vpnEnhAI.applying = false;
      }
    },

    // ── Rule tester ──
    async runVPNRuleTest() {
      const t = this.vpnRuleTest;
      if (!t.input.trim()) return;
      t.busy = true;
      t.error = '';
      try {
        t.result = await TestVPNRule(t.input, this.vpnRulesDraft);
      } catch (e) {
        t.result = null;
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
