import React, { useCallback, useEffect, useState } from 'react';
import {
  BarChart3,
  Clock,
  Globe,
  LogOut,
  Menu,
  Moon,
  QrCode,
  ScanLine,
  Settings,
  ShieldAlert,
  ShieldCheck,
  Sun,
  Users,
  Webhook,
  X,
} from 'lucide-react';
import type { Language, SystemSettings, ThemeMode, UserAccount } from './core/types';
import { useT } from './i18n/translations';
import { apiFetch, setAuthToken } from './lib/api';
import { AuditTasksView } from './components/AuditTasksView';
import { CodesView } from './components/CodesView';
import { DashboardView } from './components/DashboardView';
import { IntegrationsView } from './components/IntegrationsView';
import { PublicGateway } from './components/PublicGateway';
import { RiskCenterView } from './components/RiskCenterView';
import { SettingsView } from './components/SettingsView';
import { SetupWizard } from './components/SetupWizard';
import { SimulationBar } from './components/SimulationBar';
import { ToastProvider, useToast } from './components/ToastProvider';
import { UsersView } from './components/UsersView';
import { VerifyWorkbenchView } from './components/VerifyWorkbenchView';

interface BootstrapData {
  initialized: boolean;
  simulationMode: boolean;
  siteName: string;
  issuerUrl: string;
  allowRegistration: boolean;
  wimotekEnabled: boolean;
  geoPresets: Array<{ ip: string; label: string }>;
  demoSamples: {
    freshGenuine: string | null;
    repeatRisk: string | null;
    unactivated: string | null;
    revoked: string | null;
    forgedExample: string;
  };
}

type NavKey =
  | 'dashboard'
  | 'verify'
  | 'codes'
  | 'risk'
  | 'users'
  | 'integrations'
  | 'audit'
  | 'settings';

