import { Component, Injector, afterNextRender, computed, inject, input, signal } from '@angular/core';
import { Audit, EdDb, EdDraft, EdRepo, audit, checkCount, cleanId, dbName, pendencies, repoName, slug, toDraft, toEditable, uid } from './audit';
import { CheckoutInfo, DDLStats, plural } from './model';
import { Analyses, Nav, Page, Toasts, api, message } from './services';
import { Armed, Wiring } from './wiring';

const keyOf = (fk: string) => fk.split(':')[0];
const fid = (fk: string) => 'e-' + fk.replace(/[^a-z0-9]/gi, '-');

@Component({
  selector: 'nv-editor',
  imports: [Wiring],
  host: { '(window:keydown)': 'key($event)', '(focusout)': 'blur($event)' },
  templateUrl: './editor.html',
})
export class EditorPage {
  readonly page = input.required<Page>();
  private readonly nav = inject(Nav);
  private readonly analyses = inject(Analyses);
  private readonly toasts = inject(Toasts);
  private readonly injector = inject(Injector);

  readonly rev = signal(0);
  readonly state = signal<'loading' | 'missing' | 'ready'>('loading');
  readonly saving = signal(false);
  d: EdDraft = { name: '', desc: '', dbs: [], repos: [] };
  id: string | null = null;
  isNew = true;
  touched = new Set<string>();
  attempted = false;
  open = new Set<string>();
  initial = '';
  confirm = false;
  armed: Armed | null = null;

  readonly au = computed<Audit>(() => { this.rev(); return audit(this.d); });
  readonly wireDbs = computed(() => { this.rev(); return this.d.dbs.map(b => ({ key: b.key, id: b.id, files: b.files.filter(f => f.trim()).length })); });
  readonly wireRepos = computed(() => { this.rev(); return this.d.repos.map(r => ({ key: r.key, id: r.id, dbs: r.dbs.filter(k => this.d.dbs.some(b => b.key === k)) })); });
  readonly plural = plural;
  readonly dbName = dbName;
  readonly repoName = repoName;
  readonly pendencies = pendencies;
  readonly checkCount = checkCount;
  readonly fid = fid;

  constructor() {
    afterNextRender(() => void this.init(), { injector: this.injector });
  }

  private async init() {
    const p = this.page();
    if (p.kind !== 'edit') return;
    if (!p.id) {
      const db = this.newDb();
      this.d.dbs.push(db);
      this.d.repos.push(this.newRepo());
      this.open.add(this.d.dbs[0].key).add(this.d.repos[0].key);
      this.initial = this.snap();
      this.bump();
      this.nav.title('Nova análise', [{ t: 'Análises', href: '#/' }, { t: 'Nova análise' }]);
      this.state.set('ready');
      this.after(() => (document.querySelector('[data-f="name"]') as HTMLElement | null)?.focus());
      return;
    }
    const saved = await this.analyses.get(p.id);
    if (!saved) { this.state.set('missing'); this.nav.title('Análise não encontrada', [{ t: 'Análises', href: '#/' }]); return; }
    this.id = saved.id;
    this.isNew = false;
    this.d = toEditable(saved);
    this.initial = this.snap();
    this.attempted = p.fix;
    if (p.fix) this.au().list.filter(x => x.lvl === 'err' && x.fk).forEach(x => this.open.add(keyOf(x.fk!)));
    this.rev.update(v => v + 1);
    this.nav.title(`Editar ${saved.name}`, [{ t: 'Análises', href: '#/' }, { t: saved.name }]);
    this.state.set('ready');
    if (p.fix) this.after(() => this.focusFirstError());
    // Inspecting the saved inputs shows table counts and Git state without running.
    this.d.dbs.filter(b => b.files.some(f => f.trim())).forEach(b => void this.parse(b, true));
    this.d.repos.filter(r => r.path.trim()).forEach(r => void this.check(r, true));
  }

  bump() { this.rev.update(v => v + 1); }
  private after(fn: () => void) { afterNextRender(fn, { injector: this.injector }); }
  private snap() { return JSON.stringify(toDraft(this.d)); }
  dirty() { return this.snap() !== this.initial; }
  private newDb(): EdDb { return { key: uid(), id: '', files: [''], parsed: null, problem: '', busy: false }; }
  private newRepo(): EdRepo {
    return { key: uid(), id: '', path: '', dbs: this.d.dbs.length === 1 ? [this.d.dbs[0].key] : [], git: null, problem: '', busy: false };
  }

