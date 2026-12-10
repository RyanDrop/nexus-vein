import { Component, ElementRef, computed, inject, provideZonelessChangeDetection, viewChild } from '@angular/core';
import { bootstrapApplication } from '@angular/platform-browser';
import { CanvasPage } from './canvas';
import { EditorPage } from './editor';
import { ListPage } from './list';
import { RunPage } from './run';
import { Nav, Runs, Shell, Theme, Toasts } from './services';

@Component({
  selector: 'nexus-workspace',
  imports: [ListPage, EditorPage, RunPage, CanvasPage],
  host: { '(window:keydown)': 'key($event)' },
  template: `
<header class="top">
  <a class="logo" href="#/">
    <svg width="22" height="22" viewBox="0 0 24 24" aria-hidden="true"><circle cx="5" cy="12" r="3" fill="none" stroke="#f2b705" stroke-width="2"/><path d="M8 12h4c3 0 3-6 6-6h1M12 12c3 0 3 6 6 6h1" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"/><circle cx="20" cy="6" r="2" fill="#f2b705"/><circle cx="20" cy="18" r="2" fill="currentColor"/></svg>
    NexusVein
  </a>
  <nav class="crumbs" aria-label="Navegação">
    @for (c of nav.crumbs(); track $index) {
      @if ($index) { <span class="sep">/</span> }
      @if (c.href) { <a [href]="c.href">{{ c.t }}</a> } @else { <b aria-current="page">{{ c.t }}</b> }
    }
  </nav>
  <span class="push"></span>
  @if (chip(); as c) {
    <a class="runchip" [href]="'#/a/' + c.analysis + '/execucao'" [attr.aria-label]="'Análise em andamento: ' + c.name + ', ' + runs.done() + ' de ' + c.jobs.length + ' etapas'">
      <i aria-hidden="true"></i><span>Analisando {{ c.name }} · {{ runs.done() }}/{{ c.jobs.length }}</span></a>
  }
  @if (page().kind === 'canvas') {
    <label class="search"><svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" aria-hidden="true"><circle cx="11" cy="11" r="7"/><path d="m20 20-3.5-3.5"/></svg>
      <input #search type="search" placeholder="Buscar rota, tabela ou coluna" aria-label="Buscar rota, tabela ou coluna" autocomplete="off"
        [value]="shell.query()" (input)="shell.query.set(search.value)"><kbd>Ctrl K</kbd></label>
    @if (shell.warnings() !== null) {
      <button class="warn-btn" type="button" aria-haspopup="dialog" (click)="shell.warnOpen.set(shell.warnOpen() + 1)"><span>Avisos da análise</span><i>{{ shell.warnings() }}</i></button>
    }
  }
  <button class="icon-btn" type="button" [attr.aria-label]="theme.dark() ? 'Usar tema claro' : 'Usar tema escuro'" (click)="theme.toggle()">
    @if (theme.dark()) {
      <svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" aria-hidden="true"><circle cx="12" cy="12" r="4"/><path d="M12 2v2m0 16v2M2 12h2m16 0h2M4.9 4.9l1.4 1.4m11.4 11.4 1.4 1.4M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4"/></svg>
    } @else {
      <svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round" aria-hidden="true"><path d="M20.5 13.5A8.5 8.5 0 0 1 10.5 3.5a8.5 8.5 0 1 0 10 10Z"/></svg>
    }
  </button>
</header>

@for (k of [nav.key()]; track k) {
  @switch (page().kind) {
    @case ('list') { <nv-list class="view page"/> }
    @case ('edit') { <nv-editor class="view page" [page]="page()"/> }
    @case ('run') { <nv-run class="view page" [page]="page()"/> }
    @case ('canvas') { <nv-canvas class="view canvas-view" [page]="page()"/> }
  }
}

@if (toasts.current(); as t) {
  <div class="toast" role="status"><span>{{ t.msg }}</span>@if (t.undo) { <button type="button" (click)="toasts.undo()">Desfazer</button> }</div>
}`,
})
class Workspace {
  readonly nav = inject(Nav);
  readonly runs = inject(Runs);
  readonly shell = inject(Shell);
  readonly theme = inject(Theme);
  readonly toasts = inject(Toasts);
  readonly page = this.nav.page;
  readonly search = viewChild<ElementRef<HTMLInputElement>>('search');
  readonly chip = computed(() => {
    const s = this.runs.state();
    return s && s.state === 'running' && this.runs.viewing() !== s.analysis ? s : null;
  });
  key(e: KeyboardEvent) {
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k' && this.search()) {
      e.preventDefault();
      this.search()!.nativeElement.focus();
      this.search()!.nativeElement.select();
    }
  }
}

bootstrapApplication(Workspace, { providers: [provideZonelessChangeDetection()] }).catch(console.error);
