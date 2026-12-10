import { Access, Column, Database, Diagnostic, ForeignKey, QueryEvidence, Route, Snapshot, Source, Table, basename, qualified, reason, where } from './model';

// The snapshot keeps one access per (query, table). The canvas groups them
// back into queries and hangs each query on the code step that runs it.
export interface Use { key: string; db: string; t: string; cols: [string, string][] }
export interface Query { i: number; stmt: string; src: Source; fn: number; uses: Use[]; diags: Diagnostic[]; evidence: QueryEvidence[] }
export interface Fn { symbol: string; src: Source; kind: string }
export interface RouteView {
  id: string; r: Route; label: string; repo: string; dbs: string[];
  fns: Fn[]; queries: Query[]; diags: Diagnostic[]; hay: string;
}
export interface TableInfo { key: string; db: string; t: string; def: Table | null; fks: ForeignKey[] }

export const LEGACY_DB = 'postgres';

export class Graph {
  readonly dbs: Database[];
  readonly routes: RouteView[];
  private readonly tables = new Map<string, TableInfo>();

  constructor(readonly snapshot: Snapshot) {
    this.dbs = snapshot.version === 1
      ? [{ id: LEGACY_DB, status: snapshot.catalog ? 'ready' : 'pending_ddl', catalog: snapshot.catalog }]
      : snapshot.databases ?? [];
    for (const db of this.dbs) {
      const fks = db.catalog?.foreign_keys ?? [];
      for (const schema of db.catalog?.schemas ?? []) for (const table of schema.tables) {
        const t = schema.name + '.' + table.name, key = db.id + '|' + t;
        this.tables.set(key, { key, db: db.id, t, def: table, fks: fks.filter(fk => qualified(fk.from) === t) });
      }
    }
    this.routes = snapshot.routes.map((r, i) => this.view(r, i));
  }

  table(key: string): TableInfo {
    const known = this.tables.get(key);
    if (known) return known;
    const [db, t] = key.split('|');
    return { key, db, t, def: null, fks: [] };
  }
  dbOf(r: Route, a: Access) {
    return a.database || r.database || (this.dbs.length === 1 ? this.dbs[0].id : '');
  }
  // usesOf lists every route that touches a table, or one of its columns.
  usesOf(key: string, col?: string) {
    const out: { v: RouteView; q: Query; roles: string[] }[] = [];
    for (const v of this.routes) for (const q of v.queries) for (const u of q.uses) {
      if (u.key !== key) continue;
      const roles = [...new Set(u.cols.filter(c => !col || c[0] === col).map(c => c[1]))];
      if (roles.length) out.push({ v, q, roles });
    }
    return out;
  }

  private view(r: Route, i: number): RouteView {
    const fns: Fn[] = (r.steps ?? []).map((s, k) => ({ symbol: s.symbol, src: s.source, kind: k === 0 ? 'handler' : 'chamada' }));
    if (!fns.length && r.handler?.file) fns.push({ symbol: basename(r.handler.file) + ':' + r.handler.line, src: r.handler, kind: 'handler' });
    const byQuery = new Map<string, Query>();
    const queryAt = (source: Source, statement: string) => {
      const id = where(source) + '|' + statement;
      let q = byQuery.get(id);
      if (!q) {
        q = { i: byQuery.size, stmt: statement.toUpperCase() || 'Consulta', src: source,
          fn: this.stepFor(fns, source), uses: [], diags: [], evidence: [] };
        byQuery.set(id, q);
      }
      return q;
    };
    for (const a of r.accesses) {
      const q = queryAt(a.source, a.statement);
      const db = this.dbOf(r, a), t = qualified(a), key = db + '|' + t;
      let u = q.uses.find(x => x.key === key);
      if (!u) { u = { key, db, t, cols: [] }; q.uses.push(u); }
      for (const c of a.columns) if (!u.cols.some(x => x[0] === c.name && x[1] === c.role)) u.cols.push([c.name, c.role]);
    }
    for (const entry of r.queries ?? []) {
      if (entry.text.trim()) queryAt(entry.source, entry.statement ?? '').evidence.push(entry);
    }
    const queries = [...byQuery.values()];
    const diags = r.diagnostics ?? [];
    for (const d of diags) for (const q of queries) if (where(q.src) === where(d.source)) q.diags.push(d);
    const dbs = [...new Set([r.database, ...queries.flatMap(q => q.uses.map(u => u.db))].filter((x): x is string => !!x))];
    const hay = [r.method, r.path, r.summary ?? '', r.repository ?? '', ...queries.flatMap(q => q.uses.flatMap(u => [u.t, ...u.cols.map(c => u.t + '.' + c[0])]))]
      .join(' ').toLowerCase();
    return { id: 'r' + i, r, label: r.method + ' ' + r.path, repo: r.repository || 'repositório', dbs, fns, queries, diags, hay };
  }
  private stepFor(fns: Fn[], src: Source) {
    let best = -1;
    fns.forEach((f, k) => { if (f.src.file === src.file && f.src.line <= src.line) best = k; });
    return best >= 0 ? best : fns.length - 1;
  }
}

