package config

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	DefaultIntervalSec = 300
	DefaultConcurrency = 3
)

type WorkspaceMap map[string][]string

type GlobalConfig struct {
	Workspaces WorkspaceMap `json:"workspaces"`
}

type Config struct {
	IntervalSec    int
	Concurrency    int
	NoGitHub       bool
	ShowVersion    bool
	WorkspaceMode  bool
	WorkspaceDepth int
	WorkspaceRoot  string
	ConfigPath     string
	Global         GlobalConfig
}

var readConfigFile = os.ReadFile

// ResolveConfigPath 解析全局配置文件路径，优先级：命令行指定 -> XDG_CONFIG_HOME -> ~/.config。
func ResolveConfigPath(customPath string) (string, error) {
	if trimmed := strings.TrimSpace(customPath); trimmed != "" {
		return trimmed, nil
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "peekgit", "config.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "peekgit", "config.json"), nil
}

// LoadGlobalConfig 读取全局配置。
func LoadGlobalConfig() (GlobalConfig, error) {
	configPath, err := ResolveConfigPath("")
	if err != nil {
		return GlobalConfig{}, err
	}
	return LoadGlobalConfigFromPath(configPath)
}

// LoadGlobalConfigFromPath 从指定路径读取全局配置。
func LoadGlobalConfigFromPath(configPath string) (GlobalConfig, error) {
	data, err := readConfigFile(configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return GlobalConfig{Workspaces: make(WorkspaceMap)}, nil
		}
		return GlobalConfig{}, err
	}

	var cfg GlobalConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return GlobalConfig{}, err
	}
	if cfg.Workspaces == nil {
		cfg.Workspaces = make(WorkspaceMap)
	}
	if home, err := os.UserHomeDir(); err == nil {
		expandTilde(&cfg, home)
	}
	return cfg, nil
}

func expandTilde(cfg *GlobalConfig, home string) {
	for wsName, paths := range cfg.Workspaces {
		for i, p := range paths {
			if p == "~" {
				cfg.Workspaces[wsName][i] = home
			} else if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, "~\\") {
				cfg.Workspaces[wsName][i] = filepath.Join(home, p[2:])
			}
		}
	}
}

func Parse(args []string) (Config, error) {
	return ParseWithOutput(args, os.Stderr)
}

func ParseWithOutput(args []string, errOut io.Writer) (Config, error) {
	fs := flag.NewFlagSet("peekgit", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Usage = func() {
		fmt.Fprintf(errOut, "PeekGit - 终端里的多仓库监控面板\n\n")
		fmt.Fprintf(errOut, "用法:\n  peekgit [参数]\n\n")
		fmt.Fprintf(errOut, "参数:\n")
		fs.PrintDefaults()
	}

	interval := fs.Int("interval", DefaultIntervalSec, "自动刷新间隔（秒）")
	concurrency := fs.Int("concurrency", DefaultConcurrency, "并发 fetch 数量")
	noGitHub := fs.Bool("no-github", false, "禁用 GitHub 功能（PR、Issues）")
	workspaceDepth := fs.Int("workspaces", 0, "扫描当前目录为工作区；支持可选深度（默认深度为 1）")
	configPath := fs.String("config", "", "指定配置文件路径")
	showVersion := fs.Bool("version", false, "显示版本信息并退出")
	vShort := fs.Bool("v", false, "显示版本信息并退出")

	if err := fs.Parse(normalizeWorkspaceArgs(args)); err != nil {
		return Config{}, err
	}
	if fs.NArg() > 0 {
		return Config{}, fmt.Errorf("不支持未知参数: %s", strings.Join(fs.Args(), " "))
	}

	validateLimits(interval, concurrency)

	workspaceMode := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "workspaces" {
			workspaceMode = true
		}
	})

	if *showVersion || *vShort {
		return Config{ShowVersion: true}, nil
	}

	if workspaceMode {
		return buildWorkspaceConfig(*interval, *concurrency, *noGitHub, *workspaceDepth)
	}

	resolvedPath, globalCfg, err := loadConfiguredGlobal(*configPath)
	if err != nil {
		return Config{}, err
	}

	return Config{
		IntervalSec:    *interval,
		Concurrency:    *concurrency,
		NoGitHub:       *noGitHub,
		WorkspaceMode:  false,
		WorkspaceDepth: 0,
		WorkspaceRoot:  "",
		ConfigPath:     resolvedPath,
		Global:         globalCfg,
	}, nil
}

func loadConfiguredGlobal(customPath string) (string, GlobalConfig, error) {
	resolved, err := ResolveConfigPath(customPath)
	if err != nil {
		return "", GlobalConfig{}, err
	}
	globalCfg, err := LoadGlobalConfigFromPath(resolved)
	if err != nil {
		return "", GlobalConfig{}, err
	}
	return resolved, globalCfg, nil
}

func validateLimits(interval, concurrency *int) {
	if *interval <= 0 {
		*interval = DefaultIntervalSec
	}
	if *concurrency <= 0 {
		*concurrency = DefaultConcurrency
	}
}

var getwd = os.Getwd

func buildWorkspaceConfig(interval, concurrency int, noGitHub bool, workspaceDepth int) (Config, error) {
	depth := max(workspaceDepth, 0)
	wd, err := getwd()
	if err != nil {
		return Config{}, err
	}
	root := filepath.Clean(wd)
	global := GlobalConfig{
		Workspaces: WorkspaceMap{
			root: {root},
		},
	}
	return Config{
		IntervalSec:    interval,
		Concurrency:    concurrency,
		NoGitHub:       noGitHub,
		WorkspaceMode:  true,
		WorkspaceDepth: depth,
		WorkspaceRoot:  root,
		Global:         global,
	}, nil
}

func normalizeWorkspaceArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "-workspaces" || arg == "--workspaces" {
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				out = append(out, arg+"=1")
				continue
			}
		}
		out = append(out, arg)
	}
	return out
}
