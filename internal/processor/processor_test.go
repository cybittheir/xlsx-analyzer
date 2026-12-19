package processor

import (
	"bytes"
	"testing"

	"github.com/xuri/excelize/v2"

	"xlsx-analyzer/internal/config"
	"xlsx-analyzer/internal/messages"
	"xlsx-analyzer/internal/rules"
)

func buildTestWorkbook(t *testing.T) []byte {
	t.Helper()

	f := excelize.NewFile()
	defer f.Close()
	sheet := "Данные"
	if err := f.SetSheetName("Sheet1", sheet); err != nil {
		t.Fatal(err)
	}

	rows := [][]any{
		{"rec", "cam", "periods", "begin", "intervals"},
		{"r1", "c1", 2, "2026-01-01", "2026-01-01-2026-01-02"},
		{"r1", "c2", 5, "2026-01-01", "2026-01-01-2026-01-02"},
		{"r2", "c3", 1, "2026-01-01", "2026-01-01-2026-01-02"},
		{"r2", "c3", 1, "2026-01-01", "2026-01-01-2026-01-02"},
	}
	for r, row := range rows {
		for c, value := range row {
			cell, err := excelize.CoordinatesToCellName(c+1, r+1)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.SetCellValue(sheet, cell, value); err != nil {
				t.Fatal(err)
			}
		}
	}

	buf, err := f.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestProcessBuildsTwoAndThreeColumnSheets(t *testing.T) {
	cfg := config.Default()
	cfg.SourceSheet = "Данные"
	cfg.Fields = map[string]string{
		"recorder":   "rec",
		"camera":     "cam",
		"periods":    "periods",
		"begin_Time": "begin",
		"intervals":  "intervals",
	}
	cfg.TimeFields = config.TimeFields{Begin: "begin_Time", Intervals: "intervals"}

	table := rules.Table{Rules: []rules.Rule{
		{
			Sheet:   "Counts",
			Columns: []string{"recorder", "camera"},
			Condition: rules.Condition{
				Type:       rules.ObjectCount,
				GroupField: "recorder",
				CountField: "camera",
			},
			Display: &rules.Display{Label: "Камеры по рекордерам", Better: "higher"},
		},
		{
			Sheet:   "OverPeriods",
			Columns: []string{"recorder", "camera", "periods"},
			Condition: rules.Condition{
				Type: rules.ValueGT, Field: "periods", Value: 1,
			},
		},
		{
			Sheet:   "Empty",
			Columns: []string{"recorder", "camera"},
			Condition: rules.Condition{
				Type: rules.ValueEquals, Field: "recorder", Value: "nobody",
			},
		},
	}}

	file, err := excelize.OpenReader(bytes.NewReader(buildTestWorkbook(t)))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	result, err := Process(file, cfg, "test", table, messages.Default())
	if err != nil {
		t.Fatal(err)
	}

	if len(result.Sheets) != 2 {
		t.Fatalf("ожидалось 2 листа, получено %d: %+v", len(result.Sheets), result.Sheets)
	}

	counts := result.Sheets[0]
	if counts.Name != "Counts" || len(counts.Columns) != 2 {
		t.Fatalf("некорректная сводка: %+v", counts)
	}
	if len(counts.Rows) != 2 || counts.Rows[0][0] != "r1" || counts.Rows[0][1] != "2" || counts.Rows[1][0] != "r2" || counts.Rows[1][1] != "1" {
		t.Fatalf("некорректные строки сводки: %+v", counts.Rows)
	}

	selection := result.Sheets[1]
	if selection.Name != "OverPeriods" || len(selection.Columns) != 3 {
		t.Fatalf("некорректная трёхколоночная таблица: %+v", selection)
	}
	if len(selection.Rows) != 2 {
		t.Fatalf("ожидалось 2 отобранные строки, получено %d", len(selection.Rows))
	}
	if selection.Rows[0][0] != "r1" || selection.Rows[0][2] != "2" {
		t.Fatalf("некорректная строка: %+v", selection.Rows[0])
	}
}

func buildWorkbook(t *testing.T, headers []string, rows [][]string) []byte {
	t.Helper()

	f := excelize.NewFile()
	defer f.Close()
	sheet := "Данные"
	if err := f.SetSheetName("Sheet1", sheet); err != nil {
		t.Fatal(err)
	}
	writeRow := func(r int, row []string) {
		for c, value := range row {
			cell, err := excelize.CoordinatesToCellName(c+1, r+1)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.SetCellValue(sheet, cell, value); err != nil {
				t.Fatal(err)
			}
		}
	}
	writeRow(0, headers)
	for i, row := range rows {
		writeRow(i+1, row)
	}
	buf, err := f.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestProcessDerivedFirstAndLastIntervalDates(t *testing.T) {
	cfg := config.Default()
	cfg.SourceSheet = "Данные"
	cfg.Fields = map[string]string{
		"recorder":   "rec",
		"camera":     "cam",
		"begin_Time": "begin",
		"intervals":  "intervals",
	}
	cfg.TimeFields = config.TimeFields{Begin: "begin_Time", Intervals: "intervals"}

	rulesFile := rules.Rules{Tables: map[string]rules.Table{
		"cameras": {Rules: []rules.Rule{{
			Sheet:   "PeriodDates",
			Columns: []string{"camera", "first_interval_date", "last_interval_date"},
			Condition: rules.Condition{
				Logic: "all",
				Conditions: []rules.Condition{
					{Type: rules.ValueNotEquals, Field: "first_interval_date", Value: ""},
				},
			},
			Display: &rules.Display{Label: "Даты периодов"},
		}}},
	}}
	table, err := rulesFile.Select(cfg, "cameras")
	if err != nil {
		t.Fatal(err)
	}

	data := buildWorkbook(t,
		[]string{"rec", "cam", "begin", "intervals"},
		[][]string{
			{
				"r1", "c1", "2026-01-02 00:00:00",
				"2026-01-01 10:00:00-2026-01-01 12:00:00, 2026-01-03 08:00:00-2026-01-03 09:00:00",
			},
			{
				"r2", "c2", "2026-01-01 00:00:00",
				"2025-12-31 20:00:00-2026-01-01 03:00:00, 2026-01-05 10:00:00-2026-01-05 12:00:00",
			},
			{"r3", "c3", "2026-01-02 00:00:00", ""},
		},
	)

	file, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	result, err := Process(file, cfg, "cameras", table, messages.Default())
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Sheets) != 1 {
		t.Fatalf("ожидался 1 лист, получено %d", len(result.Sheets))
	}
	sheet := result.Sheets[0]
	if len(sheet.Columns) != 3 || sheet.Columns[1] != "Первая дата периода" || sheet.Columns[2] != "Последняя дата периода" {
		t.Fatalf("некорректные заголовки: %+v", sheet.Columns)
	}
	if len(sheet.Rows) != 2 {
		t.Fatalf("ожидалось 2 строки, получено %+v", sheet.Rows)
	}
	if sheet.Rows[0][0] != "c1" || sheet.Rows[0][1] != "2026-01-01 10:00:00" || sheet.Rows[0][2] != "2026-01-03 09:00:00" {
		t.Fatalf("некорректные даты c1: %+v", sheet.Rows[0])
	}
	// Интервал c2 начинается до общего периода и обрезается по его началу.
	if sheet.Rows[1][0] != "c2" || sheet.Rows[1][1] != "2026-01-01 00:00:00" || sheet.Rows[1][2] != "2026-01-05 12:00:00" {
		t.Fatalf("некорректные даты c2: %+v", sheet.Rows[1])
	}
}

func TestConfigTableOverride(t *testing.T) {
	cfg := config.Default()
	cfg.Fields = map[string]string{"recorder": "IP"}
	cfg.Tables = map[string]config.TableConfig{
		"other": {Fields: map[string]string{"recorder": "videoServer"}},
	}

	merged := cfg.ForTable("other")
	if merged.Fields["recorder"] != "videoServer" {
		t.Fatalf("переопределение не применено: %+v", merged.Fields)
	}
	if cfg.Fields["recorder"] != "IP" {
		t.Fatalf("исходная конфигурация изменена: %+v", cfg.Fields)
	}
}
