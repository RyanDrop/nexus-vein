---
name: nexusvein-analysis
description: Analise APIs Go com o CLI ou MCP local do NexusVein. Use para explicar fluxos de rotas, buscar usos de colunas PostgreSQL e apoiar onboarding ou revisão de impacto com referências ao código.
---

# Analisar e consultar uma API

1. Identifique a raiz do checkout Git, o DDL PostgreSQL disponível e o executável NexusVein. Inspecione o commit analisado e o indicador de alterações locais quando reutilizar um snapshot.
2. Gere ou atualize o snapshot no local escolhido pela pessoa. Com DDL disponível, execute:

   ```sh
   nexusvein analyze --repo ./api --ddl ./schema.sql --out ./nexusvein.json
   ```

   Se faltar o DDL, peça o arquivo. É possível catalogar as rotas omitindo a opção --ddl. Nesse caso, indique que os acessos ao banco seguem sem validação de esquema.
3. Consulte lookup_lineage com path e method para abrir uma rota. Para analisar impacto, use schema, table e column. Exemplo:

   ```json
   {"schema":"public","table":"orders","column":"status"}
   ```

   Configure o MCP para iniciar nexusvein mcp --snapshot <caminho-do-snapshot>. Quando MCP estiver indisponível, leia o JSON local. Para entregar documentação navegável, execute nexusvein export --snapshot <arquivo> --out <pasta>.
4. Abra as referências de arquivo e linha no checkout. Para explicar a rota, ligue o registro ao handler e verifique entradas, validações, chamadas e retorno no código. Use os papéis das colunas para distinguir filtro, junção, projeção e escrita.
5. Apresente o objetivo observado da rota, os acessos ao banco e as referências relevantes. Identifique se a evidência corresponde a um checkout com alterações locais. Trate rotas em uncertain_routes e cobertura parcial ou indeterminada como lacunas. A evidência de tabela em SQL dinâmico só confirma o que o snapshot resolveu. Uma rota resolvida com lista de acessos vazia indica que nenhum acesso foi identificado no caminho analisado.

## Consultar um lote

Use analyze --config quando houver vários checkouts ou DDLs. Liste os bancos
com inspect_catalog e passe database, schema e table para verificar colunas
e chaves do DDL. Use os IDs de database e repository em lookup_lineage para
distinguir nomes repetidos e preservar a origem de cada referência.

## Descobrir caminhos diretamente no checkout

Se o scanner tiver cobertura incompleta, faça o inventário a partir do
código Go. Ache o ponto de entrada que monta o servidor e siga os registros
do roteador e os grupos realmente conectados à aplicação. Resolva constantes
de caminho, prefixos, parâmetros e o handler final após os middlewares.
Use a documentação gerada para conferir resultados. Para caminhos definidos
por dependências, verifique as versões locais disponíveis no projeto.

Para cada rota, abra o handler HTTP e acompanhe as chamadas até os pontos
que executam lógica de negócio, I/O ou persistência. Se houver interfaces,
identifique a implementação conectada pelos construtores e pela composição
da aplicação. Percorra services, use cases, repositories e helpers onde
necessário, também quando a chamada muda de pacote. Em rotas com bifurcações,
descreva as condições observadas no código e os efeitos de cada ramo relevante.
Inclua em summary o propósito, as regras e os efeitos observados na execução.

No banco, siga chamadas SQL até constantes ou builders, e chamadas ORM até
a tabela explícita, o método TableName e as tags de coluna. Confira operações,
filtros, joins e escritas com o DDL. Use como evidência a linha da operação
ou da definição da consulta. Preserve lacunas quando uma chamada dinâmica,
dependência externa, coluna implícita ou tabela não puder ser verificada.

Salve um manifesto JSON com commit e routes. Cada rota tem method, path
completo e source com file relativo ao checkout e line positivo. Inclua
handler no mesmo formato quando a declaração estiver no checkout e summary
para explicar o comportamento observado. Use steps como lista de objetos
com symbol e source para registrar as funções de negócio, persistência e
integração percorridas, com evidência no checkout. Informe accesses no formato do
snapshot quando tiver evidência do código e confirmação de tabela e coluna
no DDL. Rotas localizadas sem acesso comprovado continuam visíveis com
cobertura indeterminada.

Publique as evidências:

    nexusvein import-routes --snapshot nexusvein.json --repo <id> --checkout <checkout> --input rotas.json

Informe a quantidade de caminhos resolvidos e cite registros que ainda
dependam de configuração dinâmica ou estejam sem evidência de banco.
