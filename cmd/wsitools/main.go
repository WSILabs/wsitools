package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"runtime/pprof"
	"syscall"

	_ "github.com/wsilabs/wsitools/internal/codec/all"
	"github.com/wsilabs/wsitools/internal/memlimit"
	_ "github.com/wsilabs/wsireader/decoder/all"
	"github.com/spf13/cobra"
)

var (
	flagQuiet      bool
	flagVerbose    bool
	flagLogLevel   string
	flagLogFormat  string
	flagCPUProfile string
	flagMaxMemory  string

	cpuProfileFile *os.File

	memLimitResult memlimit.Result
)

var rootCmd = &cobra.Command{
	Use:   "wsitools",
	Short: "Utilities for whole-slide imaging (WSI) files",
	Long: `wsitools — a Swiss-army knife for whole-slide imaging files used in digital pathology.

Run 'wsitools <command> --help' for command-specific flags and examples.`,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		if err := setupLogger(); err != nil {
			return err
		}
		if err := setupProgress(); err != nil {
			return err
		}
		if flagErrorFormat != "text" && flagErrorFormat != "json" {
			return fmt.Errorf("invalid --error-format %q: want text|json", flagErrorFormat)
		}
		res, applyErr := memlimit.Apply(flagMaxMemory)
		if applyErr != nil {
			return applyErr
		}
		// The flags are valid: from here on a failure isn't a usage error.
		preRunStarted = true
		runCtx = cmd.Context()
		beginEvents(cmd, args)
		if flagCancelOnStdin {
			go watchStdin(os.Stdin, cancelRun)
		}
		memLimitResult = res
		slog.Debug("memory soft limit",
			"limit", memLimitDisplay(res),
			"source", res.Source,
			"ram", formatBytes(int64(res.RAMBytes)),
			"applied", res.Applied)
		if flagVerbose && res.Source != memlimit.SourceUnset {
			fmt.Fprintf(os.Stderr, "memory soft limit: %s (%s)\n", memLimitDisplay(res), res.Source)
		}
		if flagCPUProfile != "" {
			f, err := os.Create(flagCPUProfile)
			if err != nil {
				return fmt.Errorf("create cpu profile: %w", err)
			}
			cpuProfileFile = f
			if err := pprof.StartCPUProfile(f); err != nil {
				f.Close()
				return fmt.Errorf("start cpu profile: %w", err)
			}
		}
		return nil
	},
	PersistentPostRunE: func(cmd *cobra.Command, args []string) error {
		if cpuProfileFile != nil {
			pprof.StopCPUProfile()
			cpuProfileFile.Close()
		}
		return nil
	},
}

func init() {
	// main() owns error output (it prints a single "error: <msg>" line and sets
	// the exit code). Silence cobra's own "Error: <msg>" print on the root so it
	// isn't duplicated for every subcommand. SilenceUsage stays false here so an
	// arg/flag-parse error still prints the usage menu; each command sets
	// cmd.SilenceUsage=true inside its RunE to suppress the flag wall on runtime
	// errors only.
	rootCmd.SilenceErrors = true

	rootCmd.PersistentFlags().BoolVarP(&flagQuiet, "quiet", "q", false, "suppress progress bar and success/info output")
	rootCmd.PersistentFlags().BoolVar(&flagVerbose, "verbose", false, "enable per-level summaries on stderr")
	rootCmd.PersistentFlags().StringVar(&flagLogLevel, "log-level", "info", "debug|info|warn|error")
	rootCmd.PersistentFlags().StringVar(&flagLogFormat, "log-format", "text", "text|json")
	rootCmd.PersistentFlags().StringVar(&flagProgress, "progress", "auto",
		"progress output: auto (a bar on a terminal), bar, json (NDJSON events on stderr), or none")
	rootCmd.PersistentFlags().StringVar(&flagErrorFormat, "error-format", "text",
		"how a failure is reported on stderr: text (an \"error: …\" line) or json (one object with a stable code)")
	rootCmd.PersistentFlags().BoolVar(&flagCancelOnStdin, "cancel-on-stdin", false,
		"cancel the run, cleaning up, when stdin closes or a \"cancel\" line arrives (for front ends; works on Windows)")
	rootCmd.PersistentFlags().StringVar(&flagCPUProfile, "cpu-profile", "", "write CPU profile to <file> (debug)")
	rootCmd.PersistentFlags().StringVar(&flagMaxMemory, "max-memory", "",
		"soft memory cap, e.g. 8000 (MiB), 12GiB, or off; default 75% of RAM")
}

func setupLogger() error {
	var level slog.Level
	switch flagLogLevel {
	case "debug":
		level = slog.LevelDebug
	case "info":
		level = slog.LevelInfo
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		return fmt.Errorf("invalid --log-level %q", flagLogLevel)
	}
	var handler slog.Handler
	opts := &slog.HandlerOptions{Level: level}
	switch flagLogFormat {
	case "text":
		handler = slog.NewTextHandler(os.Stderr, opts)
	case "json":
		handler = slog.NewJSONHandler(os.Stderr, opts)
	default:
		return fmt.Errorf("invalid --log-format %q", flagLogFormat)
	}
	slog.SetDefault(slog.New(handler))
	return nil
}

func main() {
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithCancel(sigCtx)
	defer cancel()
	cancelRun = cancel
	defer func() {
		// Always finalize CPU profile on exit so SIGINT mid-run still writes data.
		if cpuProfileFile != nil {
			pprof.StopCPUProfile()
			cpuProfileFile.Close()
			cpuProfileFile = nil
		}
	}()
	rootCmd.SetContext(ctx)
	err := rootCmd.ExecuteContext(ctx)
	if err == nil {
		endEvents()
		return
	}
	// A run that fails after a cancel was canceled, whatever error the
	// interrupted step reported.
	if ctx.Err() != nil && !errors.Is(err, context.Canceled) {
		err = fmt.Errorf("%w (%v)", context.Canceled, err)
	}
	os.Exit(reportError(os.Stderr, err, eventInput))
}

// infof prints an informational / success line to stdout, suppressed by the
// global --quiet flag. Use it for every "wrote …" / progress-summary line so
// --quiet behaves uniformly across commands. Errors are never routed through
// here — they always print (via main's "error:" line or the command's own
// stderr) regardless of --quiet.
func infof(format string, a ...any) {
	if !flagQuiet {
		fmt.Printf(format, a...)
	}
}

// memLimitDisplay renders a Result's limit for human output: the raw
// GOMEMLIMIT string on the env path, "none (unlimited)" for an uncapped
// limit, otherwise a human byte size.
func memLimitDisplay(r memlimit.Result) string {
	if r.Source == memlimit.SourceEnv {
		return r.RawEnv
	}
	if r.LimitBytes == memlimit.Unlimited {
		return "none (unlimited)"
	}
	return formatBytes(r.LimitBytes)
}
