// Package processor выполняет первичную обработку исходного XLSX по правилам
// выбранной таблицы rules.json. Результат — набор листов (таблиц) с уже
// отобранными строками; агрегация для просмотра выполняется отдельно.
package processor

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"

	"xlsx-analyzer/internal/config"
	"xlsx-analyzer/internal/messages"
	"xlsx-analyzer/internal/rules"
	"xlsx-analyzer/internal/xlsx"
)

// SheetResult — результат применения одного правила (одна результирующая таблица).
type SheetResult struct {
	Name      string
	Columns   []string
	Rows      [][]string
	Display   *rules.Display
	Dimension int
}

// Result — результат обработки исходного файла по таблице правил.
type Result struct {
	Table       string
	SourceSheet string
	SourceRows  int
	Sheets      []SheetResult
	Skipped     []string
}

// Process применяет таблицу правил к открытому XLSX-файлу.
// cfg должен быть уже разрешён для tableName (config.Config.ForTable).
// table должен быть уже проверен rules.Rules.Select.
func Process(
	file *excelize.File,
	cfg config.Config,
	tableName string,
	table rules.Table,
	msgs messages.Messages,
) (Result, error) {
	result := Result{
		Table:       tableName,
		SourceSheet: cfg.SourceSheet,
	}

	headers, rows, err := xlsx.ReadRows(file, cfg.SourceSheet)
	if err != nil {
		return result, mapReadError(msgs, cfg.SourceSheet, err)
	}
	result.SourceRows = len(rows)

	sheets, skipped, err := Compose(cfg, headers, rows, table)
	if err != nil {
		return result, err
	}
	result.Sheets = sheets
	result.Skipped = skipped
	return result, nil
}

// Compose применяет таблицу правил к уже прочитанным заголовкам и строкам.
// Используется как при импорте XLSX, так и при компоновке 2D-таблиц
// анализатором по сохранённым 3D-данным.
func Compose(
	cfg config.Config,
	headers []string,
	rows []xlsx.Row,
	table rules.Table,
) ([]SheetResult, []string, error) {
	result := make([]SheetResult, 0)
	skipped := make([]string, 0)

	fieldsToResolve := rules.UsedFields(table)
	if tableRequiresPeriod(table) {
		if cfg.TimeFields.Begin != "" {
			fieldsToResolve[cfg.TimeFields.Begin] = struct{}{}
		}
		if cfg.TimeFields.Intervals != "" {
			fieldsToResolve[cfg.TimeFields.Intervals] = struct{}{}
		}
	}

	selectedFields := make(map[string]string, len(fieldsToResolve))
	for field := range fieldsToResolve {
		if header, ok := cfg.Fields[field]; ok {
			selectedFields[field] = header
		}
	}

	columns, err := xlsx.ResolveColumns(headers, selectedFields)
	if err != nil {
		return nil, nil, err
	}
	cfg.Columns = columns

	var period xlsx.Period
	if tableRequiresPeriod(table) && config.HasTimeFields(cfg) {
		detected, _, _, periodErr := xlsx.DetectPeriod(cfg, rows)
		if periodErr == nil {
			period = detected
		} else if !errors.Is(periodErr, xlsx.ErrNoDates) {
			return nil, nil, periodErr
		}
	}

	for _, rule := range table.Rules {
		if rules.RequiresPeriod(rule.Condition) && period.Start.IsZero() {
			skipped = append(skipped, rule.Sheet+": период не определён")
			continue
		}

		matched := filterRows(cfg, rows, rule, period)
		if len(matched) == 0 {
			skipped = append(skipped, rule.Sheet+": строки не отобраны")
			continue
		}

		var sheet SheetResult
		if aggregation, ok := rules.Aggregation(rule.Condition); ok {
			sheet = buildCountStats(cfg, headers, matched, aggregation, rule.Display)
		} else {
			sheet = buildSelection(cfg, headers, matched, rule, period)
		}
		sheet.Name = rule.Sheet
		sheet.Dimension = rule.Dimension
		if sheet.Dimension <= 0 {
			sheet.Dimension = len(sheet.Columns)
		}

		if len(sheet.Rows) == 0 {
			skipped = append(skipped, rule.Sheet+": нет строк после свёртки")
			continue
		}

		result = append(result, sheet)
	}

	return result, skipped, nil
}

