// Package rules загружает правила создания листов
// и проверяет условия отбора строк.
package rules

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"xlsx-analyzer/internal/config"
	"xlsx-analyzer/internal/xlsx"
)

const FileName = "rules.json"

// ConditionType — тип условия отбора.
type ConditionType string

const (
	ValueEquals           ConditionType = "value_equals"
	ValueNotEquals        ConditionType = "value_not_equals"
	ValueEmpty            ConditionType = "value_empty"
	ValueContains         ConditionType = "value_contains"
	ValueGT               ConditionType = "value_gt"
	ValueLT               ConditionType = "value_lt"
	NoIntervalFirstDay    ConditionType = "no_interval_first_day"
	NoIntervalLastDay     ConditionType = "no_interval_last_day"
	NoIntervalLastTwoDays ConditionType = "no_interval_last_two_days"
	LastDayIntervalCount  ConditionType = "last_day_interval_count"
	DaysWithoutIntervals  ConditionType = "days_without_intervals"
	ObjectCount           ConditionType = "object_count"
	Always                ConditionType = "always"
)

// Condition описывает одно условие или группу условий.
type Condition struct {
	Logic      string      `json:"logic,omitempty"`
	Conditions []Condition `json:"conditions,omitempty"`

	Type     ConditionType `json:"type,omitempty"`
	Field    string        `json:"field,omitempty"`
	Value    interface{}   `json:"value,omitempty"`
	Operator string        `json:"operator,omitempty"`

	GroupField string `json:"group_field,omitempty"`
	CountField string `json:"count_field,omitempty"`
}

// Display содержит метаданные правила для отображения в аналитике.
type Display struct {
	Label    string   `json:"label,omitempty"`
	Operator string   `json:"operator,omitempty"`
	Value    *float64 `json:"value,omitempty"`
	Better   string   `json:"better,omitempty"`
}

// Rule описывает один лист результата.
type Rule struct {
	Sheet     string    `json:"sheet"`
	Columns   []string  `json:"columns"`
	Condition Condition `json:"condition"`
	Display   *Display  `json:"display,omitempty"`
	// Dimension задаёт размерность результата явно. Если не задана,
	// используется число колонок (2 колонки — 2D, 3 колонки — 3D).
	// Для 3D-базы импорта может быть больше колонок-атрибутов.
	Dimension int `json:"dimension,omitempty"`
}

// Table — именованный набор правил импорта (листы результирующих таблиц).
type Table struct {
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Rules       []Rule `json:"rules"`
}

// AnalyticsTable — набор правил компоновки 2D-таблиц из сохранённой 3D-базы.
type AnalyticsTable struct {
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	SourceTable string `json:"source_table"`
	Rules       []Rule `json:"rules"`
}

// Rules — корневая структура rules.json.
type Rules struct {
	Tables    map[string]Table          `json:"tables"`
	Analytics map[string]AnalyticsTable `json:"analytics,omitempty"`
}

// Load читает rules.json без проверки отдельных таблиц.
func Load(path string) (Rules, error) {
	var rules Rules

	if _, err := os.Stat(path); err != nil {
		return rules, fmt.Errorf("файл не найден: %w", err)
	}

	content, err := os.ReadFile(path)
	if err != nil {
		return rules, fmt.Errorf("не удалось прочитать файл: %w", err)
	}

	if err := json.Unmarshal(content, &rules); err != nil {
		return rules, fmt.Errorf("не удалось разобрать JSON: %w", err)
	}

	if len(rules.Tables) == 0 {
		return rules, fmt.Errorf("в rules.json не задано ни одной таблицы правил")
	}

	return rules, nil
}

// Select возвращает и проверяет одну таблицу правил.
func (r Rules) Select(cfg config.Config, name string) (Table, error) {
	table, ok := r.Tables[name]
	if !ok {
		names := make([]string, 0, len(r.Tables))
		for tableName := range r.Tables {
			names = append(names, tableName)
		}
		sort.Strings(names)

		return Table{}, fmt.Errorf(
			"таблица правил %q не найдена. Доступные таблицы: %s",
			name, strings.Join(names, ", "),
		)
	}

	if len(table.Rules) == 0 {
		return Table{}, fmt.Errorf("в таблице правил %q нет ни одного правила", name)
	}

	if err := validateRules(cfg, "таблице правил "+fmt.Sprintf("%q", name), table.Rules); err != nil {
		return Table{}, err
	}

	return table, nil
}

