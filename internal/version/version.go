// Package version хранит сведения о версии и сборке приложения.
// Значения можно переопределить при сборке через -ldflags -X.
package version

import (
	"fmt"
	"strings"
)

var (
	Version   = "2.2.0"
	Build     = "9"
	BuildDate = "2026-12-19"
	Commit    = "local"
)

// Info — сведения о версии для API и интерфейса.
type Info struct {
	Name      string `json:"name"`
	Version   string `json:"version"`
	Build     string `json:"build"`
	BuildDate string `json:"build_date"`
	Commit    string `json:"commit"`
	Full      string `json:"full"`
}

// Current возвращает текущие сведения о версии.
func Current() Info {
	return Info{
		Name:      "XLSX Analyzer",
		Version:   Version,
		Build:     Build,
		BuildDate: BuildDate,
		Commit:    Commit,
		Full:      Short(),
	}
}

// Short возвращает строку вида «2.1.0 (build 2, 2026-12-19)».
func Short() string {
	parts := []string{}
	if strings.TrimSpace(Build) != "" {
		parts = append(parts, "build "+Build)
	}
	if strings.TrimSpace(BuildDate) != "" {
		parts = append(parts, BuildDate)
	}
	if commit := strings.TrimSpace(Commit); commit != "" && commit != "local" {
		parts = append(parts, commit)
	}
	if len(parts) == 0 {
		return Version
	}
	return fmt.Sprintf("%s (%s)", Version, strings.Join(parts, ", "))
}

// String возвращает многострочную информацию для --version и логов.
func String() string {
	info := Current()
	return fmt.Sprintf("%s\nВерсия: %s\nСборка: %s от %s\nКоммит: %s",
		info.Name, info.Version, info.Build, info.BuildDate, info.Commit)
}
