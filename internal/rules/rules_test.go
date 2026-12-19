package rules

import (
	"strings"
	"testing"

	"xlsx-analyzer/internal/config"
)

func analyticsTestConfig() config.Config {
	cfg := config.Default()
	cfg.Fields = map[string]string{
		"recorder":   "rec",
		"camera":     "cam",
		"periods":    "periods",
		"begin_Time": "begin",
		"intervals":  "intervals",
	}
	cfg.TimeFields = config.TimeFields{Begin: "begin_Time", Intervals: "intervals"}
	return cfg
}

func TestSelectAnalytics(t *testing.T) {
	cfg := analyticsTestConfig()
	file := Rules{
		Tables: map[string]Table{
			"cameras": {Rules: []Rule{{
				Sheet:     "Камеры",
				Columns:   []string{"recorder", "camera", "periods", "begin_Time", "intervals"},
				Condition: Condition{Type: Always},
				Dimension: 3,
			}}},
		},
		Analytics: map[string]AnalyticsTable{
			"archives": {
				SourceTable: "cameras",
				Rules: []Rule{{
					Sheet:   "Counts",
					Columns: []string{"recorder", "camera"},
					Condition: Condition{
						Logic: "all",
						Conditions: []Condition{
							{Type: ValueContains, Field: "recorder", Value: "10.78.0."},
							{Type: ObjectCount, GroupField: "recorder", CountField: "camera"},
						},
					},
				}},
			},
			"broken_source": {SourceTable: "missing", Rules: []Rule{{
				Sheet: "X", Columns: []string{"recorder"}, Condition: Condition{Type: Always},
			}}},
			"empty": {SourceTable: "cameras"},
		},
	}

	table, err := file.SelectAnalytics(cfg, "archives")
	if err != nil {
		t.Fatalf("корректные правила аналитики не прошли проверку: %v", err)
	}
	if table.SourceTable != "cameras" || len(table.Rules) != 1 {
		t.Fatalf("некорректный результат выбора: %+v", table)
	}

	if _, err := file.SelectAnalytics(cfg, "unknown"); err == nil || !strings.Contains(err.Error(), "archives") {
		t.Fatalf("ожидалась ошибка со списком доступных наборов, получено %v", err)
	}
	if _, err := file.SelectAnalytics(cfg, "broken_source"); err == nil {
		t.Fatal("ожидалась ошибка для неизвестной исходной таблицы")
	}
	if _, err := file.SelectAnalytics(cfg, "empty"); err == nil {
		t.Fatal("ожидалась ошибка для набора без правил")
	}
}

func TestAlwaysConditionPassesValidation(t *testing.T) {
	cfg := analyticsTestConfig()
	table := Table{Rules: []Rule{{
		Sheet:     "All",
		Columns:   []string{"recorder", "camera"},
		Condition: Condition{Type: Always},
	}}}
	file := Rules{Tables: map[string]Table{"cameras": table}}
	if _, err := file.Select(cfg, "cameras"); err != nil {
		t.Fatalf("правило always не прошло проверку: %v", err)
	}
	if RequiresPeriod(Condition{Type: Always}) {
		t.Fatal("условие always не должно требовать период")
	}
}

func TestAnalyticsUsedFields(t *testing.T) {
	file := Rules{
		Analytics: map[string]AnalyticsTable{
			"archives": {
				SourceTable: "cameras",
				Rules: []Rule{{
					Sheet:   "First",
					Columns: []string{"camera", "first_interval_date"},
					Condition: Condition{Logic: "all", Conditions: []Condition{
						{Type: ValueNotEquals, Field: "first_interval_date", Value: ""},
						{Type: ValueContains, Field: "recorder", Value: "10.78.0."},
					}},
				}},
			},
		},
	}
	used := UsedFields(Table{Rules: file.Analytics["archives"].Rules})
	for _, field := range []string{"camera", "first_interval_date", "recorder"} {
		if _, ok := used[field]; !ok {
			t.Fatalf("поле %q не попало в UsedFields: %+v", field, used)
		}
	}
}
