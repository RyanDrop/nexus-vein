# NexusVein · Relatório de cheques

API Go com um DDL PostgreSQL fictício para demonstrar como o NexusVein liga rotas, consultas, tabelas e colunas. A loja, as contas e os bancos têm nomes inventados.

## Abrir no NexusVein

Para partir deste repositório, copie a pasta `examples/checks-demo` para um diretório novo fora do checkout do NexusVein. A análise exige a raiz de um repositório Git. Na raiz do projeto NexusVein, execute:

```powershell
Copy-Item -Recurse examples/checks-demo ../nexusvein-checks-demo
git -C ../nexusvein-checks-demo init
git -C ../nexusvein-checks-demo add .
git -C ../nexusvein-checks-demo commit -m "Adicionar exemplo de cheques"
```

No Linux e no macOS, use `cp -R examples/checks-demo ../nexusvein-checks-demo` no lugar de `Copy-Item`. Se já tiver um checkout independente do exemplo, siga direto para a configuração.

1. Crie uma análise e cadastre um banco PostgreSQL chamado `loja-demo` com [schema.sql](schema.sql).
2. Cadastre este checkout Git como repositório `checks-demo` e associe-o ao banco `loja-demo`.
3. Execute a análise e selecione **GET /v1/reports/checks** no canvas.

A rota em [main.go](main.go) leva a duas consultas em [report.go](report.go). A primeira cruza cinco tabelas para listar cheques por loja. A segunda filtra os cheques em aberto que venceram até uma data. O canvas mostra os usos de coluna em projeções, junções, filtros e ordenação.

O NexusVein analisa o checkout e o DDL localmente. Para ver apenas o mapa, basta o `schema.sql`. Os três avisos de catálogo correspondem a restrições `CHECK` que o NexusVein não exibe. As cinco rotas ficam resolvidas.

## Rotas do exemplo

| Método e caminho | Acesso esperado |
| --- | --- |
| `GET /v1/reports/checks?store=LUA&through=2026-05-20` | Dois `SELECT`. O resumo inclui `EX-001` e `EX-002`. A lista de vencidos inclui `EX-001`. |
| `POST /v1/checks` | `INSERT` de um cheque. |
| `GET /v1/checks/{id}` | `SELECT` do cheque ativo pelo ID. |
| `PATCH /v1/checks/{id}` | `UPDATE` do status para `open` ou `cleared`. |
| `DELETE /v1/checks/{id}` | `UPDATE` de `archived_at`. O cheque some dos resultados. |

## Executar a API

Com Go 1.25 ou superior e um banco PostgreSQL vazio dedicado ao exemplo, aplique [schema.sql](schema.sql) e, uma vez, [seed.sql](seed.sql). O seed inclui referências, lojas e pedidos fictícios.

```powershell
psql -v ON_ERROR_STOP=1 -d nexusvein_demo -f schema.sql
psql -v ON_ERROR_STOP=1 -d nexusvein_demo -f seed.sql
$env:DATABASE_URL = 'postgres://localhost:5432/nexusvein_demo'
go run .
```

Ajuste `DATABASE_URL` conforme a configuração do seu PostgreSQL. A API escuta em `127.0.0.1:8091`. Para testar o relatório:

```powershell
Invoke-RestMethod 'http://127.0.0.1:8091/v1/reports/checks?store=LUA&through=2026-05-20'
```

Um corpo para `POST /v1/checks`:

```json
{"order_id":1,"bank_id":1,"reference":"EX-004","amount_cents":15000,"issued_on":"2026-05-04","due_on":"2026-05-18"}
```

Para `PATCH /v1/checks/{id}`, envie `{"status":"cleared"}`.

[Licença MIT](LICENSE) · [RyanDrop](https://www.ryandrop.dev/)