// ---------- layout ----------
export const X = { route: 40, fn: 300, q: 590, t: 930 }, W = { route: 200, fn: 220, q: 250, t: 280 };
export const PIN = 30, HEAD = 44;

export interface PinUse { role: string; qi: number }
export interface Pin { col: Column | { name: string; type: string; nullable?: boolean }; uses: PinUse[]; missing: boolean; y: number }
export interface Conn { qs: number[]; key: string; t: string; db: string; info: TableInfo; pins: Pin[]; hidden: number; total: number; x: number; y: number; w: number; h: number }
export interface Box { x: number; y: number; w: number; h: number }
export interface Layout {
  route: Box; fns: (Fn & Box & { i: number })[]; qs: (Query & Box)[];
  extra: (Box & { kind: 'stop' | 'none' })[]; conns: Conn[]; H: number;
}

export function layout(g: Graph, v: RouteView, all: boolean, expanded: Set<string>): Layout {
  const fns = v.fns.map((f, i) => ({ ...f, i, x: X.fn, y: i * 86, w: W.fn, h: 62 }));
  const qs = v.queries.map((q, i) => ({ ...q, x: X.q, y: i * 108, w: W.q, h: 86 }));
  const extra = v.queries.length ? [] : [{ kind: (v.r.coverage === 'resolved' ? 'none' : 'stop') as 'stop' | 'none', x: X.q, y: 0, w: W.q, h: 86 }];
  const order: { key: string; used: Map<string, PinUse[]>; qs: Set<number> }[] = [];
  v.queries.forEach((q, qi) => q.uses.forEach(u => {
    let tc = order.find(o => o.key === u.key);
    if (!tc) { tc = { key: u.key, used: new Map(), qs: new Set() }; order.push(tc); }
    tc.qs.add(qi);
    for (const [c, role] of u.cols) { const list = tc.used.get(c) ?? []; list.push({ role, qi }); tc.used.set(c, list); }
  }));
  let ty = 0;
  const conns: Conn[] = order.map(tc => {
    const info = g.table(tc.key), defCols = info.def?.columns ?? [];
    const shown = all || expanded.has(tc.key) ? defCols : defCols.filter(c => tc.used.has(c.name));
    const pins: Pin[] = shown.map(c => ({ col: c, uses: tc.used.get(c.name) ?? [], missing: false, y: 0 }));
    // Columns the query uses but the DDL lacks still get a pin, marked as missing.
    for (const [name, uses] of tc.used) if (!defCols.some(c => c.name === name)) pins.push({ col: { name, type: '' }, uses, missing: true, y: 0 });
    const hidden = defCols.length - shown.length;
    const h = HEAD + pins.length * PIN + (hidden ? 30 : 6);
    const c: Conn = { qs: [...tc.qs], key: tc.key, t: info.t, db: info.db, info, pins, hidden, total: defCols.length, x: X.t, y: ty, w: W.t, h };
    ty += h + 30;
    return c;
  });
  const laneH = (arr: Box[]) => arr.length ? Math.max(...arr.map(n => n.y + n.h)) : 0;
  const H = Math.max(laneH(fns), laneH([...qs, ...extra]), laneH(conns), 72);
  const center = (arr: Box[]) => { const off = (H - laneH(arr)) / 2; arr.forEach(n => n.y += off); };
  center(fns); center([...qs, ...extra]); center(conns);
  conns.forEach(c => c.pins.forEach((p, i) => p.y = c.y + HEAD + i * PIN + PIN / 2));
  return { route: { x: X.route, y: H / 2 - 36, w: W.route, h: 72 }, fns, qs, extra, conns, H };
}

// Offset is how far a person dragged a card from its automatic place. Ids are
// "route", "f<i>" for functions, "q<i>" for queries, "x<i>" for the stop card
// and "t:<table key>" for tables.
export type Offsets = ReadonlyMap<string, { dx: number; dy: number }>;

