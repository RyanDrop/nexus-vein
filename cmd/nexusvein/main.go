package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"

	"github.com/RyanDrop/nexus-vein/internal/analysis"
	"github.com/RyanDrop/nexus-vein/internal/localmcp"
	"github.com/RyanDrop/nexus-vein/internal/markdown"
	"github.com/RyanDrop/nexus-vein/internal/workspace"
	"github.com/RyanDrop/nexus-vein/internal/workspaceweb"
)

const usage = `NexusVein: mapa de rotas e acessos ao banco de uma API.

Uso:
  nexusvein analyze --repo <checkout> [--ddl <schema.sql>] [--out <snapshot.json>]
  nexusvein analyze --config <workspace.json> [--out <snapshot.json>]
  nexusvein import-routes --snapshot <snapshot.json> [--repo <id>] --checkout <pasta> --input <rotas.json> [--out <snapshot.json>]
  nexusvein export [--snapshot <snapshot.json>] [--format markdown] [--out <pasta>]
  nexusvein mcp [--snapshot <snapshot.json>] [--analysis <nome ou id>]
  nexusvein ui [--snapshot <snapshot.json>] [--no-open]
  nexusvein --help

Padrões:
  Snapshot: nexusvein.json
  Exportação: docs/nexusvein
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stdout, usage)
		return 0
	}
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help") {
		fmt.Fprint(stdout, usage)
		return 0
	}

	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	var action func() error
	switch args[0] {
	case "ui":
		source := flags.String("snapshot", "nexusvein.json", "Arquivo JSON da análise")
		noOpen := flags.Bool("no-open", false, "Não abrir o navegador automaticamente")
		action = func() error {
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
			defer stop()
			return workspaceweb.Run(ctx, *source, *noOpen, stdout)
		}
	case "mcp":
		source := flags.String("snapshot", "nexusvein.json", "Arquivo JSON da análise")
		selected := flags.String("analysis", "", "Nome ou id da análise salva")
		action = func() error { return localmcp.Run(context.Background(), *source, *selected) }
	case "analyze":
		repo := flags.String("repo", "", "Raiz do checkout Git")
		config := flags.String("config", "", "Configuração de repositórios e bancos")
		ddl := flags.String("ddl", "", "Arquivo DDL PostgreSQL")
		out := flags.String("out", "nexusvein.json", "Destino do snapshot JSON")
		action = func() error {
			if *out == "" || (*repo == "") == (*config == "") || *config != "" && *ddl != "" {
				return fmt.Errorf("use --repo com --ddl opcional ou --config, e um destino válido")
			}
			var snapshot analysis.Snapshot
			var err error
			if *config != "" {
				input, readErr := workspace.ReadBatchInput(*config)
				if readErr != nil {
					return readErr
				}
				snapshot, err = workspace.AnalyzeBatch(input)
			} else {
				snapshot, err = workspace.Analyze(*repo, *ddl)
			}
			if err != nil {
				return err
			}
			if err := workspace.SaveSnapshot(*out, snapshot); err != nil {
				return err
			}
			gaps := len(snapshot.Diagnostics)
			for _, source := range snapshot.Repositories {
				if source.Status == analysis.Failed {
					fmt.Fprintf(stdout, "Falha em %s: %s\n", source.ID, source.Problem)
				}
			}
			for _, route := range snapshot.Routes {
				if route.Coverage != analysis.Resolved {
					gaps++
				}
			}
			fmt.Fprintf(stdout, "%d rota(s), %d lacuna(s) de cobertura. Snapshot: %s\n", len(snapshot.Routes), gaps, *out)
			return nil
		}
	case "import-routes":
		snapshot := flags.String("snapshot", "nexusvein.json", "Arquivo JSON da análise")
		repo := flags.String("repo", "", "ID do repositório no snapshot")
		checkout := flags.String("checkout", "", "Raiz do checkout analisado")
		input := flags.String("input", "", "Manifesto JSON produzido pelo agente")
		out := flags.String("out", "", "Destino; por padrão atualiza o snapshot")
		action = func() error {
			if *checkout == "" || *input == "" {
				return fmt.Errorf("informe --checkout e --input")
			}
			saved, err := analysis.ReadSnapshot(*snapshot)
			if err != nil {
				return err
			}
			updated, err := workspace.ImportRoutes(saved, *repo, *checkout, *input)
			if err != nil {
				return err
			}
			dest := *out
			if dest == "" {
				dest = *snapshot
			}
			if err := workspace.SaveSnapshot(dest, updated); err != nil {
				return err
			}
			fmt.Fprintf(stdout, "%d rota(s) no snapshot atualizado: %s\n", len(updated.Routes), dest)
			return nil
		}
	case "export":
		source := flags.String("snapshot", "nexusvein.json", "Arquivo JSON da análise")
		format := flags.String("format", "markdown", "Formato de saída")
		out := flags.String("out", "docs/nexusvein", "Diretório de exportação")
		action = func() error {
			if *format != "markdown" || *out == "" {
				return fmt.Errorf("use --format markdown e um destino não vazio")
			}
			snapshot, err := analysis.ReadSnapshot(*source)
			if err != nil {
				return err
			}
			if err := markdown.Export(snapshot, *out); err != nil {
				return err
			}
			fmt.Fprintf(stdout, "Documentação: %s\n", filepath.Join(*out, "index.md"))
			return nil
		}
	default:
		fmt.Fprintf(stderr, "Comando inválido: %q\n\n%s", args[0], usage)
		return 2
	}

	err := flags.Parse(args[1:])
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(stderr, "Argumentos posicionais inesperados:", flags.Args())
		return 2
	}
	if err := action(); err != nil {
		fmt.Fprintln(stderr, "NexusVein:", err)
		return 1
	}
	return 0
}
