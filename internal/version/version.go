// Package version exposes build-time application version metadata injected via -ldflags.
package version

import (
	"fmt"
	"runtime"
)

// Build-time variables overridden by -ldflags in release/container builds.
var (
	Version   = "dev"
	Commit    = "none"
	BuildDate = "unknown"
)

// Summary formats a concise single-line version banner for CLI output.
func Summary() string {
	return fmt.Sprintf("chaptercity %s (commit %s, built %s, %s, %s/%s)",
		Version, Commit, BuildDate, runtime.Version(), runtime.GOOS, runtime.GOARCH)
}
