import { Component, DestroyRef, ElementRef, Injector, afterNextRender, computed, effect, inject, input, signal, untracked, viewChild } from '@angular/core';
import { Fn, Graph, HEAD, LEGACY_DB, Offsets, PIN, Query, RouteView, W, X, bounds, curve, down, layout, place, warnings, wires } from './graph';
import { Analysis, COVERAGE, ROLES, basename, plural, reason, roleLabel, basePath, relPath, shortTable, trunc, truncStart, where, noRoutes } from './model';
import { Analyses, Nav, Page, Shell, Toasts, message } from './services';

type Sel = { kind: 'route' } | { kind: 'query'; qi: number } | { kind: 'table'; key: string } | { kind: 'pin'; key: string; col: string };

@Component({
  selector: 'nv-canvas',
  host: { '(window:keydown)': 'key($event)', '[style.--left]': 'widthCss("left")', '[style.--right]': 'widthCss("right")' },
  templateUrl: './canvas.html',
})
export class CanvasPage {
  readonly page = input.required<Page>();
  private readonly nav = inject(Nav);
  private readonly analyses = inject(Analyses);
  private readonly toasts = inject(Toasts);
  private readonly injector = inject(Injector);
  readonly shell = inject(Shell);
  readonly svg = viewChild<ElementRef<SVGSVGElement>>('cv');
  readonly drawer = viewChild<ElementRef<HTMLDialogElement>>('drawer');

  readonly analysis = signal<Analysis | null>(null);
  readonly graph = signal<Graph | null>(null);
  readonly emptyText = signal('');
  readonly state = signal<'loading' | 'missing' | 'empty' | 'error' | 'ready'>('loading');
  readonly problem = signal('');
  readonly routeId = signal('');
  readonly sel = signal<Sel>({ kind: 'route' });
  readonly filter = signal<'all' | 'resolved' | 'gaps'>('all');
  readonly cols = signal<'used' | 'all'>('used');
  readonly expanded = signal(new Set<string>());
  readonly roles = signal(new Set(Object.keys(ROLES)));
  readonly view = signal({ k: 1, tx: 0, ty: 0 });
  readonly dragging = signal(false);
  // Cards a person dragged, per route, so each route keeps its own arrangement
  // while the page is open.
  readonly moved = signal(new Map<string, Offsets>());
  readonly offsets = computed<Offsets>(() => this.moved().get(this.routeId()) ?? new Map());
  // Side widths a person chose; null keeps the stylesheet default.
  readonly widths = signal<{ left: number | null; right: number | null }>({ left: stored('left'), right: stored('right') });

  readonly X = X; readonly W = W; readonly HEAD = HEAD; readonly PIN = PIN;
  readonly ROLES = Object.entries(ROLES).map(([key, v]) => ({ key, ...v }));
  readonly COVERAGE = COVERAGE;
  readonly roleAbbr: Record<string, string> = Object.fromEntries(Object.entries(ROLES).map(([k, v]) => [k, v.abbr]));
  readonly where = where; readonly basename = basename; readonly trunc = trunc; readonly plural = plural;
  readonly truncStart = truncStart; readonly shortTable = shortTable; readonly relPath = relPath;
  readonly roleLabel = roleLabel; readonly reason = reason; readonly curve = curve;

