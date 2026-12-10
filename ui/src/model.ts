// Snapshot written by the Go analyzer (versions 1 to 3).
export interface Source { file: string; line: number }
export interface Diagnostic { source: Source; message: string; repository?: string }
export interface ColumnUse { name: string; role: string }
export interface TableRef { schema: string; table: string }
export interface Access extends TableRef { database?: string; statement: string; source: Source; columns: ColumnUse[] }
export interface CodeStep { symbol: string; source: Source }
export interface QueryEvidence { source: Source; kind: 'sql' | 'gorm'; statement?: string; text: string; static: boolean }
export interface Route {
  method: string; path: string; source: Source; coverage: Coverage;
  repository?: string; database?: string; summary?: string; origin?: string; handler?: Source;
  accesses: Access[]; diagnostics?: Diagnostic[]; steps?: CodeStep[]; queries?: QueryEvidence[];
}
export type Coverage = 'resolved' | 'partial' | 'unresolved';
export interface Column { name: string; type: string; nullable: boolean; default?: string; source: Source }
export interface Key { name?: string; kind: string; columns: string[]; source: Source }
export interface Table { name: string; source: Source; columns: Column[]; keys?: Key[] }
export interface Schema { name: string; tables: Table[] }
export interface ForeignKey {
  name?: string; from: TableRef; to: TableRef; from_fields: string[]; to_fields?: string[];
  resolved: boolean; source: Source;
}
export interface Catalog { schemas: Schema[]; foreign_keys: ForeignKey[]; diagnostics?: Diagnostic[] }
export interface Database { id: string; status: string; ddl_sha256?: string; files?: string[]; catalog?: Catalog; problem?: string }
export interface Repository {
  id: string; database?: string; databases?: string[]; branch?: string; commit?: string; status: string;
  working_tree_dirty?: boolean; problem?: string; unsupported?: string;
}
export interface Snapshot {
  version: number; commit?: string; ddl_sha256?: string; working_tree_dirty?: boolean;
  routes: Route[]; diagnostics?: Diagnostic[]; repositories?: Repository[]; databases?: Database[]; catalog?: Catalog;
}

// Saved analyses and runs served by /api/analyses and /api/run.
export interface DraftDatabase { key: string; id: string; files: string[] }
export interface DraftRepository { key: string; id: string; path: string; databases: string[] }
export interface Draft { name: string; description: string; databases: DraftDatabase[]; repositories: DraftRepository[] }
export interface Summary { routes: number; resolved: number; partial: number; unresolved: number; tables: number; warnings: number; failed: number }
export interface LastRun { finished_at: string; input_hash: string; summary: Summary }
export interface Analysis extends Draft { id: string; created_at: string; updated_at: string; last_run?: LastRun; stale: boolean }

export type JobState = 'wait' | 'run' | 'ok' | 'err';
export interface RunJob {
  kind: 'db' | 'repo'; key: string; id: string; detail: string; state: JobState;
  phase: number; phases: string[]; result?: string; problem?: string;
}
export type RunPhase = 'running' | 'done' | 'cancelled' | 'failed';
export interface RunState {
  analysis: string; name: string; state: RunPhase; error?: string;
  started_at: string; finished_at?: string; jobs: RunJob[];
}
export interface DDLStats { tables: number; schemas: number; warnings: number }
export interface CheckoutInfo { branch?: string; commit: string; dirty?: boolean }