// SelectAnalytics возвращает и проверяет набор правил аналитики.
// cfg должен быть уже разрешён для исходной таблицы (config.ForTable(source_table)).
func (r Rules) SelectAnalytics(cfg config.Config, name string) (AnalyticsTable, error) {
	table, ok := r.Analytics[name]
	if !ok {
		names := make([]string, 0, len(r.Analytics))
		for tableName := range r.Analytics {
			names = append(names, tableName)
		}
		sort.Strings(names)

		return AnalyticsTable{}, fmt.Errorf(
			"набор правил аналитики %q не найден. Доступные наборы: %s",
			name, strings.Join(names, ", "),
		)
	}

	if strings.TrimSpace(table.SourceTable) == "" {
		return AnalyticsTable{}, fmt.Errorf("в наборе правил аналитики %q не задано поле source_table", name)
	}
	if _, ok := r.Tables[table.SourceTable]; !ok {
		return AnalyticsTable{}, fmt.Errorf(
			"набор правил аналитики %q ссылается на неизвестную таблицу импорта %q",
			name, table.SourceTable,
		)
	}
	if len(table.Rules) == 0 {
		return AnalyticsTable{}, fmt.Errorf("в наборе правил аналитики %q нет ни одного правила", name)
	}

	if err := validateRules(cfg, "наборе правил аналитики "+fmt.Sprintf("%q", name), table.Rules); err != nil {
		return AnalyticsTable{}, err
	}

	return table, nil
}

func validateRules(cfg config.Config, scope string, rulesList []Rule) error {
	seenSheets := make(map[string]bool)

	for _, rule := range rulesList {
		sheetName := strings.TrimSpace(rule.Sheet)
		if sheetName == "" {
			return fmt.Errorf("в %s есть правило с пустым полем sheet", scope)
		}
		if seenSheets[sheetName] {
			return fmt.Errorf(
				"в %s лист %q объявлен несколько раз",
				scope, sheetName,
			)
		}
		seenSheets[sheetName] = true

		for _, field := range rule.Columns {
			if !fieldExists(cfg, field) {
				return fmt.Errorf(
					"поле %q из columns правила %q не задано в config.json",
					field, rule.Sheet,
				)
			}
		}

		if err := validateCondition(cfg, rule.Sheet, rule.Condition, 0); err != nil {
			return err
		}
	}

	return nil
}