  readonly route = computed(() => this.graph()?.routes.find(v => v.id === this.routeId()) ?? null);
  readonly counts = computed(() => {
    const all = this.graph()?.routes ?? [];
    const resolved = all.filter(v => v.r.coverage === 'resolved').length;
    return { all: all.length, resolved, gaps: all.length - resolved };
  });
  readonly groups = computed(() => {
    const q = this.shell.query().trim().toLowerCase(), f = this.filter();
    const words = q.split(/\s+/).filter(Boolean);
    const list = (this.graph()?.routes ?? []).filter(v =>
      (f === 'all' || (f === 'resolved' ? v.r.coverage === 'resolved' : v.r.coverage !== 'resolved')) && words.every(w => v.hay.includes(w)));
    const groups = new Map<string, RouteView[]>();
    for (const v of list) groups.set(v.repo, [...(groups.get(v.repo) ?? []), v]);
    const all = this.graph()?.routes ?? [];
    return [...groups].map(([repo, routes]) => ({
      repo, routes, dbs: [...new Set(routes.flatMap(v => v.dbs))].join(', ') || 'sem banco',
      base: basePath(all.filter(v => v.repo === repo).map(v => v.r.path)),
    }));
  });
  readonly L = computed(() => {
    const g = this.graph(), v = this.route();
    return g && v ? place(layout(g, v, this.cols() === 'all', this.expanded()), this.offsets()) : null;
  });
  readonly wires = computed(() => {
    const L = this.L(), sel = this.sel(), roles = this.roles();
    if (!L) return [];
    const any = sel.kind !== 'route';
    return wires(L).filter(w => w.role === 'unknown' || roles.has(w.role)).map(w => {
      const hot = (sel.kind === 'query' && sel.qi === w.q) || (sel.kind === 'pin' && sel.key === w.key && sel.col === w.col) || (sel.kind === 'table' && sel.key === w.key);
      return { ...w, cls: `wire ${w.role} role-${w.role}` + (any ? (hot ? ' hot' : ' dim') : '') };
    });
  });
  readonly edges = computed(() => {
    const L = this.L();
    if (!L) return [];
    const R = L.route, out: { d: string; dashed: boolean }[] = [];
    const last = L.fns[L.fns.length - 1];
    if (L.fns.length) out.push({ d: curve(R.x + R.w, R.y + R.h / 2, L.fns[0].x, L.fns[0].y + 31), dashed: false });
    L.fns.forEach((f, i) => { const p = L.fns[i - 1]; if (p) out.push({ d: down(p.x + 24, p.y + p.h, f.x + 24, f.y), dashed: false }); });
    for (const q of L.qs) {
      const f = L.fns[q.fn];
      out.push({ d: f ? curve(f.x + f.w, f.y + 31, q.x, q.y + 43) : curve(R.x + R.w, R.y + R.h / 2, q.x, q.y + 43), dashed: false });
    }
    for (const e of L.extra) out.push({ d: last ? curve(last.x + last.w, last.y + 31, e.x, e.y + 43) : curve(R.x + R.w, R.y + R.h / 2, e.x, e.y + 43), dashed: true });
    return out;
  });
  readonly warnGroups = computed(() => { const g = this.graph(); return g ? warnings(g) : []; });
  readonly transform = computed(() => { const v = this.view(); return `translate(${v.tx} ${v.ty}) scale(${v.k})`; });

  // ---- panel data ----
  readonly pinPanel = computed(() => {
    const s = this.sel(), v = this.route(), g = this.graph();
    if (s.kind !== 'pin' || !v || !g) return null;
    const info = g.table(s.key), col = info.def?.columns.find(c => c.name === s.col) ?? null;
    const pk = !!info.def?.keys?.some(k => k.kind === 'primary' && k.columns.includes(s.col));
    const fk = info.fks.find(k => k.from_fields.includes(s.col));
    const here = v.queries.map(q => ({ q, roles: [...new Set(q.uses.filter(u => u.key === s.key).flatMap(u => u.cols.filter(c => c[0] === s.col).map(c => c[1])))] }))
      .filter(x => x.roles.length);
    const others = new Map<string, { v: RouteView; roles: Set<string> }>();
    for (const o of g.usesOf(s.key, s.col)) {
      if (o.v === v) continue;
      const e = others.get(o.v.id) ?? { v: o.v, roles: new Set<string>() };
      o.roles.forEach(r => e.roles.add(r));
      others.set(o.v.id, e);
    }
    const facts = col ? [col.type, col.nullable ? 'aceita NULL' : 'NOT NULL', pk ? 'PK' : '', fk ? `FK → ${fk.to.schema}.${fk.to.table}` : ''].filter(Boolean).join(' · ') : '';
    return { info, col, facts, here, others: [...others.values()].map(o => ({ v: o.v, roles: [...o.roles] })) };
  });
  readonly tablePanel = computed(() => {
    const s = this.sel(), v = this.route(), g = this.graph();
    if (s.kind !== 'table' || !v || !g) return null;
    const info = g.table(s.key), uses = g.usesOf(s.key);
    const mine = (col: string) => [...new Set(uses.filter(u => u.v === v).flatMap(u => u.q.uses.filter(x => x.key === s.key).flatMap(x => x.cols.filter(c => c[0] === col).map(c => c[1]))))];
    const names = info.def ? info.def.columns.map(c => ({ name: c.name, type: c.type }))
      : [...new Set(v.queries.flatMap(q => q.uses.filter(u => u.key === s.key).flatMap(u => u.cols.map(c => c[0]))))].map(name => ({ name, type: '' }));
    return { info, cols: names.map(c => ({ ...c, roles: mine(c.name) })), routes: [...new Set(uses.map(u => u.v))] };
  });

