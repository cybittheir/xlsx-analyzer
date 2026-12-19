// Package analytics строит 2D-таблицы «объекты × даты» из сохранённой
// 3D-базы по правилам компоновки (секция analytics в rules.json).
// Агрегация и отбор выполняются в момент просмотра, в БД хранятся только
// строки первичной обработки.
package analytics

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"xlsx-analyzer/internal/config"
	"xlsx-analyzer/internal/processor"
	"xlsx-analyzer/internal/rules"
	"xlsx-analyzer/internal/store"
	"xlsx-analyzer/internal/xlsx"
)

// MaxViewDays — максимальное число дат в одном окне просмотра аналитики.
const MaxViewDays = 7

var (
	// ErrSheetNotFound — запрошенного листа нет в наборе правил аналитики.
	ErrSheetNotFound = errors.New("таблица правил аналитики не найдена")
	// ErrInvalidFrom — некорректная дата начала обзора.
	ErrInvalidFrom = errors.New("некорректная дата начала обзора")
)

// RuleSetInfo — описание набора правил аналитики для интерфейса и API.
type RuleSetInfo struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	SourceTable string `json:"source_table"`
	Rules       int    `json:"rules"`
}

// Table — скомпонованная 2D-таблица «объекты × даты».
type Table struct {
	SourceDatasetID int64
	RuleSet         string
	Sheet           string
	Title           string
	Columns         []string
	Rule            *rules.Display
	Dates           []string
	Objects         []string
	Values          [][]any
}