export const qualified = (ref: TableRef) => ref.schema + '.' + ref.table;
export const where = (source?: Source) => source?.file ? source.file + ':' + source.line : '';
export const basename = (file: string) => file.split(/[\\/]/).pop() ?? file;
export const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;
export const trunc = (s: string, n: number) => s.length > n ? s.slice(0, n - 1) + '…' : s;
// truncStart keeps the end of a text, where paths and file names differ.
export const truncStart = (s: string, n: number) => s.length > n ? '…' + s.slice(s.length - n + 1) : s;
// basePath is the longest path prefix, of two segments or more, shared by
// nearly all routes of a repository, such as /v1/api/orders. Lists show it once.
export function basePath(paths: string[]) {
  if (paths.length < 3) return '';
  const counts = new Map<string, number>();
  for (const p of paths) {
    const segs = p.split('/');
    for (let i = 3; i < segs.length; i++) {
      const k = segs.slice(0, i).join('/');
      counts.set(k, (counts.get(k) ?? 0) + 1);
    }
  }
  let best = '';
  for (const [k, n] of counts) if (n >= paths.length * .85 && k.length > best.length) best = k;
  return best;
}
export const relPath = (path: string, base: string) => base && path.startsWith(base + '/') ? path.slice(base.length) : path;
// shortTable drops the default schema from a table name.
export const shortTable = (t: string) => t.replace(/^public\./, '');

export const ROLES: Record<string, { label: string; abbr: string }> = {
  projection: { label: 'Projeção', abbr: 'PROJ' },
  filter: { label: 'Filtro', abbr: 'FILTRO' },
  write: { label: 'Escrita', abbr: 'ESCRITA' },
  join: { label: 'Junção', abbr: 'JUNÇÃO' },
  sort: { label: 'Ordenação', abbr: 'ORDEM' },
};
export const roleLabel = (role: string) => ROLES[role]?.label ?? role;
export const COVERAGE: Record<string, string> = { resolved: 'Resolvida', partial: 'Parcial', unresolved: 'Indeterminada' };

// The analyzer writes diagnostics in English; the interface groups them by
// reason in Portuguese and keeps the original text next to each occurrence.
const REASONS: [RegExp, string][] = [
  [/SQL is assembled at runtime|SQL dinâmico/i, 'SQL montado em execução'],
  [/Could not follow a call/i, 'Chamada fora dos padrões estáticos'],
  [/inline callback/i, 'Callback inline sem momento definido'],
  [/GORM clause is built at runtime/i, 'Cláusula GORM montada em execução'],
  [/GORM condition given as a struct|GORM association join|Could not read a GORM clause/i, 'Cláusula GORM não lida'],
  [/table of a GORM query/i, 'Tabela da consulta GORM não identificada'],
  [/implementation of an interface call/i, 'Interface com mais de uma implementação'],
  [/Gin route/i, 'Rota Gin não resolvida'],
  [/registered HTTP handler|net\/http route pattern/i, 'Handler HTTP não resolvido'],
  [/^Table .* is absent from the DDL/i, 'Tabela ausente do DDL'],
  [/exists in more than one linked database/i, 'Tabela em mais de um banco ligado'],
  [/^Column .*ambiguous/i, 'Coluna ambígua'],
  [/^Column /i, 'Coluna fora da consulta ou do DDL'],
  [/outside the supported PostgreSQL subset/i, 'SQL fora do subconjunto PostgreSQL suportado'],
  [/without PostgreSQL DDL|No PostgreSQL DDL/i, 'Sem DDL PostgreSQL'],
  [/Rota localizada pelo agente/i, 'Rota registrada pelo agente'],
  [/does not support yet/i, 'Roteador HTTP ainda não suportado'],
];

// noRoutes explains an analysis that read no route, naming the router a
// repository uses when the analyzer does not support it yet.
export function noRoutes(repos: Repository[] = []) {
  const named = repos.filter(r => r.unsupported).map(r => `${r.id} usa ${r.unsupported}`);
  if (named.length) return `${named.join('; ')}, que o analisador ainda não suporta. Hoje ele lê rotas do net/http (http.HandleFunc e http.Handle) e do Gin.`;
  return 'O analisador lê rotas do net/http (http.HandleFunc e http.Handle) e do Gin. Confira se os checkouts apontam para a raiz dos serviços HTTP.';
}
export function reason(message: string, fromDDL = false) {
  for (const [pattern, label] of REASONS) if (pattern.test(message)) return label;
  return fromDDL ? 'Trecho do DDL fora do recorte' : 'Outro motivo';
}
