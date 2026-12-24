import {
  CheckZshrc,
  CleanupDataDir,
  ExportBackup,
  GetAppDataInventory,
  GetAppDataPaths,
  GetAutoLaunchEnabled,
  GetConfig,
  GetRetentionPolicy,
  ImportBackup,
  OpenFile,
  SaveAppDataPaths,
  SaveRetentionPolicy,
  SetAutoLaunchEnabled,
} from '../api.js';

export function settingsState() {
  let autoLaunchRevision = 0;
  return {
    cfg: { directories: [], exports: [] },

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
      const next = !!this.autoLaunchEnabled;
      this.autoLaunchSaving = true;
      autoLaunchRevision++;
      try {
        await SetAutoLaunchEnabled(next);
        this.autoLaunchEnabled = await GetAutoLaunchEnabled();
        this.cfg.autoLaunch = this.autoLaunchEnabled;
        this.showSuccess(this.autoLaunchEnabled ? '开机自启已开启' : '开机自启已关闭');
      } catch (e) {
        this.autoLaunchEnabled = !next;
        this.showError(`设置开机自启失败: ${e}`);
      } finally {
        this.autoLaunchSaving = false;
      }
    },

    // App data paths config
    dataPaths: {},           // AppDataPaths from Go
    dataPathsForm: { traceLogDir: '', skillsDir: '' },
    dataPathsSaving: false,

    async loadConfig({ basic = false } = {}) {
      try {
        const config = await GetConfig();
        if (this.rootDestroyed) return;
        this.cfg = config || { directories: [], exports: [] };
        if (basic) this.autoLaunchEnabled = !!this.cfg.autoLaunch;
        this.aiForm = {
          enabled: !!this.cfg.ai?.enabled,
          baseUrl: this.cfg.ai?.baseUrl || 'https://api.openai.com/v1',
          apiKey: this.cfg.ai?.apiKey || '',
          model: this.cfg.ai?.model || '',
          traceRetainDays: this.cfg.ai?.traceRetainDays || 3,
        };
      } catch (e) { this.showError(`加载配置失败: ${e}`);   }
      if (!basic && !this.rootDestroyed) await this.loadConfigExtras();
    },

    async loadConfigExtras() {
      const revision = autoLaunchRevision;
      await Promise.allSettled([
        Promise.resolve().then(CheckZshrc).then(info => {
          if (!this.rootDestroyed) this.zshrcInfo = info;
        }),
        Promise.resolve().then(GetAutoLaunchEnabled).catch(() => !!this.cfg.autoLaunch).then(enabled => {
          if (!this.rootDestroyed && !this.autoLaunchSaving && revision === autoLaunchRevision) this.autoLaunchEnabled = enabled;
        }),
      ]);
    },

    // v1.3+: data dir inventory + retention
    get retentionDirty() {
      return !!this.retentionSnapshot && JSON.stringify(this.retention) !== this.retentionSnapshot;
    },

    async loadDataInventory() {
      if (this.dataInventoryLoading) return;
      this.dataInventoryLoading = true;
      this.dataInventoryError = '';
      try {
        const [inventory, policy] = await Promise.allSettled([GetAppDataInventory(), GetRetentionPolicy()]);
        if (inventory.status === 'fulfilled') this.dataInventory = inventory.value || [];
        else this.dataInventoryError = `加载存储清单失败：${inventory.reason}`;

        if (policy.status === 'rejected') this.showError(`加载保留策略失败: ${policy.reason}`);
        else if (policy.value && !this.retentionDirty) {
          const r = policy.value;
          this.retention = {
            traceRetainDays: r.traceRetainDays || 3,
            runsRetainDays: r.runsRetainDays || 14,
            runsKeepPerName: r.runsKeepPerName || 50,
          };
          this.retentionSnapshot = JSON.stringify(this.retention);
        }
      } finally { this.dataInventoryLoading = false; }
    },
    async saveRetention() {
      if (!this.retentionSnapshot || this.retentionSaving || this.dataInventoryLoading) return;
      const policy = { ...this.retention };
      this.retentionSaving = true;
      try {
        await SaveRetentionPolicy(policy.traceRetainDays|0, policy.runsRetainDays|0, policy.runsKeepPerName|0);
        this.retentionSnapshot = JSON.stringify(policy);
        this.showSuccess('保留策略已保存并立即应用。');
        await this.loadDataInventory();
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
    async loadDataPaths() {
      try {
        this.dataPaths = await GetAppDataPaths();
        this.dataPathsForm = {
          traceLogDir: this.dataPaths.traceLogDir || '',
          skillsDir: this.dataPaths.skillsDir || '',
        };
      } catch (_) {}
    },

    async saveDataPaths() {
      if (this.dataPathsSaving) return;
      this.dataPathsSaving = true;
      try {
        const traceDir = (this.dataPathsForm.traceLogDir || '').trim();
        const skillsDir = (this.dataPathsForm.skillsDir || '').trim();
        await SaveAppDataPaths(traceDir, skillsDir);
        if (traceDir !== (this.dataPaths.traceLogDir || '')) this.clearAITraceState();
        if (skillsDir !== (this.dataPaths.skillsDir || '')) {
          this.clearSkillReads();
          this.loadSkills();
        }
        await this.loadDataPaths();
        this.showSuccess('路径配置已保存');
      } catch (e) { this.showError(`保存路径失败: ${e}`); }
      finally { this.dataPathsSaving = false; }
    },

    async resetDataPaths() {
      if (this.dataPathsSaving) return;
      if (!(await this.askConfirm('要将 AI 调用日志与 Skills 的存储路径恢复为默认路径吗？', { title: '恢复默认路径', confirmText: '恢复默认' }))) return;
      this.dataPathsForm = { traceLogDir: '', skillsDir: '' };
      await this.saveDataPaths();
    },

    async exportHatchBackup() {
      this.backupBusy = true;
      try {
        this.backupResult = await ExportBackup('');
        this.showSuccess('备份已导出');
      } catch (e) { this.showError(`导出失败: ${e}`); }
      finally { this.backupBusy = false; }
    },

    async importHatchBackup() {
      const path = this.backupImportPath.trim();
      if (!path) return;
      if (!(await this.askConfirm(`用「${path}」恢复 Hatch 配置、脚本缓存、Skills、备忘录、附件及 MCP 暂存？当前配置、脚本缓存和备忘录记录会先备份。`, { title: '从备份恢复', confirmText: '恢复' }))) return;
      this.backupBusy = true;
      try {
        const msg = await ImportBackup(path);
        this.clearAITraceState();
        this.clearSkillReads();
        this.clearHookReads();
        this.clearVPNReads();
        this.showSuccess(msg || '已恢复');
        this.backupImportPath = '';
        await this.loadConfig();
        await this.scanAll();
        this.loadRecentRuns();
        this.loadDataInventory();
        this.loadDataPaths();
        this.loadAIProviders();
        this.clearMemoReads();
        this.loadMemoModule();
      } catch (e) { this.showError(`恢复失败: ${e}`); }
      finally { this.backupBusy = false; }
    },
  };
}
