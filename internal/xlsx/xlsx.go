// Package xlsx читает XLSX, обрабатывает даты и временные интервалы.
package xlsx

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/xuri/excelize/v2"

	"xlsx-analyzer/internal/config"
)

var intervalSeparatorPattern = regexp.MustCompile(`(:\d{2})-(\d{4}-)`)

var (
	ErrOpenFile       = errors.New("open file")
	ErrReadSheet      = errors.New("read sheet")
	ErrNoDataRows     = errors.New("no data rows")
	ErrNoDates        = errors.New("no valid dates")
	ErrNoStartDate    = errors.New("no start date")
	ErrNoEndDate      = errors.New("no end date")
	ErrEndBeforeStart = errors.New("end date is earlier than start date")
)

// Row — одна строка исходной таблицы.
type Row struct {
	Index int
	Data  []string
}

// Interval — один временной отрезок.
type Interval struct {
	Start time.Time
	End   time.Time
}

// Period — исследуемый период.
type Period struct {
	Start     time.Time
	End       time.Time
	Intervals []Interval
}

// DateDiagnostics — статистика распознавания дат.
type DateDiagnostics struct {
	Total    int
	Parsed   int
	Unparsed []string
}

// ReadRows читает заголовки и строки с данными из открытого файла.
func ReadRows(file *excelize.File, sheet string) ([]string, []Row, error) {
	rows, err := file.GetRows(sheet)
	if err != nil {
		return nil, nil, ErrReadSheet
	}

	if len(rows) < 2 {
		return nil, nil, ErrNoDataRows
	}

	headers := rows[0]
	data := make([]Row, 0, len(rows)-1)

	for i, values := range rows[1:] {
		data = append(data, Row{Index: i + 2, Data: values})
	}

	return headers, data, nil
}

// DetectPeriod определяет период по настроенным полям времени.
func DetectPeriod(cfg config.Config, rows []Row) (Period, DateDiagnostics, DateDiagnostics, error) {
	var start, end time.Time

	allIntervals := make([]Interval, 0)
	beginStats := DateDiagnostics{}
	intervalStats := DateDiagnostics{}

	beginField := cfg.TimeFields.Begin
	intervalsField := cfg.TimeFields.Intervals

	for _, row := range rows {
		beginRaw := CellByField(row, cfg, beginField)
		intervalsRaw := CellByField(row, cfg, intervalsField)

		if beginRaw != "" {
			beginStats.Total++

			if begin, ok := ParseDate(beginRaw, cfg.DateLayouts); ok {
				beginStats.Parsed++

				if start.IsZero() || begin.Before(start) {
					start = begin
				}
			} else if len(beginStats.Unparsed) < 5 {
				beginStats.Unparsed = append(beginStats.Unparsed, beginRaw)
			}
		}

		intervals := ParseIntervals(cfg, intervalsRaw)
		allIntervals = append(allIntervals, intervals...)

		if intervalsRaw != "" {
			intervalStats.Parsed += len(intervals)

			if len(intervals) == 0 && len(intervalStats.Unparsed) < 5 {
				intervalStats.Unparsed = append(intervalStats.Unparsed, intervalsRaw)
			}
		}

		for _, interval := range intervals {
			if end.IsZero() || interval.End.After(end) {
				end = interval.End
			}
		}
	}

	if start.IsZero() && end.IsZero() {
		return Period{}, beginStats, intervalStats, ErrNoDates
	}

	if start.IsZero() {
		return Period{}, beginStats, intervalStats, ErrNoStartDate
	}

	if end.IsZero() {
		return Period{}, beginStats, intervalStats, ErrNoEndDate
	}

	if end.Before(start) {
		return Period{}, beginStats, intervalStats, ErrEndBeforeStart
	}

	return Period{
		Start:     start,
		End:       end,
		Intervals: allIntervals,
	}, beginStats, intervalStats, nil
}

// Вычисляемые поля, которые не требуют описания в config.json.
const (
	FieldFirstIntervalDate = "first_interval_date"
	FieldLastIntervalDate  = "last_interval_date"
	// FieldFirstIntervalDay — количество дней от начала исследуемого периода
	// (минимальная дата начала архива в снимке) до первой даты периода камеры.
	FieldFirstIntervalDay = "first_interval_day"
	// FieldLastIntervalDay — количество дней от последней даты периода камеры
	// до последнего дня исследуемого периода (максимальная дата конца периода).
	FieldLastIntervalDay = "last_interval_day"
)

var derivedFieldAliases = map[string]string{
	FieldFirstIntervalDate: FieldFirstIntervalDate,
	"first_period_date":    FieldFirstIntervalDate,
	FieldLastIntervalDate:  FieldLastIntervalDate,
	"last_period_date":     FieldLastIntervalDate,
	FieldFirstIntervalDay:  FieldFirstIntervalDay,
	"first_period_day":     FieldFirstIntervalDay,
	FieldLastIntervalDay:   FieldLastIntervalDay,
	"last_period_day":      FieldLastIntervalDay,
}

