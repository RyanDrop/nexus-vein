import { Injectable, computed, signal } from '@angular/core';
import { Analysis, Draft, RunState, Snapshot } from './model';

export class ApiError extends Error {
  constructor(message: string, readonly status: number) { super(message); }
}

// api calls the local server and returns null for 204 No Content.
export async function api<T>(method: string, url: string, body?: unknown): Promise<T | null> {
  let response: Response;
  try {
    response = await fetch(url, {
      method,
      headers: body === undefined ? undefined : { 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  } catch {
    throw new ApiError('O NexusVein local não respondeu. Confira se o comando nexusvein ui continua aberto.', 0);
  }
  if (response.status === 204) return null;
  const data = await response.json().catch(() => ({}));
  if (!response.ok) throw new ApiError(data.error || 'Não foi possível concluir a operação.', response.status);
  return data as T;
}
export const message = (error: unknown) => error instanceof Error ? error.message : 'Não foi possível concluir a operação.';

export interface Crumb { t: string; href?: string }
export type Page =
  | { kind: 'list' }
  | { kind: 'edit'; id: string | null; fix: boolean }
  | { kind: 'run'; id: string; fresh: boolean }
  | { kind: 'canvas'; id: string; gaps: boolean };

const ID = '(a[0-9a-f]{16})';

// Nav is a hash router: the app has four screens and no server-side routes.
@Injectable({ providedIn: 'root' })
export class Nav {
  readonly hash = signal(location.hash);
  readonly page = computed<Page>(() => {
    const [path, query = ''] = (this.hash().replace(/^#/, '') || '/').split('?');
    let m: RegExpMatchArray | null;
    if (path === '/nova') return { kind: 'edit', id: null, fix: false };
    if ((m = path.match(new RegExp(`^/a/${ID}/editar$`)))) return { kind: 'edit', id: m[1], fix: query === 'corrigir' };
    if ((m = path.match(new RegExp(`^/a/${ID}/execucao$`)))) return { kind: 'run', id: m[1], fresh: query === 'nova' };
    if ((m = path.match(new RegExp(`^/a/${ID}$`)))) return { kind: 'canvas', id: m[1], gaps: query === 'lacunas' };
    return { kind: 'list' };
  });
  // key changes whenever the screen or the analysis changes, so pages start fresh.
  readonly key = computed(() => { const p = this.page(); return p.kind + ':' + ('id' in p ? p.id : '') + ':' + this.hash().includes('?'); });
  readonly crumbs = signal<Crumb[]>([]);
  constructor() { addEventListener('hashchange', () => this.hash.set(location.hash)); }
  go(hash: string) { location.hash = hash; }
  // replace changes the address without creating a screen in the history.
  replace(hash: string) { history.replaceState(null, '', hash); }
  title(t: string, crumbs: Crumb[]) { document.title = t + ' · NexusVein'; this.crumbs.set(crumbs); }
}

export interface Toast { msg: string; undo?: () => void; id: number }

@Injectable({ providedIn: 'root' })
export class Toasts {
  readonly current = signal<Toast | null>(null);
  private timer = 0;
  private seq = 0;
  show(msg: string, undo?: () => void) {
    clearTimeout(this.timer);
    this.current.set({ msg, undo, id: ++this.seq });
    this.timer = setTimeout(() => this.current.set(null), undo ? 7000 : 4000);
  }
  undo() { const t = this.current(); this.current.set(null); t?.undo?.(); }
}

@Injectable({ providedIn: 'root' })
export class Analyses {
  readonly list = signal<Analysis[] | null>(null);
  readonly error = signal('');
  async load() {
    try {
      this.list.set(await api<Analysis[]>('GET', '/api/analyses') ?? []);
      this.error.set('');
    } catch (error) { this.error.set(message(error)); }
  }
  async get(id: string) {
    if (!this.list()) await this.load();
    return this.list()?.find(a => a.id === id) ?? null;
  }
  async save(id: string | null, draft: Draft) {
    const saved = id ? await api<Analysis>('PUT', `/api/analyses/${id}`, draft) : await api<Analysis>('POST', '/api/analyses', draft);
    await this.load();
    return saved!;
  }
  async remove(id: string) {
    await api('DELETE', `/api/analyses/${id}`);
    this.list.update(list => list?.filter(a => a.id !== id) ?? null);
  }
  snapshot(id: string) { return api<Snapshot>('GET', `/api/analyses/${id}/snapshot`); }
}

// Runs follows the single background run of the local server. It polls only
// while a run is in progress.
@Injectable({ providedIn: 'root' })
export class Runs {
  readonly state = signal<RunState | null>(null);
  // viewing is the analysis whose run screen is open; it hides the top bar chip.
  readonly viewing = signal<string | null>(null);
  readonly done = computed(() => this.state()?.jobs.filter(j => j.state === 'ok' || j.state === 'err').length ?? 0);
  private timer = 0;
  constructor(private readonly analyses: Analyses, private readonly toasts: Toasts) { void this.refresh(); }

  running(id?: string) { const s = this.state(); return !!s && s.state === 'running' && (!id || s.analysis === id); }

  async start(id: string) {
    const state = await api<RunState>('POST', `/api/analyses/${id}/run`);
    this.state.set(state);
    this.schedule();
    return state!;
  }
  async cancel() { await api('DELETE', '/api/run'); await this.refresh(); }

  async refresh() {
    clearTimeout(this.timer);
    const before = this.state();
    let next: RunState | null;
    try { next = await api<RunState>('GET', '/api/run'); } catch { this.schedule(2000); return; }
    this.state.set(next);
    if (before?.state === 'running' && next && next.state !== 'running') this.finished(next);
    if (next?.state === 'running') this.schedule();
  }
  private schedule(delay = 400) { clearTimeout(this.timer); this.timer = setTimeout(() => void this.refresh(), delay); }
  private finished(run: RunState) {
    void this.analyses.load();
    if (this.viewing() === run.analysis) return;
    const failed = run.jobs.filter(j => j.state === 'err').length;
    const text = run.state === 'cancelled' ? `${run.name}: análise cancelada.`
      : run.state === 'failed' ? `${run.name}: a análise falhou. ${run.error ?? ''}`
      : failed ? `${run.name}: análise concluída com ${failed === 1 ? '1 falha' : failed + ' falhas'}.`
      : `${run.name}: análise concluída.`;
    this.toasts.show(text.trim());
  }
}

@Injectable({ providedIn: 'root' })
export class Theme {
  private readonly media = matchMedia('(prefers-color-scheme: dark)');
  private readonly choice = signal<'light' | 'dark' | null>(this.saved());
  private readonly system = signal(this.media.matches);
  readonly dark = computed(() => this.choice() ? this.choice() === 'dark' : this.system());
  constructor() {
    this.media.addEventListener('change', e => this.system.set(e.matches));
    const c = this.choice();
    if (c) document.documentElement.dataset['theme'] = c;
  }
  toggle() {
    const next = this.dark() ? 'light' : 'dark';
    this.choice.set(next);
    document.documentElement.dataset['theme'] = next;
    try { localStorage.setItem('nexusvein-theme', next); } catch { /* storage blocked */ }
  }
  private saved() {
    try { const t = localStorage.getItem('nexusvein-theme'); return t === 'light' || t === 'dark' ? t : null; } catch { return null; }
  }
}

// Shell carries the canvas controls that live in the top bar.
@Injectable({ providedIn: 'root' })
export class Shell {
  readonly query = signal('');
  readonly warnings = signal<number | null>(null);
  readonly warnOpen = signal(0);
}
