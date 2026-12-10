import { Component, input } from '@angular/core';

export interface Counts { routes: number; resolved: number; partial: number; unresolved: number }

// Coverage shows how many routes the analysis resolved, partly resolved or lost.
@Component({
  selector: 'nv-coverage',
  template: `
<div class="cov" [class.wide]="wide()" role="img" [attr.aria-label]="s().resolved + ' resolvidas, ' + s().partial + ' parciais, ' + s().unresolved + ' indeterminadas'">
  <i class="ok" [style.width.%]="pct(s().resolved)"></i><i class="partial" [style.width.%]="pct(s().partial)"></i><i class="fail" [style.width.%]="pct(s().unresolved)"></i>
</div>
<div class="covtxt"><span class="c-ok"><b>{{ s().resolved }}</b> resolvidas</span><span class="c-partial"><b>{{ s().partial }}</b> parciais</span><span class="c-fail"><b>{{ s().unresolved }}</b> indeterminadas</span></div>`,
})
export class Coverage {
  readonly s = input.required<Counts>();
  readonly wide = input(false);
  pct(n: number) { return this.s().routes ? n / this.s().routes * 100 : 0; }
}
