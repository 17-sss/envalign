package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/17-sss/envalign"
	cfgpkg "github.com/17-sss/envalign/internal/config"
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

type cliOptions struct {
	command       string
	dir           string
	configPath    string
	template      string
	target        string
	check         bool
	strict        bool
	disallowEmpty bool
	dryRun        bool
	diff          bool
	prune         bool
	backup        bool
	interactive   bool
}

type targetJob struct {
	name            string
	paths           resolve.Paths
	templatePathRes pathResolution
	targetPathRes   pathResolution
	strict          bool
	disallowEmpty   bool
	prune           bool
	backup          bool
}

type preparedJob struct {
	job         targetJob
	templateDoc *dotenv.Document
	targetDoc   *dotenv.Document
	targetRaw   string
	snapshot    targetSnapshot
	res         *envsync.Result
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

	cmdName := cliCommandName()

	opts, err := parseArgs(args)
	if err != nil {
		fmt.Fprintf(streams.Stderr, "envalign: %v\nRun '%s help' for usage.\n", err, cmdName)
		return ExitError
	}

	switch opts.command {
	case "help":
		printUsage(streams.Stdout, cmdName)
		return ExitOK
	case "version":
		fmt.Fprintf(streams.Stdout, "envalign v%s\n", envalign.Version())
		return ExitOK
	case "check", "sync":
		return runSyncOrCheck(opts, streams)
	default:
		fmt.Fprintf(streams.Stderr, "envalign: unknown command %q\nRun '%s help' for usage.\n", opts.command, cmdName)
		return ExitError
	}
}

