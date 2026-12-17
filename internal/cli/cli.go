package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/17-sss/envalign"
	"github.com/17-sss/envalign/internal/dotenv"
	"github.com/17-sss/envalign/internal/resolve"
	envsync "github.com/17-sss/envalign/internal/sync"
)

const (
	ExitOK        = 0
	ExitOutOfSync = 1
	ExitError     = 2
)

// IO holds the streams used by the CLI so commands can be tested cleanly.
type IO struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

type config struct {
	command     string
	dir         string
	template    string
	target      string
	check       bool
	strict      bool
	dryRun      bool
	prune       bool
	backup      bool
	interactive bool
}

// Run executes the envalign CLI with the given arguments and returns a process exit code.
func Run(args []string, streams IO) int {
	if streams.Stdin == nil {
		streams.Stdin = os.Stdin
	}
	if streams.Stdout == nil {
		streams.Stdout = os.Stdout
	}
	if streams.Stderr == nil {
		streams.Stderr = os.Stderr
	}

	cfg, err := parseArgs(args)
	if err != nil {
		fmt.Fprintf(streams.Stderr, "envalign: %v\nRun 'envalign help' for usage.\n", err)
		return ExitError
	}

	switch cfg.command {
	case "help":
		printUsage(streams.Stdout)
		return ExitOK
	case "version":
		fmt.Fprintf(streams.Stdout, "envalign v%s\n", envalign.Version())
		return ExitOK
	case "check", "sync":
		return runSyncOrCheck(cfg, streams)
	default:
		fmt.Fprintf(streams.Stderr, "envalign: unknown command %q\nRun 'envalign help' for usage.\n", cfg.command)
		return ExitError
	}
}

func runSyncOrCheck(cfg config, streams IO) int {
	paths, err := resolve.Resolve(resolve.Options{
		Dir:      cfg.dir,
		Template: cfg.template,
		Target:   cfg.target,
	})
	if err != nil {
		fmt.Fprintf(streams.Stderr, "envalign: %v\n", err)
		return ExitError
	}

	templateBytes, err := os.ReadFile(paths.Template)
	if err != nil {
		fmt.Fprintf(streams.Stderr, "envalign: read template %s: %v\n", paths.Template, err)
		return ExitError
	}
	templateDoc, err := dotenv.Parse(string(templateBytes))
	if err != nil {
		fmt.Fprintf(streams.Stderr, "envalign: parse template %s: %v\n", paths.Template, err)
		return ExitError
	}

	var targetRaw string
	var targetDoc *dotenv.Document
	if paths.TargetExists {
		targetBytes, err := os.ReadFile(paths.Target)
		if err != nil {
			fmt.Fprintf(streams.Stderr, "envalign: read target %s: %v\n", paths.Target, err)
			return ExitError
		}
		targetRaw = string(targetBytes)
		targetDoc, err = dotenv.Parse(targetRaw)
		if err != nil {
			fmt.Fprintf(streams.Stderr, "envalign: parse target %s: %v\n", paths.Target, err)
			return ExitError
		}
	}

	res := envsync.Sync(templateDoc, targetDoc, envsync.Options{
		Prune: cfg.prune,
	})

	for _, w := range res.Warnings {
		fmt.Fprintf(streams.Stderr, "warning: %s %s\n", w.Source, w.Diagnostic.Message)
	}

	if cfg.command == "check" {
		return reportCheck(paths, res, cfg.strict, streams)
	}

	if cfg.interactive && len(res.Added) > 0 && !cfg.dryRun {
		overrides, err := promptAddedKeys(templateDoc, res.Added, streams)
		if err != nil {
			fmt.Fprintf(streams.Stderr, "envalign: interactive input failed: %v\n", err)
			return ExitError
		}
		if len(overrides) > 0 {
			res = envsync.Sync(templateDoc, targetDoc, envsync.Options{
				Prune:     cfg.prune,
				Overrides: overrides,
			})
		}
	}

	if cfg.dryRun {
		reportDryRun(paths, res, streams)
		return ExitOK
	}

	if !res.Changed {
		fmt.Fprintf(streams.Stdout, "envalign: %s -> %s (already up to date; %s)\n", paths.Template, paths.Target, res.FormatSummaryLine())
		return ExitOK
	}

	mode := targetFileMode(paths.Target, paths.TargetExists)
	if cfg.backup && paths.TargetExists {
		backupPath := paths.Target + ".bak"
		if err := writeFileAtomic(backupPath, targetRaw, mode); err != nil {
			fmt.Fprintf(streams.Stderr, "envalign: write backup %s: %v\n", backupPath, err)
			return ExitError
		}
		fmt.Fprintf(streams.Stdout, "envalign: backup written to %s\n", backupPath)
	}

	if err := writeFileAtomic(paths.Target, res.Output, mode); err != nil {
		fmt.Fprintf(streams.Stderr, "envalign: %v\n", err)
		return ExitError
	}

	reportApplied(paths, res, streams)
	return ExitOK
}

