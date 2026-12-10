import { NgTemplateOutlet } from '@angular/common';
import { Component, DestroyRef, Injector, afterNextRender, computed, effect, inject, input, signal } from '@angular/core';
import { Coverage } from './coverage';
import { when } from './list';
import { Analysis, RunJob, RunState, Snapshot, noRoutes, plural, reason } from './model';
import { Analyses, ApiError, Nav, Page, Runs, Toasts, message } from './services';
import { Wiring } from './wiring';
import { McpPanel } from './mcp';

// summarize counts what the canvas will show, grouping gaps by reason.
export function summarize(s: Snapshot) {
  const out = { routes: s.routes.length, resolved: 0, partial: 0, unresolved: 0, tables: 0, warnings: (s.diagnostics ?? []).length, ddl: 0,
    gaps: [] as { reason: string; n: number }[], empty: s.routes.length ? '' : noRoutes(s.repositories) };
  const gaps = new Map<string, number>();
  for (const r of s.routes) {
    out[r.coverage === 'resolved' ? 'resolved' : r.coverage === 'partial' ? 'partial' : 'unresolved']++;
    out.warnings += (r.diagnostics ?? []).length;
    if (r.coverage !== 'resolved') for (const why of new Set((r.diagnostics ?? []).map(d => reason(d.message)))) gaps.set(why, (gaps.get(why) ?? 0) + 1);
  }
  const dbs = s.version === 1 ? [{ catalog: s.catalog }] : s.databases ?? [];
  for (const db of dbs) {
    out.ddl += (db.catalog?.diagnostics ?? []).length;
    for (const schema of db.catalog?.schemas ?? []) out.tables += schema.tables.length;
  }
  out.gaps = [...gaps].map(([reason, n]) => ({ reason, n })).sort((a, b) => b.n - a.n);
  return out;
}