func runSyncOrCheck(opts cliOptions, streams IO) int {
	origCwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(streams.Stderr, "envalign: resolve working directory: %v\n", err)
		return ExitError
	}

	jobs, configPath, configRaw, configPathRes, err := buildTargetJobs(opts, origCwd)
	if err != nil {
		fmt.Fprintf(streams.Stderr, "envalign: %v\n", err)
		return ExitError
	}
	fromConfig := configPath != ""

	if err := validateJobPaths(jobs, configPath, opts.command == "check"); err != nil {
		fmt.Fprintf(streams.Stderr, "envalign: %v\n", err)
		return ExitError
	}

	// Read and parse every target upfront so a syntax or I/O error in a later
	// target never leaves earlier targets partially modified.
	prepared := make([]preparedJob, 0, len(jobs))
	defer func() {
		for i := range prepared {
			prepared[i].snapshot.close()
		}
	}()
	needSnapshots := opts.command == "sync" && !opts.dryRun
	var configSnap inputFileSnapshot
	hasConfigSnap := false
	if needSnapshots && configPath != "" {
		if err := configPathRes.verify("config"); err != nil {
			fmt.Fprintf(streams.Stderr, "envalign: %v\n", err)
			return ExitError
		}
		configSnap, err = captureInputSnapshot("config", configPath)
		if err != nil {
			fmt.Fprintf(streams.Stderr, "envalign: %v\n", err)
			return ExitError
		}
		configSnap.pathRes = configPathRes
		if configSnap.raw != configRaw {
			fmt.Fprintf(streams.Stderr, "envalign: config %s changed while envalign was running; aborting (rerun envalign)\n", configPath)
			return ExitError
		}
		if err := configSnap.pathRes.verify("config"); err != nil {
			fmt.Fprintf(streams.Stderr, "envalign: %v\n", err)
			return ExitError
		}
		hasConfigSnap = true
	}

	for _, job := range jobs {
		var templateRaw string
		var templateSnap inputFileSnapshot
		if needSnapshots {
			if err := job.templatePathRes.verify("template"); err != nil {
				fmt.Fprintf(streams.Stderr, "envalign: %v\n", err)
				return ExitError
			}
			templateSnap, err = captureInputSnapshot("template", job.paths.Template)
			if err != nil {
				fmt.Fprintf(streams.Stderr, "envalign: %v\n", err)
				return ExitError
			}
			templateSnap.pathRes = job.templatePathRes
			if err := templateSnap.pathRes.verify("template"); err != nil {
				fmt.Fprintf(streams.Stderr, "envalign: %v\n", err)
				return ExitError
			}
			templateRaw = templateSnap.raw
		} else {
			templateBytes, err := os.ReadFile(job.paths.Template)
			if err != nil {
				fmt.Fprintf(streams.Stderr, "envalign: read template %s: %v\n", job.paths.Template, err)
				return ExitError
			}
			templateRaw = string(templateBytes)
		}
		templateDoc, err := dotenv.Parse(templateRaw)
		if err != nil {
			fmt.Fprintf(streams.Stderr, "envalign: parse template %s: %v\n", job.paths.Template, err)
			return ExitError
		}
		if unknownLines := templateDoc.UnknownLines(); len(unknownLines) > 0 {
			fmt.Fprintf(
				streams.Stderr,
				"envalign: template %s contains unrecognized syntax on line(s) %s; fix or comment out those lines before syncing\n",
				job.paths.Template,
				formatLineNumbers(unknownLines),
			)
			return ExitError
		}
		if dups := templateDoc.DuplicateKeys(); len(dups) > 0 {
			fmt.Fprintf(
				streams.Stderr,
				"envalign: template %s contains duplicate active key %q on line %d; remove or comment out duplicates before syncing\n",
				job.paths.Template,
				dups[0].Key,
				dups[0].Line,
			)
			return ExitError
		}

		var targetRaw string
		var targetDoc *dotenv.Document
		var snapshot targetSnapshot
		if needSnapshots {
			if err := job.targetPathRes.verify("target"); err != nil {
				fmt.Fprintf(streams.Stderr, "envalign: %v\n", err)
				return ExitError
			}
			snapshot, err = openTargetSnapshot(job.paths.Target, job.paths.TargetExists, job.backup)
			if err != nil {
				fmt.Fprintf(streams.Stderr, "envalign: %v\n", err)
				return ExitError
			}
			snapshot.targetPathRes = job.targetPathRes
			snapshot.hasTemplate = true
			snapshot.template = templateSnap
			if hasConfigSnap {
				snapshot.hasConfig = true
				snapshot.config = configSnap
			}
			if err := snapshot.targetPathRes.verify("target"); err != nil {
				snapshot.close()
				fmt.Fprintf(streams.Stderr, "envalign: %v\n", err)
				return ExitError
			}
			targetRaw = snapshot.target.raw
		} else if job.paths.TargetExists {
			targetBytes, err := os.ReadFile(job.paths.Target)
			if err != nil {
				fmt.Fprintf(streams.Stderr, "envalign: read target %s: %v\n", job.paths.Target, err)
				return ExitError
			}
			targetRaw = string(targetBytes)
		}

		if job.paths.TargetExists {
			targetDoc, err = dotenv.Parse(targetRaw)
			if err != nil {
				snapshot.close()
				fmt.Fprintf(streams.Stderr, "envalign: parse target %s: %v\n", job.paths.Target, err)
				return ExitError
			}
			if unknownLines := targetDoc.UnknownLines(); len(unknownLines) > 0 {
				snapshot.close()
				fmt.Fprintf(
					streams.Stderr,
					"envalign: target %s contains unrecognized syntax on line(s) %s; fix or comment out those lines before syncing\n",
					job.paths.Target,
					formatLineNumbers(unknownLines),
				)
				return ExitError
			}
		}

		prune := job.prune && opts.command != "check"
		res := envsync.Sync(templateDoc, targetDoc, envsync.Options{
			Prune: prune,
		})

		prepared = append(prepared, preparedJob{
			job:         job,
			templateDoc: templateDoc,
			targetDoc:   targetDoc,
			targetRaw:   targetRaw,
			snapshot:    snapshot,
			res:         res,
		})
	}

	for _, p := range prepared {
		for _, w := range p.res.Warnings {
			if fromConfig {
				label := p.job.name
				if label == "" {
					label = p.job.paths.Target
				}
				fmt.Fprintf(streams.Stderr, "warning: [%s] %s %s\n", label, w.Source, w.Diagnostic.Message)
			} else {
				fmt.Fprintf(streams.Stderr, "warning: %s %s\n", w.Source, w.Diagnostic.Message)
			}
		}
	}

	if opts.command == "check" {
		okCount := 0
		outOfSyncCount := 0
		for _, p := range prepared {
			code := reportCheck(p.job, p.res, opts.diff, streams)
			if code == ExitOK {
				okCount++
			} else {
				outOfSyncCount++
			}
		}
		if len(prepared) > 1 {
			if outOfSyncCount == 0 {
				fmt.Fprintf(streams.Stdout, "envalign check: %d/%d targets in sync\n", okCount, len(prepared))
			} else {
				fmt.Fprintf(streams.Stdout, "envalign check: %d/%d targets in sync (%d out of sync)\n", okCount, len(prepared), outOfSyncCount)
			}
		}
		if outOfSyncCount > 0 {
			return ExitOutOfSync
		}
		return ExitOK
	}

	if opts.interactive && !opts.dryRun {
		reader := bufio.NewReader(streams.Stdin)
		for i := range prepared {
			p := &prepared[i]
			if len(p.res.Added) == 0 {
				continue
			}
			if len(prepared) > 1 || p.job.name != "" {
				fmt.Fprintf(streams.Stdout, "%s: %s -> %s\n", formatPrefix("envalign", p.job.name), p.job.paths.Template, p.job.paths.Target)
			}
			overrides, err := promptAddedKeys(reader, p.templateDoc, p.res.Added, streams.Stdout)
			if err != nil {
				fmt.Fprintf(streams.Stderr, "envalign: interactive input failed: %v\n", err)
				return ExitError
			}
			if len(overrides) > 0 {
				p.res = envsync.Sync(p.templateDoc, p.targetDoc, envsync.Options{
					Prune:     p.job.prune,
					Overrides: overrides,
				})
			}
		}
	}

	if opts.dryRun {
		changedCount := 0
		for _, p := range prepared {
			if p.res.Changed {
				changedCount++
			}
			reportDryRun(p.job, p.res, opts.diff, streams)
		}
		if len(prepared) > 1 {
			if changedCount == 0 {
				fmt.Fprintf(streams.Stdout, "envalign (dry-run): all %d targets already up to date\n", len(prepared))
			} else {
				fmt.Fprintf(streams.Stdout, "envalign (dry-run): %d of %d targets would change\n", changedCount, len(prepared))
			}
		}
		return ExitOK
	}

	// Verify config, all templates, and all changed target/backup snapshots are
	// still intact before writing any file.
	if hasConfigSnap {
		if err := verifyInputSnapshot(configSnap); err != nil {
			fmt.Fprintf(streams.Stderr, "envalign: %v\n", err)
			return ExitError
		}
	}
	for _, p := range prepared {
		if p.snapshot.hasTemplate {
			if err := verifyInputSnapshot(p.snapshot.template); err != nil {
				fmt.Fprintf(streams.Stderr, "envalign: %v\n", err)
				return ExitError
			}
		}
		if !p.res.Changed {
			continue
		}
		if err := verifyBeforeBackupWrite(p.snapshot); err != nil {
			fmt.Fprintf(streams.Stderr, "envalign: %v\n", err)
			return ExitError
		}
	}

	updatedCount := 0
	for i := range prepared {
		p := &prepared[i]
		if !p.res.Changed {
			fmt.Fprintf(streams.Stdout, "%s: %s -> %s (already up to date; %s)\n", formatPrefix("envalign", p.job.name), p.job.paths.Template, p.job.paths.Target, p.res.FormatSummaryLine())
			continue
		}

		if err := verifyBeforeBackupWrite(p.snapshot); err != nil {
			fmt.Fprintf(streams.Stderr, "envalign: %v\n", err)
			return ExitError
		}

		mode := p.snapshot.targetMode()
		if p.job.backup && p.job.paths.TargetExists {
			backupPath := p.job.paths.Target + ".bak"
			verifyBackup := func() error {
				return verifyBeforeBackupWrite(p.snapshot)
			}
			verifyBackupFast := func() error {
				return verifyBeforeBackupWriteFast(p.snapshot)
			}
			var bakInfo os.FileInfo
			var bakACL fileACL
			var bakErr error
			if !p.snapshot.backup.existed {
				bakInfo, bakACL, bakErr = writeNewFileAtomic(p.snapshot.dh, backupPath, p.targetRaw, backupFileMode, verifyBackup, verifyBackupFast)
			} else {
				bakInfo, bakACL, bakErr = writeFileAtomic(p.snapshot.dh, backupPath, p.targetRaw, backupFileMode, fileOwner{}, fileACL{}, verifyBackup, verifyBackupFast)
			}
			if bakErr != nil {
				fmt.Fprintf(streams.Stderr, "envalign: write backup %s: %v\n", backupPath, bakErr)
				return ExitError
			}
			p.snapshot.recordPublishedBackup(p.targetRaw, bakInfo, bakACL)
			if err := verifyBeforeTargetWrite(p.snapshot); err != nil {
				fmt.Fprintf(streams.Stderr, "envalign: %v\n", err)
				return ExitError
			}
			fmt.Fprintf(streams.Stdout, "%s: backup written to %s\n", formatPrefix("envalign", p.job.name), backupPath)
		}

		verifyTarget := func() error {
			return verifyBeforeTargetWrite(p.snapshot)
		}
		verifyTargetFast := func() error {
			return verifyBeforeTargetWriteFast(p.snapshot)
		}
		if !p.job.paths.TargetExists {
			if _, _, err := writeNewFileAtomic(p.snapshot.dh, p.job.paths.Target, p.res.Output, mode, verifyTarget, verifyTargetFast); err != nil {
				fmt.Fprintf(streams.Stderr, "envalign: %v\n", err)
				return ExitError
			}
		} else {
			if _, _, err := writeFileAtomic(p.snapshot.dh, p.job.paths.Target, p.res.Output, mode, p.snapshot.targetOwner(), p.snapshot.targetACL(), verifyTarget, verifyTargetFast); err != nil {
				fmt.Fprintf(streams.Stderr, "envalign: %v\n", err)
				return ExitError
			}
		}

		updatedCount++
		reportApplied(p.job, p.res, streams)
	}

	if len(prepared) > 1 {
		if updatedCount == 0 {
			fmt.Fprintf(streams.Stdout, "envalign: all %d targets already up to date\n", len(prepared))
		} else {
			fmt.Fprintf(streams.Stdout, "envalign: synced %d of %d targets (%d already up to date)\n", updatedCount, len(prepared), len(prepared)-updatedCount)
		}
	}

	return ExitOK
}

