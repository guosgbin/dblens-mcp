package dblensmcp

import (
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"os/exec"
	"runtime"

	"github.com/guosgbin/dblens-mcp/internal/auditviewer"
)

func runAuditViewer(args []string, version string) int {
	const bytesPerMB int64 = 1 << 20
	flags := flag.NewFlagSet("audit-viewer", flag.ContinueOnError)
	var opts auditviewer.Options
	flags.StringVar(&opts.Dir, "dir", "", "audit directory")
	flags.StringVar(&opts.Output, "output", "", "output HTML path")
	flags.IntVar(&opts.MaxEvents, "max-events", 50000, "maximum embedded events (0 omits event details)")
	maxEmbedMB := flags.Int64("max-embed-mb", 32, "maximum embedded event JSON size in MB (1 MB = 1024 × 1024 bytes; 0 omits event details)")
	flags.StringVar(&opts.Version, "version", version, "version shown in report")
	open := flags.Bool("open", true, "open generated report in browser")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if flags.NArg() != 0 {
		fmt.Fprintf(os.Stderr, "audit_viewer_error: unexpected argument %q\n", flags.Arg(0))
		return exitUsage
	}
	if opts.MaxEvents < 0 {
		fmt.Fprintln(os.Stderr, "audit_viewer_error: -max-events must be non-negative")
		return exitUsage
	}
	if *maxEmbedMB < 0 || *maxEmbedMB > math.MaxInt64/bytesPerMB {
		fmt.Fprintf(os.Stderr, "audit_viewer_error: -max-embed-mb must be between 0 and %d\n", math.MaxInt64/bytesPerMB)
		return exitUsage
	}
	opts.MaxEmbedBytes = *maxEmbedMB * bytesPerMB

	result, err := auditviewer.Generate(opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "audit_viewer_error: %s\n", err)
		return exitError
	}
	if result.VersionWarning != "" {
		fmt.Fprintln(os.Stderr, "audit_viewer_warning:", result.VersionWarning)
	}
	fmt.Fprintf(os.Stderr, "audit_viewer: files=%d valid=%d bad=%d embedded=%d output=%s\n",
		result.Files, result.ValidEvents, result.BadLines, result.EmbeddedEvents, result.Path)
	fmt.Fprintln(os.Stdout, result.Path)
	if *open {
		if err := openBrowser(result.Path); err != nil {
			fmt.Fprintf(os.Stderr, "audit_viewer_warning: could not open browser: %s\n", err)
		}
	}
	return exitOK
}

func openBrowser(path string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", path)
	case "windows":
		cmd = exec.Command("cmd", "/c", "start", "", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}
	return cmd.Start()
}
