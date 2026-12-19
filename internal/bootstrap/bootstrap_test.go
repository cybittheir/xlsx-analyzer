package bootstrap

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"xlsx-analyzer/internal/config"
	"xlsx-analyzer/internal/rules"
	"xlsx-analyzer/internal/settings"
)

func TestEnsureDefaultFilesCreatesWebJSON(t *testing.T) {
	t.Chdir(t.TempDir())

	if err := EnsureDefaultFiles(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"config.json", "config.jsonc", "rules.json", "messages.json", settings.FileName} {
		if _, err := os.Stat(name); err != nil {
			t.Errorf("файл %s не создан: %v", name, err)
		}
	}
}

func TestDefaultFilesAreConsistent(t *testing.T) {
	t.Chdir(t.TempDir())

	if err := EnsureDefaultFiles(); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(config.FileName)
	if err != nil {
		t.Fatalf("config.json по умолчанию не прошёл проверку: %v", err)
	}
	rulesFile, err := rules.Load(rules.FileName)
	if err != nil {
		t.Fatalf("rules.json по умолчанию не прошёл проверку: %v", err)
	}

	if len(rulesFile.Tables) != 2 {
		t.Fatalf("ожидались две таблицы импорта по умолчанию, получено: %v", rulesFile.Tables)
	}
	if _, ok := rulesFile.Tables["cameras"]; !ok {
		t.Fatal("в правилах по умолчанию нет таблицы импорта cameras")
	}
	if _, ok := rulesFile.Tables["vservers"]; !ok {
		t.Fatal("в правилах по умолчанию нет таблицы импорта vservers")
	}
	if _, ok := rulesFile.Analytics["archives"]; !ok {
		t.Fatal("в правилах по умолчанию нет набора аналитики archives")
	}

	analytics := rulesFile.Analytics["archives"]
	sheets := make(map[string]bool, len(analytics.Rules))
	for _, rule := range analytics.Rules {
		sheets[rule.Sheet] = true
	}
	for _, sheet := range []string{
		"AllRecCameras",
		"RecCameras",
		"Без_последнего_дня",
		"Без_первого_дня",
		"Превышение_периодов",
		"Потеря архивов",
		"Снижена_доступность",
		"Снижена_длительность",
		"Много_периодов_в_последний_день",
		"Дни_без_периодов",
		"Первая_дата_периода",
		"Последняя_дата_периода",
	} {
		if !sheets[sheet] {
			t.Errorf("в наборе аналитики archives по умолчанию нет таблицы %q", sheet)
		}
	}

	for name := range rulesFile.Tables {
		if _, err := rulesFile.Select(cfg.ForTable(name), name); err != nil {
			t.Errorf("таблица импорта %q: %v", name, err)
		}
	}
	for name, table := range rulesFile.Analytics {
		if _, err := rulesFile.SelectAnalytics(cfg.ForTable(table.SourceTable), name); err != nil {
			t.Errorf("правила аналитики %q: %v", name, err)
		}
	}
}

func TestDefaultRulesMatchRootFile(t *testing.T) {
	rootRules, err := rules.Load(filepath.Join("..", "..", rules.FileName))
	if err != nil {
		t.Fatalf("не удалось прочитать корневой rules.json: %v", err)
	}
	var embedded rules.Rules
	if err := json.Unmarshal([]byte(defaultRules), &embedded); err != nil {
		t.Fatalf("встроенные правила по умолчанию не разбираются: %v", err)
	}
	if !reflect.DeepEqual(rootRules, embedded) {
		t.Fatal("встроенные правила по умолчанию (internal/bootstrap/default_rules.json) расходятся с корневым rules.json")
	}
}

func TestEnsureDefaultFilesKeepsLegacySettings(t *testing.T) {
	t.Chdir(t.TempDir())

	if err := os.WriteFile(settings.LegacyFileName, []byte(`{"listen":"127.0.0.1:9090"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDefaultFiles(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(settings.FileName); !os.IsNotExist(err) {
		t.Fatalf("web.json не должен создаваться по умолчанию при наличии analyze.json: %v", err)
	}
}