  constructor() {
    afterNextRender(() => void this.init(), { injector: this.injector });
    const destroy = inject(DestroyRef);
    destroy.onDestroy(() => { this.shell.warnings.set(null); this.shell.query.set(''); });
    let opened = this.shell.warnOpen();
    effect(() => {
      const n = this.shell.warnOpen();
      if (n !== opened) { opened = n; untracked(() => this.drawer()?.nativeElement.showModal()); }
    });
    // Typing table.column in the search jumps to that pin in the open route.
    effect(() => {
      const m = this.shell.query().trim().match(/^([\w.]+)\.(\w+)$/);
      if (!m) return;
      untracked(() => {
        const conn = this.L()?.conns.find(c => c.t === m[1] || c.t.endsWith('.' + m[1]));
        if (conn?.pins.some(p => p.col.name === m[2])) this.select({ kind: 'pin', key: conn.key, col: m[2] });
      });
    });
    afterNextRender(() => {
      const el = this.svg()?.nativeElement;
      if (!el) return;
      const observer = new ResizeObserver(() => this.fit());
      observer.observe(el);
      destroy.onDestroy(() => observer.disconnect());
    }, { injector: this.injector });
  }

  private async init() {
    const p = this.page();
    if (p.kind !== 'canvas') return;
    try {
      const [a, snapshot] = await Promise.all([this.analyses.get(p.id), this.analyses.snapshot(p.id)]);
      if (!a) { this.state.set('missing'); this.nav.title('Análise não encontrada', [{ t: 'Análises', href: '#/' }]); return; }
      this.analysis.set(a);
      this.nav.title(a.name, [{ t: 'Análises', href: '#/' }, { t: a.name }]);
      if (!snapshot) { this.state.set('empty'); return; }
      this.emptyText.set(noRoutes(snapshot.repositories));
      const g = new Graph(snapshot);
      this.graph.set(g);
      this.shell.warnings.set(this.warnGroups().reduce((n, w) => n + w.items.length, 0));
      if (!g.routes.length) { this.state.set('empty'); return; }
      this.state.set('ready');
      let first = g.routes.find(v => v.r.coverage === 'resolved' && v.queries.length) ?? g.routes[0];
      if (p.gaps) { this.filter.set('gaps'); first = g.routes.find(v => v.r.coverage !== 'resolved') ?? first; }
      this.open(first);
    } catch (error) { this.problem.set(message(error)); this.state.set('error'); }
  }

  // ---- navigation ----
  open(v: RouteView, keep?: Sel) {
    this.routeId.set(v.id);
    this.sel.set(keep ?? { kind: 'route' });
    this.expanded.set(new Set());
    afterNextRender(() => this.fit(), { injector: this.injector });
  }
  select(s: Sel) { if (!this.dragged) this.sel.set(s); }
  // arrange drops the dragged positions of the open route.
  arrange() {
    const id = this.routeId();
    this.moved.update(all => { const next = new Map(all); next.delete(id); return next; });
    afterNextRender(() => this.fit(), { injector: this.injector });
  }
  go(v: RouteView) { const s = this.sel(); this.open(v, s.kind === 'pin' || s.kind === 'table' ? s : undefined); }
  routeKey(e: KeyboardEvent) {
    if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return;
    const items = Array.from(document.querySelectorAll<HTMLButtonElement>('nv-canvas .route')), i = items.indexOf(document.activeElement as HTMLButtonElement);
    const next = items[Math.max(0, Math.min(items.length - 1, i + (e.key === 'ArrowDown' ? 1 : -1)))];
    if (next) { e.preventDefault(); next.focus(); next.click(); }
  }
  key(e: KeyboardEvent) {
    const typing = (e.target as HTMLElement | null)?.closest?.('input, textarea');
    if (e.key === 'Escape' && !typing && !this.drawer()?.nativeElement.open) this.select({ kind: 'route' });
  }
  toggleRole(role: string) { const s = new Set(this.roles()); s.has(role) ? s.delete(role) : s.add(role); this.roles.set(s); }
  setCols(c: 'used' | 'all') { this.cols.set(c); this.expanded.set(new Set()); afterNextRender(() => this.fit(), { injector: this.injector }); }
  expand(key: string) { const s = new Set(this.expanded()); s.add(key); this.expanded.set(s); }

