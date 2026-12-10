# NexusVein para Windows x64

Extraia a pasta para um local gravável ou use a pasta instalada pelo Synapse.
Execute **Abrir-NexusVein.cmd** para abrir a interface no navegador padrão.
Informe a raiz do repositório Go e o arquivo DDL PostgreSQL. Para analisar um
checkout, mantenha o Git no PATH. A consulta de um snapshot usa apenas o binário
e, para a interface, um navegador.

## Terminal

No PowerShell, a partir da pasta extraída:

```powershell
.\NexusVein.exe analyze --repo C:\projetos\api --ddl C:\projetos\schema.sql --out .\nexusvein.json
.\NexusVein.exe export --snapshot .\nexusvein.json --out .\docs\nexusvein
```

O arquivo docs/nexusvein/index.md é o índice da exportação. Copie a pasta
completa para preservar os links entre rotas e tabelas.

## MCP e skill

Configure o cliente MCP com o caminho absoluto de **NexusVein.exe** como comando
e os argumentos **mcp --snapshot caminho-absoluto-para-nexusvein.json**.
A ferramenta **lookup_lineage** consulta o snapshot por rota, tabela ou coluna.

A skill distribuída está em **skills/nexusvein-analysis/SKILL.md**. Use-a no
agente para gerar uma análise e explicar as rotas a partir das evidências.