func buildTargetJobs(opts cliOptions, origCwd string) ([]targetJob, string, string, pathResolution, error) {
	if opts.configPath != "" {
		resolvedConfig, err := cfgpkg.ResolvePath(opts.dir, opts.configPath)
		if err != nil {
			return nil, "", "", pathResolution{}, err
		}
		cfgRes := pathResolution{
			anchor:   origCwd,
			steps:    []string{opts.dir, opts.configPath},
			expected: absFromAnchor(origCwd, resolvedConfig),
		}
		jobs, raw, err := loadConfigJobs(resolvedConfig, opts, origCwd)
		return jobs, resolvedConfig, raw, cfgRes, err
	}

	if opts.template == "" && opts.target == "" {
		discovered, found, err := cfgpkg.Discover(opts.dir)
		if err != nil {
			return nil, "", "", pathResolution{}, err
		}
		if found {
			cfgRes := pathResolution{
				anchor:   origCwd,
				steps:    []string{opts.dir, cfgpkg.DefaultFileName},
				expected: absFromAnchor(origCwd, discovered),
			}
			jobs, raw, err := loadConfigJobs(discovered, opts, origCwd)
			return jobs, discovered, raw, cfgRes, err
		}
	}

	paths, err := resolve.Resolve(resolve.Options{
		Dir:      opts.dir,
		Template: opts.template,
		Target:   opts.target,
	})
	if err != nil {
		return nil, "", "", pathResolution{}, err
	}

	tplStep := opts.template
	if tplStep == "" {
		tplStep = filepath.Base(paths.Template)
	}
	tgtStep := opts.target
	if tgtStep == "" {
		tgtStep = filepath.Base(paths.Target)
	}

	return []targetJob{
		{
			paths: paths,
			templatePathRes: pathResolution{
				anchor:   origCwd,
				steps:    []string{opts.dir, tplStep},
				expected: absFromAnchor(origCwd, paths.Template),
			},
			targetPathRes: pathResolution{
				anchor:   origCwd,
				steps:    []string{opts.dir, tgtStep},
				expected: absFromAnchor(origCwd, paths.Target),
			},
			strict:        opts.strict,
			disallowEmpty: opts.disallowEmpty,
			prune:         opts.prune,
			backup:        opts.backup,
		},
	}, "", "", pathResolution{}, nil
}

