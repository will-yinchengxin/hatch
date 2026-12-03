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
  return {
    cfg: { directories: [], exports: [] },

    // v1.3+: data dir inventory & retention
    dataInventory: [],
    backupBusy: false,
    backupResult: null,      // ExportBackup result { path, size, numFiles }
    backupImportPath: '',
    retention: { traceRetainDays: 3, runsRetainDays: 14, runsKeepPerName: 50 },
    retentionSaving: false,

    autoLaunchEnabled: false,
    autoLaunchSaving: false,

    async toggleAutoLaunch() {
      const next = !!this.autoLaunchEnabled;
      this.autoLaunchSaving = true;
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

    async loadConfig() {
      try {
        this.cfg = await GetConfig() || { directories: [], exports: [] };
        this.aiForm = {
          enabled: !!this.cfg.ai?.enabled,
          baseUrl: this.cfg.ai?.baseUrl || 'https://api.openai.com/v1',
          apiKey: this.cfg.ai?.apiKey || '',
          model: this.cfg.ai?.model || '',
          traceRetainDays: this.cfg.ai?.traceRetainDays || 3,
        };
      } catch (e) { this.showError(`加载配置失败: ${e}`);   }
      try { this.zshrcInfo = await CheckZshrc(); } catch (_) {}
      try { this.autoLaunchEnabled = await GetAutoLaunchEnabled(); } catch (_) {
        this.autoLaunchEnabled = !!this.cfg.autoLaunch;
      }
    },

    // v1.3+: data dir inventory + retention
    async loadDataInventory() {
      try {
        this.dataInventory = (await GetAppDataInventory()) || [];
        const r = await GetRetentionPolicy();
        this.retention = {
          traceRetainDays: r.traceRetainDays || 3,
          runsRetainDays: r.runsRetainDays || 14,
          runsKeepPerName: r.runsKeepPerName || 50,
        };
      } catch (e) { this.showError(`加载数据目录失败: ${e}`); }
    },
    async saveRetention() {
      this.retentionSaving = true;
      try {
        await SaveRetentionPolicy(this.retention.traceRetainDays|0, this.retention.runsRetainDays|0, this.retention.runsKeepPerName|0);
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
      this.dataPathsSaving = true;
      try {
        await SaveAppDataPaths(
          (this.dataPathsForm.traceLogDir || '').trim(),
          (this.dataPathsForm.skillsDir   || '').trim(),
        );
        await this.loadDataPaths();
        this.showSuccess('路径配置已保存');
      } catch (e) { this.showError(`保存路径失败: ${e}`); }
      finally { this.dataPathsSaving = false; }
    },

    async resetDataPaths() {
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
        this.showSuccess(msg || '已恢复');
        this.backupImportPath = '';
        await this.loadConfig();
        await this.scanAll();
        this.loadRecentRuns();
        this.loadDataInventory();
        this.loadDataPaths();
        this.loadAIProviders();
        this.loadMemoModule();
      } catch (e) { this.showError(`恢复失败: ${e}`); }
      finally { this.backupBusy = false; }
    },
  };
}
