//go:build !windows

package workspaceweb

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
)

func openBrowser(url string) error {
	command := "xdg-open"
	if runtime.GOOS == "darwin" {
		command = "open"
	}
	cmd := exec.Command(command, url)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func pickPath(context.Context, string) (string, error) {
	return "", errors.New("digite o caminho no campo de entrada")
}