func loadConfigJobs(configPath string, opts cliOptions, origCwd string) ([]targetJob, string, error) {
	loaded, err := cfgpkg.Load(configPath)
	if err != nil {
		return nil, "", err
	}
	configDir := filepath.Dir(absFromAnchor(origCwd, loaded.Path))
	jobs := make([]targetJob, 0, len(loaded.Targets))
	for _, t := range loaded.Targets {
		tplStep := t.RawTemplate
		if tplStep == "" {
			tplStep = filepath.Base(t.Paths.Template)
		}
		tgtStep := t.RawTarget
		if tgtStep == "" {
			tgtStep = filepath.Base(t.Paths.Target)
		}
		jobs = append(jobs, targetJob{
			name:  t.Name,
			paths: t.Paths,
			templatePathRes: pathResolution{
				anchor:   configDir,
				steps:    []string{t.RawDir, tplStep},
				expected: absFromAnchor(origCwd, t.Paths.Template),
			},
			targetPathRes: pathResolution{
				anchor:   configDir,
				steps:    []string{t.RawDir, tgtStep},
				expected: absFromAnchor(origCwd, t.Paths.Target),
			},
			strict:        opts.strict || t.Strict,
			disallowEmpty: opts.disallowEmpty || t.DisallowEmpty,
			prune:         opts.prune || t.Prune,
			backup:        opts.backup || t.Backup,
		})
	}
	return jobs, loaded.Raw, nil
}