@Component({
  selector: 'nv-run',
  imports: [Wiring, Coverage, NgTemplateOutlet, McpPanel],
  template: `
@if (!analysis()) {
  <div class="wrap"><div class="listbox empty"><p>{{ missing() ? 'Análise não encontrada.' : 'Carregando…' }}</p>@if (missing()) { <p class="cta"><a class="btn" href="#/">Voltar às análises</a></p> }</div></div>
} @else {
@let a = analysis()!;
@let run = mine();
<div class="wrap">
  <div class="ph1"><div><h1>{{ a.name }}</h1>
    <p>Lê os DDLs de cada banco e depois percorre os repositórios ligados a eles. Você pode sair desta tela: a análise continua e o andamento aparece na barra superior.</p>
    <div class="statusline" role="status" [class]="'statusline ' + status().c">{{ status().t }}</div></div>
    <div class="acts">
      @if (run?.state === 'running') {
        <button type="button" class="btn danger" [disabled]="cancelling()" (click)="cancel()">Cancelar análise</button>
      } @else {
        <a class="btn" [href]="'#/a/' + a.id + '/editar'">Editar entradas</a>
        @if (!run || run.state !== 'running') { <button type="button" class="btn" [disabled]="starting() || runs.running()" (click)="start()">Analisar de novo</button> }
        @if (a.last_run?.summary?.routes) { <a class="btn primary" [href]="'#/a/' + a.id">Abrir canvas</a> }
      }
    </div></div>
  @if (run) {
    <div class="run">
      <section class="jobs" aria-label="Etapas da análise">
        <h2 class="cap">Bancos · {{ dbJobs().length }}</h2>
        @for (j of dbJobs(); track j.key) { <ng-container *ngTemplateOutlet="row; context: { $implicit: j }"/> }
        <h2 class="cap">Repositórios · {{ repoJobs().length }}</h2>
        @for (j of repoJobs(); track j.key) { <ng-container *ngTemplateOutlet="row; context: { $implicit: j }"/> }
      </section>
      <div class="side">
        <section class="pane board" aria-labelledby="p-rl"><div class="pane-h"><h2 class="cap" id="p-rl">Ligações</h2><small>{{ plural(links(), 'ligação', 'ligações') }}</small></div>
          <nv-wiring [dbs]="wireDbs()" [repos]="wireRepos()" mode="run" [states]="repoStates()"/></section>
        <section class="pane sum" aria-labelledby="p-sum">
          @if (run.state === 'running') {
            <h2 class="cap" id="p-sum">Progresso</h2>
            <dl><dt>Etapas concluídas</dt><dd>{{ runs.done() }} de {{ run.jobs.length }}</dd><dt>Falhas</dt><dd>{{ failed() }}</dd></dl>
          } @else if (result(); as r) {
            <h2 class="cap" id="p-sum">Resultado</h2>
            @if (r.routes) {
              <div class="big">{{ round(r.resolved / r.routes * 100) }}%<small>das rotas resolvidas</small></div>
              <nv-coverage [s]="r" [wide]="true"/>
            } @else {
              <p class="norote"><b>Nenhuma rota reconhecida.</b> {{ r.empty }}</p>
            }
            <dl><dt>Rotas</dt><dd>{{ r.routes }}</dd><dt>Tabelas no catálogo</dt><dd>{{ r.tables }}</dd><dt>Avisos do código</dt><dd>{{ r.warnings }}</dd>
              <dt>Trechos do DDL fora do catálogo</dt><dd>{{ r.ddl }}</dd>
              @if (failed()) { <dt>Etapas com falha</dt><dd class="bad">{{ failed() }}</dd> }</dl>
            @if (r.gaps.length) {
              <h2 class="cap gaps-h">Lacunas por motivo</h2>
              <ul class="gaps">@for (g of r.gaps; track g.reason) { <li><span>{{ g.reason }}</span><b>{{ g.n }}</b></li> }</ul>
              <div class="acts"><a class="btn sm" [href]="'#/a/' + a.id + '?lacunas'">Ver rotas com lacunas no canvas</a></div>
            }
          } @else {
            <h2 class="cap" id="p-sum">Resultado</h2>
            <p class="note">{{ run.state === 'cancelled' ? 'A análise foi cancelada. O resultado anterior continua valendo.' : 'Nenhuma rota foi lida. Corrija as etapas com falha e analise de novo.' }}</p>
            @if (run.state !== 'cancelled') { <div class="acts"><a class="btn primary" [href]="'#/a/' + a.id + '/editar?corrigir'">Corrigir configuração</a></div> }
          }
        </section>
      </div>
    </div>
  } @else {
    <div class="listbox empty"><h2>Nenhuma execução nesta sessão</h2>
      <p>{{ a.last_run ? 'A última análise terminou ' + when(a.last_run.finished_at) + '.' : 'Esta análise ainda não foi executada.' }}</p>
      <p class="cta"><button type="button" class="btn primary" [disabled]="starting() || runs.running()" (click)="start()">Analisar agora</button></p></div>
  }
  @if (a.last_run && run?.state !== 'running') { <nv-mcp [analysis]="a.name"/> }
</div>
}
<ng-template #row let-j>
  <div class="job" [attr.data-s]="j.state">
    <span class="ic" aria-hidden="true"></span>
    <div><div class="nm"><b>{{ j.id || 'sem nome' }}</b><span>{{ j.detail }}</span></div>
      <div class="phase">{{ phase(j) }}</div>
      <div class="bar2"><i [style.width.%]="progress(j)"></i></div></div>
    <div class="res" [class.err]="j.state === 'err'">
      @if (j.state === 'err') { {{ j.problem }}<br><a class="link" [href]="'#/a/' + mine()!.analysis + '/editar?corrigir'">Corrigir na configuração</a> }
      @else { {{ j.result }} }
    </div>
  </div>
</ng-template>`,
})
export class RunPage {
  readonly page = input.required<Page>();
  readonly runs = inject(Runs);
  private readonly nav = inject(Nav);
  private readonly analyses = inject(Analyses);
  private readonly toasts = inject(Toasts);
  private readonly injector = inject(Injector);
  readonly analysis = signal<Analysis | null>(null);
  readonly missing = signal(false);
  readonly starting = signal(false);
  readonly cancelling = signal(false);
  readonly result = signal<ReturnType<typeof summarize> | null>(null);
  readonly plural = plural;
  readonly when = when;
  readonly round = Math.round;