  // ---- pan and zoom ----
  fit() {
    const L = this.L(), el = this.svg()?.nativeElement;
    if (!L || !el) return;
    const b = el.getBoundingClientRect();
    if (!b.width) return;
    const B = bounds(L), w = B.w + 40, h = B.h + 60, top = 70, bottom = 60;
    const k = Math.max(.22, Math.min(1.25, (b.width - 40) / w, (b.height - top - bottom) / h));
    this.view.set({ k, tx: (b.width - w * k) / 2 - B.x * k, ty: top + 26 * k + ((b.height - top - bottom) - h * k) / 2 - B.y * k });
  }
  zoomAt(f: number, cx?: number, cy?: number) {
    const el = this.svg()?.nativeElement, v = this.view();
    if (!el) return;
    const b = el.getBoundingClientRect();
    cx ??= b.width / 2; cy ??= b.height / 2;
    const k = Math.max(.2, Math.min(2.5, v.k * f));
    this.view.set({ k, tx: cx - (cx - v.tx) * (k / v.k), ty: cy - (cy - v.ty) * (k / v.k) });
  }
  wheel(e: WheelEvent) {
    e.preventDefault();
    const b = this.svg()!.nativeElement.getBoundingClientRect();
    this.zoomAt(Math.exp(-e.deltaY * 0.0015), e.clientX - b.left, e.clientY - b.top);
  }
  private drag: { x: number; y: number; tx: number; ty: number; moved: boolean } | null = null;
  // card is the card being dragged; dragged swallows the click that ends a
  // drag, so dropping a card does not also select it.
  private card: { id: string; x: number; y: number; dx: number; dy: number; moved: boolean } | null = null;
  private dragged = false;
  readonly movingCard = signal(false);
  down(e: PointerEvent) {
    const handle = (e.target as Element).closest('[data-drag]');
    if (handle && e.button === 0) {
      const id = handle.getAttribute('data-drag')!, o = this.offsets().get(id) ?? { dx: 0, dy: 0 };
      this.card = { id, x: e.clientX, y: e.clientY, dx: o.dx, dy: o.dy, moved: false };
      handle.setPointerCapture(e.pointerId);
      return;
    }
    if ((e.target as Element).closest('[data-sel],[data-expand]')) return;
    const v = this.view();
    this.drag = { x: e.clientX, y: e.clientY, tx: v.tx, ty: v.ty, moved: false };
    this.svg()!.nativeElement.setPointerCapture(e.pointerId);
    this.dragging.set(true);
  }
  move(e: PointerEvent) {
    if (this.card) {
      const c = this.card, sx = e.clientX - c.x, sy = e.clientY - c.y;
      if (!c.moved && Math.abs(sx) + Math.abs(sy) <= 3) return;
      if (!c.moved) { c.moved = true; this.movingCard.set(true); }
      const k = this.view().k, id = this.routeId();
      this.moved.update(all => {
        const next = new Map(all), mine = new Map(next.get(id) ?? []);
        mine.set(c.id, { dx: c.dx + sx / k, dy: c.dy + sy / k });
        return next.set(id, mine);
      });
      return;
    }
    if (!this.drag) return;
    const dx = e.clientX - this.drag.x, dy = e.clientY - this.drag.y;
    if (Math.abs(dx) + Math.abs(dy) > 3) this.drag.moved = true;
    this.view.update(v => ({ ...v, tx: this.drag!.tx + dx, ty: this.drag!.ty + dy }));
  }
  up() {
    if (this.card) {
      if (this.card.moved) { this.dragged = true; setTimeout(() => this.dragged = false); }
      this.card = null;
      this.movingCard.set(false);
      return;
    }
    if (this.drag && !this.drag.moved && this.sel().kind !== 'route') this.select({ kind: 'route' });
    this.drag = null;
    this.dragging.set(false);
  }

  // ---- side widths ----
  private side: { which: 'left' | 'right'; x: number; w: number } | null = null;
  widthCss(which: 'left' | 'right') { const w = this.widths()[which]; return w === null ? null : w + 'px'; }
  private part(which: 'left' | 'right') {
    const host = this.svg()?.nativeElement.closest('nv-canvas');
    return host?.querySelector<HTMLElement>(which === 'left' ? 'aside' : 'section.panel') ?? null;
  }
  private setWidth(which: 'left' | 'right', w: number | null) {
    if (w !== null) {
      // Each side keeps a readable minimum and leaves the canvas at least 360px.
      const host = this.svg()?.nativeElement.closest('nv-canvas') as HTMLElement | null;
      const other = this.part(which === 'left' ? 'right' : 'left')?.offsetWidth ?? 300;
      const room = (host?.offsetWidth ?? 1400) - other - 360;
      const [min, cap] = which === 'left' ? [200, 620] : [260, 720];
      w = Math.round(Math.max(min, Math.min(cap, room, w)));
    }
    this.widths.update(v => ({ ...v, [which]: w }));
    try { w === null ? localStorage.removeItem('nv.canvas.' + which) : localStorage.setItem('nv.canvas.' + which, String(w)); } catch { /* storage off */ }
  }
  sideNow(which: 'left' | 'right') { return this.part(which)?.offsetWidth ?? 0; }
  sideDown(e: PointerEvent, which: 'left' | 'right') {
    if (e.button !== 0) return;
    e.preventDefault();
    this.side = { which, x: e.clientX, w: this.sideNow(which) };
    (e.currentTarget as Element).setPointerCapture(e.pointerId);
  }
  sideMove(e: PointerEvent) {
    const s = this.side;
    if (!s) return;
    const dx = e.clientX - s.x;
    this.setWidth(s.which, s.which === 'left' ? s.w + dx : s.w - dx);
  }
  sideUp() { this.side = null; }
  sideKey(e: KeyboardEvent, which: 'left' | 'right') {
    const step = e.shiftKey ? 64 : 16, grow = which === 'left' ? 'ArrowRight' : 'ArrowLeft', shrink = which === 'left' ? 'ArrowLeft' : 'ArrowRight';
    if (e.key === grow) this.setWidth(which, this.sideNow(which) + step);
    else if (e.key === shrink) this.setWidth(which, this.sideNow(which) - step);
    else if (e.key === 'Home') this.setWidth(which, null);
    else return;
    e.preventDefault();
  }
  sideReset(which: 'left' | 'right') { this.setWidth(which, null); }

