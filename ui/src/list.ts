import { Component, ElementRef, computed, inject, signal, viewChild } from '@angular/core';
import { audit } from './audit';
import { Analysis, Summary, plural } from './model';
import { Analyses, Nav, Runs, Toasts, message } from './services';
import { Coverage } from './coverage';

type RowState = 'running' | 'blocked' | 'never' | 'stale' | 'ready';

export function when(iso?: string) {
  if (!iso) return '';
  const d = new Date(iso), now = new Date();
  const time = d.toLocaleTimeString('pt-BR', { hour: '2-digit', minute: '2-digit' });
  const day = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime() - new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
  if (day === 0) return 'hoje, ' + time;
  if (day === 86400000) return 'ontem, ' + time;
  return d.toLocaleDateString('pt-BR', { day: '2-digit', month: 'short' }) + ', ' + time;
}

@Component({
  selector: 'nv-list',
  imports: [Coverage],
  template: `
<div class="wrap">
  <div class="ph1"><div><h1>Análises</h1><p>Cada análise junta repositórios Git e os DDLs dos bancos que eles usam. O resultado alimenta o canvas e a exportação Markdown. O MCP lê a análise pelo nome. Veja “Usar no MCP” na tela de execução.</p></div>
    <a class="btn primary" href="#/nova"><svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" aria-hidden="true"><path d="M12 5v14M5 12h14"/></svg>Nova análise</a></div>
  @if (analyses.error() && !analyses.list()) {
    <div class="listbox empty" role="alert"><h2>Não foi possível listar as análises</h2><p>{{ analyses.error() }}</p><p class="cta"><button type="button" class="btn" (click)="analyses.load()">Tentar de novo</button></p></div>
  } @else if (!analyses.list()) {
    <div class="listbox empty"><p>Carregando análises…</p></div>
  } @else if (!rows().length) {
    <div class="listbox empty"><h2>Nenhuma análise ainda</h2><p>Comece pelos repositórios e pelos DDLs dos bancos que eles acessam.</p>
      <p class="cta"><a class="btn primary" href="#/nova">Nova análise</a></p></div>
  } @else {
    <div class="listbox"><table class="an">
      <thead><tr><th scope="col">Análise</th><th scope="col">Repositórios</th><th scope="col">Bancos</th><th scope="col">Rotas e cobertura</th><th scope="col">Última execução</th><th scope="col"><span class="sr-only">Ações</span></th></tr></thead>
      <tbody>
      @for (row of rows(); track row.a.id) {
        <tr>
          <td data-label="Análise"><a class="an-name" [href]="row.sum ? '#/a/' + row.a.id : '#/a/' + row.a.id + '/editar'">{{ row.a.name }}</a>
            @if (row.a.description) { <div class="an-sub">{{ row.a.description }}</div> }
            @switch (row.s) {
              @case ('running') { <a class="flag c-brand" [href]="'#/a/' + row.a.id + '/execucao'">Analisando · {{ runs.done() }} de {{ runs.state()?.jobs?.length }} etapas</a> }
              @case ('blocked') { <a class="flag c-fail" [href]="'#/a/' + row.a.id + '/editar?corrigir'">{{ row.errs }} na configuração</a> }
              @case ('stale') { <span class="flag c-partial">Entradas mudaram desde a última análise</span> }
            }
          </td>
          <td data-label="Repositórios"><div class="num">{{ row.a.repositories.length }}</div>
            <div class="ids">@for (r of row.a.repositories; track r.key) { <span class="id">{{ r.id || 'sem nome' }}</span> }</div></td>
          <td data-label="Bancos"><div class="num">{{ row.a.databases.length }}</div>
            <div class="ids">@for (b of row.a.databases; track b.key) { <span class="id">{{ b.id || 'sem nome' }} · {{ b.files.length }} DDL</span> }</div></td>
          <td data-label="Rotas e cobertura">
            @if (row.sum; as r) { <div class="num">{{ r.routes }} <span class="unit">rotas</span></div><nv-coverage [s]="r"/> }
            @else if (row.a.last_run) { <span class="muted">Nenhuma rota reconhecida</span> }
            @else { <span class="muted">Ainda não analisada</span> }
          </td>
          <td data-label="Última execução">
            @if (row.a.last_run; as last) {
              <span class="an-last">{{ when(last.finished_at) }}</span>
              @if (last.summary.failed) { <div class="an-sub">{{ plural(last.summary.failed, 'etapa falhou', 'etapas falharam') }}</div> }
            } @else { <span class="muted">Nunca</span> }
          </td>
          <td><div class="acts icons">
            @if (row.s === 'stale' || (row.s === 'blocked' && row.sum)) { <a class="ib" [href]="'#/a/' + row.a.id" aria-label="Abrir canvas"><svg viewBox="0 0 24 24" aria-hidden="true"><use href="#i-canvas"/></svg></a> }
            @if (row.s === 'ready') { <a class="ib" [href]="'#/a/' + row.a.id + '/execucao?nova'" aria-label="Reanalisar"><svg viewBox="0 0 24 24" aria-hidden="true"><use href="#i-again"/></svg></a> }
            @if (row.s !== 'blocked') { <a class="ib" [href]="'#/a/' + row.a.id + '/editar'" aria-label="Editar"><svg viewBox="0 0 24 24" aria-hidden="true"><use href="#i-edit"/></svg></a> }
            @switch (row.s) {
              @case ('running') { <a class="ib primary" [href]="'#/a/' + row.a.id + '/execucao'" aria-label="Acompanhar a execução"><svg viewBox="0 0 24 24" aria-hidden="true"><use href="#i-pulse"/></svg></a> }
              @case ('blocked') { <a class="ib primary" [href]="'#/a/' + row.a.id + '/editar?corrigir'" aria-label="Corrigir pendências"><svg viewBox="0 0 24 24" aria-hidden="true"><use href="#i-fix"/></svg></a> }
              @case ('never') { <a class="ib primary" [href]="'#/a/' + row.a.id + '/execucao?nova'" aria-label="Analisar"><svg viewBox="0 0 24 24" aria-hidden="true"><use href="#i-play"/></svg></a> }
              @case ('stale') { <a class="ib primary" [href]="'#/a/' + row.a.id + '/execucao?nova'" aria-label="Reanalisar"><svg viewBox="0 0 24 24" aria-hidden="true"><use href="#i-play"/></svg></a> }
              @case ('ready') { <a class="ib primary" [href]="'#/a/' + row.a.id" aria-label="Abrir canvas"><svg viewBox="0 0 24 24" aria-hidden="true"><use href="#i-canvas"/></svg></a> }
            }
            <button type="button" class="ib danger" [disabled]="row.s === 'running'" [attr.aria-label]="row.s === 'running' ? 'Cancele a execução para excluir' : 'Excluir'" (click)="ask(row.a)"><svg viewBox="0 0 24 24" aria-hidden="true"><use href="#i-trash"/></svg></button>
          </div></td>
        </tr>
      }
      </tbody></table></div>
  }
</div>
<svg class="sr-only" aria-hidden="true"><defs>
  <symbol id="i-canvas" viewBox="0 0 24 24"><circle cx="5" cy="12" r="2.2"/><circle cx="19" cy="5" r="2.2"/><circle cx="19" cy="19" r="2.2"/><path d="M7.2 12H10c3 0 3-7 6.8-7M10 12c3 0 3 7 6.8 7"/></symbol>
  <symbol id="i-play" viewBox="0 0 24 24"><path class="fill" d="M8 5.5v13l10.5-6.5z"/></symbol>
  <symbol id="i-again" viewBox="0 0 24 24"><path d="M19.5 12a7.5 7.5 0 1 1-2.2-5.3"/><path d="M19.5 4v4.5H15"/></symbol>
  <symbol id="i-edit" viewBox="0 0 24 24"><path d="M4.5 19.5h4l10-10-4-4-10 10z"/><path d="M13 7l4 4"/></symbol>
  <symbol id="i-pulse" viewBox="0 0 24 24"><path d="M3 12h4l2.5-6 5 12 2.5-6h4"/></symbol>
  <symbol id="i-fix" viewBox="0 0 24 24"><path d="M12 4.5 3 19.5h18z"/><path d="M12 10v4M12 16.8v.2"/></symbol>
  <symbol id="i-trash" viewBox="0 0 24 24"><path d="M4.5 7h15M9.5 7V4.5h5V7M6.5 7l1 12.5h9l1-12.5M10.2 10.5v5.5M13.8 10.5v5.5"/></symbol>
</defs></svg>
<dialog #del class="confirm" aria-labelledby="del-title">
  <h2 id="del-title">Excluir “{{ target()?.name }}”?</h2>
  <p>A configuração e o resultado da última execução saem desta máquina. Os repositórios e os arquivos DDL não são alterados. Não dá para desfazer.</p>
  <div class="acts"><button type="button" class="btn" (click)="del.close()" autofocus>Cancelar</button>
    <button type="button" class="btn danger solid" [attr.aria-busy]="busy() || null" [disabled]="busy()" (click)="remove()">Excluir análise</button></div>
</dialog>`,
})
export class ListPage {
  readonly analyses = inject(Analyses);
  readonly runs = inject(Runs);
  readonly when = when;
  readonly plural = plural;
  readonly target = signal<Analysis | null>(null);
  readonly busy = signal(false);
  readonly del = viewChild.required<ElementRef<HTMLDialogElement>>('del');
  private readonly toasts = inject(Toasts);
  readonly rows = computed(() => (this.analyses.list() ?? []).map(a => {
    const errs = audit(a).errs;
    const sum: Summary | null = a.last_run?.summary.routes ? a.last_run.summary : null;
    const s: RowState = this.runs.running(a.id) ? 'running' : errs ? 'blocked' : !a.last_run ? 'never' : a.stale ? 'stale' : 'ready';
    return { a, s, sum, errs: plural(errs, 'pendência', 'pendências') };
  }));
  ask(a: Analysis) {
    this.target.set(a);
    this.del().nativeElement.showModal();
  }
  async remove() {
    const a = this.target();
    if (!a) return;
    this.busy.set(true);
    try {
      await this.analyses.remove(a.id);
      this.toasts.show(`“${a.name}” foi excluída.`);
    } catch (error) {
      this.toasts.show(message(error));
    } finally {
      this.busy.set(false);
      this.del().nativeElement.close();
    }
  }
  constructor() {
    inject(Nav).title('Análises', [{ t: 'Análises' }]);
    void this.analyses.load();
  }
}