func validateJobPaths(jobs []targetJob, configPath string, isCheck bool) error {
	items := make([]resolve.PathItem, len(jobs))
	for i, job := range jobs {
		label := fmt.Sprintf("target #%d", i+1)
		if job.name != "" {
			label = fmt.Sprintf("target #%d (%q)", i+1, job.name)
		}
		backup := ""
		if !isCheck && job.backup {
			backup = job.paths.Target + ".bak"
		}
		items[i] = resolve.PathItem{
			Label:    label,
			Template: job.paths.Template,
			Target:   job.paths.Target,
			Backup:   backup,
		}
	}
	return resolve.CheckPathConflicts(items, configPath)
}

func formatLineNumbers(lines []int) string {
	parts := make([]string, len(lines))
	for i, n := range lines {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ", ")
}

func promptAddedKeys(reader *bufio.Reader, templateDoc *dotenv.Document, added []envsync.KeyChange, out io.Writer) (map[string]string, error) {
	defaults := templateDoc.ActiveAssignments()
	overrides := make(map[string]string)

	for idx, item := range added {
		defVal := defaults[item.Key].Value
		if defVal != "" {
			fmt.Fprintf(out, "%s [default: %s]: ", item.Key, defVal)
		} else {
			fmt.Fprintf(out, "%s: ", item.Key)
		}

		line, err := reader.ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) {
				trimmed := strings.TrimRight(line, "\r\n")
				if trimmed == "" {
					return nil, fmt.Errorf("unexpected EOF while prompting for %s", item.Key)
				}
				overrides[item.Key] = trimmed
				if idx+1 < len(added) {
					return nil, fmt.Errorf("unexpected EOF while prompting for %s", added[idx+1].Key)
				}
				break
			}
			return nil, err
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed != "" {
			overrides[item.Key] = trimmed
		}
	}

	return overrides, nil
}