  readonly mine = computed<RunState | null>(() => { const s = this.runs.state(), a = this.analysis(); return s && a && s.analysis === a.id ? s : null; });
  readonly dbJobs = computed(() => this.mine()?.jobs.filter(j => j.kind === 'db') ?? []);
  readonly repoJobs = computed(() => this.mine()?.jobs.filter(j => j.kind === 'repo') ?? []);
  readonly failed = computed(() => this.mine()?.jobs.filter(j => j.state === 'err').length ?? 0);
  readonly wireDbs = computed(() => (this.analysis()?.databases ?? []).map(b => ({ key: b.key, id: b.id, files: b.files.length })));
  readonly wireRepos = computed(() => (this.analysis()?.repositories ?? []).map(r => ({ key: r.key, id: r.id, dbs: r.databases })));
  readonly links = computed(() => this.wireRepos().reduce((n, r) => n + r.dbs.length, 0));
  readonly repoStates = computed(() => Object.fromEntries(this.repoJobs().map(j => [j.key, j.state])));
  readonly status = computed(() => {
    const run = this.mine(), f = this.failed();
    if (!run) return { c: 'c-muted', t: 'Sem execução em andamento.' };
    const end = run.finished_at ? new Date(run.finished_at).toLocaleTimeString('pt-BR', { hour: '2-digit', minute: '2-digit' }) : '';
    switch (run.state) {
      case 'running': return { c: 'c-brand', t: `Analisando · ${this.runs.done()} de ${run.jobs.length} etapas` };
      case 'cancelled': return { c: 'c-muted', t: `Cancelada às ${end}.` };
      case 'failed': return { c: 'c-fail', t: `Falhou às ${end}. ${run.error ?? ''}` };
      default: return f ? { c: 'c-fail', t: `Concluída às ${end} com ${plural(f, 'falha', 'falhas')}. O canvas abre com o que foi resolvido.` }
        : { c: 'c-ok', t: `Concluída às ${end}. Para conectar um agente à análise, veja “Usar no MCP” abaixo.` };
    }
  });

  constructor() {
    afterNextRender(() => void this.init(), { injector: this.injector });
    inject(DestroyRef).onDestroy(() => this.runs.viewing.set(null));
    // Load the summary once the run this screen follows finishes.
    let seen = '';
    effect(() => {
      const run = this.mine();
      if (!run || run.state !== 'done') return;
      const key = run.analysis + run.finished_at;
      if (key === seen) return;
      seen = key;
      void this.loadResult(run.analysis);
    });
  }

  private async init() {
    const p = this.page();
    if (p.kind !== 'run') return;
    const a = await this.analyses.get(p.id);
    if (!a) { this.missing.set(true); this.nav.title('Análise não encontrada', [{ t: 'Análises', href: '#/' }]); return; }
    this.analysis.set(a);
    this.runs.viewing.set(a.id);
    this.nav.title(`Execução de ${a.name}`, [{ t: 'Análises', href: '#/' }, { t: a.name, href: `#/a/${a.id}/editar` }, { t: 'Execução' }]);
    if (p.fresh) {
      this.nav.replace(`#/a/${a.id}/execucao`);
      if (!this.runs.running(a.id)) await this.start();
    }
  }
  async start() {
    const a = this.analysis();
    if (!a || this.starting()) return;
    this.starting.set(true);
    this.result.set(null);
    try { await this.runs.start(a.id); }
    catch (error) {
      if (error instanceof ApiError && error.status === 422) {
        this.toasts.show(message(error));
        this.nav.go(`#/a/${a.id}/editar?corrigir`);
      } else this.toasts.show(message(error));
    } finally { this.starting.set(false); }
  }
  async cancel() {
    this.cancelling.set(true);
    try { await this.runs.cancel(); this.toasts.show('Análise cancelada. O resultado anterior continua valendo.'); }
    catch (error) { this.toasts.show(message(error)); }
    finally { this.cancelling.set(false); }
  }
  private async loadResult(id: string) {
    try {
      const snapshot = await this.analyses.snapshot(id);
      this.result.set(snapshot ? summarize(snapshot) : null);
      await this.analyses.load();
      const fresh = await this.analyses.get(id);
      if (fresh) this.analysis.set(fresh);
    } catch { this.result.set(null); }
  }
  phase(j: RunJob) { return j.state === 'wait' ? 'Na fila' : j.state === 'ok' ? 'Concluído' : j.state === 'err' ? 'Falhou' : j.phases[j.phase] ?? 'Em andamento'; }
  progress(j: RunJob) { return j.state === 'ok' || j.state === 'err' ? 100 : j.state === 'wait' ? 0 : Math.round((j.phase + .5) / Math.max(1, j.phases.length) * 100); }
}