func promptAddedKeys(templateDoc *dotenv.Document, added []envsync.KeyChange, streams IO) (map[string]string, error) {
	defaults := templateDoc.ActiveAssignments()
	reader := bufio.NewReader(streams.Stdin)
	overrides := make(map[string]string)

	for _, item := range added {
		defVal := defaults[item.Key].Value
		if defVal != "" {
			fmt.Fprintf(streams.Stdout, "%s [default: %s]: ", item.Key, defVal)
		} else {
			fmt.Fprintf(streams.Stdout, "%s: ", item.Key)
		}

		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line != "" {
			overrides[item.Key] = line
		}
		if errors.Is(err, io.EOF) {
			break
		}
	}

	return overrides, nil
}

func reportCheck(paths resolve.Paths, res *envsync.Result, strict bool, streams IO) int {
	if res.InSync(strict) {
		fmt.Fprintf(streams.Stdout, "envalign check: %s -> %s (ok: %s)\n", paths.Template, paths.Target, res.FormatSummaryLine())
		for _, item := range res.Extra {
			fmt.Fprintf(streams.Stdout, "  ~ %s (extra key not in template)\n", item.Key)
		}
		return ExitOK
	}

	fmt.Fprintf(streams.Stdout, "envalign check: %s -> %s\n", paths.Template, paths.Target)
	if !res.TargetExists {
		fmt.Fprintf(streams.Stdout, "  ! target file does not exist (%s)\n", paths.Target)
	}
	for _, item := range res.Added {
		fmt.Fprintf(streams.Stdout, "  + %s (missing)\n", item.Key)
	}
	for _, item := range res.Extra {
		if strict {
			fmt.Fprintf(streams.Stdout, "  ~ %s (extra key disallowed by --strict)\n", item.Key)
		} else {
			fmt.Fprintf(streams.Stdout, "  ~ %s (extra key not in template)\n", item.Key)
		}
	}
	fmt.Fprintf(streams.Stdout, "out of sync (%s)\n", res.FormatSummaryLine())
	return ExitOutOfSync
}

func reportDryRun(paths resolve.Paths, res *envsync.Result, streams IO) {
	if !res.Changed {
		fmt.Fprintf(streams.Stdout, "envalign (dry-run): %s -> %s (already up to date; %s)\n", paths.Template, paths.Target, res.FormatSummaryLine())
		return
	}
	fmt.Fprintf(streams.Stdout, "envalign (dry-run): %s -> %s\n", paths.Template, paths.Target)
	printChangeLines(res, true, streams.Stdout)
	action := "would update"
	if !res.TargetExists {
		action = "would create"
	}
	fmt.Fprintf(streams.Stdout, "dry-run: %s %s (%s)\n", action, paths.Target, res.FormatSummaryLine())
}

func reportApplied(paths resolve.Paths, res *envsync.Result, streams IO) {
	fmt.Fprintf(streams.Stdout, "envalign: %s -> %s\n", paths.Template, paths.Target)
	printChangeLines(res, false, streams.Stdout)
	action := "updated"
	if !res.TargetExists {
		action = "created"
	}
	fmt.Fprintf(streams.Stdout, "%s %s (%s)\n", action, paths.Target, res.FormatSummaryLine())
}

func printChangeLines(res *envsync.Result, dryRun bool, out io.Writer) {
	for _, item := range res.Added {
		if dryRun {
			fmt.Fprintf(out, "  + %s (would add)\n", item.Key)
		} else {
			fmt.Fprintf(out, "  + %s (added)\n", item.Key)
		}
	}
	for _, item := range res.Extra {
		if dryRun {
			fmt.Fprintf(out, "  ~ %s (would keep in extra section)\n", item.Key)
		} else {
			fmt.Fprintf(out, "  ~ %s (kept in extra section)\n", item.Key)
		}
	}
	for _, item := range res.Pruned {
		if dryRun {
			fmt.Fprintf(out, "  - %s (would prune)\n", item.Key)
		} else {
			fmt.Fprintf(out, "  - %s (pruned)\n", item.Key)
		}
	}
}