  // Field errors appear after the field is left or after a blocked run.
  showErr(fk: string) { return this.attempted || this.touched.has(fk); }
  err(fk: string) { const m = this.au().fields[fk]; return m && this.showErr(fk) ? m : ''; }
  cardErrs(key: string) { return Object.keys(this.au().fields).filter(fk => keyOf(fk) === key && this.showErr(fk)).length; }
  dbNames(r: EdRepo) { return r.dbs.map(k => this.d.dbs.find(b => b.key === k)).filter(b => !!b).map(b => b!.id || 'banco sem nome'); }
  files(b: EdDb) { return b.files.filter(f => f.trim()).length; }
  links() { return this.wireRepos().reduce((n, r) => n + r.dbs.length, 0); }
  totalFiles() { return this.d.dbs.reduce((n, b) => n + this.files(b), 0); }
  ddlStatus(p: DDLStats) { return `${plural(p.tables, 'tabela', 'tabelas')} · ${plural(p.schemas, 'schema', 'schemas')} · ${plural(p.warnings, 'aviso', 'avisos')}`; }
  gitStatus(g: CheckoutInfo) { return [g.branch || 'HEAD destacado', g.commit.slice(0, 7), g.dirty ? 'com alterações locais' : ''].filter(Boolean).join(' · '); }
  boardHelp() {
    const a = this.armed;
    if (!this.d.repos.length || !this.d.dbs.length) return { text: 'Adicione repositórios e bancos para ligá-los aqui.' };
    if (a) {
      const x = (a.side === 'repo' ? this.d.repos : this.d.dbs).find(y => y.key === a.key);
      return a.side === 'repo' ? { pre: 'Escolha o banco que ', b: x?.id || 'sem nome', post: ' acessa. Esc cancela.' }
        : { pre: 'Escolha o repositório que acessa ', b: x?.id || 'sem nome', post: '. Esc cancela.' };
    }
    return { text: 'Clique num repositório e depois num banco para ligar ou desligar. Também funciona pelo teclado.' };
  }

  // ---- edits ----
  setName(v: string) { this.d.name = v; this.changed(); }
  setDesc(v: string) { this.d.desc = v; this.changed(); }
  setId(x: EdDb | EdRepo, el: HTMLInputElement) {
    const v = el.value, c = cleanId(v);
    if (c !== v) { const p = Math.max(0, (el.selectionStart ?? v.length) - (v.length - c.length)); el.value = c; el.setSelectionRange(p, p); }
    x.id = c; this.changed();
  }
  setFile(b: EdDb, i: number, v: string) { b.files[i] = v; b.parsed = null; b.problem = ''; this.changed(); }
  setPath(r: EdRepo, v: string) { r.path = v; r.git = null; r.problem = ''; this.changed(); }
  private changed() { this.confirm = false; this.bump(); }
  blur(e: FocusEvent) {
    const fk = (e.target as HTMLElement | null)?.dataset?.['fk'];
    if (fk && e.target instanceof HTMLInputElement && !this.touched.has(fk)) { this.touched.add(fk); this.bump(); }
  }

  toggle(key: string) { this.open.has(key) ? this.open.delete(key) : this.open.add(key); this.bump(); }
  addDb() { const x = this.newDb(); this.d.dbs.push(x); this.open.add(x.key); this.bump(); this.focusSel(`[data-card="${x.key}"] [data-f="id"]`); }
  addRepo() { const x = this.newRepo(); this.d.repos.push(x); this.open.add(x.key); this.bump(); this.focusSel(`[data-card="${x.key}"] [data-f="id"]`); }
  addFile(b: EdDb) {
    b.files.push(''); b.parsed = null; this.bump();
    this.after(() => { const rows = document.querySelectorAll<HTMLInputElement>(`[data-card="${b.key}"] .frow.idx input`); this.focusEl(rows[rows.length - 1] ?? null); });
  }
  delFile(b: EdDb, i: number) { b.files.splice(i, 1); b.parsed = null; this.bump(); }
  bind(r: EdRepo, k: string) { r.dbs = r.dbs.includes(k) ? r.dbs.filter(x => x !== k) : [...r.dbs, k]; this.bump(); }
  remove(kind: 'db' | 'repo', x: EdDb | EdRepo, i: number) {
    const before = { dbs: [...this.d.dbs], repos: this.d.repos.map(r => ({ ...r, dbs: [...r.dbs] })) };
    if (kind === 'db') { this.d.dbs = this.d.dbs.filter(y => y !== x); this.d.repos.forEach(r => r.dbs = r.dbs.filter(k => k !== x.key)); }
    else this.d.repos = this.d.repos.filter(y => y !== x);
    if (this.armed?.key === x.key) this.armed = null;
    this.bump();
    this.toasts.show(`${kind === 'db' ? 'Banco' : 'Repositório'} ${x.id.trim() || i + 1} removido.`, () => {
      this.d.dbs = before.dbs; this.d.repos = before.repos; this.bump();
    });
  }
  board(node: string) {
    const [side, key] = node.split(':') as ['repo' | 'db', string], a = this.armed;
    if (!a || a.side === side) this.armed = a && a.key === key ? null : { side, key };
    else {
      const r = this.d.repos.find(x => x.key === (side === 'repo' ? key : a.key))!, dk = side === 'db' ? key : a.key;
      r.dbs = r.dbs.includes(dk) ? r.dbs.filter(k => k !== dk) : [...r.dbs, dk];
      this.armed = null;
    }
    this.bump();
    this.after(() => (document.querySelector(`[data-node="${node}"]`) as HTMLElement | null)?.focus());
  }

