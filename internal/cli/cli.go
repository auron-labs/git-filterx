// Package cli defines the git-filterx command tree. Handlers are thin: they
// parse arguments, load configuration and delegate.
package cli

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/spf13/cobra"

	"github.com/aaronflorey/git-filterx/internal/config"
	"github.com/aaronflorey/git-filterx/internal/exit"
	"github.com/aaronflorey/git-filterx/internal/git"
	"github.com/aaronflorey/git-filterx/internal/preflight"
	"github.com/aaronflorey/git-filterx/internal/rewrite"
	"github.com/aaronflorey/git-filterx/internal/selection"
)

// Env carries everything a command reads from the process, so handlers can be
// exercised without touching the real environment.
type Env struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	Getenv func(string) string
	// StdinIsTerminal overrides terminal detection of Stdin; nil detects it.
	StdinIsTerminal func() bool
	// StderrIsTerminal overrides terminal detection of Stderr; nil detects it.
	StderrIsTerminal func() bool
}

type selectionFlags struct {
	templates []string
	includes  []string
	excludes  []string
}

type rangeFlags struct {
	since string
	local bool
}

type app struct {
	env        Env
	configPath string
	dir        string
	verbose    bool
	version    string
}

const rootLong = `git-filterx removes every trace of a configured set of paths from a git
repository's history, in place, after taking a verified backup.

It can be invoked as "git-filterx" or "git filterx".

Configuration
  Config file: %s
  The file is TOML. "git-filterx config init" writes a starter file. When no
  file exists, the built-in templates are available but none is active.

  Settings are resolved in this order, lowest to highest precedence:
    1. built-in defaults
    2. the config file
    3. environment variables (GIT_FILTERX_DEFAULT_TEMPLATES, GIT_FILTERX_RESTORE_ORIGIN,
       GIT_FILTERX_BACKUP_DIR, GIT_FILTERX_SKIP_DIRS,
       GIT_FILTERX_STRIP_COAUTHORS, GIT_FILTERX_FIND_ALLOW; GIT_FILTERX_CONFIG selects the file)
    4. command-line flags
  --template replaces the configured default templates for that invocation.

Selection
  A path is selected when it matches an active template entry or an --include
  glob, and does not match any --exclude glob. Exclusion always wins. Template
  entries are regexes, or globs when prefixed with "glob:".`

// NewRoot builds the command tree.
func NewRoot(env Env, version string) *cobra.Command {
	a := &app{env: env, version: version}

	configHint := "~/.config/git-filterx/config.toml"
	if path, _, err := config.ResolvePath("", env.Getenv); err == nil {
		configHint = path
	}

	root := &cobra.Command{
		Use:           "git-filterx",
		Short:         "Remove paths from every trace of a git repository's history",
		Long:          fmt.Sprintf(rootLong, configHint),
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return usageError(cmd, fmt.Errorf("unknown command %q", args[0]))
			}
			return cmd.Help()
		},
	}
	root.SetIn(env.Stdin)
	root.SetOut(env.Stdout)
	root.SetErr(env.Stderr)
	root.SetVersionTemplate("{{.Name}} {{.Version}}\n")
	root.SetFlagErrorFunc(usageError)

	pf := root.PersistentFlags()
	pf.StringVar(&a.configPath, "config", "", "config file (default "+configHint+")")
	pf.StringVarP(&a.dir, "directory", "C", ".", "run as if started in this directory")
	pf.BoolVarP(&a.verbose, "verbose", "v", false, "log every git invocation to stderr")

	root.AddCommand(a.findCmd(), a.scanCmd(), a.runCmd(), a.conventionalCmd(), a.restoreCmd(), a.configCmd())
	return root
}

func misuse(err error) error { return &exit.Error{Code: exit.Misuse, Err: err} }

func failure(err error) error { return &exit.Error{Code: exit.Failure, Err: err} }

// refusal is the exit-3 error for failed preflight; the repository is untouched.
func refusal(conds []preflight.Condition) error {
	var b strings.Builder
	b.WriteString("refusing to run, the repository was not changed:")
	for _, c := range conds {
		b.WriteString("\n  - " + c.String())
	}
	return &exit.Error{Code: exit.Preflight, Err: errors.New(b.String())}
}

func usageError(cmd *cobra.Command, err error) error {
	return misuse(fmt.Errorf("%w\n\n%s", err, cmd.UsageString()))
}

