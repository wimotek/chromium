import React, { useCallback, useEffect, useState } from 'react';
import { Clock, HardDrive, Play, RefreshCw, Trash2 } from 'lucide-react';
import type { AuditLogEntry, BackupRecord, Language, ScheduledTask } from '../core/types';
import { useT } from '../i18n/translations';
import { apiFetch } from '../lib/api';
import { useToast } from './ToastProvider';

export function AuditTasksView({ lang }: { lang: Language }) {
  const t = useT(lang);
  const toast = useToast();

  const [auditLogs, setAuditLogs] = useState<AuditLogEntry[]>([]);
  const [policy, setPolicy] = useState({ maxRows: 5000, maxDays: 90, currentRows: 0 });
  const [tasks, setTasks] = useState<ScheduledTask[]>([]);
  const [backups, setBackups] = useState<BackupRecord[]>([]);
  const [search, setSearch] = useState('');
  const [loading, setLoading] = useState(true);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const [aud, tsk] = await Promise.all([
        apiFetch<{ logs: AuditLogEntry[]; policy: { maxRows: number; maxDays: number; currentRows: number } }>(
          `/api/audit?q=${encodeURIComponent(search)}`
        ),
        apiFetch<{ tasks: ScheduledTask[]; backups: BackupRecord[] }>('/api/tasks'),
      ]);
      setAuditLogs(aud.logs);
      setPolicy(aud.policy);
      setTasks(tsk.tasks);
      setBackups(tsk.backups);
    } catch (err: any) {
      toast.error(err.message);
    } finally {
      setLoading(false);
    }
  }, [search, toast]);

  useEffect(() => {
    void load();
  }, [load]);

  const handlePruneAudit = async () => {
    try {
      const res = await apiFetch<{ prunedCount: number; remaining: number }>('/api/audit/prune', {
        method: 'POST',
        body: { maxRows: policy.maxRows, maxDays: policy.maxDays },
      });
      toast.success(
        lang === 'zh-CN'
          ? `滚动清理完成：移除 ${res.prunedCount} 条，当前保留 ${res.remaining} 条`
          : `Rolling prune complete: ${res.prunedCount} pruned, ${res.remaining} retained`
      );
      await load();
    } catch (err: any) {
      toast.error(err.message);
    }
  };

  const handleToggleTask = async (task: ScheduledTask) => {
    try {
      await apiFetch(`/api/tasks/${task.id}`, {
        method: 'PATCH',
        body: { enabled: !task.enabled },
      });
      toast.success(
        `${task.name}: ${!task.enabled ? t('enabled') : t('disabled')}`
      );
      await load();
    } catch (err: any) {
      toast.error(err.message);
    }
  };

  const handleRunTask = async (task: ScheduledTask) => {
    try {
      const res = await apiFetch<{ task: ScheduledTask }>(`/api/tasks/${task.id}/run`, {
        method: 'POST',
      });
      toast.success(res.task.lastMessage);
      await load();
    } catch (err: any) {
      toast.error(err.message);
    }
  };

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-xl font-bold tracking-tight text-slate-900 dark:text-slate-100">
            {t('navAuditTasks')}
          </h1>
          <p className="mt-0.5 text-sm text-slate-500 dark:text-slate-400">
            {lang === 'zh-CN'
              ? '全链路不可篡改审计、滚动存储清理策略、Cron 计划任务调度与数据库备份留存'
              : 'Rolling-storage audit ledger, scheduled cron tasks, and automated database backup archives'}
          </p>
        </div>

        <button
          type="button"
          onClick={() => void load()}
          className="inline-flex items-center gap-1.5 rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-xs font-medium text-slate-800 hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200"
        >
          <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
          {t('refresh')}
        </button>
      </div>

      {/* Scheduled Tasks */}
      <section className="rounded-xl border border-slate-200 bg-white dark:border-slate-800 dark:bg-slate-900 overflow-hidden">
        <div className="flex items-center justify-between border-b border-slate-200 px-5 py-3.5 dark:border-slate-800">
          <div className="flex items-center gap-2 text-sm font-semibold text-slate-900 dark:text-slate-100">
            <Clock className="h-4 w-4 text-blue-600 dark:text-blue-400" />
            <h2>{t('scheduledTasksTitle')}</h2>
          </div>
        </div>
        <div className="divide-y divide-slate-100 dark:divide-slate-800">
          {tasks.map((task) => (
            <div key={task.id} className="flex flex-wrap items-center justify-between gap-4 px-5 py-3.5 text-xs">
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-semibold text-slate-900 dark:text-slate-100">{task.name}</span>
                  <span className="font-mono text-slate-500">cron {task.cronExpr}</span>
                  <span className="text-slate-400">·</span>
                  <span className="font-mono text-slate-500 tabular-nums">
                    retention {task.retentionDays}d · runs {task.runCount}
                  </span>
                </div>
                <div className="mt-1 text-slate-500 dark:text-slate-400">{task.lastMessage}</div>
              </div>

              <div className="flex items-center gap-2 shrink-0">
                <button
                  type="button"
                  onClick={() => void handleToggleTask(task)}
                  className={`rounded-md border px-2.5 py-1 text-xs font-medium transition-colors ${
                    task.enabled
                      ? 'border-emerald-300 bg-emerald-50 text-emerald-800 dark:border-emerald-900 dark:bg-emerald-950/40 dark:text-emerald-300'
                      : 'border-slate-300 bg-slate-50 text-slate-600 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-400'
                  }`}
                >
                  {task.enabled ? t('enabled') : t('disabled')}
                </button>
                <button
                  type="button"
                  onClick={() => void handleRunTask(task)}
                  className="inline-flex items-center gap-1 rounded-md bg-slate-900 px-3 py-1 text-xs font-medium text-white hover:bg-slate-800 dark:bg-blue-600 dark:hover:bg-blue-500"
                >
                  <Play className="h-3 w-3" />
                  {t('runTaskNow')}
                </button>
              </div>
            </div>
          ))}
        </div>
      </section>

      {/* Automated Database Backups */}
      <section className="rounded-xl border border-slate-200 bg-white dark:border-slate-800 dark:bg-slate-900 overflow-hidden">
        <div className="flex items-center gap-2 border-b border-slate-200 px-5 py-3.5 text-sm font-semibold text-slate-900 dark:border-slate-800 dark:text-slate-100">
          <HardDrive className="h-4 w-4 text-blue-600 dark:text-blue-400" />
          <h2>{t('backupsTitle')}</h2>
        </div>
        <div className="overflow-x-auto">
          <table className="w-full text-left text-xs">
            <thead>
              <tr className="border-b border-slate-100 bg-slate-50/70 text-slate-500 dark:border-slate-800 dark:bg-slate-900/60 dark:text-slate-400">
                <th className="px-5 py-2.5 font-medium">{lang === 'zh-CN' ? '备份文件名' : 'Archive File'}</th>
                <th className="px-3 py-2.5 font-medium">{lang === 'zh-CN' ? '引擎' : 'Driver'}</th>
                <th className="px-3 py-2.5 font-medium text-right">{lang === 'zh-CN' ? '体积' : 'Size'}</th>
                <th className="px-5 py-2.5 font-medium text-right">{lang === 'zh-CN' ? '创建时间' : 'Created At'}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100 dark:divide-slate-800/80">
              {backups.map((b) => (
                <tr key={b.id}>
                  <td className="px-5 py-2.5 font-mono text-slate-900 dark:text-slate-100">{b.filename}</td>
                  <td className="px-3 py-2.5 font-mono text-slate-600 dark:text-slate-300">{b.dbDriver}</td>
                  <td className="px-3 py-2.5 text-right font-mono text-slate-600 dark:text-slate-300 tabular-nums">
                    {(b.sizeBytes / 1024).toFixed(1)} KB
                  </td>
                  <td className="px-5 py-2.5 text-right font-mono text-slate-500 tabular-nums">
                    {new Date(b.createdAt).toLocaleString()}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>

      {/* Rolling Storage Audit Log */}
      <section className="rounded-xl border border-slate-200 bg-white dark:border-slate-800 dark:bg-slate-900 overflow-hidden">
        <div className="flex flex-wrap items-center justify-between gap-3 border-b border-slate-200 px-5 py-3.5 dark:border-slate-800">
          <div>
            <h2 className="text-sm font-semibold text-slate-900 dark:text-slate-100">{t('auditRollingTitle')}</h2>
            <p className="text-xs text-slate-500 dark:text-slate-400 font-mono tabular-nums">
              {policy.currentRows} / {policy.maxRows} rows · {policy.maxDays} days rolling cap
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <input
              type="search"
              aria-label="Filter audit logs"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder={lang === 'zh-CN' ? '检索操作人 / 动作 / 目标' : 'Filter actor, action, target...'}
              className="w-52 rounded-lg border border-slate-300 bg-white px-3 py-1.5 text-xs dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
            />
            <button
              type="button"
              onClick={() => void handlePruneAudit()}
              className="inline-flex items-center gap-1.5 rounded-lg border border-slate-300 bg-white px-3 py-1.5 text-xs font-medium text-slate-700 hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200"
            >
              <Trash2 className="h-3.5 w-3.5" />
              {t('runPruneNow')}
            </button>
          </div>
        </div>

        <div className="overflow-x-auto">
          <table className="w-full text-left text-xs">
            <thead>
              <tr className="border-b border-slate-100 bg-slate-50/70 text-slate-500 dark:border-slate-800 dark:bg-slate-900/60 dark:text-slate-400">
                <th className="px-5 py-2.5 font-medium">{lang === 'zh-CN' ? '操作人' : 'Actor'}</th>
                <th className="px-3 py-2.5 font-medium">{lang === 'zh-CN' ? '动作' : 'Action'}</th>
                <th className="px-3 py-2.5 font-medium">{lang === 'zh-CN' ? '详情' : 'Detail'}</th>
                <th className="px-3 py-2.5 font-medium">IP</th>
                <th className="px-5 py-2.5 font-medium text-right">{lang === 'zh-CN' ? '时间' : 'Time'}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100 dark:divide-slate-800/80">
              {auditLogs.slice(0, 40).map((log) => (
                <tr key={log.id} className="hover:bg-slate-50/60 dark:hover:bg-slate-800/40">
                  <td className="px-5 py-2.5 font-medium text-slate-900 dark:text-slate-100 whitespace-nowrap">
                    {log.actor} <span className="font-mono text-[11px] text-slate-400">({log.actorRole})</span>
                  </td>
                  <td className="px-3 py-2.5 font-mono text-slate-700 dark:text-slate-300 whitespace-nowrap">
                    {log.action}
                  </td>
                  <td className="px-3 py-2.5 text-slate-600 dark:text-slate-400 max-w-md truncate">
                    {log.detail}
                  </td>
                  <td className="px-3 py-2.5 font-mono text-slate-500 whitespace-nowrap">{log.ip}</td>
                  <td className="px-5 py-2.5 text-right font-mono text-slate-500 tabular-nums whitespace-nowrap">
                    {new Date(log.createdAt).toLocaleString()}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>
    </div>
  );
}
