package analytics

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/xuri/excelize/v2"

	"xlsx-analyzer/internal/config"
	"xlsx-analyzer/internal/messages"
	"xlsx-analyzer/internal/processor"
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

func testConfig() config.Config {
	cfg := config.Default()
	cfg.SourceSheet = "Данные"
	cfg.Fields = map[string]string{
		"recorder":      "rec",
		"camera":        "cam",
		"archiveLength": "alen",
		"operator":      "op",
		"condition":     "cond",
		"begin_Time":    "begin",
		"intervals":     "intervals",
		"periods":       "periods",
		"duration":      "duration",
		"available":     "available",
	}
	cfg.TimeFields = config.TimeFields{Begin: "begin_Time", Intervals: "intervals"}
	return cfg
}

func importBaseColumns() []string {
	return []string{
		"recorder", "camera", "archiveLength", "operator", "condition",
		"begin_Time", "intervals", "periods", "duration", "available",
	}
}

func testRules() (rules.Rules, rules.AnalyticsTable) {
	importTable := rules.Table{Rules: []rules.Rule{{
		Sheet:     "Камеры",
		Dimension: 3,
		Columns:   importBaseColumns(),
		Condition: rules.Condition{Type: rules.Always},
		Display:   &rules.Display{Label: "Камеры — база 3D", Better: "none"},
	}}}

	analyticsTable := rules.AnalyticsTable{
		Title:       "Архивы камер",
		SourceTable: "cameras",
		Rules: []rules.Rule{
			{
				Sheet:   "Counts",
				Columns: []string{"recorder", "camera"},
				Condition: rules.Condition{
					Type:       rules.ObjectCount,
					GroupField: "recorder",
					CountField: "camera",
				},
				Display: &rules.Display{Label: "Все регистраторы", Better: "none"},
			},
			{
				Sheet:   "NoLastDay",
				Columns: []string{"recorder", "camera", "intervals", "periods", "begin_Time"},
				Condition: rules.Condition{
					Logic: "all",
					Conditions: []rules.Condition{
						{Type: rules.ValueContains, Field: "recorder", Value: "10.78.0."},
						{Type: rules.NoIntervalLastDay},
						{Type: rules.ObjectCount, GroupField: "recorder", CountField: "camera"},
					},
				},
				Display: &rules.Display{Label: "Без последнего дня", Better: "lower"},
			},
			{
				Sheet:   "FirstDate",
				Columns: []string{"camera", "first_interval_date"},
				Condition: rules.Condition{
					Logic: "all",
					Conditions: []rules.Condition{
						{Type: rules.ValueContains, Field: "recorder", Value: "10.78.0."},
						{Type: rules.ValueNotEquals, Field: "first_interval_date", Value: ""},
					},
				},
				Display: &rules.Display{Label: "Первая дата периода", Better: "none"},
			},
			{
				Sheet:   "FirstDay",
				Columns: []string{"camera", "first_interval_day"},
				Condition: rules.Condition{
					Logic: "all",
					Conditions: []rules.Condition{
						{Type: rules.ValueContains, Field: "recorder", Value: "10.78.0."},
						{Type: rules.ValueGT, Field: "first_interval_day", Value: 0},
					},
				},
				Display: &rules.Display{Label: "Первая дата периода, дней от начала выборки", Better: "none"},
			},
			{
				Sheet:   "LastDay",
				Columns: []string{"camera", "last_interval_day"},
				Condition: rules.Condition{
					Logic: "all",
					Conditions: []rules.Condition{
						{Type: rules.ValueContains, Field: "recorder", Value: "10.78.0."},
						{Type: rules.ValueGT, Field: "last_interval_day", Value: 0},
					},
				},
				Display: &rules.Display{Label: "Последняя дата периода, дней до конца выборки", Better: "none"},
			},
			{
				Sheet:   "EmptyRule",
				Columns: []string{"recorder", "camera"},
				Condition: rules.Condition{
					Type: rules.ValueContains, Field: "recorder", Value: "нет-такого-рекордера",
				},
				Display: &rules.Display{Label: "Пустая таблица", Better: "none"},
			},
		},
	}

	file := rules.Rules{
		Tables:    map[string]rules.Table{"cameras": importTable},
		Analytics: map[string]rules.AnalyticsTable{"archives": analyticsTable},
	}
	return file, analyticsTable
}

