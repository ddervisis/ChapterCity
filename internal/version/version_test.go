package version_test

import (
	"strings"
	"testing"

	"github.com/ddervisis/ChapterCity/internal/version"
)

func TestSummaryIncludesMetadata(t *testing.T) {
	t.Parallel()

	got := version.Summary()
	for _, want := range []string{"chaptercity ", version.Version, version.Commit, version.BuildDate} {
		if !strings.Contains(got, want) {
			t.Fatalf("Summary() = %q, want substring %q", got, want)
		}
	}
}
