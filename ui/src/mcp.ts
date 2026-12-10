import { Component, computed, input, signal } from '@angular/core';
import { api, message } from './services';

interface McpConfig { executable: string; snapshot: string; analysesDir: string }

@Component({
  selector: 'nv-mcp',
  template: `
<section class="pane mcp" aria-labelledby="mcp-title">
  <h2 id="mcp-title">Usar no MCP</h2>
  <p class="note">O MCP lê a análise “{{ analysis() }}” pelo nome. Peça ao agente: “monte um UPDATE em Y”, “confira este SQL” ou “onde a coluna X é escrita”.</p>
  @if (config(); as c) {
    <div class="mcp-heading"><h3>Claude Code</h3><button type="button" class="btn sm" (click)="copy(command(), 'Comando copiado.')">Copiar comando</button></div>
    <p class="note">Execute no {{ windows() ? 'PowerShell' : 'terminal' }} da máquina onde o NexusVein está instalado.</p>
    <pre class="sql" tabindex="0" aria-label="Comando do Claude Code"><code>{{ command() }}</code></pre>
    <div class="mcp-heading"><h3>Outros clientes MCP</h3><button type="button" class="btn sm" (click)="copy(json(), 'JSON copiado.')">Copiar JSON</button></div>
    <pre class="sql" tabindex="0" aria-label="Configuração JSON do cliente MCP"><code>{{ json() }}</code></pre>
    <p class="note">Adicione esta entrada à configuração do cliente. Transporte stdio. Análises em <code>{{ c.analysesDir }}</code>.</p>
  } @else if (error()) {
    <p role="alert">{{ error() }}</p>
    <button type="button" class="btn sm" (click)="load()">Tentar carregar configuração de novo</button>
  } @else {
    <p class="note">Carregando configuração do MCP…</p>
  }
  <p class="mcp-feedback" aria-live="polite" aria-atomic="true">{{ feedback() }}</p>
</section>`,
})
export class McpPanel {
  readonly analysis = input.required<string>();
  readonly config = signal<McpConfig | null>(null);
  readonly error = signal('');
  readonly feedback = signal('');
  readonly windows = computed(() => /^[A-Za-z]:|^\\\\/.test(this.config()?.executable ?? ''));
  private readonly args = computed(() => ['mcp', '--snapshot', this.config()?.snapshot ?? '', '--analysis', this.analysis()]);
  readonly command = computed(() => {
    const quote = (value: string) => "'" + (this.windows() ? value.replaceAll("'", "''") : value.replaceAll("'", "'\"'\"'")) + "'";
    return `claude mcp add nexusvein -- ${quote(this.config()?.executable ?? '')} mcp --snapshot ${quote(this.config()?.snapshot ?? '')} --analysis ${quote(this.analysis())}`;
  });
  readonly json = computed(() => JSON.stringify({ mcpServers: { nexusvein: { command: this.config()?.executable ?? '', args: this.args() } } }, null, 2));

  constructor() { void this.load(); }

  async load() {
    this.error.set('');
    try {
      const config = await api<McpConfig>('GET', '/api/mcp');
      if (!config) throw new Error('Configuração do MCP indisponível.');
      this.config.set(config);
    } catch (error) { this.error.set(message(error)); }
  }

  async copy(value: string, success: string) {
    this.feedback.set('');
    try {
      await navigator.clipboard.writeText(value);
      this.feedback.set(success);
    } catch {
      this.feedback.set('Não foi possível copiar. Selecione o texto e copie manualmente.');
    }
  }
}