func saveSnapshot(t *testing.T, st *store.Store, cfg config.Config, date string, rows [][]string) {
	t.Helper()

	file, analyticsTable := testRules()
	_ = analyticsTable
	table, err := file.Select(cfg, "cameras")
	if err != nil {
		t.Fatal(err)
	}

	headers := []string{"rec", "cam", "alen", "op", "cond", "begin", "intervals", "periods", "duration", "available"}
	data := buildWorkbook(t, headers, rows)
	book, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()

	result, err := processor.Process(book, cfg, "cameras", table, messages.Default())
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Sheets) != 1 {
		t.Fatalf("ожидался 1 лист 3D-базы, получено %+v", result.Sheets)
	}
	sheet := result.Sheets[0]
	if sheet.Dimension != 3 {
		t.Fatalf("ожидалась размерность 3, получено %d", sheet.Dimension)
	}
	inputs := []store.SheetInput{{
		SheetName: sheet.Name,
		Columns:   sheet.Columns,
		Rows:      sheet.Rows,
		Display:   sheet.Display,
		Dimension: sheet.Dimension,
	}}
	if _, err := st.SaveImport("cameras", date, "detail.xlsx", inputs); err != nil {
		t.Fatal(err)
	}
}

func findTable(t *testing.T, tables []Table, sheet string) Table {
	t.Helper()
	for _, table := range tables {
		if table.Sheet == sheet {
			return table
		}
	}
	t.Fatalf("таблица %q не сформирована, получены: %+v", sheet, tables)
	return Table{}
}

func assertCellNumber(t *testing.T, value any, want float64) {
	t.Helper()
	number, ok := value.(float64)
	if !ok || number != want {
		t.Fatalf("ожидалось число %v, получено %#v", want, value)
	}
}