  // ---- local server helpers ----
  async pickDdl(b: EdDb) {
    b.busy = true; this.bump();
    try {
      const picked = await api<{ paths: string[] }>('POST', '/api/pick/ddl');
      const paths = (picked?.paths ?? []).filter(p => !b.files.includes(p));
      if (paths.length) {
        b.files = [...b.files.filter(f => f.trim()), ...paths];
        if (!b.id) b.id = slug(b.files[0]);
        this.toasts.show(`${plural(paths.length, 'arquivo adicionado', 'arquivos adicionados')} a ${b.id || 'banco sem nome'}.`);
        b.busy = false;
        await this.parse(b, true);
      }
    } catch (error) { this.toasts.show(message(error)); }
    b.busy = false; this.bump();
  }
  async pickRepo(r: EdRepo) {
    r.busy = true; this.bump();
    try {
      const picked = await api<{ path: string }>('POST', '/api/pick/repo');
      if (picked?.path) {
        r.path = picked.path; r.git = null; r.problem = '';
        if (!r.id) r.id = slug(r.path);
        r.busy = false;
        await this.check(r, true);
      }
    } catch (error) { this.toasts.show(message(error)); }
    r.busy = false; this.bump();
  }
  async parse(b: EdDb, quiet = false) {
    const files = b.files.map(f => f.trim()).filter(Boolean);
    if (!files.length) { if (!quiet) { this.touched.add(`${b.key}:files`); this.bump(); this.focusField(`${b.key}:files`); } return; }
    b.busy = true; b.problem = ''; this.bump();
    try { b.parsed = await api<DDLStats>('POST', '/api/inspect/ddl', { files }); }
    catch (error) { b.parsed = null; b.problem = message(error); }
    b.busy = false; this.bump();
  }
  async check(r: EdRepo, quiet = false) {
    if (!r.path.trim()) { if (!quiet) { this.touched.add(`${r.key}:path`); this.bump(); this.focusField(`${r.key}:path`); } return; }
    r.busy = true; r.problem = ''; this.bump();
    try { r.git = await api<CheckoutInfo>('POST', '/api/inspect/repo', { path: r.path.trim() }); }
    catch (error) { r.git = null; r.problem = message(error); }
    r.busy = false; this.bump();
  }

  // ---- focus ----
  private focusEl(el: HTMLElement | null) {
    if (!el) return;
    const still = matchMedia('(prefers-reduced-motion: reduce)').matches;
    el.scrollIntoView({ block: 'center', behavior: still ? 'auto' : 'smooth' });
    el.focus({ preventScroll: true });
  }
  private focusSel(sel: string) { this.after(() => this.focusEl(document.querySelector(sel))); }
  focusField(fk: string) {
    const k = keyOf(fk), dbBind = fk.endsWith(':bind') && this.d.dbs.some(b => b.key === k);
    if (!dbBind && (this.d.dbs.some(b => b.key === k) || this.d.repos.some(r => r.key === k))) this.open.add(k);
    this.bump();
    this.focusSel(`nv-editor [data-fk="${fk}"]`);
  }
  focusFirstError() { const f = this.au().list.find(x => x.lvl === 'err' && x.fk); if (f) this.focusField(f.fk!); }

  // ---- save ----
  cancel() {
    if (this.dirty()) { this.confirm = true; this.bump(); this.focusSel('.foot [data-act="keep"]'); }
    else this.nav.go('#/');
  }
  keep() { this.confirm = false; this.bump(); this.focusSel('.foot [data-act="cancel"]'); }
  discard() { this.initial = this.snap(); this.nav.go('#/'); }
  async save(run: boolean) {
    if (this.saving()) return;
    const au = this.au();
    if (run && au.errs) {
      this.attempted = true;
      au.list.filter(x => x.lvl === 'err' && x.fk).forEach(x => this.open.add(keyOf(x.fk!)));
      this.bump(); this.after(() => this.focusFirstError());
      return;
    }
    if (!this.d.name.trim()) { this.touched.add('name'); this.focusField('name'); this.toasts.show('Dê um nome antes de salvar.'); return; }
    this.saving.set(true);
    try {
      const saved = await this.analyses.save(this.id, toDraft(this.d));
      this.initial = this.snap();
      this.id = saved.id;
      if (run) { this.nav.go(`#/a/${saved.id}/execucao?nova`); return; }
      if (this.isNew) { this.isNew = false; this.nav.replace(`#/a/${saved.id}/editar`); }
      this.nav.title(`Editar ${saved.name}`, [{ t: 'Análises', href: '#/' }, { t: saved.name }]);
      this.toasts.show('Alterações salvas.');
    } catch (error) { this.toasts.show(message(error)); }
    finally { this.saving.set(false); this.bump(); }
  }
  key(e: KeyboardEvent) {
    if (this.state() !== 'ready') return;
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's') { e.preventDefault(); void this.save(false); }
    else if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') { e.preventDefault(); void this.save(true); }
    else if (e.key === 'Escape' && this.armed) {
      const node = `${this.armed.side}:${this.armed.key}`;
      this.armed = null; this.bump();
      this.after(() => (document.querySelector(`[data-node="${node}"]`) as HTMLElement | null)?.focus());
    }
  }
}