func usageArgs(v cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := v(cmd, args); err != nil {
			return usageError(cmd, err)
		}
		return nil
	}
}

func (a *app) logger() *slog.Logger {
	level := slog.LevelWarn
	if a.verbose {
		level = slog.LevelDebug
	}
	return slog.New(slog.NewTextHandler(a.env.Stderr, &slog.HandlerOptions{Level: level}))
}

func addSelectionFlags(cmd *cobra.Command, f *selectionFlags, a *app) {
	fl := cmd.Flags()
	fl.StringArrayVarP(&f.templates, "template", "t", nil, "template to activate; replaces the configured default templates (repeatable)")
	fl.StringArrayVar(&f.includes, "include", nil, "glob of paths to select, anchored at the repository root (repeatable)")
	fl.StringArrayVar(&f.excludes, "exclude", nil, "glob of paths to protect even when otherwise selected (repeatable)")
	_ = cmd.RegisterFlagCompletionFunc("template", a.completeTemplates)
}

func addRangeFlags(cmd *cobra.Command, f *rangeFlags) {
	fl := cmd.Flags()
	fl.StringVar(&f.since, "since", "", "only consider commits after this commit, or since this date")
	fl.BoolVar(&f.local, "local", false, "only consider commits no remote-tracking branch contains")
}

func (f rangeFlags) resolve(cmd *cobra.Command, g *git.Git) ([]string, error) {
	rng, err := rewrite.Range(cmd.Context(), g, f.since, f.local)
	if err != nil {
		return nil, failure(err)
	}
	return rng, nil
}

func (a *app) completeTemplates(cmd *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	cfg, err := a.loadConfig(cmd)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var out []string
	for _, name := range cfg.TemplateNames() {
		if strings.HasPrefix(name, strings.ToLower(toComplete)) {
			out = append(out, name)
		}
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

// loadConfig resolves and loads configuration, applying any flags the command
// defines that override settings.
func (a *app) loadConfig(cmd *cobra.Command) (*config.Config, error) {
	path, explicit, err := config.ResolvePath(a.configPath, a.env.Getenv)
	if err != nil {
		return nil, misuse(err)
	}
	overrides := map[string]any{}
	for flag, key := range map[string]string{
		"backup-dir":     config.OverrideBackupDir,
		"restore-origin": config.OverrideRestoreOrigin,
	} {
		if f := cmd.Flags().Lookup(flag); f != nil && f.Changed {
			overrides[key] = f.Value.String()
		}
	}
	cfg, err := config.Load(path, explicit, a.env.Getenv, overrides)
	if err != nil {
		return nil, misuse(err)
	}
	a.logger().Debug("config loaded", "path", path)
	return cfg, nil
}

// resolveSelection builds the selection predicate. Template flags, when
// given, replace the configured default templates.
func resolveSelection(cfg *config.Config, f selectionFlags) (*selection.Selector, error) {
	names := cfg.DefaultTemplates
	if len(f.templates) > 0 {
		names = f.templates
	}
	rules, err := templateRules(cfg, names)
	if err != nil {
		return nil, err
	}
	sel, err := selection.New(rules, f.includes, f.excludes, cfg.StripCoauthors, cfg.ReplaceAuthors)
	if err != nil {
		return nil, misuse(err)
	}
	return sel, nil
}

func templateRules(cfg *config.Config, names []string) ([]selection.Rule, error) {
	var rules []selection.Rule
	for _, name := range names {
		canonical, patterns, err := cfg.TemplatePatterns(name)
		if err != nil {
			return nil, misuse(err)
		}
		for _, p := range patterns {
			rules = append(rules, selection.Rule{Template: canonical, Pattern: p})
		}
	}
	return rules, nil
}

func (a *app) findCmd() *cobra.Command {
	var rf rangeFlags
	cmd := &cobra.Command{
		Use:   "find",
		Short: "List paths anywhere in history or the reflogs that may be unwanted",
		Long: `find lists every path in history, including commits only the reflogs
reach, that no find_allow regex matches or that any template matches, whether
or not the template is active. Nothing is changed.`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			rules, err := templateRules(cfg, cfg.TemplateNames())
			if err != nil {
				return err
			}
			f, err := selection.NewFinder(rules, cfg.FindAllow)
			if err != nil {
				return misuse(err)
			}
			g, err := git.Open(cmd.Context(), a.dir, a.logger())
			if err != nil {
				return failure(err)
			}
			rng, err := rf.resolve(cmd, g)
			if err != nil {
				return err
			}
			done := a.step("Searching history")
			report, err := rewrite.Analyze(cmd.Context(), g, f, append([]string{"--reflog"}, rng...)...)
			done()
			if err != nil {
				return failure(fmt.Errorf("searching history: %w", err))
			}
			writeFindReport(a.env.Stdout, f, report)
			return nil
		},
	}
	addRangeFlags(cmd, &rf)
	return cmd
}

func (a *app) scanCmd() *cobra.Command {
	var f selectionFlags
	var rf rangeFlags
	cmd := &cobra.Command{
		Use:   "scan",
		Short: "Preview what would be removed without changing anything",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			sel, err := resolveSelection(cfg, f)
			if err != nil {
				return err
			}
			if !sel.Active() {
				_, _ = fmt.Fprintln(a.env.Stdout, "Nothing selected: no template, include glob, default template, strip_coauthors pattern or replace_authors rule is active.")
				return nil
			}
			g, err := git.Open(cmd.Context(), a.dir, a.logger())
			if err != nil {
				return failure(err)
			}
			rng, err := rf.resolve(cmd, g)
			if err != nil {
				return err
			}
			done := a.step("Analysing history")
			report, err := rewrite.Analyze(cmd.Context(), g, sel, rng...)
			done()
			if err != nil {
				return failure(fmt.Errorf("analysing history: %w", err))
			}
			writeScanReport(a.env.Stdout, sel, report)
			conds, err := preflight.Check(cmd.Context(), g, preflight.Options{BackupDir: cfg.BackupDir})
			if err != nil {
				return failure(err)
			}
			writePreflightWarnings(a.env.Stdout, conds)
			return nil
		},
	}
	addSelectionFlags(cmd, &f, a)
	addRangeFlags(cmd, &rf)
	return cmd
}