var derivedFieldTitles = map[string]string{
	FieldFirstIntervalDate: "Первая дата периода",
	FieldLastIntervalDate:  "Последняя дата периода",
	FieldFirstIntervalDay:  "Первая дата периода, дней от начала выборки",
	FieldLastIntervalDay:   "Последняя дата периода, дней до конца выборки",
}

// IsDerivedField сообщает, является ли поле вычисляемым.
func IsDerivedField(field string) bool {
	_, ok := derivedFieldAliases[strings.TrimSpace(field)]
	return ok
}

// CanonicalDerivedField возвращает каноническое имя вычисляемого поля.
func CanonicalDerivedField(field string) string {
	return derivedFieldAliases[strings.TrimSpace(field)]
}

// DerivedTitle возвращает заголовок колонки вычисляемого поля.
func DerivedTitle(field string) string {
	canonical := CanonicalDerivedField(field)
	if title, ok := derivedFieldTitles[canonical]; ok {
		return title
	}
	return field
}

// CellByField возвращает значение ячейки по имени поля.
func CellByField(row Row, cfg config.Config, field string) string {
	return CellByColumn(row, ColumnByField(cfg, field))
}

// CellValue возвращает значение поля строки, включая вычисляемые поля
// (первая и последняя даты периодов в пределах исследуемого периода).
func CellValue(row Row, cfg config.Config, field string, period Period) string {
	if !IsDerivedField(field) {
		return CellByField(row, cfg, field)
	}

	canonical := CanonicalDerivedField(field)
	intervals := ParseIntervals(cfg, CellByField(row, cfg, cfg.TimeFields.Intervals))
	if len(intervals) == 0 {
		return ""
	}

	hasPeriod := !period.Start.IsZero() && !period.End.IsZero()
	var first, last time.Time
	found := false

	for _, interval := range intervals {
		start, end := interval.Start, interval.End
		if hasPeriod {
			if end.Before(period.Start) || start.After(period.End) {
				continue
			}
			if start.Before(period.Start) {
				start = period.Start
			}
			if end.After(period.End) {
				end = period.End
			}
		}
		if end.Before(start) {
			continue
		}
		if !found || start.Before(first) {
			first = start
		}
		if !found || end.After(last) {
			last = end
		}
		found = true
	}

	if !found {
		return ""
	}

	if canonical == FieldFirstIntervalDay {
		if period.Start.IsZero() {
			return ""
		}
		return strconv.Itoa(calendarDays(period.Start, first))
	}
	if canonical == FieldLastIntervalDay {
		if period.End.IsZero() {
			return ""
		}
		return strconv.Itoa(calendarDays(last, period.End))
	}

	const layout = "2006-01-02 15:04:05"
	if canonical == FieldLastIntervalDate {
		return last.Format(layout)
	}
	return first.Format(layout)
}

// calendarDays возвращает количество календарных дней между датами
// (без учёта времени и часового пояса).
func calendarDays(from, to time.Time) int {
	a := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, time.UTC)
	b := time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, time.UTC)
	return int(b.Sub(a) / (24 * time.Hour))
}

// ColumnByField возвращает букву колонки по имени поля.
func ColumnByField(cfg config.Config, field string) string {
	if cfg.Columns == nil {
		return ""
	}

	return cfg.Columns[field]
}

// CellByColumn возвращает значение ячейки по букве колонки.
func CellByColumn(row Row, column string) string {
	index, err := excelize.ColumnNameToNumber(column)
	if err != nil || index < 1 || index > len(row.Data) {
		return ""
	}

	return strings.TrimSpace(row.Data[index-1])
}

// HeaderByColumn возвращает заголовок колонки.
func HeaderByColumn(headers []string, column string) string {
	index, err := excelize.ColumnNameToNumber(column)
	if err != nil || index < 1 || index > len(headers) {
		return column
	}

	title := strings.TrimSpace(headers[index-1])
	if title == "" {
		return column
	}

	return title
}

// ParseIntervals разбирает список временных отрезков.
func ParseIntervals(cfg config.Config, value string) []Interval {
	result := make([]Interval, 0)

	value = intervalSeparatorPattern.ReplaceAllString(value, "$1#$2")

	for _, part := range strings.Split(value, cfg.ListSeparator) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}

		bounds := strings.SplitN(part, "#", 2)
		if len(bounds) != 2 {
			continue
		}

		start, okStart := ParseDate(strings.TrimSpace(bounds[0]), cfg.DateLayouts)
		end, okEnd := ParseDate(strings.TrimSpace(bounds[1]), cfg.DateLayouts)

		if !okStart || !okEnd || end.Before(start) {
			continue
		}

		result = append(result, Interval{Start: start, End: end})
	}

	return result
}