func reportCheck(job targetJob, res *envsync.Result, showDiff bool, streams IO) int {
	checkOpts := envsync.CheckOptions{
		Strict:        job.strict,
		DisallowEmpty: job.disallowEmpty,
	}
	prefix := formatPrefix("envalign check", job.name)
	summary := res.FormatCheckSummaryLine(checkOpts)

	if res.Satisfies(checkOpts) {
		fmt.Fprintf(streams.Stdout, "%s: %s -> %s (ok: %s)\n", prefix, job.paths.Template, job.paths.Target, summary)
		for _, item := range res.Extra {
			fmt.Fprintf(streams.Stdout, "  ~ %s (extra key not in template)\n", item.Key)
		}
		if showDiff && res.Changed {
			fmt.Fprint(streams.Stdout, res.MaskedDiff(job.paths.Target))
		}
		return ExitOK
	}

	fmt.Fprintf(streams.Stdout, "%s: %s -> %s\n", prefix, job.paths.Template, job.paths.Target)
	if !res.TargetExists {
		fmt.Fprintf(streams.Stdout, "  ! target file does not exist (%s)\n", job.paths.Target)
	}
	for _, item := range res.Added {
		fmt.Fprintf(streams.Stdout, "  + %s (missing)\n", item.Key)
	}
	if job.disallowEmpty {
		for _, item := range res.Empty {
			fmt.Fprintf(streams.Stdout, "  ! %s (empty value disallowed by --disallow-empty)\n", item.Key)
		}
	}
	for _, item := range res.Extra {
		if job.strict {
			fmt.Fprintf(streams.Stdout, "  ~ %s (extra key disallowed by --strict)\n", item.Key)
		} else {
			fmt.Fprintf(streams.Stdout, "  ~ %s (extra key not in template)\n", item.Key)
		}
	}
	fmt.Fprintf(streams.Stdout, "out of sync (%s)\n", summary)
	if showDiff && res.Changed {
		fmt.Fprint(streams.Stdout, res.MaskedDiff(job.paths.Target))
	}
	return ExitOutOfSync
}

func reportDryRun(job targetJob, res *envsync.Result, showDiff bool, streams IO) {
	prefix := formatPrefix("envalign (dry-run)", job.name)
	if !res.Changed {
		fmt.Fprintf(streams.Stdout, "%s: %s -> %s (already up to date; %s)\n", prefix, job.paths.Template, job.paths.Target, res.FormatSummaryLine())
		return
	}
	fmt.Fprintf(streams.Stdout, "%s: %s -> %s\n", prefix, job.paths.Template, job.paths.Target)
	printChangeLines(res, true, streams.Stdout)
	action := "would update"
	if !res.TargetExists {
		action = "would create"
	}
	fmt.Fprintf(streams.Stdout, "dry-run: %s %s (%s)\n", action, job.paths.Target, res.FormatSummaryLine())
	if showDiff {
		fmt.Fprint(streams.Stdout, res.MaskedDiff(job.paths.Target))
	}
}

