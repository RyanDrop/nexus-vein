# Referência da análise da API piloto

O checkout deste repositório contém a API sintética e o DDL PostgreSQL em [schema.sql](schema.sql). O DDL declara a tabela `public.orders`. Todos os nomes e dados são de exemplo.

| Rota | Cobertura esperada | Evidência esperada |
| --- | --- | --- |
| `GET /orders` | Resolvida | `listOrders` chama `findByStatus`. O SELECT de `public.orders` projeta `id` e `total_cents`, filtra por `status` e ordena por `id`. |
| `POST /orders` | Resolvida | `createOrder` usa INSERT em `public.orders`. Grava `status` e `total_cents`. O RETURNING projeta `id`. |
| `GET /healthz` | Resolvida | `health` retorna HTTP 204. A lista de acessos ao banco está vazia. |
| `GET /orders/search` | Parcial | `searchOrder` consulta `public.orders` com uma coluna de filtro escolhida em execução. A chamada deve ter evidência e diagnóstico de SQL dinâmico. A coluna do filtro fica indeterminada no recorte inicial. |

Na consulta inversa de `public.orders.status`, esperar dois vínculos resolvidos. O GET filtra pela coluna e o POST a grava. A rota de busca dinâmica aparece como lacuna da análise.