// List возвращает наборы правил аналитики в стабильном порядке.
func List(r rules.Rules) []RuleSetInfo {
	ids := make([]string, 0, len(r.Analytics))
	for id := range r.Analytics {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	result := make([]RuleSetInfo, 0, len(ids))
	for _, id := range ids {
		table := r.Analytics[id]
		title := strings.TrimSpace(table.Title)
		if title == "" {
			title = id
		}
		result = append(result, RuleSetInfo{
			ID:          id,
			Title:       title,
			Description: table.Description,
			SourceTable: table.SourceTable,
			Rules:       len(table.Rules),
		})
	}
	return result
}

// SheetMeta — описание скомпонованной таблицы без чтения строк из БД.
type SheetMeta struct {
	SourceDatasetID int64
	Sheet           string
	Title           string
	Columns         []string
	Rule            *rules.Display
	DatesCount      int
}

// Describe возвращает описания всех 2D-таблиц набора правил аналитики для
// подходящих наборов данных. Строки не читаются: список формируется сразу,
// а содержимое таблицы компонуется при просмотре.
func Describe(ruleSet rules.AnalyticsTable, source rules.Table, datasets []store.DatasetInfo) []SheetMeta {
	result := make([]SheetMeta, 0)
	for _, ds := range datasets {
		if ds.TableID != ruleSet.SourceTable {
			continue
		}
		titles := sourceFieldTitles(source, ds)
		for _, rule := range ruleSet.Rules {
			sheet := strings.TrimSpace(rule.Sheet)
			title := sheet
			if rule.Display != nil && strings.TrimSpace(rule.Display.Label) != "" {
				title = strings.TrimSpace(rule.Display.Label)
			}
			result = append(result, SheetMeta{
				SourceDatasetID: ds.ID,
				Sheet:           sheet,
				Title:           title,
				Columns:         columnTitles(rule, titles),
				Rule:            rule.Display,
				DatesCount:      ds.DatesCount,
			})
		}
	}
	return result
}

func sourceFieldTitles(source rules.Table, dataset store.DatasetInfo) map[string]string {
	titles := make(map[string]string)
	for _, rule := range source.Rules {
		if len(rule.Columns) != len(dataset.Columns) {
			continue
		}
		for i, field := range rule.Columns {
			title := strings.TrimSpace(dataset.Columns[i])
			if title != "" {
				titles[field] = title
			}
		}
		break
	}
	return titles
}

func columnTitles(rule rules.Rule, titles map[string]string) []string {
	fields := rule.Columns
	if aggregation, ok := rules.Aggregation(rule.Condition); ok {
		fields = []string{aggregation.GroupField, aggregation.CountField}
	}
	result := make([]string, len(fields))
	for i, field := range fields {
		field = strings.TrimSpace(field)
		switch {
		case xlsx.IsDerivedField(field):
			result[i] = xlsx.DerivedTitle(field)
		case titles[field] != "":
			result[i] = titles[field]
		default:
			result[i] = field
		}
	}
	return result
}

// Compose применяет правила аналитики ко всем сохранённым наборам исходной
// таблицы (например, 3D-базе «cameras»). cfg должен быть разрешён для source_table.
func Compose(
	st *store.Store,
	cfg config.Config,
	ruleSetID string,
	ruleSet rules.AnalyticsTable,
) ([]Table, error) {
	datasets, err := st.ListDatasets()
	if err != nil {
		return nil, err
	}

	result := make([]Table, 0)
	for _, ds := range datasets {
		if ds.TableID != ruleSet.SourceTable {
			continue
		}
		data, err := st.LoadDataset(ds.ID)
		if err != nil {
			return nil, err
		}
		tables, err := composeLoaded(cfg, ruleSetID, data, rules.Table{Rules: ruleSet.Rules})
		if err != nil {
			return nil, err
		}
		result = append(result, tables...)
	}
	return result, nil
}

// ComposeDataset применяет правила аналитики к одному сохранённому набору данных.
func ComposeDataset(
	st *store.Store,
	cfg config.Config,
	ruleSetID string,
	ruleSet rules.AnalyticsTable,
	datasetID int64,
) ([]Table, error) {
	data, err := st.LoadDataset(datasetID)
	if err != nil {
		return nil, err
	}
	if data.Dataset.TableID != ruleSet.SourceTable {
		return nil, fmt.Errorf(
			"набор данных %d относится к таблице %q, а правила аналитики %q применяются к таблице %q",
			datasetID, data.Dataset.TableID, ruleSetID, ruleSet.SourceTable,
		)
	}
	return composeLoaded(cfg, ruleSetID, data, rules.Table{Rules: ruleSet.Rules})
}

// SheetView — скомпонованная 2D-таблица для окна просмотра (не более
// MaxViewDays дат) вместе со списком всех доступных дат набора данных.
type SheetView struct {
	Table
	AvailableDates []string
	// PreviousValues — значения объектов за дату перед началом окна
	// (для подсветки изменений в первом столбце); может отсутствовать.
	PreviousValues []any
}

// ComposeSheet компонует один лист набора правил аналитики для одного набора
// данных и окна дат (не более MaxViewDays). from задаёт дату начала обзора
// (ГГГГ-ММ-ДД); пустое значение — последние доступные даты. progress, если
// задан, получает названия этапов обработки.
func ComposeSheet(
	st *store.Store,
	cfg config.Config,
	ruleSetID string,
	ruleSet rules.AnalyticsTable,
	source rules.Table,
	datasetID int64,
	sheetName string,
	from string,
	maxDays int,
	progress func(string),
) (SheetView, error) {
	report := func(stage string) {
		if progress != nil {
			progress(stage)
		}
	}

	sheetName = strings.TrimSpace(sheetName)
	var rule rules.Rule
	found := false
	for _, candidate := range ruleSet.Rules {
		if strings.TrimSpace(candidate.Sheet) == sheetName {
			rule = candidate
			found = true
			break
		}
	}
	if !found {
		return SheetView{}, fmt.Errorf("%w: %q в наборе %q", ErrSheetNotFound, sheetName, ruleSetID)
	}

	report("Загрузка данных из базы")
	info, err := st.Dataset(datasetID)
	if err != nil {
		return SheetView{}, err
	}
	if info.TableID != ruleSet.SourceTable {
		return SheetView{}, fmt.Errorf(
			"набор данных %d относится к таблице %q, а правила аналитики %q применяются к таблице %q",
			datasetID, info.TableID, ruleSetID, ruleSet.SourceTable,
		)
	}

	allDates, err := st.DatasetDates(datasetID)
	if err != nil {
		return SheetView{}, err
	}
	window, _, previousDate, err := SelectWindow(allDates, from, maxDays)
	if err != nil {
		return SheetView{}, err
	}

	computeDates := make([]string, 0, len(window)+1)
	if previousDate != "" {
		computeDates = append(computeDates, previousDate)
	}
	computeDates = append(computeDates, window...)

	data, err := st.LoadDatasetWindow(datasetID, computeDates)
	if err != nil {
		return SheetView{}, err
	}

	report("Применение правил аналитики")
	rowsByDate := make(map[string][][]string)
	singleTable := rules.Table{Rules: []rules.Rule{rule}}
	for _, snapshot := range data.Snapshots {
		xrows := make([]xlsx.Row, len(snapshot.Rows))
		for i, row := range snapshot.Rows {
			xrows[i] = xlsx.Row{Index: i + 2, Data: row}
		}
		sheets, _, err := processor.Compose(cfg, data.Dataset.Columns, xrows, singleTable)
		if err != nil {
			return SheetView{}, fmt.Errorf("дата %s: %w", snapshot.Date, err)
		}
		for _, sheet := range sheets {
			rowsByDate[snapshot.Date] = append(rowsByDate[snapshot.Date], sheet.Rows...)
		}
	}

	report("Построение таблицы")
	objects, values := buildMatrix(computeDates, rowsByDate)

	var previousValues []any
	if previousDate != "" && len(computeDates) == len(window)+1 {
		previousValues = make([]any, len(objects))
		for i := range objects {
			if len(values[i]) > 0 {
				previousValues[i] = values[i][0]
				values[i] = values[i][1:]
			}
		}
	}

	title := sheetName
	if rule.Display != nil && strings.TrimSpace(rule.Display.Label) != "" {
		title = strings.TrimSpace(rule.Display.Label)
	}
	titles := sourceFieldTitles(source, info)

	return SheetView{
		Table: Table{
			SourceDatasetID: datasetID,
			RuleSet:         ruleSetID,
			Sheet:           sheetName,
			Title:           title,
			Columns:         columnTitles(rule, titles),
			Rule:            rule.Display,
			Dates:           window,
			Objects:         objects,
			Values:          values,
		},
		AvailableDates: allDates,
		PreviousValues: previousValues,
	}, nil
}

// SelectWindow выбирает окно просмотра аналитики: не более maxDays дат
// (по умолчанию и максимум — MaxViewDays). from задаёт дату начала обзора
// (ГГГГ-ММ-ДД); пустое значение — последние доступные даты. Если from позже
// последней даты, окно начинается с последней даты. Возвращает даты окна,
// индекс первой даты в dates и дату перед окном (пустую, если её нет).
func SelectWindow(dates []string, from string, maxDays int) (window []string, start int, previous string, err error) {
	if maxDays <= 0 || maxDays > MaxViewDays {
		maxDays = MaxViewDays
	}
	if len(dates) == 0 {
		return []string{}, 0, "", nil
	}
	if strings.TrimSpace(from) == "" {
		start = len(dates) - maxDays
		if start < 0 {
			start = 0
		}
	} else {
		from = strings.TrimSpace(from)
		if _, parseErr := time.Parse("2006-01-02", from); parseErr != nil {
			return nil, 0, "", fmt.Errorf("%w: %q (ожидается ГГГГ-ММ-ДД)", ErrInvalidFrom, from)
		}
		start = sort.SearchStrings(dates, from)
		if start >= len(dates) {
			start = len(dates) - 1
		}
	}
	end := start + maxDays
	if end > len(dates) {
		end = len(dates)
	}
	window = append([]string(nil), dates[start:end]...)
	if start > 0 {
		previous = dates[start-1]
	}
	return window, start, previous, nil
}

type sheetAccumulator struct {
	name       string
	title      string
	columns    []string
	display    *rules.Display
	rowsByDate map[string][][]string
}

func composeLoaded(
	cfg config.Config,
	ruleSetID string,
	data store.DatasetData,
	table rules.Table,
) ([]Table, error) {
	dates := make([]string, 0, len(data.Snapshots))
	order := make([]string, 0)
	accumulators := make(map[string]*sheetAccumulator)

	// Таблица создаётся для каждого правила, даже если за все даты не
	// отобрано ни одной строки: пустой лист должен остаться в списке
	// наборов данных, чтобы было видно, что правило не нашло нарушений.
	for _, rule := range table.Rules {
		name := strings.TrimSpace(rule.Sheet)
		if _, ok := accumulators[name]; ok {
			continue
		}
		title := name
		if rule.Display != nil && strings.TrimSpace(rule.Display.Label) != "" {
			title = strings.TrimSpace(rule.Display.Label)
		}
		accumulators[name] = &sheetAccumulator{
			name:       name,
			title:      title,
			columns:    append([]string(nil), rule.Columns...),
			display:    rule.Display,
			rowsByDate: make(map[string][][]string),
		}
		order = append(order, name)
	}

	for _, snapshot := range data.Snapshots {
		dates = append(dates, snapshot.Date)

		xrows := make([]xlsx.Row, len(snapshot.Rows))
		for i, row := range snapshot.Rows {
			xrows[i] = xlsx.Row{Index: i + 2, Data: row}
		}

		sheets, _, err := processor.Compose(cfg, data.Dataset.Columns, xrows, table)
		if err != nil {
			return nil, fmt.Errorf("дата %s: %w", snapshot.Date, err)
		}

		for _, sheet := range sheets {
			acc, ok := accumulators[sheet.Name]
			if !ok {
				acc = &sheetAccumulator{
					name:       sheet.Name,
					title:      sheet.Name,
					columns:    append([]string(nil), sheet.Columns...),
					display:    sheet.Display,
					rowsByDate: make(map[string][][]string),
				}
				accumulators[sheet.Name] = acc
				order = append(order, sheet.Name)
			}
			if len(acc.columns) == 0 {
				acc.columns = sheet.Columns
			}
			if sheet.Display != nil {
				acc.display = sheet.Display
			}
			acc.rowsByDate[snapshot.Date] = append(acc.rowsByDate[snapshot.Date], sheet.Rows...)
		}
	}

	result := make([]Table, 0, len(order))
	for _, name := range order {
		acc := accumulators[name]
		objects, values := buildMatrix(dates, acc.rowsByDate)
		result = append(result, Table{
			SourceDatasetID: data.Dataset.ID,
			RuleSet:         ruleSetID,
			Sheet:           name,
			Title:           acc.title,
			Columns:         acc.columns,
			Rule:            acc.display,
			Dates:           dates,
			Objects:         objects,
			Values:          values,
		})
	}
	return result, nil
}

type cellKey struct {
	date   string
	object string
}

type cellValue struct {
	number    float64
	hasNumber bool
	text      string
}

func buildMatrix(dates []string, rowsByDate map[string][][]string) ([]string, [][]any) {
	values := make(map[cellKey]cellValue)
	objectSet := make(map[string]struct{})

	for date, rows := range rowsByDate {
		for _, row := range rows {
			if len(row) < 2 {
				continue
			}
			object := strings.TrimSpace(row[0])
			if object == "" {
				continue
			}
			key := cellKey{date: date, object: object}
			current := values[key]
			if number, ok := xlsx.ToFloat(row[1]); ok {
				current.number += number
				current.hasNumber = true
			} else if text := strings.TrimSpace(row[1]); text != "" && current.text == "" {
				current.text = text
			}
			values[key] = current
			objectSet[object] = struct{}{}
		}
	}

	objects := make([]string, 0, len(objectSet))
	for object := range objectSet {
		objects = append(objects, object)
	}
	sort.Strings(objects)

	matrix := make([][]any, len(objects))
	for objectIndex, object := range objects {
		matrix[objectIndex] = make([]any, len(dates))
		for dateIndex, date := range dates {
			value, ok := values[cellKey{date: date, object: object}]
			if !ok {
				continue
			}
			switch {
			case value.hasNumber:
				matrix[objectIndex][dateIndex] = value.number
			case value.text != "":
				matrix[objectIndex][dateIndex] = value.text
			}
		}
	}
	return objects, matrix
}
