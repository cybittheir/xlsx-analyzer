package importer

import (
	"path/filepath"
	"testing"

	"github.com/xuri/excelize/v2"

	"xlsx-analyzer/internal/config"
	"xlsx-analyzer/internal/rules"
	"xlsx-analyzer/internal/store"
)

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

func TestImportSavesThreeDimensionalBase(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	cfg := config.Default()
	cfg.SourceSheet = "Данные"
	cfg.Fields = map[string]string{"recorder": "rec", "camera": "cam", "periods": "periods"}

	rulesFile := rules.Rules{
		Tables: map[string]rules.Table{
			"cameras": {Rules: []rules.Rule{{
				Sheet:     "Камеры",
				Dimension: 3,
				Columns:   []string{"recorder", "camera", "periods"},
				Condition: rules.Condition{Type: rules.Always},
				Display:   &rules.Display{Label: "Камеры — база 3D", Better: "none"},
			}}},
		},
		Analytics: map[string]rules.AnalyticsTable{
			"archives": {
				SourceTable: "cameras",
				Rules: []rules.Rule{{
					Sheet:   "Counts",
					Columns: []string{"recorder", "camera"},
					Condition: rules.Condition{
						Type:       rules.ObjectCount,
						GroupField: "recorder",
						CountField: "camera",
					},
				}},
			},
		},
	}

	imp := New(st, cfg, rulesFile, nil, "")
	data := buildWorkbook(t,
		[]string{"rec", "cam", "periods"},
		[][]string{
			{"r1", "c1", "2"},
			{"r1", "c2", "5"},
		},
	)
	summary, err := imp.Import("detail.xlsx", data, "cameras", "2026-01-01")
	if err != nil {
		t.Fatal(err)
	}
	if summary.Rows != 2 || len(summary.Sheets) != 1 || summary.Sheets[0] != "Камеры" {
		t.Fatalf("некорректная сводка импорта: %+v", summary)
	}

	datasets, err := st.ListDatasets()
	if err != nil {
		t.Fatal(err)
	}
	if len(datasets) != 1 || datasets[0].Dimension != 3 || datasets[0].SheetName != "Камеры" || datasets[0].TableID != "cameras" {
		t.Fatalf("3D-база сохранена некорректно: %+v", datasets)
	}

	loaded, err := st.LoadDataset(datasets[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Snapshots) != 1 || loaded.Snapshots[0].Date != "2026-01-01" || len(loaded.Snapshots[0].Rows) != 2 {
		t.Fatalf("некорректно загруженная 3D-база: %+v", loaded)
	}
	row := loaded.Snapshots[0].Rows[1]
	if len(row) != 3 || row[0] != "r1" || row[1] != "c2" || row[2] != "5" {
		t.Fatalf("некорректная сохранённая строка: %+v", row)
	}
}
