import { CheckoutInfo, DDLStats, Draft, plural } from './model';

// Editable form of a saved analysis. Keys stay stable while identifiers change.
export interface EdDb { key: string; id: string; files: string[]; parsed: DDLStats | null; problem: string; busy: boolean }
export interface EdRepo { key: string; id: string; path: string; dbs: string[]; git: CheckoutInfo | null; problem: string; busy: boolean }
export interface EdDraft { name: string; desc: string; dbs: EdDb[]; repos: EdRepo[] }

export const uid = () => 'k' + Math.random().toString(36).slice(2, 10);
export const ID_PATTERN = /^[a-z0-9][a-z0-9_-]{0,47}$/;
export const cleanId = (v: string) => v.toLowerCase().replace(/[^a-z0-9_-]/g, '').slice(0, 48);
export const slug = (path: string) => cleanId((path.split(/[\\/]/).filter(Boolean).pop() ?? '').replace(/\.(sql|txt)$/i, '')).replace(/^[_-]+/, '');

export function toEditable(draft: Draft): EdDraft {
  return {
    name: draft.name, desc: draft.description,
    dbs: draft.databases.map(b => ({ key: b.key, id: b.id, files: b.files.length ? [...b.files] : [''], parsed: null, problem: '', busy: false })),
    repos: draft.repositories.map(r => ({ key: r.key, id: r.id, path: r.path, dbs: [...r.databases], git: null, problem: '', busy: false })),
  };
}
export function toDraft(d: EdDraft): Draft {
  return {
    name: d.name.trim(), description: d.desc.trim(),
    databases: d.dbs.map(b => ({ key: b.key, id: b.id.trim(), files: b.files.map(f => f.trim()).filter(Boolean) })),
    repositories: d.repos.map(r => ({ key: r.key, id: r.id.trim(), path: r.path.trim(), databases: r.dbs.filter(k => d.dbs.some(b => b.key === k)) })),
  };
}

export interface Check { lvl: 'err' | 'warn'; msg: string; fk: string | null }
export interface Audit { list: Check[]; fields: Record<string, string>; errs: number; warns: number }

const nameOf = (x: { id: string }, i: number, kind: string) => x.id.trim() || `${kind} ${i + 1} (sem nome)`;
export const dbName = (b: { id: string }, i: number) => nameOf(b, i, 'Banco');
export const repoName = (r: { id: string }, i: number) => nameOf(r, i, 'Repositório');

// audit mirrors the server validation so problems show up while editing.
export function audit(d: Draft | EdDraft): Audit {
  const e = 'dbs' in d ? d : { name: d.name, dbs: d.databases.map(b => ({ key: b.key, id: b.id, files: b.files })),
    repos: d.repositories.map(r => ({ key: r.key, id: r.id, path: r.path, dbs: r.databases })) };
  const list: Check[] = [], fields: Record<string, string> = {};
  const add = (lvl: 'err' | 'warn', msg: string, fk: string | null, fmsg?: string) => {
    list.push({ lvl, msg, fk });
    if (lvl === 'err' && fk && !fields[fk]) fields[fk] = fmsg ?? msg;
  };
  if (!e.name.trim()) add('err', 'Dê um nome à análise.', 'name');
  const seenDb = new Set<string>(), seenRepo = new Set<string>();
  e.dbs.forEach((b, i) => {
    const n = dbName(b, i), id = b.id.trim();
    if (!id) add('err', `${n}: falta o identificador.`, `${b.key}:id`, 'Informe um identificador.');
    else if (!ID_PATTERN.test(id)) add('err', `${n}: o identificador deve começar com letra ou número.`, `${b.key}:id`, 'Comece com letra minúscula ou número.');
    else if (seenDb.has(id)) add('err', `Dois bancos usam o identificador ${id}.`, `${b.key}:id`, 'Já existe um banco com este identificador.');
    seenDb.add(id);
    if (!b.files.some(f => f.trim())) add('err', `${n}: adicione ao menos um arquivo DDL.`, `${b.key}:files`, 'Adicione ao menos um arquivo DDL.');
    if (!e.repos.some(r => r.dbs.includes(b.key))) add('warn', `${n} não está ligado a nenhum repositório. As tabelas entram no catálogo, sem rotas.`, `${b.key}:bind`);
  });
  e.repos.forEach((r, i) => {
    const n = repoName(r, i), id = r.id.trim();
    if (!id) add('err', `${n}: falta o identificador.`, `${r.key}:id`, 'Informe um identificador.');
    else if (!ID_PATTERN.test(id)) add('err', `${n}: o identificador deve começar com letra ou número.`, `${r.key}:id`, 'Comece com letra minúscula ou número.');
    else if (seenRepo.has(id)) add('err', `Dois repositórios usam o identificador ${id}.`, `${r.key}:id`, 'Já existe um repositório com este identificador.');
    seenRepo.add(id);
    if (!r.path.trim()) add('err', `${n}: informe a pasta do checkout Git.`, `${r.key}:path`, 'Informe a pasta do checkout Git.');
    if (!r.dbs.some(k => e.dbs.some(b => b.key === k))) add('warn', `${n} não acessa nenhum banco. As rotas aparecem sem validação de schema.`, `${r.key}:bind`);
  });
  if (!e.repos.length) add('err', 'Adicione ao menos um repositório.', null);
  list.sort((a, b) => (a.lvl === 'err' ? 0 : 1) - (b.lvl === 'err' ? 0 : 1));
  return { list, fields, errs: list.filter(x => x.lvl === 'err').length, warns: list.filter(x => x.lvl === 'warn').length };
}

export const pendencies = (n: number) => n === 1 ? '1 pendência impede' : `${n} pendências impedem`;
export const checkCount = (au: Audit) => !au.list.length ? 'sem pendências'
  : [au.errs && plural(au.errs, 'pendência', 'pendências'), au.warns && plural(au.warns, 'aviso', 'avisos')].filter(Boolean).join(' · ');