function AppInner() {
  const [lang, setLang] = useState<Language>('zh-CN');
  const [theme, setTheme] = useState<ThemeMode>('light');
  const [bootstrap, setBootstrap] = useState<BootstrapData | null>(null);
  const [user, setUser] = useState<UserAccount | null>(null);
  const [activeNav, setActiveNav] = useState<NavKey>('dashboard');
  const [mobileMenuOpen, setMobileMenuOpen] = useState(false);
  const [initialVerifyCode, setInitialVerifyCode] = useState<string | undefined>(undefined);

  const t = useT(lang);
  const toast = useToast();

  // Sync Tailwind v4 dark class & HTML lang attribute
  useEffect(() => {
    const root = document.documentElement;
    if (theme === 'dark') root.classList.add('dark');
    else root.classList.remove('dark');
  }, [theme]);

  useEffect(() => {
    document.documentElement.lang = lang;
  }, [lang]);

  const fetchBootstrap = useCallback(async () => {
    try {
      const data = await apiFetch<BootstrapData>('/api/system/bootstrap');
      setBootstrap(data);
      return data;
    } catch (err: any) {
      toast.error(err.message || 'Failed to reach server');
      return null;
    }
  }, [toast]);

  useEffect(() => {
    const params = new URLSearchParams(window.location.search);
    const verifyParam = params.get('verify');
    if (verifyParam) setInitialVerifyCode(verifyParam);

    void (async () => {
      const data = await fetchBootstrap();
      if (data && data.initialized && params.get('autostart') === '1' && data.simulationMode) {
        try {
          const auth = await apiFetch<{ token: string; user: UserAccount }>('/api/sim/quick-login', {
            method: 'POST',
            body: { role: 'super_admin' },
          });
          setAuthToken(auth.token);
          setUser(auth.user);
        } catch {
          // Stay on public gateway
        }
      }
    })();
  }, [fetchBootstrap]);

  const handleLogout = async () => {
    try {
      await apiFetch('/api/auth/logout', { method: 'POST' });
    } catch {
      // Ignore network errors on sign out
    }
    setAuthToken(null);
    setUser(null);
    setActiveNav('dashboard');
    toast.info(lang === 'zh-CN' ? '已安全退出登录' : 'Signed out');
  };

  if (!bootstrap) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-slate-50 text-sm text-slate-500 dark:bg-slate-950 dark:text-slate-400">
        {t('loading')}
      </div>
    );
  }

  const navItems: Array<{ key: NavKey; label: string; icon: React.ReactNode }> = [
    { key: 'dashboard', label: t('navDashboard'), icon: <BarChart3 className="h-4 w-4 shrink-0" /> },
    { key: 'verify', label: t('navVerify'), icon: <ScanLine className="h-4 w-4 shrink-0" /> },
    { key: 'codes', label: t('navCodes'), icon: <QrCode className="h-4 w-4 shrink-0" /> },
    { key: 'risk', label: t('navRisk'), icon: <ShieldAlert className="h-4 w-4 shrink-0" /> },
    { key: 'users', label: t('navUsers'), icon: <Users className="h-4 w-4 shrink-0" /> },
    { key: 'integrations', label: t('navIntegrations'), icon: <Webhook className="h-4 w-4 shrink-0" /> },
    { key: 'audit', label: t('navAuditTasks'), icon: <Clock className="h-4 w-4 shrink-0" /> },
    { key: 'settings', label: t('navSettings'), icon: <Settings className="h-4 w-4 shrink-0" /> },
  ];

  // Mode 1: Uninitialized -> First-Run Setup Wizard
  if (!bootstrap.initialized) {
    return (
      <div className="min-h-screen bg-slate-50 dark:bg-slate-950">
        <SimulationBar
          lang={lang}
          currentUser={user}
          inWizard={true}
          onAuthenticated={(u) => setUser(u)}
          onToggleWizard={() => void fetchBootstrap()}
        />
        <SetupWizard
          lang={lang}
          onComplete={(u) => {
            setUser(u);
            void fetchBootstrap();
          }}
        />
      </div>
    );
  }

  // Mode 2: Unauthenticated -> Public Anti-Counterfeit Verification & Enterprise Login Gateway
  if (!user) {
    return (
      <div className="min-h-screen bg-slate-50 dark:bg-slate-950">
        <SimulationBar
          lang={lang}
          currentUser={null}
          inWizard={false}
          onAuthenticated={(u) => setUser(u)}
          onToggleWizard={() => void fetchBootstrap()}
        />
        <PublicGateway
          lang={lang}
          setLang={setLang}
          theme={theme}
          setTheme={setTheme}
          allowRegistration={bootstrap.allowRegistration}
          wimotekEnabled={bootstrap.wimotekEnabled}
          initialVerifyCode={initialVerifyCode}
          demoSamples={bootstrap.demoSamples}
          onAuthenticated={(u) => setUser(u)}
        />
      </div>
    );
  }

  // Mode 3: Authenticated Enterprise Console
  const activeItem = navItems.find((i) => i.key === activeNav);

  return (
    <div className="flex min-h-screen flex-col bg-slate-50 dark:bg-slate-950">
      <SimulationBar
        lang={lang}
        currentUser={user}
        inWizard={false}
        onAuthenticated={(u) => setUser(u)}
        onToggleWizard={() => void fetchBootstrap()}
      />

      <div className="flex flex-1 min-h-0">
        {/* Desktop Sidebar */}
        <aside className="hidden w-60 shrink-0 flex-col border-r border-slate-200 bg-white dark:border-slate-800 dark:bg-slate-900 lg:flex">
          <div className="flex h-14 items-center gap-2.5 border-b border-slate-200 px-5 dark:border-slate-800">
            <ShieldCheck className="h-5 w-5 shrink-0 text-blue-700 dark:text-blue-400" />
            <span className="truncate font-display text-sm font-bold tracking-tight text-slate-900 dark:text-slate-100">
              {bootstrap.siteName === 'SN Anti-Counterfeit Platform' ? t('appTitle') : bootstrap.siteName}
            </span>
          </div>

          <nav aria-label="Main navigation" className="flex-1 space-y-1 p-3">
            {navItems.map((item) => {
              const active = activeNav === item.key;
              return (
                <button
                  key={item.key}
                  type="button"
                  onClick={() => setActiveNav(item.key)}
                  className={`flex w-full items-center gap-2.5 rounded-lg px-3 py-2 text-left text-sm font-medium transition-colors whitespace-nowrap ${
                    active
                      ? 'bg-blue-50 text-blue-800 dark:bg-blue-950/60 dark:text-blue-200'
                      : 'text-slate-600 hover:bg-slate-100 hover:text-slate-900 dark:text-slate-400 dark:hover:bg-slate-800/70 dark:hover:text-slate-100'
                  }`}
                >
                  {item.icon}
                  <span className="truncate">{item.label}</span>
                </button>
              );
            })}
          </nav>

          <div className="border-t border-slate-200 p-4 dark:border-slate-800">
            <div className="truncate text-xs font-semibold text-slate-900 dark:text-slate-100">
              {user.displayName}
            </div>
            <div className="mt-0.5 truncate font-mono text-[11px] text-slate-500 dark:text-slate-400">
              {user.role} · @{user.username}
            </div>
            <button
              type="button"
              onClick={() => void handleLogout()}
              className="mt-3 inline-flex w-full items-center justify-center gap-1.5 rounded-lg border border-slate-200 bg-white px-3 py-1.5 text-xs font-medium text-slate-700 transition-colors hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200 dark:hover:bg-slate-700"
            >
              <LogOut className="h-3.5 w-3.5" />
              {t('logout')}
            </button>
          </div>
        </aside>

        {/* Mobile Drawer */}
        {mobileMenuOpen && (
          <div className="fixed inset-0 z-50 flex lg:hidden">
            <div
              className="fixed inset-0 bg-slate-950/50 backdrop-blur-xs"
              onClick={() => setMobileMenuOpen(false)}
            />
            <div className="relative z-10 flex w-64 flex-col bg-white shadow-xl dark:bg-slate-900">
              <div className="flex h-14 items-center justify-between border-b border-slate-200 px-4 dark:border-slate-800">
                <span className="font-display text-sm font-bold text-slate-900 dark:text-slate-100">
                  {t('appTitle')}
                </span>
                <button
                  type="button"
                  aria-label="Close navigation menu"
                  onClick={() => setMobileMenuOpen(false)}
                  className="rounded p-1.5 text-slate-500"
                >
                  <X className="h-5 w-5" />
                </button>
              </div>
              <nav className="flex-1 space-y-1 p-3">
                {navItems.map((item) => (
                  <button
                    key={item.key}
                    type="button"
                    onClick={() => {
                      setActiveNav(item.key);
                      setMobileMenuOpen(false);
                    }}
                    className={`flex w-full items-center gap-2.5 rounded-lg px-3 py-2.5 text-left text-sm font-medium ${
                      activeNav === item.key
                        ? 'bg-blue-50 text-blue-800 dark:bg-blue-950/60 dark:text-blue-200'
                        : 'text-slate-600 dark:text-slate-300'
                    }`}
                  >
                    {item.icon}
                    <span>{item.label}</span>
                  </button>
                ))}
              </nav>
              <div className="border-t border-slate-200 p-4 dark:border-slate-800">
                <button
                  type="button"
                  onClick={() => void handleLogout()}
                  className="inline-flex w-full items-center justify-center gap-1.5 rounded-lg border border-slate-200 py-2 text-xs font-medium text-slate-700 dark:border-slate-700 dark:text-slate-200"
                >
                  <LogOut className="h-3.5 w-3.5" />
                  {t('logout')}
                </button>
              </div>
            </div>
          </div>
        )}

        {/* Right Workspace Column */}
        <div className="flex min-w-0 flex-1 flex-col">
          {/* Top Header */}
          <header className="flex h-14 shrink-0 items-center justify-between gap-4 border-b border-slate-200 bg-white px-4 dark:border-slate-800 dark:bg-slate-900 sm:px-6">
            <div className="flex items-center gap-3 min-w-0">
              <button
                type="button"
                aria-label="Open navigation menu"
                onClick={() => setMobileMenuOpen(true)}
                className="rounded-lg border border-slate-200 p-1.5 text-slate-600 lg:hidden dark:border-slate-700 dark:text-slate-300"
              >
                <Menu className="h-4 w-4" />
              </button>
              <div className="flex items-center gap-2 text-sm text-slate-500 dark:text-slate-400 truncate">
                <span className="hidden sm:inline">SN</span>
                <span className="hidden sm:inline" aria-hidden="true">/</span>
                <span className="font-semibold text-slate-900 dark:text-slate-100 truncate">
                  {activeItem?.label}
                </span>
              </div>
            </div>

            <div className="flex items-center gap-2 shrink-0">
              <div className="flex items-center rounded-lg border border-slate-200 bg-slate-50 p-0.5 dark:border-slate-700 dark:bg-slate-800">
                <Globe className="mx-1.5 hidden h-3.5 w-3.5 text-slate-400 sm:block" aria-hidden="true" />
                {(['zh-CN', 'en-US', 'ja-JP'] as Language[]).map((l) => (
                  <button
                    key={l}
                    type="button"
                    onClick={() => setLang(l)}
                    className={`rounded-md px-2 py-1 text-xs font-medium transition-colors whitespace-nowrap ${
                      lang === l
                        ? 'bg-white text-slate-900 shadow-xs dark:bg-slate-700 dark:text-white'
                        : 'text-slate-600 hover:text-slate-900 dark:text-slate-400'
                    }`}
                  >
                    {l === 'zh-CN' ? '中文' : l === 'en-US' ? 'EN' : '日本語'}
                  </button>
                ))}
              </div>

              <button
                type="button"
                aria-label={theme === 'dark' ? t('themeLight') : t('themeDark')}
                onClick={() => setTheme(theme === 'dark' ? 'light' : 'dark')}
                className="inline-flex h-8 w-8 items-center justify-center rounded-lg border border-slate-200 bg-white text-slate-600 transition-colors hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300"
              >
                {theme === 'dark' ? <Sun className="h-4 w-4" /> : <Moon className="h-4 w-4" />}
              </button>
            </div>
          </header>

          {/* Main Content Viewport */}
          <main className="flex-1 overflow-y-auto px-4 py-6 sm:px-6 lg:px-8">
            <div className="mx-auto max-w-[1280px]">
              {activeNav === 'dashboard' && (
                <DashboardView lang={lang} onNavigate={(k) => setActiveNav(k as NavKey)} />
              )}
              {activeNav === 'verify' && (
                <VerifyWorkbenchView
                  lang={lang}
                  geoPresets={bootstrap.geoPresets}
                  demoSamples={bootstrap.demoSamples}
                />
              )}
              {activeNav === 'codes' && <CodesView lang={lang} />}
              {activeNav === 'risk' && <RiskCenterView lang={lang} />}
              {activeNav === 'users' && (
                <UsersView
                  lang={lang}
                  currentUser={user}
                  onRegistrationToggle={(val) =>
                    setBootstrap((prev) => (prev ? { ...prev, allowRegistration: val } : prev))
                  }
                />
              )}
              {activeNav === 'integrations' && <IntegrationsView lang={lang} />}
              {activeNav === 'audit' && <AuditTasksView lang={lang} />}
              {activeNav === 'settings' && (
                <SettingsView
                  lang={lang}
                  onSettingsUpdated={(s: SystemSettings) =>
                    setBootstrap((prev) =>
                      prev
                        ? {
                            ...prev,
                            siteName: s.siteName,
                            issuerUrl: s.issuerUrl,
                            allowRegistration: s.allowRegistration,
                            wimotekEnabled: s.oauth.wimotekEnabled,
                          }
                        : prev
                    )
                  }
                />
              )}
            </div>
          </main>
        </div>
      </div>
    </div>
  );
}

export default function App() {
  return (
    <ToastProvider>
      <AppInner />
    </ToastProvider>
  );
}