func reportApplied(job targetJob, res *envsync.Result, streams IO) {
	fmt.Fprintf(streams.Stdout, "%s: %s -> %s\n", formatPrefix("envalign", job.name), job.paths.Template, job.paths.Target)
	printChangeLines(res, false, streams.Stdout)
	action := "updated"
	if !res.TargetExists {
		action = "created"
	}
	fmt.Fprintf(streams.Stdout, "%s %s (%s)\n", action, job.paths.Target, res.FormatSummaryLine())
}

func formatPrefix(base, name string) string {
	if name != "" {
		return fmt.Sprintf("%s [%s]", base, name)
	}
	return base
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

func parseArgs(args []string) (cliOptions, error) {
	opts := cliOptions{
		command: "sync",
		dir:     ".",
	}

	if len(args) > 0 {
		switch args[0] {
		case "sync", "check", "version", "help":
			opts.command = args[0]
			args = args[1:]
			if opts.command == "check" {
				opts.check = true
			}
		case "-h", "--help":
			opts.command = "help"
			return opts, nil
		case "-v", "--version":
			opts.command = "version"
			return opts, nil
		}
	}

	if opts.command == "help" || opts.command == "version" {
		if len(args) > 0 {
			return cliOptions{}, fmt.Errorf("%s takes no extra arguments", opts.command)
		}
		return opts, nil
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
				if strings.TrimSpace(inlineVal) == "" {
					return "", fmt.Errorf("flag %s requires a non-empty path", name)
				}
				return inlineVal, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("flag %s requires a value", name)
			}
			next := args[i+1]
			if isKnownFlagToken(next) {
				return "", fmt.Errorf("flag %s requires a value (got flag %s; pass %s=%s or ./%s for a literal path)", name, next, name, next, next)
			}
			if strings.TrimSpace(next) == "" {
				return "", fmt.Errorf("flag %s requires a non-empty path", name)
			}
			i++
			return next, nil
		}

		switch name {
		case "-h", "--help":
			opts.command = "help"
			return opts, nil
		case "-v", "--version":
			opts.command = "version"
			return opts, nil
		case "--config":
			v, err := nextValue()
			if err != nil {
				return cliOptions{}, err
			}
			opts.configPath = v
		case "-t", "--template":
			v, err := nextValue()
			if err != nil {
				return cliOptions{}, err
			}
			opts.template = v
		case "-o", "--target":
			v, err := nextValue()
			if err != nil {
				return cliOptions{}, err
			}
			opts.target = v
		case "-d", "--dir":
			v, err := nextValue()
			if err != nil {
				return cliOptions{}, err
			}
			opts.dir = v
		case "-c", "--check":
			if hasInline {
				return cliOptions{}, fmt.Errorf("flag %s does not accept a value", name)
			}
			opts.check = true
			opts.command = "check"
		case "--strict":
			if hasInline {
				return cliOptions{}, fmt.Errorf("flag %s does not accept a value", name)
			}
			opts.strict = true
		case "--disallow-empty":
			if hasInline {
				return cliOptions{}, fmt.Errorf("flag %s does not accept a value", name)
			}
			opts.disallowEmpty = true
		case "-n", "--dry-run":
			if hasInline {
				return cliOptions{}, fmt.Errorf("flag %s does not accept a value", name)
			}
			opts.dryRun = true
		case "--diff":
			if hasInline {
				return cliOptions{}, fmt.Errorf("flag %s does not accept a value", name)
			}
			opts.diff = true
		case "--prune":
			if hasInline {
				return cliOptions{}, fmt.Errorf("flag %s does not accept a value", name)
			}
			opts.prune = true
		case "-b", "--backup":
			if hasInline {
				return cliOptions{}, fmt.Errorf("flag %s does not accept a value", name)
			}
			opts.backup = true
		case "-i", "--interactive":
			if hasInline {
				return cliOptions{}, fmt.Errorf("flag %s does not accept a value", name)
			}
			opts.interactive = true
		default:
			return cliOptions{}, fmt.Errorf("unknown flag: %s", name)
		}
	}

	switch len(positionals) {
	case 0:
	case 2:
		if opts.template != "" || opts.target != "" {
			return cliOptions{}, errors.New("cannot mix positional <template> <target> with --template or --target")
		}
		if strings.TrimSpace(positionals[0]) == "" || strings.TrimSpace(positionals[1]) == "" {
			return cliOptions{}, errors.New("positional <template> and <target> paths must not be empty")
		}
		opts.template = positionals[0]
		opts.target = positionals[1]
	default:
		return cliOptions{}, errors.New("expected either 0 or 2 positional arguments (<template> <target>), or use --template / --target")
	}

	if opts.configPath != "" && (opts.template != "" || opts.target != "") {
		return cliOptions{}, errors.New("cannot combine --config with --template, --target, or positional paths")
	}

	if opts.command == "check" {
		if opts.interactive {
			return cliOptions{}, errors.New("--interactive cannot be used with check mode")
		}
		if opts.backup {
			return cliOptions{}, errors.New("--backup cannot be used with check mode")
		}
		if opts.prune {
			return cliOptions{}, errors.New("--prune cannot be used with check mode")
		}
	} else {
		if opts.strict {
			return cliOptions{}, errors.New("--strict is only valid with check or --check")
		}
		if opts.disallowEmpty {
			return cliOptions{}, errors.New("--disallow-empty is only valid with check or --check")
		}
		if opts.diff && !opts.dryRun {
			return cliOptions{}, errors.New("--diff is only valid with --dry-run or check")
		}
	}

	return opts, nil
}

