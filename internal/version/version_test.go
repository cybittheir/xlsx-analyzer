package version

import (
	"strings"
	"testing"
)

func TestShort(t *testing.T) {
	oldVersion, oldBuild, oldDate, oldCommit := Version, Build, BuildDate, Commit
	t.Cleanup(func() {
		Version, Build, BuildDate, Commit = oldVersion, oldBuild, oldDate, oldCommit
	})

	Version, Build, BuildDate, Commit = "2.1.0", "2", "2026-12-19", "local"
	if got := Short(); got != "2.1.0 (build 2, 2026-12-19)" {
		t.Fatalf("Short() = %q", got)
	}

	Commit = "abc1234"
	if got := Short(); !strings.HasSuffix(got, ", abc1234)") {
		t.Fatalf("Short() без коммита: %q", got)
	}
}