  // ---- labels ----
  zoomText() { return Math.round(this.view().k * 100) + '%'; }
  fnKind(f: Fn) { return (f.kind + ' · ' + basename(f.src.file)).toUpperCase(); }
  // pinRoom is how many characters of a column name fit beside its role tags
  // or its type, so names never run under them.
  pinRoom(roles: number, type?: string) {
    const right = roles ? roles * 54 : type ? Math.min(type.length, 16) * 6.6 + 8 : 0;
    return Math.max(6, Math.floor((W.t - 36 - right) / 7.6));
  }
  queryLabel(q: Query) {
    const at = basename(q.src.file).replace(/\.go$/i, '').toUpperCase() + ':' + q.src.line;
    return q.stmt + ' · ' + truncStart(at, 30 - q.stmt.length);
  }
  queryTip(q: Query) { return [q.stmt + ' · ' + where(q.src), ...q.diags.map(d => reason(d.message))].join('\n'); }
  queryName(q: Query) { return trunc([...new Set(q.uses.map(u => u.t.replace(/^public\./, '')))].join(' + ') || 'sem tabela mapeada', 24); }
  queryHint(q: Query) {
    if (q.diags.length) return trunc('lacuna: ' + reason(q.diags[0].message).toLowerCase(), 30);
    const roles = [...new Set(q.uses.flatMap(u => u.cols.map(c => c[1])))];
    const n = q.uses.reduce((t, u) => t + new Set(u.cols.map(c => c[0])).size, 0);
    return trunc(plural(n, 'coluna', 'colunas') + (roles.length ? ' · ' + roles.map(r => roleLabel(r).toLowerCase()).join(', ') : ''), 30);
  }
  queryTables(q: Query) { return [...new Set(q.uses.map(u => u.t))].join(', '); }

  async copyQuery(text: string) {
    try {
      await navigator.clipboard.writeText(text);
      this.toasts.show('Consulta copiada.');
    } catch {
      this.toasts.show('Não foi possível copiar. Selecione o texto da consulta para copiar manualmente.');
    }
  }
  usedCount(c: { pins: { uses: unknown[]; missing: boolean }[] }) { return c.pins.filter(p => p.uses.length && !p.missing).length; }
  pinRoles(uses: { role: string }[]) { return [...new Set(uses.map(u => u.role))]; }
  isSel(kind: string, a?: string | number, b?: string) {
    const s = this.sel();
    if (s.kind !== kind) return false;
    if (s.kind === 'query') return s.qi === a;
    if (s.kind === 'table') return s.key === a;
    if (s.kind === 'pin') return s.key === a && s.col === b;
    return true;
  }
  dbLabel(id: string) { return id === LEGACY_DB ? 'PostgreSQL' : id; }
  stopReason(v: RouteView) { return v.diags[0] ? reason(v.diags[0].message) : 'Caminho não seguido até o banco'; }
  selKindLabel() { const k = this.sel().kind; return k === 'query' ? 'Consulta' : k === 'table' ? 'Tabela' : 'Coluna'; }
  closeDrawer(e: MouseEvent) { if (e.target === this.drawer()?.nativeElement) this.drawer()!.nativeElement.close(); }
}

function stored(which: 'left' | 'right') {
  try {
    const n = Number(localStorage.getItem('nv.canvas.' + which));
    return n > 0 ? n : null;
  } catch { return null; }
}