func isKnownFlagToken(arg string) bool {
	if arg == "--" {
		return true
	}
	name := arg
	if strings.HasPrefix(arg, "--") {
		if eq := strings.IndexByte(arg, '='); eq >= 0 {
			name = arg[:eq]
		}
	}
	switch name {
	case "-h", "--help",
		"-v", "--version",
		"--config",
		"-t", "--template",
		"-o", "--target",
		"-d", "--dir",
		"-c", "--check",
		"--strict",
		"--disallow-empty",
		"-n", "--dry-run",
		"--diff",
		"--prune",
		"-b", "--backup",
		"-i", "--interactive":
		return true
	default:
		return false
	}
}

func cliCommandName() string {
	switch os.Getenv("ENVALIGN_INVOKED_AS") {
	case "envalign", "envalign-cli":
		return os.Getenv("ENVALIGN_INVOKED_AS")
	}
	if len(os.Args) > 0 {
		base := strings.ToLower(filepath.Base(os.Args[0]))
		base = strings.TrimSuffix(base, ".exe")
		if base == "envalign-cli" {
			return "envalign-cli"
		}
	}
	return "envalign"
}

func printUsage(w io.Writer, cmd string) {
	if cmd == "" {
		cmd = "envalign"
	}
	fmt.Fprintf(w, `envalign - sync local .env files from a template without losing values or layout

Usage:
  %s [sync] [flags] [<template> <target>]
  %s check [flags] [<template> <target>]
  %s version
  %s help

Flags:
      --config <path>    Multi-target JSON config path (auto-detects .envalign.json in --dir)
  -t, --template <path>  Template env file path (auto-detects .env.example, .env.sample, .env.template, .env.dist)
  -o, --target <path>    Target env file path (auto-detects .env or .env.local; defaults to .env when absent)
  -d, --dir <path>       Working directory for file resolution (default ".")
  -n, --dry-run          Preview changes without writing files
      --diff             With --dry-run or check, print a masked unified diff without leaking local secret values
  -c, --check            Verify target against template without modifying files (exit 1 if out of sync)
      --strict           With check/--check, also fail if extra keys exist in target
      --disallow-empty   With check/--check, also fail if a present template key has an empty value
      --prune            Remove target-only keys and local-only comments/entries instead of keeping them in the extra section
  -b, --backup           Write <target>.bak before updating an existing target file
  -i, --interactive      Prompt for values of newly added keys
  -v, --version          Print version and exit
  -h, --help             Show this help message
`, cmd, cmd, cmd, cmd)
}