func (a *app) runCmd() *cobra.Command {
	var f selectionFlags
	var rf rangeFlags
	var yes, keep bool
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Back up, rewrite history to remove the selected paths, and verify the result",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			sel, err := resolveSelection(cfg, f)
			if err != nil {
				return err
			}
			if !sel.Active() {
				_, _ = fmt.Fprintln(a.env.Stdout, "Nothing selected: no template, include glob, default template, strip_coauthors pattern or replace_authors rule is active.")
				return nil
			}
			g, err := git.Open(cmd.Context(), a.dir, a.logger())
			if err != nil {
				if c, ok := preflight.FromOpenError(err); ok {
					return refusal([]preflight.Condition{c})
				}
				return failure(err)
			}
			backupDir, err := a.backupDir(cfg)
			if err != nil {
				return failure(err)
			}
			conds, err := preflight.Check(cmd.Context(), g, preflight.Options{BackupDir: backupDir})
			if err != nil {
				return failure(err)
			}
			if len(conds) > 0 {
				return refusal(conds)
			}
			rng, err := rf.resolve(cmd, g)
			if err != nil {
				return err
			}
			return a.purge(cmd, cfg, sel, g, rng, backupDir, yes, keep)
		},
	}
	addSelectionFlags(cmd, &f, a)
	addRangeFlags(cmd, &rf)
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "skip the confirmation prompt")
	cmd.Flags().BoolVar(&keep, "keep", false, "leave removed files in the working tree and hide them via the local exclude file")
	cmd.Flags().String("backup-dir", "", "directory to store the backup in")
	cmd.Flags().Bool("restore-origin", false, "put the origin remote back after the run")
	return cmd
}

func (a *app) configCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Manage the configuration file",
	}
	var force bool
	initCmd := &cobra.Command{
		Use:   "init",
		Short: "Write the default config file and print its path",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(_ *cobra.Command, _ []string) error {
			path, _, err := config.ResolvePath(a.configPath, a.env.Getenv)
			if err != nil {
				return failure(err)
			}
			if err := config.Init(path, force); err != nil {
				return failure(err)
			}
			_, _ = fmt.Fprintln(a.env.Stdout, path)
			return nil
		},
	}
	initCmd.Flags().BoolVar(&force, "force", false, "overwrite an existing config file")
	cmd.AddCommand(initCmd)
	return cmd
}
