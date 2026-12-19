package store

import (
	"errors"
	"path/filepath"
	"testing"

	"xlsx-analyzer/internal/rules"
)

func TestSaveImportAndBuildTable2D(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	sheet := SheetInput{
		SheetName: "Failed",
		Columns:   []string{"recorder", "camera"},
		Rows:      [][]string{{"r1", "2"}, {"r2", "5"}},
		Display:   &rules.Display{Label: "Неисправные", Better: "lower"},
	}
	if _, err := st.SaveImport("archives", "2026-01-01", "a.xlsx", []SheetInput{sheet}); err != nil {
		t.Fatal(err)
	}

	sheet.Rows = [][]string{{"r1", "3"}, {"r1", "4"}}
	if _, err := st.SaveImport("archives", "2026-01-02", "b.xlsx", []SheetInput{sheet}); err != nil {
		t.Fatal(err)
	}

	datasets, err := st.ListDatasets()
	if err != nil {
		t.Fatal(err)
	}
	if len(datasets) != 1 || datasets[0].Dimension != 2 || datasets[0].DatesCount != 2 {
		t.Fatalf("некорректный список наборов: %+v", datasets)
	}
	id := datasets[0].ID

	table, err := st.Table2D(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(table.Dates) != 2 || len(table.Objects) != 2 || table.Objects[0] != "r1" || table.Objects[1] != "r2" {
		t.Fatalf("некорректная таблица: %+v", table)
	}
	assertNumber(t, table.Values[0][0], 2)
	assertNumber(t, table.Values[1][0], 5)
	// За 2026-01-02 значения r1 суммируются во время просмотра: 3 + 4 = 7.
	assertNumber(t, table.Values[0][1], 7)
	if table.Values[1][1] != nil {
		t.Fatalf("у r2 не должно быть значения за 2026-01-02: %+v", table.Values)
	}

	// Повторный импорт той же даты заменяет снимок.
	sheet.Rows = [][]string{{"r1", "10"}}
	if _, err := st.SaveImport("archives", "2026-01-02", "c.xlsx", []SheetInput{sheet}); err != nil {
		t.Fatal(err)
	}
	table, err = st.Table2D(id)
	if err != nil {
		t.Fatal(err)
	}
	assertNumber(t, table.Values[0][1], 10)

	info, err := st.datasetByID(id)
	if err != nil || info.Rule == nil || info.Rule.Label != "Неисправные" {
		t.Fatalf("метаданные правила не сохранены: %+v, %v", info, err)
	}
}

func TestReimportClearsSkippedSheetsForSameDate(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	first := []SheetInput{
		{SheetName: "A", Columns: []string{"k", "v"}, Rows: [][]string{{"x", "1"}}},
		{SheetName: "B", Columns: []string{"k", "v"}, Rows: [][]string{{"y", "2"}}},
	}
	if _, err := st.SaveImport("t", "2026-01-01", "a.xlsx", first); err != nil {
		t.Fatal(err)
	}

	// Повторный импорт за ту же дату: лист B теперь пропущен.
	second := []SheetInput{
		{SheetName: "A", Columns: []string{"k", "v"}, Rows: [][]string{{"x", "5"}}},
	}
	if _, err := st.SaveImport("t", "2026-01-01", "b.xlsx", second); err != nil {
		t.Fatal(err)
	}

	datasets, err := st.ListDatasets()
	if err != nil {
		t.Fatal(err)
	}
	if len(datasets) != 1 || datasets[0].SheetName != "A" {
		t.Fatalf("ожидался только лист A, получено %+v", datasets)
	}
	table, err := st.Table2D(datasets[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	assertNumber(t, table.Values[0][0], 5)
}

func assertNumber(t *testing.T, value any, want float64) {
	t.Helper()
	number, ok := value.(float64)
	if !ok || number != want {
		t.Fatalf("ожидалось число %v, получено %#v", want, value)
	}
}

func TestTextValuesAndDeleteBefore(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	sheet := SheetInput{
		SheetName: "FirstDates",
		Columns:   []string{"camera", "first_interval_date"},
		Rows:      [][]string{{"cam1", "2026-01-01 10:00:00"}, {"cam2", "2026-01-01 11:00:00"}},
	}
	for _, date := range []string{"2026-01-01", "2026-01-02", "2026-01-03"} {
		sheet.Rows[0][1] = date + " 10:00:00"
		if _, err := st.SaveImport("cameras", date, "f.xlsx", []SheetInput{sheet}); err != nil {
			t.Fatal(err)
		}
	}

	stats, err := st.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if stats.EarliestDate != "2026-01-01" || stats.LatestDate != "2026-01-03" || stats.Batches != 3 || stats.Rows != 6 {
		t.Fatalf("некорректная статистика: %+v", stats)
	}

	datasets, err := st.ListDatasets()
	if err != nil {
		t.Fatal(err)
	}
	table, err := st.Table2D(datasets[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(table.Dates) != 3 {
		t.Fatalf("некорректные даты: %+v", table.Dates)
	}
	if got, ok := table.Values[0][0].(string); !ok || got != "2026-01-01 10:00:00" {
		t.Fatalf("текстовое значение не сохранено: %#v", table.Values[0][0])
	}

	result, err := st.DeleteBefore("2026-01-03")
	if err != nil {
		t.Fatal(err)
	}
	if result.DeletedBatches != 2 || result.DeletedRows != 4 || result.Stats.EarliestDate != "2026-01-03" || result.Stats.Batches != 1 {
		t.Fatalf("некорректный результат очистки: %+v", result)
	}

	table, err = st.Table2D(datasets[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(table.Dates) != 1 || table.Dates[0] != "2026-01-03" {
		t.Fatalf("после очистки остались старые даты: %+v", table.Dates)
	}
}

func TestTable3DNotSupported(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if _, err := st.SaveImport("archives", "2026-01-01", "a.xlsx", []SheetInput{{
		SheetName: "Archives",
		Columns:   []string{"recorder", "camera", "archiveLength"},
		Rows:      [][]string{{"r1", "c1", "10"}},
	}}); err != nil {
		t.Fatal(err)
	}

	datasets, err := st.ListDatasets()
	if err != nil {
		t.Fatal(err)
	}
	if datasets[0].Dimension != 3 {
		t.Fatalf("ожидалась размерность 3: %+v", datasets[0])
	}

	_, err = st.Table2D(datasets[0].ID)
	if !errors.Is(err, ErrUnsupportedDimension) {
		t.Fatalf("ожидалась ErrUnsupportedDimension, получено %v", err)
	}
}