func mapReadError(msgs messages.Messages, sheet string, err error) error {
	switch {
	case errors.Is(err, xlsx.ErrReadSheet):
		return fmt.Errorf("%s", messages.Get(msgs, "sheet_read_failed", map[string]string{"sheet": sheet}))
	case errors.Is(err, xlsx.ErrNoDataRows):
		return fmt.Errorf("%s", messages.Get(msgs, "no_data_rows", nil))
	default:
		return fmt.Errorf("%s", messages.Get(msgs, "unexpected_error", map[string]string{"error": err.Error()}))
	}
}

func filterRows(
	cfg config.Config,
	rows []xlsx.Row,
	rule rules.Rule,
	period xlsx.Period,
) []xlsx.Row {
	matched := make([]xlsx.Row, 0)
	for _, row := range rows {
		if rules.Match(cfg, row, rule.Condition, period) {
			matched = append(matched, row)
		}
	}
	return matched
}

// buildCountStats формирует двухколоночную сводку: группа и количество
// уникальных значений count_field.
func buildCountStats(
	cfg config.Config,
	headers []string,
	rows []xlsx.Row,
	condition rules.Condition,
	display *rules.Display,
) SheetResult {
	groupField := condition.GroupField
	countField := condition.CountField

	counts := make(map[string]map[string]struct{})
	for _, row := range rows {
		group := xlsx.CellByField(row, cfg, groupField)
		item := xlsx.CellByField(row, cfg, countField)
		if group == "" || item == "" {
			continue
		}
		if counts[group] == nil {
			counts[group] = make(map[string]struct{})
		}
		counts[group][item] = struct{}{}
	}

	groups := make([]string, 0, len(counts))
	for group := range counts {
		groups = append(groups, group)
	}
	sort.Strings(groups)

	groupTitle := headerOrField(headers, cfg.Columns[groupField], groupField)
	countTitle := headerOrField(headers, cfg.Columns[countField], countField)

	resultRows := make([][]string, 0, len(groups))
	for _, group := range groups {
		resultRows = append(resultRows, []string{group, strconv.Itoa(len(counts[group]))})
	}

	return SheetResult{
		Columns: []string{groupTitle, countTitle},
		Rows:    resultRows,
		Display: display,
	}
}

// buildSelection формирует таблицу из отобранных строк с колонками правила.
func buildSelection(
	cfg config.Config,
	headers []string,
	rows []xlsx.Row,
	rule rules.Rule,
	period xlsx.Period,
) SheetResult {
	columns := make([]string, len(rule.Columns))
	for i, field := range rule.Columns {
		if xlsx.IsDerivedField(field) {
			columns[i] = xlsx.DerivedTitle(field)
			continue
		}
		columns[i] = headerOrField(headers, cfg.Columns[field], field)
	}

	resultRows := make([][]string, 0, len(rows))
	for _, row := range rows {
		values := make([]string, len(rule.Columns))
		for i, field := range rule.Columns {
			values[i] = xlsx.CellValue(row, cfg, field, period)
		}
		resultRows = append(resultRows, values)
	}

	return SheetResult{
		Columns: columns,
		Rows:    resultRows,
		Display: rule.Display,
	}
}

func headerOrField(headers []string, column, field string) string {
	title := xlsx.HeaderByColumn(headers, column)
	if title == "" || title == column {
		return field
	}
	return strings.TrimSpace(title)
}

func tableRequiresPeriod(table rules.Table) bool {
	for _, rule := range table.Rules {
		if rules.RequiresPeriod(rule.Condition) {
			return true
		}
	}
	for field := range rules.UsedFields(table) {
		if xlsx.IsDerivedField(field) {
			return true
		}
	}
	return false
}