func validateCondition(cfg config.Config, ruleName string, condition Condition, depth int) error {
	if condition.Logic != "" {
		logic := strings.ToLower(strings.TrimSpace(condition.Logic))

		if logic != "all" && logic != "any" {
			return fmt.Errorf(
				"неверная логика %q в правиле %q. Допустимые значения: all, any",
				condition.Logic, ruleName,
			)
		}

		if len(condition.Conditions) == 0 {
			return fmt.Errorf(
				"в правиле %q для logic %q не заданы вложенные условия",
				ruleName, condition.Logic,
			)
		}

		aggregations := 0
		for _, child := range condition.Conditions {
			if child.Type == ObjectCount {
				if depth != 0 || logic != "all" {
					return fmt.Errorf(
						"в правиле %q условие object_count допустимо только на верхнем уровне или первым уровнем группы all",
						ruleName,
					)
				}
				aggregations++
				if aggregations > 1 {
					return fmt.Errorf("в правиле %q указано несколько условий object_count", ruleName)
				}
			}

			if err := validateCondition(cfg, ruleName, child, depth+1); err != nil {
				return err
			}
		}

		return nil
	}

	switch condition.Type {
	case ObjectCount:
		if depth > 1 {
			return fmt.Errorf(
				"в правиле %q условие object_count допустимо только на верхнем уровне или первым уровнем группы all",
				ruleName,
			)
		}
		if !fieldExists(cfg, condition.GroupField) {
			return fmt.Errorf(
				"поле group_field %q используется в правиле %q, но не задано в config.json",
				condition.GroupField, ruleName,
			)
		}
		if !fieldExists(cfg, condition.CountField) {
			return fmt.Errorf(
				"поле count_field %q используется в правиле %q, но не задано в config.json",
				condition.CountField, ruleName,
			)
		}
		return nil

	case Always:
		return nil

	case ValueEquals, ValueNotEquals, ValueEmpty, ValueContains, ValueGT, ValueLT:
		if !fieldExists(cfg, condition.Field) {
			return fmt.Errorf(
				"поле %q используется в правиле %q, но не задано в config.json",
				condition.Field, ruleName,
			)
		}

		return nil

	case NoIntervalFirstDay, NoIntervalLastDay, NoIntervalLastTwoDays:
		if !config.HasTimeFields(cfg) {
			return fmt.Errorf(
				"правило %q использует условие %q, но поля периода не настроены в config.json",
				ruleName, condition.Type,
			)
		}

		return nil

	case LastDayIntervalCount, DaysWithoutIntervals:
		if !config.HasTimeFields(cfg) {
			return fmt.Errorf(
				"правило %q использует условие %q, но поля периода не настроены в config.json",
				ruleName, condition.Type,
			)
		}

		if !validOperator(condition.Operator) {
			return fmt.Errorf(
				"неверный operator %q в правиле %q. Допустимые значения: gt, gte, lt, lte, eq, neq",
				condition.Operator, ruleName,
			)
		}

		if _, ok := xlsx.ToFloat(toString(condition.Value)); !ok {
			return fmt.Errorf(
				"для условия %q в правиле %q нужно числовое value",
				condition.Type, ruleName,
			)
		}

		return nil

	default:
		return fmt.Errorf(
			"неизвестный тип условия %q в правиле %q",
			condition.Type, ruleName,
		)
	}
}

func fieldExists(cfg config.Config, field string) bool {
	if xlsx.IsDerivedField(field) {
		return true
	}
	if cfg.Fields == nil {
		return false
	}

	column, ok := cfg.Fields[field]
	return ok && column != ""
}

// Match проверяет, подходит ли строка под условие.
func Match(cfg config.Config, row xlsx.Row, condition Condition, period xlsx.Period) bool {
	if condition.Logic != "" {
		logic := strings.ToLower(strings.TrimSpace(condition.Logic))

		if logic == "all" {
			for _, child := range condition.Conditions {
				if !Match(cfg, row, child, period) {
					return false
				}
			}

			return true
		}

		if logic == "any" {
			for _, child := range condition.Conditions {
				if Match(cfg, row, child, period) {
					return true
				}
			}

			return false
		}

		return false
	}

	switch condition.Type {
	case ValueEquals:
		return normalize(cellValue(cfg, row, condition.Field, period)) == normalize(toString(condition.Value))

	case ValueNotEquals:
		return normalize(cellValue(cfg, row, condition.Field, period)) != normalize(toString(condition.Value))

	case ValueEmpty:
		return normalize(cellValue(cfg, row, condition.Field, period)) == ""

	case ValueContains:
		cell := strings.ToLower(normalize(cellValue(cfg, row, condition.Field, period)))
		search := strings.ToLower(normalize(toString(condition.Value)))

		return strings.Contains(cell, search)

	case ValueGT:
		value, ok := xlsx.ToFloat(cellValue(cfg, row, condition.Field, period))
		threshold, _ := xlsx.ToFloat(toString(condition.Value))
		return ok && value > threshold

	case ValueLT:
		value, ok := xlsx.ToFloat(cellValue(cfg, row, condition.Field, period))
		threshold, _ := xlsx.ToFloat(toString(condition.Value))
		return ok && value < threshold

	case NoIntervalFirstDay:
		intervals := xlsx.ParseIntervals(cfg, cellValue(cfg, row, cfg.TimeFields.Intervals, period))
		return !xlsx.HasIntervalInFirstDay(intervals, period)

	case NoIntervalLastDay:
		intervals := xlsx.ParseIntervals(cfg, cellValue(cfg, row, cfg.TimeFields.Intervals, period))
		return !xlsx.HasIntervalInLastDay(intervals, period)

	case NoIntervalLastTwoDays:
		intervals := xlsx.ParseIntervals(cfg, cellValue(cfg, row, cfg.TimeFields.Intervals, period))
		return !xlsx.HasIntervalInLastTwoDays(intervals, period)

	case LastDayIntervalCount:
		intervals := xlsx.ParseIntervals(cfg, cellValue(cfg, row, cfg.TimeFields.Intervals, period))
		n := xlsx.CountIntervalsInLastDay(intervals, period)
		return compareNumber(n, condition.Operator, condition.Value)

	case DaysWithoutIntervals:
		intervals := xlsx.ParseIntervals(cfg, cellValue(cfg, row, cfg.TimeFields.Intervals, period))
		n := xlsx.CountDaysWithoutIntervals(intervals, period)
		return compareNumber(n, condition.Operator, condition.Value)

	case ObjectCount, Always:
		return true

	default:
		return false
	}
}