func parseArgs(args []string) (config, error) {
	cfg := config{
		command: "sync",
		dir:     ".",
	}

	if len(args) > 0 {
		switch args[0] {
		case "sync", "check", "version", "help":
			cfg.command = args[0]
			args = args[1:]
			if cfg.command == "check" {
				cfg.check = true
			}
		case "-h", "--help":
			cfg.command = "help"
			return cfg, nil
		case "-v", "--version":
			cfg.command = "version"
			return cfg, nil
		}
	}

	if cfg.command == "help" || cfg.command == "version" {
		if len(args) > 0 {
			return config{}, fmt.Errorf("%s takes no extra arguments", cfg.command)
		}
		return cfg, nil
	}

	var positionals []string
	flagsDone := false

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !flagsDone && arg == "--" {
			flagsDone = true
			continue
		}
		if flagsDone || !strings.HasPrefix(arg, "-") || arg == "-" {
			positionals = append(positionals, arg)
			continue
		}

		name := arg
		inlineVal := ""
		hasInline := false
		if strings.HasPrefix(arg, "--") {
			if eq := strings.IndexByte(arg, '='); eq >= 0 {
				name = arg[:eq]
				inlineVal = arg[eq+1:]
				hasInline = true
			}
		}

		nextValue := func() (string, error) {
			if hasInline {
				return inlineVal, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("flag %s requires a value", name)
			}
			i++
			return args[i], nil
		}

		switch name {
		case "-h", "--help":
			cfg.command = "help"
			return cfg, nil
		case "-v", "--version":
			cfg.command = "version"
			return cfg, nil
		case "-t", "--template":
			v, err := nextValue()
			if err != nil {
				return config{}, err
			}
			cfg.template = v
		case "-o", "--target":
			v, err := nextValue()
			if err != nil {
				return config{}, err
			}
			cfg.target = v
		case "-d", "--dir":
			v, err := nextValue()
			if err != nil {
				return config{}, err
			}
			cfg.dir = v
		case "-c", "--check":
			if hasInline {
				return config{}, fmt.Errorf("flag %s does not accept a value", name)
			}
			cfg.check = true
			cfg.command = "check"
		case "--strict":
			if hasInline {
				return config{}, fmt.Errorf("flag %s does not accept a value", name)
			}
			cfg.strict = true
		case "-n", "--dry-run":
			if hasInline {
				return config{}, fmt.Errorf("flag %s does not accept a value", name)
			}
			cfg.dryRun = true
		case "--prune":
			if hasInline {
				return config{}, fmt.Errorf("flag %s does not accept a value", name)
			}
			cfg.prune = true
		case "-b", "--backup":
			if hasInline {
				return config{}, fmt.Errorf("flag %s does not accept a value", name)
			}
			cfg.backup = true
		case "-i", "--interactive":
			if hasInline {
				return config{}, fmt.Errorf("flag %s does not accept a value", name)
			}
			cfg.interactive = true
		default:
			return config{}, fmt.Errorf("unknown flag: %s", name)
		}
	}

	switch len(positionals) {
	case 0:
	case 2:
		if cfg.template != "" || cfg.target != "" {
			return config{}, errors.New("cannot mix positional <template> <target> with --template or --target")
		}
		cfg.template = positionals[0]
		cfg.target = positionals[1]
	default:
		return config{}, errors.New("expected either 0 or 2 positional arguments (<template> <target>), or use --template / --target")
	}

	if cfg.command == "check" {
		if cfg.interactive {
			return config{}, errors.New("--interactive cannot be used with check mode")
		}
		if cfg.backup {
			return config{}, errors.New("--backup cannot be used with check mode")
		}
		if cfg.prune {
			return config{}, errors.New("--prune cannot be used with check mode")
		}
	} else if cfg.strict {
		return config{}, errors.New("--strict is only valid with check or --check")
	}

	return cfg, nil
}

func printUsage(w io.Writer) {
	fmt.Fprint(w, `envalign - sync local .env files from a template without losing values or layout

Usage:
  envalign [sync] [flags] [<template> <target>]
  envalign check [flags] [<template> <target>]
  envalign version
  envalign help

Flags:
  -t, --template <path>  Template env file path (auto-detects .env.example, .env.sample, .env.template, .env.dist)
  -o, --target <path>    Target env file path (auto-detects .env or .env.local; defaults to .env when absent)
  -d, --dir <path>       Working directory for file resolution (default ".")
  -n, --dry-run          Preview changes without writing files
  -c, --check            Verify target against template without modifying files (exit 1 if out of sync)
      --strict           With check/--check, also fail if extra keys exist in target
      --prune            Remove keys in target that are absent from template (default keeps them at bottom)
  -b, --backup           Write <target>.bak before updating an existing target file
  -i, --interactive      Prompt for values of newly added keys
  -v, --version          Print version and exit
  -h, --help             Show this help message
`)
}
