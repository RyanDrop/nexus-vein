# NexusVein

**Do endpoint à coluna, com evidência no código.**

O NexusVein mapeia como uma API usa o banco de dados. Abra uma rota para seguir o caminho do handler até as consultas, ou comece por uma coluna para descobrir quais endpoints a leem, filtram ou gravam.

[Começar](#começar) · [Usar com seu projeto](#usar-com-seu-projeto) · [Suporte atual](#suporte-atual) · [Como funciona](#como-funciona) · [Como contribuir](#como-contribuir)

```mermaid
flowchart LR
    A["Rota HTTP"] --> B["Handler e chamadas"]
    B --> C["SQL ou GORM"]
    C --> D["Tabelas e colunas"]
```

- **Conheça uma API.** Encontre a rota, acompanhe as chamadas e abra a evidência no código.
- **Revise uma migration.** Parta da coluna que vai mudar e veja onde ela é consultada ou gravada.
- **Reaproveite a análise.** Explore o canvas no navegador, consulte o snapshot via MCP ou gere documentação Markdown para a equipe.

## Suporte atual

| Etapa | Suporte automático hoje |
| --- | --- |
| Código-fonte | Go em um checkout Git local |
| Rotas HTTP | `net/http` e Gin, incluindo grupos com prefixos |
| Acesso a dados | `database/sql` e padrões de GORM, incluindo `Raw`, `Exec` e cadeias de métodos |
| Banco de dados | PostgreSQL, a partir de arquivos DDL `.sql` ou `.txt` |
| Saídas | Interface local com análises salvas, snapshot JSON, MCP via stdio e exportação Markdown |

O motor roda localmente, sem executar a aplicação analisada, conectar ao banco ou chamar um modelo de IA. Um agente pode consultar os resultados pelo MCP se você conectar um cliente.

## Começar

Na raiz do checkout, com **Git**, **Go 1.25+** e **Node.js 24**, compile a interface e abra o NexusVein:

```sh
npm --prefix ui ci
npm --prefix ui run build
go run ./cmd/nexusvein ui
```

O NexusVein abre a interface em `127.0.0.1`. Crie uma análise com um ou mais checkouts Git locais, adicione os arquivos DDL de cada banco e associe os bancos aos repositórios. Depois de executar, abra uma rota no canvas para ver as consultas e as colunas associadas.

### Demonstração com uma loja fictícia

O [exemplo em Go](examples/checks-demo/README.md) inclui um CRUD de cheques, o [DDL PostgreSQL](examples/checks-demo/schema.sql) e [dados sintéticos](examples/checks-demo/seed.sql). O DDL descreve as tabelas e colunas usadas pelo analisador. O arquivo de dados serve para quem também quiser executar a API de exemplo.

1. **Configure as entradas.** Crie a análise e cadastre o banco `loja-demo` com `schema.sql`. Aponte `checks-demo` para o checkout Git do exemplo e ligue o repositório ao banco no quadro **Ligações**.
2. **Execute a análise.** Clique em **Salvar e analisar**. O NexusVein segue as chamadas a partir das rotas e cruza as consultas encontradas com o DDL. Neste exemplo, ele resolve cinco rotas. Os avisos do DDL indicam restrições `CHECK` que o catálogo não exibe.
3. **Explore o resultado.** Abra o canvas e selecione `GET /v1/reports/checks`. As duas consultas da rota se ligam a cinco tabelas. As cores indicam projeção, filtro, junção, escrita e ordenação quando presentes. Clique numa coluna para ver seus usos.
4. **Copie o SQL.** Selecione um cartão de consulta e clique em **Copiar consulta** no painel de detalhes. O botão copia o texto armazenado na análise. Trechos aproximados são identificados no painel.

![Canvas escuro da rota GET /v1/reports/checks com duas consultas e cinco tabelas fictícias](docs/screenshots/nexusvein-canvas-relatorio.png)

<details>
<summary>Ver a configuração Git e DDL e o painel de cópia</summary>

![Editor em modo escuro com o checkout checks-demo ligado ao DDL do banco loja-demo](docs/screenshots/nexusvein-repositorio-e-ddl.png)

![Consulta SQL selecionada no canvas em modo escuro com o botão Copiar consulta](docs/screenshots/nexusvein-copiar-consulta.png)

</details>

### Testar com a API piloto

O repositório inclui uma [API sintética](examples/pilot/main.go) e o [DDL da tabela `public.orders`](examples/pilot/schema.sql). Na raiz do checkout, gere um snapshot e exporte o mapa:

```sh
go run ./cmd/nexusvein analyze --repo . --ddl examples/pilot/schema.sql --out nexusvein-piloto.json
go run ./cmd/nexusvein export --snapshot nexusvein-piloto.json --out docs/nexusvein-piloto
```

Abra `docs/nexusvein-piloto/index.md`. Como o checkout inteiro é analisado, o resultado também pode incluir as rotas do NexusVein e da demonstração de cheques. A [referência do piloto](examples/pilot/expected.md) descreve as quatro rotas do exemplo. Para abrir o snapshot no navegador, execute `go run ./cmd/nexusvein ui --snapshot nexusvein-piloto.json` após o build da interface.

## Usar com seu projeto

Para uma API Go com roteamento e acesso a banco da [matriz de suporte](#suporte-atual), use o código e o DDL da sua equipe como entradas.

1. **Escolha o checkout.** Abra um repositório Git local na branch que contém a API. No NexusVein, informe a raiz do checkout, onde `git rev-parse --show-toplevel` aponta.
2. **Separe o DDL PostgreSQL.** Use um arquivo de estrutura compatível com a versão da aplicação. Você pode usar os DDLs do projeto ou exportar a estrutura de um banco. O comando abaixo usa uma conexão já configurada no seu ambiente.

   ```sh
   pg_dump --schema-only --no-owner --no-privileges --dbname minha_base --file schema.sql
   ```

3. **Substitua as entradas da demonstração.** Em **Nova análise**, dê um nome ao seu banco e adicione o DDL. Cadastre o seu checkout no lugar de `checks-demo` e associe-o ao banco. Para múltiplos bancos, cadastre cada conjunto de DDLs separadamente e ligue a cada checkout os bancos que ele usa.
4. **Valide uma rota conhecida.** Clique em **Salvar e analisar**. No canvas, abra um endpoint cujo SQL você conhece e compare as tabelas, as colunas e as referências de arquivo e linha. Se aparecer uma lacuna, abra o diagnóstico para identificar onde o scanner parou.

Com o executável no PATH, o mesmo primeiro teste pode ser feito pelo terminal. Ajuste os três caminhos para sua máquina:

```sh
nexusvein analyze --repo /caminho/minha-api --ddl /caminho/schema.sql --out /caminho/minha-api.snapshot.json
```

Para compartilhar um caso nas Issues, monte um exemplo sintético com uma rota e um DDL pequeno. Os snapshots podem conter nomes internos e trechos de SQL do checkout analisado.

## Como funciona

1. O scanner lê a árvore sintática do Go, identifica registros de rota e segue chamadas que consegue resolver estaticamente.
2. O analisador extrai SQL ou reconstrói as operações conhecidas de uma cadeia GORM e cruza as referências com o catálogo do DDL.
3. O snapshot guarda tabelas, colunas, operações, evidências com arquivo e linha e a cobertura de cada rota. Quando a estrutura do SQL depende de valores em tempo de execução ou uma chamada é ambígua, o mapa registra a lacuna junto ao trecho identificado.

A interface organiza o resultado em análises salvas. Cada análise pode reunir vários repositórios e bancos, com vários arquivos DDL por banco. O [contrato do snapshot](internal/analysis/snapshot.go) é compartilhado pelo scanner, pela interface, pelo MCP e pela exportação.

### Usar o MCP

A tela de execução concluída tem a seção **Usar no MCP**, com a configuração para copiar. Para usar um executável persistente, compile com `go build -o nexusvein ./cmd/nexusvein`. No Windows, use `-o nexusvein.exe`. Se quiser a interface embutida, rode o build do front-end antes de compilar o binário.

Configure seu cliente MCP para iniciar o executável via stdio com os seguintes argumentos:

```text
nexusvein mcp --snapshot /caminho/absoluto/nexusvein.json --analysis "Minha análise"
```

| Ferramenta | O que faz |
| --- | --- |
| `list_analyses` | Lista as análises salvas e informa quais têm resultado. |
| `lookup_lineage` | Localiza evidências por rota, tabela ou coluna. |
| `inspect_catalog` | Lista tabelas ou detalha as colunas e chaves de uma tabela. |
| `table_context` | Mostra usos encontrados no código, exemplos de consultas e caminhos de `JOIN`. |
| `draft_query` | Gera rascunhos de `SELECT`, `UPDATE` e `INSERT` em PostgreSQL. |
| `check_query` | Verifica SQL contra o catálogo e mostra as rotas que usam as mesmas colunas. |

`--analysis` seleciona a análise padrão pelo nome ou ID. Sem esse argumento, o MCP usa o snapshot indicado se ele existir. Se houver uma única análise salva com resultado, ela pode servir de padrão. A maioria das ferramentas aceita `analysis` para escolher o resultado em cada consulta. A validação de SQL é estática. Os `JOINs` inferidos são marcados como tal.

#### Testar o MCP com a loja fictícia

O MCP dá a um cliente acesso programático ao mesmo resultado que você explora no canvas. Na tela de execução concluída de **Loja fictícia**, abra **Usar no MCP** e copie a configuração para seu cliente. A análise pode ser consultada por nome ou pelo arquivo de snapshot.

No MCP Inspector, conecte o executável por **stdio** e abra **Tools**. Selecione `check_query` e envie:

```json
{
  "sql": "SELECT reference, due_on FROM public.demo_checks WHERE status = 'open' ORDER BY due_on"
}
```

A ferramenta verifica estaticamente a consulta contra o DDL. O retorno mostra os problemas encontrados, os papéis das colunas e as rotas que usam as mesmas colunas.

![MCP Inspector em modo escuro mostrando o resultado de check_query para a tabela fictícia demo_checks](docs/screenshots/nexusvein-mcp-check-query.png)

<details>
<summary>Configuração em lote, importação de rotas e pacote Windows</summary>

### Analisar vários repositórios pelo terminal

Crie um `workspace.json` com os checkouts e os arquivos DDL. Caminhos relativos partem da pasta desse arquivo.

```json
{
  "repositories": [
    {"id": "pedidos", "path": "./pedidos-api", "databases": ["loja"]}
  ],
  "databases": [
    {"id": "loja", "files": ["./schema.sql", "./restricoes.sql"]}
  ]
}
```

```sh
go run ./cmd/nexusvein analyze --config workspace.json --out nexusvein.json
```

### Importar rotas levantadas por um agente

O agente pode gerar um manifesto com o hash completo do checkout e as rotas encontradas. Cada rota informa método, caminho HTTP completo e evidência com caminho relativo e linha a partir de 1. O manifesto pode incluir handler, resumo, passos intermediários e acessos confirmados no DDL. A importação preserva os resultados do scanner e substitui a importação anterior para aquele repositório. [Skill de análise](skills/nexusvein-analysis/SKILL.md)

```sh
go run ./cmd/nexusvein import-routes --snapshot nexusvein.json --repo pedidos --checkout ./pedidos-api --input rotas.json
```

### Gerar o pacote Windows x64

```powershell
pwsh -File scripts/package-windows.ps1
```

O pacote fica em `release/NexusVein-windows-amd64` com o executável, a interface embutida e a skill de análise. Git continua sendo necessário na máquina que vai analisar os checkouts. Para explorar outros comandos, rode `go run ./cmd/nexusvein --help`.

</details>

## Como contribuir

Quer analisar uma stack que usa no trabalho? O NexusVein recebe contribuições. **Java** e **Oracle Database** são duas frentes que podem avançar separadamente.

| Frente | Um bom primeiro recorte |
| --- | --- |
| **Java** | Descobrir rotas de um serviço Spring Boot pequeno, seguir um handler até uma consulta JDBC e registrar método, caminho e evidência. |
| **Oracle Database** | Ler um DDL sintético com tabelas, colunas e chaves, depois resolver um `SELECT` com `JOIN` usando esse catálogo. |
| **Go e PostgreSQL** | Reproduzir uma rota perdida, uma consulta dinâmica ou um trecho de DDL que o analisador interpreta parcialmente. |
| **Interface e documentação** | Melhorar a navegação do canvas, a explicação das lacunas ou os exemplos de uso. |

Use as [Issues](https://github.com/RyanDrop/nexus-vein/issues) para propor um recorte. Conte qual combinação de linguagem, framework e banco você quer cobrir e inclua um exemplo sintético pequeno com o resultado esperado. Para um novo analisador, uma rota ligada a uma consulta e a uma coluna já serve como primeiro caso verificável.

Pontos de partida no código:

- [`internal/goscan`](internal/goscan) contém os adaptadores de rotas Go e o rastreamento de chamadas.
- [`internal/postgres`](internal/postgres) contém a leitura do DDL e a correlação de consultas.
- [`internal/analysis`](internal/analysis) define o formato de evidências compartilhado entre as saídas.
- [`examples/pilot`](examples/pilot) e [`internal/goscan/testdata/gingorm`](internal/goscan/testdata/gingorm) têm exemplos sintéticos para reproduzir o comportamento atual.

### Adicionar suporte a outra stack

| Quero adaptar | Por onde começar |
| --- | --- |
| Um roteador HTTP em Go | Use os adaptadores em [`internal/goscan`](internal/goscan) como referência. Registre um novo adaptador ao lado de `netHTTP` e `ginRouter` em [`discovery.go`](internal/goscan/discovery.go). Comece por método, caminho completo, handler e evidência de origem. |
| Um padrão de acesso a dados em Go | Estenda o rastreamento em [`trace.go`](internal/goscan/trace.go) e use [`gorm.go`](internal/goscan/gorm.go) como exemplo de como reconhecer consultas em uma biblioteca. Valide uma operação de leitura ou escrita antes de ampliar a cobertura. |
| Outra linguagem, como Java | Faça um scanner específico para a linguagem. Comece com um endpoint e uma chamada ao banco, com caminho completo e arquivo/linha. A [execução em lote](internal/workspace/batch.go) hoje chama o scanner Go diretamente, então a seleção entre scanners também faz parte da integração. |
| Outro banco, como Oracle Database | Comece pelo leitor de DDL e pelo reconhecimento de tabelas, colunas e chaves. Depois implemente a correlação de uma consulta desse dialeto. A [execução em lote](internal/workspace/batch.go) hoje chama diretamente o catálogo e a correlação de [PostgreSQL](internal/postgres). A escolha do dialeto precisa entrar nesse fluxo. |

Para preparar um PR, abra uma Issue com a stack e o recorte que pretende cobrir. Use um repositório sintético com uma rota, uma consulta e um DDL pequeno. Descreva o resultado esperado com método, caminho, operação, tabela, coluna e arquivo/linha. O [snapshot](internal/analysis/snapshot.go) é o contrato compartilhado pela interface, pelo MCP e pela exportação.

Rode `go test ./...` na raiz antes de abrir o PR. Para mudanças no exemplo, execute o mesmo comando dentro de `examples/checks-demo`, que tem seu próprio módulo. Para mudanças na interface, rode `npm --prefix ui run build`.

## Licença

O NexusVein é distribuído sob a [licença MIT](LICENSE). Copyright © 2026 [RyanDrop](https://www.ryandrop.dev/).
