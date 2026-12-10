import { Component, computed, input, output } from '@angular/core';
import { plural, trunc } from './model';

export interface WireDb { key: string; id: string; files: number }
export interface WireRepo { key: string; id: string; dbs: string[] }
export interface Armed { side: 'repo' | 'db'; key: string }

// Wiring draws repositories on the left, databases on the right and one wire
// per binding. In edit mode the nodes toggle bindings; in run mode the wires
// show the state of each repository job.
@Component({
  selector: 'nv-wiring',
  template: `
<svg [attr.viewBox]="'0 0 ' + (BX + W + 4) + ' ' + g().h" [attr.role]="mode() === 'edit' ? 'group' : 'img'" aria-label="Ligações entre repositórios e bancos">
  <text class="sub" [attr.x]="RX" y="12">REPOSITÓRIOS</text><text class="sub" [attr.x]="BX" y="12">BANCOS</text>
  @for (w of g().wires; track w.id) { <path [class]="'w ' + w.cls" [attr.d]="w.d"/> }
  @for (r of g().repos; track r.key) {
    <g [class]="mode() === 'edit' ? 'wn' + (r.armed ? ' armed' : '') + (r.cand ? ' cand' : '') : ''"
       [attr.tabindex]="mode() === 'edit' ? 0 : null" [attr.role]="mode() === 'edit' ? 'button' : null"
       [attr.aria-label]="mode() === 'edit' ? r.label : null" [attr.data-node]="'repo:' + r.key"
       (click)="hit('repo', r.key)" (keydown)="key($event, 'repo', r.key)">
      <rect class="nd" [attr.x]="RX" [attr.y]="r.y" [attr.width]="W" height="30" rx="8"/>
      <circle [class]="'dotp' + (r.on ? ' on' : '')" [attr.cx]="RX + W" [attr.cy]="r.y + 15" r="4.5"/>
      <text class="lbl" [attr.x]="RX + 10" [attr.y]="r.y + 19">{{ r.name }}</text>
    </g>
  }
  @for (b of g().dbs; track b.key) {
    <g [class]="mode() === 'edit' ? 'wn' + (b.armed ? ' armed' : '') + (b.cand ? ' cand' : '') : ''"
       [attr.tabindex]="mode() === 'edit' ? 0 : null" [attr.role]="mode() === 'edit' ? 'button' : null"
       [attr.aria-label]="mode() === 'edit' ? b.label : null" [attr.data-node]="'db:' + b.key" [attr.data-fk]="b.key + ':bind'"
       (click)="hit('db', b.key)" (keydown)="key($event, 'db', b.key)">
      <rect class="hd" [attr.x]="BX" [attr.y]="b.y" [attr.width]="W" height="30" rx="8"/>
      <circle [class]="'dotp' + (b.on ? ' on' : '')" [attr.cx]="BX" [attr.cy]="b.y + 15" r="4.5"/>
      <text class="hdt" [attr.x]="BX + 12" [attr.y]="b.y + 19">{{ b.name }}</text>
      <text class="cnt" [attr.x]="BX + W - 10" [attr.y]="b.y + 19" text-anchor="end"><title>{{ b.title }}</title>{{ b.files }}</text>
    </g>
  }
</svg>`,
})
export class Wiring {
  readonly dbs = input.required<WireDb[]>();
  readonly repos = input.required<WireRepo[]>();
  readonly mode = input<'edit' | 'run'>('edit');
  readonly states = input<Record<string, string>>({});
  readonly armed = input<Armed | null>(null);
  readonly act = output<string>();
  readonly RX = 4; readonly BX = 236; readonly W = 164;

  readonly g = computed(() => {
    const dbs = this.dbs(), repos = this.repos(), edit = this.mode() === 'edit', armed = edit ? this.armed() : null;
    const rowH = 42, top = 28, n = Math.max(repos.length, dbs.length, 1);
    const ry = (i: number) => top + i * rowH + (n - repos.length) * rowH / 2;
    const by = (j: number) => top + j * rowH + (n - dbs.length) * rowH / 2;
    const wires: { id: string; d: string; cls: string }[] = [];
    repos.forEach((r, i) => r.dbs.forEach(k => {
      const j = dbs.findIndex(b => b.key === k);
      if (j < 0) return;
      let cls = '';
      if (!edit) cls = this.states()[r.key] ?? 'wait';
      else if (armed && !((armed.side === 'repo' && armed.key === r.key) || (armed.side === 'db' && armed.key === k))) cls = 'dim';
      const y1 = ry(i) + 15, y2 = by(j) + 15, x1 = this.RX + this.W, x2 = this.BX;
      wires.push({ id: r.key + '>' + k, cls, d: `M${x1} ${y1} C${x1 + 34} ${y1}, ${x2 - 34} ${y2}, ${x2} ${y2}` });
    }));
    const armedRepo = armed?.side === 'repo' ? repos.find(r => r.key === armed.key) : undefined;
    const armedDb = armed?.side === 'db' ? dbs.find(b => b.key === armed.key) : undefined;
    return {
      h: n * rowH + top, wires,
      repos: repos.map((r, i) => {
        const nm = r.id || 'sem nome';
        return {
          key: r.key, y: ry(i), on: r.dbs.length > 0, name: trunc(nm, 19),
          armed: armed?.side === 'repo' && armed.key === r.key, cand: !!armedDb,
          label: armedDb ? `${r.dbs.includes(armedDb.key) ? 'Desligar' : 'Ligar'} ${nm} e ${armedDb.id || 'banco sem nome'}` : `Repositório ${nm}. Escolher para ligar a um banco`,
        };
      }),
      dbs: dbs.map((b, j) => {
        const nm = b.id || 'sem nome';
        return {
          key: b.key, y: by(j), on: repos.some(r => r.dbs.includes(b.key)), name: trunc(nm, 16), files: b.files,
          title: plural(b.files, 'arquivo DDL', 'arquivos DDL'),
          armed: armed?.side === 'db' && armed.key === b.key, cand: !!armedRepo,
          label: armedRepo ? `${armedRepo.dbs.includes(b.key) ? 'Desligar' : 'Ligar'} ${armedRepo.id || 'repositório sem nome'} e ${nm}` : `Banco ${nm}. Escolher para ligar a um repositório`,
        };
      }),
    };
  });

  hit(side: string, key: string) { if (this.mode() === 'edit') this.act.emit(side + ':' + key); }
  key(e: KeyboardEvent, side: string, key: string) {
    if (this.mode() !== 'edit' || (e.key !== 'Enter' && e.key !== ' ')) return;
    e.preventDefault();
    this.act.emit(side + ':' + key);
  }
}