// HasIntervalInFirstDay проверяет отрезки за первые сутки периода.
func HasIntervalInFirstDay(intervals []Interval, period Period) bool {
	limit := period.Start.AddDate(0, 0, 1)

	for _, interval := range intervals {
		if interval.Start.Before(limit) && interval.End.After(period.Start) {
			return true
		}
	}

	return false
}

// HasIntervalInLastDay проверяет отрезки за последние сутки периода.
func HasIntervalInLastDay(intervals []Interval, period Period) bool {
	limit := period.End.AddDate(0, 0, -1)

	for _, interval := range intervals {
		if interval.Start.Before(period.End) && interval.End.After(limit) {
			return true
		}
	}

	return false
}

// HasIntervalInLastTwoDays проверяет отрезки за последние двое суток.
func HasIntervalInLastTwoDays(intervals []Interval, period Period) bool {
	limit := period.End.AddDate(0, 0, -2)

	for _, interval := range intervals {
		if interval.Start.Before(period.End) && interval.End.After(limit) {
			return true
		}
	}

	return false
}

// CountIntervalsInLastDay считает отрезки за последние сутки периода.
// Границы те же, что в HasIntervalInLastDay.
func CountIntervalsInLastDay(intervals []Interval, period Period) int {
	limit := period.End.AddDate(0, 0, -1)
	count := 0

	for _, interval := range intervals {
		if interval.Start.Before(period.End) && interval.End.After(limit) {
			count++
		}
	}

	return count
}

// PeriodDays возвращает число суток в периоде (минимум 1).
// Сутки отсчитываются от period.Start, как в HasIntervalInFirstDay.
func PeriodDays(period Period) int {
	const day = 24 * time.Hour

	total := period.End.Sub(period.Start)
	if total <= 0 {
		return 1
	}

	return int((total + day - 1) / day)
}

// CountDaysWithoutIntervals считает сутки периода, в которые нет ни одного отрезка.
// Отрезок, идущий несколько суток, закрывает все эти сутки.
// Если отрезков нет, результат равен числу суток периода.
func CountDaysWithoutIntervals(intervals []Interval, period Period) int {
	const day = 24 * time.Hour

	days := PeriodDays(period)
	covered := make([]bool, days)

	for _, interval := range intervals {
		if interval.End.Before(period.Start) || !interval.Start.Before(period.End) {
			continue
		}

		first := 0
		if interval.Start.After(period.Start) {
			first = int(interval.Start.Sub(period.Start) / day)
		}

		last := int((interval.End.Sub(period.Start)+day-1)/day) - 1
		if last < first {
			last = first
		}

		if last > days-1 {
			last = days - 1
		}

		for i := first; i <= last; i++ {
			covered[i] = true
		}
	}

	missing := 0
	for _, ok := range covered {
		if !ok {
			missing++
		}
	}

	return missing
}

// ToFloat преобразует строку в число.
// Поддерживает запятую, пробелы, неразрывные пробелы и знак процента.
func ToFloat(value string) (float64, bool) {
	value = strings.TrimSpace(value)
	value = strings.ReplaceAll(value, "\u00a0", "")
	value = strings.ReplaceAll(value, " ", "")
	value = strings.ReplaceAll(value, "%", "")
	value = strings.ReplaceAll(value, ",", ".")

	if value == "" {
		return 0, false
	}

	result, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(result) || math.IsInf(result, 0) {
		return 0, false
	}
	return result, true
}

// ParseDate преобразует значение ячейки в дату.
func ParseDate(value string, layouts []string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, false
	}

	if serial, err := strconv.ParseFloat(strings.ReplaceAll(value, ",", "."), 64); err == nil {
		excelEpoch := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
		return excelEpoch.Add(time.Duration(serial * float64(24*time.Hour))), true
	}

	for _, layout := range layouts {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed, true
		}
	}

	return time.Time{}, false
}

// ExpectedIntervalFormat возвращает нейтральный шаблон отрезка.
func ExpectedIntervalFormat(cfg config.Config) string {
	layout := cfg.DateLayouts[0]
	return layout + "-{separator}-" + layout
}

// ResolveColumns сопоставляет логические поля с заголовками
// и возвращает буквы найденных колонок.
func ResolveColumns(
	headers []string,
	fields map[string]string,
) (map[string]string, error) {
	indexByHeader := make(map[string]int)

	for index, header := range headers {
		header = strings.TrimSpace(header)
		if header == "" {
			continue
		}

		if _, exists := indexByHeader[header]; exists {
			return nil, fmt.Errorf(
				"заголовок %q встречается в таблице несколько раз",
				header,
			)
		}

		indexByHeader[header] = index
	}

	result := make(map[string]string, len(fields))

	for field, header := range fields {
		header = strings.TrimSpace(header)

		index, ok := indexByHeader[header]
		if !ok {
			return nil, fmt.Errorf(
				"поле %q: колонка с заголовком %q не найдена",
				field, header,
			)
		}

		column, err := excelize.ColumnNumberToName(index + 1)
		if err != nil {
			return nil, err
		}

		result[field] = column
	}

	return result, nil
}