// place moves the cards of a fresh layout by the dragged offsets; wires and
// edges are drawn from the moved boxes, so they follow.
export function place(L: Layout, off: Offsets): Layout {
  if (!off.size) return L;
  const shift = (b: Box, id: string) => { const o = off.get(id); if (o) { b.x += o.dx; b.y += o.dy; } return o; };
  shift(L.route, 'route');
  L.fns.forEach(f => shift(f, 'f' + f.i));
  L.qs.forEach(q => shift(q, 'q' + q.i));
  L.extra.forEach((e, i) => shift(e, 'x' + i));
  L.conns.forEach(c => { const o = shift(c, 't:' + c.key); if (o) c.pins.forEach(p => p.y += o.dy); });
  return L;
}

// bounds is the box around every card, for framing the view.
export function bounds(L: Layout): Box {
  const all: Box[] = [L.route, ...L.fns, ...L.qs, ...L.extra, ...L.conns];
  const x = Math.min(0, ...all.map(b => b.x)), y = Math.min(0, ...all.map(b => b.y));
  const r = Math.max(X.t + W.t, ...all.map(b => b.x + b.w)), btm = Math.max(L.H, ...all.map(b => b.y + b.h));
  return { x, y, w: r - x, h: btm - y };
}

// down draws a vertical link between stacked function cards, bending when a
// card was dragged sideways.
export const down = (x1: number, y1: number, x2: number, y2: number) => {
  const d = Math.max(16, (y2 - y1) / 2);
  return `M${x1} ${y1} C${x1} ${y1 + d}, ${x2} ${y2 - d}, ${x2} ${y2}`;
};

export const curve = (x1: number, y1: number, x2: number, y2: number) => {
  const d = Math.max(40, (x2 - x1) / 2);
  return `M${x1} ${y1} C${x1 + d} ${y1}, ${x2 - d} ${y2}, ${x2} ${y2}`;
};

export interface Wire { id: string; q: number; key: string; col: string; role: string; d: string }
export function wires(L: Layout): Wire[] {
  const out: Wire[] = [];
  for (const q of L.qs) {
    const ends: { c: Conn; p: Pin; role: string }[] = [];
    for (const c of L.conns) for (const p of c.pins) for (const u of p.uses) if (u.qi === q.i) ends.push({ c, p, role: u.role });
    ends.sort((a, b) => a.p.y - b.p.y);
    // A table read without known columns (dynamic SQL) gets one wire to its header.
    for (const c of L.conns) if (c.qs.includes(q.i) && !c.pins.some(p => p.uses.some(u => u.qi === q.i))) {
      out.push({ id: `${q.i}|${c.key}|*`, q: q.i, key: c.key, col: '', role: 'unknown', d: curve(q.x + q.w, q.y + q.h / 2, c.x - 2, c.y + HEAD / 2) });
    }
    ends.forEach((e, k) => {
      const sy = q.y + 18 + (ends.length > 1 ? k * (q.h - 36) / (ends.length - 1) : (q.h - 36) / 2);
      const dup = e.p.uses.filter(u => u.qi === q.i);
      const off = dup.length > 1 ? (dup.findIndex(u => u.role === e.role) - (dup.length - 1) / 2) * 4 : 0;
      out.push({ id: `${q.i}|${e.c.key}|${e.p.col.name}|${e.role}`, q: q.i, key: e.c.key, col: e.p.col.name, role: e.role, d: curve(q.x + q.w, sy, e.c.x - 7, e.p.y + off) });
    });
  }
  return out;
}

// Warnings group diagnostics by origin and reason, for the drawer.
export interface WarnGroup { reason: string; origin: string; items: { at: string; msg: string }[] }
export function warnings(g: Graph): WarnGroup[] {
  const groups = new Map<string, WarnGroup>();
  const add = (origin: string, d: Diagnostic, at: string, ddl = false) => {
    const why = reason(d.message, ddl), id = origin + '|' + why;
    const group = groups.get(id) ?? { reason: why, origin, items: [] };
    group.items.push({ at, msg: d.message });
    groups.set(id, group);
  };
  for (const d of g.snapshot.diagnostics ?? []) add(d.repository || 'análise', d, where(d.source));
  for (const v of g.routes) for (const d of v.diags) add(v.repo, d, where(d.source) + ' · ' + v.label);
  for (const db of g.dbs) for (const d of db.catalog?.diagnostics ?? []) add(db.id === LEGACY_DB ? 'DDL' : db.id, d, where(d.source), true);
  return [...groups.values()].sort((a, b) => b.items.length - a.items.length);
}