func validOperator(op string) bool {
	switch op {
	case "gt", "gte", "lt", "lte", "eq", "neq":
		return true
	}

	return false
}

func compareNumber(n int, op string, value interface{}) bool {
	threshold, ok := xlsx.ToFloat(toString(value))
	if !ok {
		return false
	}

	x := float64(n)

	switch op {
	case "gt":
		return x > threshold
	case "gte":
		return x >= threshold
	case "lt":
		return x < threshold
	case "lte":
		return x <= threshold
	case "eq":
		return x == threshold
	case "neq":
		return x != threshold
	}

	return false
}

func cellValue(cfg config.Config, row xlsx.Row, field string, period xlsx.Period) string {
	return xlsx.CellValue(row, cfg, field, period)
}

func normalize(value string) string {
	return strings.TrimSpace(value)
}

func toString(value interface{}) string {
	switch v := value.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case int:
		return strconv.Itoa(v)
	case bool:
		return strconv.FormatBool(v)
	default:
		return fmt.Sprintf("%v", v)
	}
}

// IsObjectCount определяет правило сводки.
func IsObjectCount(rule Rule) bool {
	return rule.Condition.Type == ObjectCount
}

// Aggregation возвращает условие сводки object_count,
// если оно является корневым или вложено в группу all.
func Aggregation(condition Condition) (Condition, bool) {
	if condition.Type == ObjectCount {
		return condition, true
	}

	logic := strings.ToLower(strings.TrimSpace(condition.Logic))
	if logic != "all" {
		return Condition{}, false
	}

	var aggregation Condition
	found := false

	for _, child := range condition.Conditions {
		if child.Type == ObjectCount {
			if found {
				return Condition{}, false
			}

			aggregation = child
			found = true
		}
	}

	return aggregation, found
}

// UsedFields возвращает поля, используемые в одной таблице правил.
func UsedFields(table Table) map[string]struct{} {
	used := make(map[string]struct{})

	for _, rule := range table.Rules {
		collectFields(rule.Columns, used)
		collectConditionFields(rule.Condition, used)
	}

	return used
}

// AllUsedFields возвращает поля, используемые во всех таблицах.
func AllUsedFields(rulesFile Rules) map[string]struct{} {
	used := make(map[string]struct{})

	for _, table := range rulesFile.Tables {
		for field := range UsedFields(table) {
			used[field] = struct{}{}
		}
	}

	return used
}

func collectFields(fields []string, used map[string]struct{}) {
	for _, field := range fields {
		if field != "" {
			used[field] = struct{}{}
		}
	}
}

func collectConditionFields(condition Condition, used map[string]struct{}) {
	if condition.Field != "" {
		used[condition.Field] = struct{}{}
	}

	if condition.GroupField != "" {
		used[condition.GroupField] = struct{}{}
	}

	if condition.CountField != "" {
		used[condition.CountField] = struct{}{}
	}

	for _, child := range condition.Conditions {
		collectConditionFields(child, used)
	}
}

// RequiresPeriod определяет, требует ли условие наличия периода.
func RequiresPeriod(condition Condition) bool {
	if condition.Logic != "" {
		for _, child := range condition.Conditions {
			if RequiresPeriod(child) {
				return true
			}
		}

		return false
	}

	switch condition.Type {
	case NoIntervalFirstDay, NoIntervalLastDay, NoIntervalLastTwoDays,
		LastDayIntervalCount, DaysWithoutIntervals:
		return true
	default:
		return false
	}
}