func TestComposeArchiveTablesFromCube(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	cfg := testConfig()

	saveSnapshot(t, st, cfg, "2026-01-01", [][]string{
		{"10.78.0.1", "c1", "24", "on", "ok", "2026-01-01 00:00:00", "2026-01-01 10:00:00-2026-01-01 12:00:00", "1", "1440", "99"},
		{"10.78.0.1", "c2", "24", "on", "ok", "2026-01-01 00:00:00", "2026-01-02 10:00:00-2026-01-02 12:00:00", "2", "1400", "95"},
		{"10.200.0.1", "c3", "24", "on", "ok", "2026-01-01 00:00:00", "2026-01-01 10:00:00-2026-01-01 12:00:00", "1", "1440", "99"},
	})
	saveSnapshot(t, st, cfg, "2026-01-02", [][]string{
		{"10.78.0.1", "c1", "24", "on", "ok", "2026-01-02 00:00:00", "2026-01-02 08:00:00-2026-01-02 09:00:00", "1", "1440", "99"},
		{"10.78.0.1", "c4", "24", "on", "ok", "2026-01-02 00:00:00", "2026-01-01 08:00:00-2026-01-01 09:00:00", "1", "1440", "99"},
	})

	datasets, err := st.ListDatasets()
	if err != nil {
		t.Fatal(err)
	}
	if len(datasets) != 1 || datasets[0].Dimension != 3 || datasets[0].DatesCount != 2 {
		t.Fatalf("ожидалась одна 3D-база с двумя датами: %+v", datasets)
	}

	file, analyticsTable := testRules()
	validated, err := file.SelectAnalytics(cfg, "archives")
	if err != nil {
		t.Fatal(err)
	}

	// Список правил аналитики содержит описание наборов.
	list := List(file)
	if len(list) != 1 || list[0].ID != "archives" || list[0].SourceTable != "cameras" || list[0].Rules != 6 {
		t.Fatalf("некорректный список правил аналитики: %+v", list)
	}

	tables, err := Compose(st, cfg, "archives", validated)
	if err != nil {
		t.Fatal(err)
	}
	if len(tables) != 6 {
		t.Fatalf("ожидалось 6 скомпонованных таблиц, получено %d: %+v", len(tables), tables)
	}

	counts := findTable(t, tables, "Counts")
	if len(counts.Dates) != 2 || counts.Dates[0] != "2026-01-01" || counts.Dates[1] != "2026-01-02" {
		t.Fatalf("некорректные даты: %+v", counts.Dates)
	}
	if len(counts.Objects) != 2 || counts.Objects[0] != "10.200.0.1" || counts.Objects[1] != "10.78.0.1" {
		t.Fatalf("некорректные объекты: %+v", counts.Objects)
	}
	// 10.78.0.1: 2 камеры в первый день и 2 во второй; 10.200.0.1 есть только в первый.
	assertCellNumber(t, counts.Values[0][0], 1)
	if counts.Values[0][1] != nil {
		t.Fatalf("у 10.200.0.1 не должно быть значения за 2026-01-02: %#v", counts.Values[0][1])
	}
	assertCellNumber(t, counts.Values[1][0], 2)
	assertCellNumber(t, counts.Values[1][1], 2)
	if counts.Rule == nil || counts.Rule.Label != "Все регистраторы" || counts.Rule.Better != "none" {
		t.Fatalf("метаданные display не переданы: %+v", counts.Rule)
	}

	noLast := findTable(t, tables, "NoLastDay")
	if len(noLast.Objects) != 1 || noLast.Objects[0] != "10.78.0.1" {
		t.Fatalf("некорректные объекты NoLastDay: %+v", noLast.Objects)
	}
	// В первый день c1 не имеет интервала в последний день периода (2026-01-02),
	// c2 имеет; во второй день наоборот — c4 не имеет, c1 имеет.
	assertCellNumber(t, noLast.Values[0][0], 1)
	assertCellNumber(t, noLast.Values[0][1], 1)

	firstDate := findTable(t, tables, "FirstDate")
	if len(firstDate.Objects) != 2 || firstDate.Objects[0] != "c1" || firstDate.Objects[1] != "c2" {
		t.Fatalf("некорректные объекты FirstDate: %+v", firstDate.Objects)
	}
	if got, ok := firstDate.Values[0][0].(string); !ok || got != "2026-01-01 10:00:00" {
		t.Fatalf("некорректная первая дата c1 за 2026-01-01: %#v", firstDate.Values[0][0])
	}
	if got, ok := firstDate.Values[0][1].(string); !ok || got != "2026-01-02 08:00:00" {
		t.Fatalf("некорректная первая дата c1 за 2026-01-02: %#v", firstDate.Values[0][1])
	}
	if got, ok := firstDate.Values[1][0].(string); !ok || got != "2026-01-02 10:00:00" {
		t.Fatalf("некорректная первая дата c2: %#v", firstDate.Values[1][0])
	}
	if firstDate.Values[1][1] != nil {
		t.Fatalf("у c2 не должно быть значения за 2026-01-02: %#v", firstDate.Values[1][1])
	}

	// Дни от начала выборки: камера c1 в первый день начинается в день начала
	// выборки (0 дней) и исключается; c2 начинается на следующий день (1 день).
	firstDay := findTable(t, tables, "FirstDay")
	if len(firstDay.Objects) != 1 || firstDay.Objects[0] != "c2" {
		t.Fatalf("некорректные объекты FirstDay: %+v", firstDay.Objects)
	}
	if len(firstDay.Dates) != 2 || firstDay.Dates[0] != "2026-01-01" || firstDay.Dates[1] != "2026-01-02" {
		t.Fatalf("некорректные даты FirstDay: %+v", firstDay.Dates)
	}
	assertCellNumber(t, firstDay.Values[0][0], 1)
	if firstDay.Values[0][1] != nil {
		t.Fatalf("у c2 не должно быть значения за 2026-01-02: %#v", firstDay.Values[0][1])
	}
	if firstDay.Title != "Первая дата периода, дней от начала выборки" {
		t.Fatalf("некорректный заголовок FirstDay: %q", firstDay.Title)
	}

	// Дни до конца выборки: за 2026-01-01 период заканчивается 2026-01-02 12:00;
	// последний период c1 закончился на день раньше (1 день), у c2 — в последний
	// день (0 дней) и исключён. За 2026-01-02 подходящих камер нет.
	lastDay := findTable(t, tables, "LastDay")
	if len(lastDay.Objects) != 1 || lastDay.Objects[0] != "c1" {
		t.Fatalf("некорректные объекты LastDay: %+v", lastDay.Objects)
	}
	if len(lastDay.Dates) != 2 || lastDay.Dates[0] != "2026-01-01" || lastDay.Dates[1] != "2026-01-02" {
		t.Fatalf("некорректные даты LastDay: %+v", lastDay.Dates)
	}
	assertCellNumber(t, lastDay.Values[0][0], 1)
	if lastDay.Values[0][1] != nil {
		t.Fatalf("у c1 не должно быть значения за 2026-01-02: %#v", lastDay.Values[0][1])
	}
	if lastDay.Title != "Последняя дата периода, дней до конца выборки" {
		t.Fatalf("некорректный заголовок LastDay: %q", lastDay.Title)
	}

	// Правило без подобранных строк всё равно остаётся в списке таблиц.
	empty := findTable(t, tables, "EmptyRule")
	if empty.Title != "Пустая таблица" {
		t.Fatalf("некорректный заголовок EmptyRule: %q", empty.Title)
	}
	if len(empty.Dates) != 2 || len(empty.Objects) != 0 || len(empty.Values) != 0 {
		t.Fatalf("пустая таблица должна содержать даты и пустые объекты: %+v", empty)
	}
	if len(empty.Columns) != 2 || empty.Columns[0] != "recorder" || empty.Columns[1] != "camera" {
		t.Fatalf("некорректные колонки пустой таблицы: %+v", empty.Columns)
	}

	// Компоновка одного набора данных работает и для чужой таблицы выдаёт ошибку.
	one, err := ComposeDataset(st, cfg, "archives", analyticsTable, datasets[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(one) != 6 {
		t.Fatalf("ComposeDataset вернул %d таблиц", len(one))
	}
}

func TestSelectWindow(t *testing.T) {
	dates := []string{
		"2026-01-01", "2026-01-02", "2026-01-03", "2026-01-04", "2026-01-05",
		"2026-01-06", "2026-01-07", "2026-01-08", "2026-01-09", "2026-01-10",
	}

	window, start, previous, err := SelectWindow(dates, "", 7)
	if err != nil {
		t.Fatal(err)
	}
	if start != 3 || previous != "2026-01-03" || len(window) != 7 || window[0] != "2026-01-04" || window[6] != "2026-01-10" {
		t.Fatalf("окно по умолчанию: start=%d previous=%q window=%v", start, previous, window)
	}

	window, start, previous, err = SelectWindow(dates, "2026-01-02", 7)
	if err != nil {
		t.Fatal(err)
	}
	if start != 1 || previous != "2026-01-01" || len(window) != 7 || window[0] != "2026-01-02" || window[6] != "2026-01-08" {
		t.Fatalf("окно от даты: start=%d previous=%q window=%v", start, previous, window)
	}

	window, start, previous, err = SelectWindow(dates, "2025-12-01", 7)
	if err != nil {
		t.Fatal(err)
	}
	if start != 0 || previous != "" || len(window) != 7 || window[0] != "2026-01-01" {
		t.Fatalf("окно с начала: start=%d previous=%q window=%v", start, previous, window)
	}

	window, start, previous, err = SelectWindow(dates, "2026-02-01", 7)
	if err != nil {
		t.Fatal(err)
	}
	if start != 9 || previous != "2026-01-09" || len(window) != 1 || window[0] != "2026-01-10" {
		t.Fatalf("окно после последней даты: start=%d previous=%q window=%v", start, previous, window)
	}

	window, _, _, err = SelectWindow(dates, "", 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(window) != 3 || window[0] != "2026-01-08" {
		t.Fatalf("окно из 3 дат: %v", window)
	}

	window, _, _, err = SelectWindow(dates, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(window) != MaxViewDays {
		t.Fatalf("окно должно ограничиваться %d датами, получено %v", MaxViewDays, window)
	}

	if _, _, _, err := SelectWindow(dates, "02.01.2026", 7); !errors.Is(err, ErrInvalidFrom) {
		t.Fatalf("ожидалась ErrInvalidFrom, получено %v", err)
	}

	window, start, previous, err = SelectWindow(nil, "", 7)
	if err != nil || len(window) != 0 || start != 0 || previous != "" {
		t.Fatalf("пустой список дат: window=%v start=%d previous=%q err=%v", window, start, previous, err)
	}
}

func TestComposeSheetWindow(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	cfg := testConfig()
	for day := 1; day <= 9; day++ {
		rows := make([][]string, 0, day)
		for c := 1; c <= day; c++ {
			rows = append(rows, []string{
				"10.78.0.1", fmt.Sprintf("c%d", c), "24", "on", "ok",
				fmt.Sprintf("2026-01-%02d 00:00:00", day),
				fmt.Sprintf("2026-01-%02d 08:00:00-2026-01-%02d 09:00:00", day, day),
				"1", "1440", "99",
			})
		}
		saveSnapshot(t, st, cfg, fmt.Sprintf("2026-01-%02d", day), rows)
	}

	datasets, err := st.ListDatasets()
	if err != nil || len(datasets) != 1 {
		t.Fatalf("ожидалась одна 3D-база: %+v, %v", datasets, err)
	}
	datasetID := datasets[0].ID
	file, _ := testRules()
	ruleSet, err := file.SelectAnalytics(cfg, "archives")
	if err != nil {
		t.Fatal(err)
	}
	source := file.Tables["cameras"]

	var stages []string
	view, err := ComposeSheet(st, cfg, "archives", ruleSet, source, datasetID, "Counts", "", 7, func(stage string) {
		stages = append(stages, stage)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(stages) != 3 || stages[0] != "Загрузка данных из базы" || stages[1] != "Применение правил аналитики" || stages[2] != "Построение таблицы" {
		t.Fatalf("некорректные этапы обработки: %v", stages)
	}
	if len(view.AvailableDates) != 9 {
		t.Fatalf("ожидалось 9 доступных дат: %v", view.AvailableDates)
	}
	if len(view.Dates) != 7 || view.Dates[0] != "2026-01-03" || view.Dates[6] != "2026-01-09" {
		t.Fatalf("некорректное окно по умолчанию: %v", view.Dates)
	}
	if len(view.Objects) != 1 || view.Objects[0] != "10.78.0.1" || len(view.Values) != 1 {
		t.Fatalf("некорректные объекты: %+v %+v", view.Objects, view.Values)
	}
	for i, want := range []float64{3, 4, 5, 6, 7, 8, 9} {
		assertCellNumber(t, view.Values[0][i], want)
	}
	if len(view.PreviousValues) != 1 {
		t.Fatalf("ожидалось значение предыдущей даты: %+v", view.PreviousValues)
	}
	assertCellNumber(t, view.PreviousValues[0], 2)

	// Дата начала обзора сдвигает окно; значение перед окном — за 2026-01-01.
	view, err = ComposeSheet(st, cfg, "archives", ruleSet, source, datasetID, "Counts", "2026-01-02", 7, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Dates) != 7 || view.Dates[0] != "2026-01-02" || view.Dates[6] != "2026-01-08" {
		t.Fatalf("некорректное окно от даты: %v", view.Dates)
	}
	assertCellNumber(t, view.Values[0][0], 2)
	assertCellNumber(t, view.PreviousValues[0], 1)

	// Окно с первой даты не имеет предыдущей даты.
	view, err = ComposeSheet(st, cfg, "archives", ruleSet, source, datasetID, "Counts", "2026-01-01", 7, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Dates) != 7 || view.Dates[0] != "2026-01-01" || view.PreviousValues != nil {
		t.Fatalf("некорректное окно с начала: dates=%v previous=%v", view.Dates, view.PreviousValues)
	}

	view, err = ComposeSheet(st, cfg, "archives", ruleSet, source, datasetID, "Counts", "", 3, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Dates) != 3 || view.Dates[0] != "2026-01-07" {
		t.Fatalf("некорректное окно из 3 дат: %v", view.Dates)
	}
	assertCellNumber(t, view.PreviousValues[0], 6)

	if _, err := ComposeSheet(st, cfg, "archives", ruleSet, source, datasetID, "Counts", "02.01.2026", 7, nil); !errors.Is(err, ErrInvalidFrom) {
		t.Fatalf("ожидалась ErrInvalidFrom, получено %v", err)
	}
	if _, err := ComposeSheet(st, cfg, "archives", ruleSet, source, datasetID, "Missing", "", 7, nil); !errors.Is(err, ErrSheetNotFound) {
		t.Fatalf("ожидалась ErrSheetNotFound, получено %v", err)
	}
}

func TestComposeDatasetRejectsForeignTable(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if _, err := st.SaveImport("vservers", "2026-01-01", "v.xlsx", []store.SheetInput{{
		SheetName: "All",
		Columns:   []string{"vServer", "cameras"},
		Rows:      [][]string{{"r1", "2"}},
		Dimension: 2,
	}}); err != nil {
		t.Fatal(err)
	}
	datasets, err := st.ListDatasets()
	if err != nil {
		t.Fatal(err)
	}

	cfg := testConfig()
	file, analyticsTable := testRules()
	_ = file
	if _, err := ComposeDataset(st, cfg, "archives", analyticsTable, datasets[0].ID); err == nil {
		t.Fatal("ожидалась ошибка при применении правил аналитики к набору из другой таблицы")
	}
}
