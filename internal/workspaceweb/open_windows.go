//go:build windows

package workspaceweb

import (
	"context"
	"errors"
	"os/exec"
	"syscall"
)

func openBrowser(url string) error {
	cmd := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", url)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func pickPath(ctx context.Context, kind string) (string, error) {
	script := "Add-Type -AssemblyName System.Windows.Forms; " +
		"[Console]::OutputEncoding=[System.Text.UTF8Encoding]::new($false); "
	if kind == "repo" {
		script += "$d=New-Object System.Windows.Forms.FolderBrowserDialog; " +
			"$d.Description='Selecione a raiz do repositório Git'; $d.ShowNewFolderButton=$false; " +
			"if ($d.ShowDialog() -eq 'OK') { [Console]::Write($d.SelectedPath) }"
	} else {
		script += "$d=New-Object System.Windows.Forms.OpenFileDialog; " +
			"$d.Filter='DDL PostgreSQL (*.sql;*.txt)|*.sql;*.txt|Todos os arquivos (*.*)|*.*'; " +
			"$d.Multiselect=$true; $d.Title='Selecione os arquivos DDL, na ordem de leitura'; " +
			"if ($d.ShowDialog() -eq 'OK') { [Console]::Write(($d.FileNames -join \"`n\")) }"
	}
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-STA", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	selected, err := cmd.Output()
	if err != nil {
		return "", errors.New("não foi possível abrir o seletor, digite o caminho")
	}
	return string(selected), nil
}
