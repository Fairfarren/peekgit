package main

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestRunInvalidFlag(t *testing.T) {
	out := bytes.NewBuffer(nil)
	errBuf := bytes.NewBuffer(nil)
	code := run([]string{"--unknown"}, out, errBuf)
	if code != 2 || !strings.Contains(errBuf.String(), "参数解析失败") {
		t.Fatalf("code=%d err=%q", code, errBuf.String())
	}

	errPos := bytes.NewBuffer(nil)
	if codePos := run([]string{"extra"}, out, errPos); codePos != 2 || !strings.Contains(errPos.String(), "不支持未知参数") {
		t.Fatalf("位置参数 code=%d err=%q", codePos, errPos.String())
	}
}

func TestRunHelpFlag(t *testing.T) {
	out := bytes.NewBuffer(nil)
	errBuf := bytes.NewBuffer(nil)
	code := run([]string{"-h"}, out, errBuf)
	if code != 0 {
		t.Fatalf("code=%d", code)
	}
	if out.Len() != 0 || !strings.Contains(errBuf.String(), "PeekGit") {
		t.Fatalf("out=%q err=%q", out.String(), errBuf.String())
	}
}

func isolateConfigEnv(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", t.TempDir())
}

func TestRunSuccess(t *testing.T) {
	isolateConfigEnv(t)
	orig := runProgram
	runProgram = func(_ tea.Model, _ ...tea.ProgramOption) error { return nil }
	defer func() { runProgram = orig }()

	out := bytes.NewBuffer(nil)
	errBuf := bytes.NewBuffer(nil)
	code := run([]string{"--no-github"}, out, errBuf)
	if code != 0 {
		t.Fatalf("code=%d", code)
	}
}

func TestRunProgramFailure(t *testing.T) {
	isolateConfigEnv(t)
	orig := runProgram
	runProgram = func(_ tea.Model, _ ...tea.ProgramOption) error { return errors.New("boom") }
	defer func() { runProgram = orig }()

	out := bytes.NewBuffer(nil)
	errBuf := bytes.NewBuffer(nil)
	code := run([]string{"--no-github"}, out, errBuf)
	if code != 1 {
		t.Fatalf("code=%d", code)
	}
}

func TestRunVersion(t *testing.T) {
	out := bytes.NewBuffer(nil)
	errBuf := bytes.NewBuffer(nil)
	code := run([]string{"--version"}, out, errBuf)
	if code != 0 || !strings.Contains(out.String(), "peekgit version") || errBuf.Len() != 0 {
		t.Fatalf("code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
}

func TestMainFunction(t *testing.T) {
	isolateConfigEnv(t)
	origExit := osExit
	origProgram := runProgram
	origArgs := os.Args
	defer func() {
		osExit = origExit
		runProgram = origProgram
		os.Args = origArgs
	}()

	os.Args = []string{"peekgit", "--no-github"}
	runProgram = func(_ tea.Model, _ ...tea.ProgramOption) error { return nil }

	exitCode := -1
	osExit = func(code int) {
		exitCode = code
	}

	main()
	if exitCode != 0 {
		t.Fatalf("expected exit code 0, got %d", exitCode)
	}
}

type immediateQuitModel struct{}

func (immediateQuitModel) Init() tea.Cmd { return tea.Quit }
func (immediateQuitModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	return immediateQuitModel{}, tea.Quit
}
func (immediateQuitModel) View() string { return "" }

func TestDefaultRunProgram(t *testing.T) {
	err := runProgram(immediateQuitModel{}, tea.WithoutRenderer(), tea.WithInput(strings.NewReader("")))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}
