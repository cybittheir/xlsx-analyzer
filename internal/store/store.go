// Package store хранит в SQLite результаты первичной обработки:
// отобранные строки результирующих таблиц без предварительных агрегатов.
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"xlsx-analyzer/internal/rules"
	"xlsx-analyzer/internal/xlsx"
)

var (
	ErrNotFound             = errors.New("набор данных не найден")
	ErrUnsupportedDimension = errors.New("просмотр таблиц этой размерности пока не реализован")
)

// Store — обёртка над SQLite.
type Store struct {
	db   *sql.DB
	path string
}

// StorageStats — сводка о хранимых данных и размере БД.
type StorageStats struct {
	EarliestDate  string `json:"earliest_date"`
	LatestDate    string `json:"latest_date"`
	Batches       int    `json:"batches"`
	Rows          int    `json:"rows"`
	DatabaseBytes int64  `json:"database_bytes"`
}

// CleanupResult — итог очистки данных до выбранной даты.
type CleanupResult struct {
	BeforeDate     string       `json:"before_date"`
	DeletedBatches int          `json:"deleted_batches"`
	DeletedRows    int          `json:"deleted_rows"`
	Stats          StorageStats `json:"stats"`
}

// DatasetInfo — описание результирующей таблицы (набора данных).
type DatasetInfo struct {
	ID         int64          `json:"id"`
	TableID    string         `json:"table"`
	SheetName  string         `json:"sheet"`
	Title      string         `json:"title"`
	Dimension  int            `json:"dimension"`
	Columns    []string       `json:"columns"`
	Rule       *rules.Display `json:"rule,omitempty"`
	CreatedAt  string         `json:"created_at"`
	DatesCount int            `json:"dates_count"`
}

// SheetInput — данные одного результирующего листа для сохранения.
type SheetInput struct {
	SheetName string
	Columns   []string
	Rows      [][]string
	Display   *rules.Display
	// Dimension — явная размерность (0 — по числу колонок).
	Dimension int
}

// DatasetSnapshot — строки набора данных за одну дату.
type DatasetSnapshot struct {
	Date string
	Rows [][]string
}

// DatasetData — сохранённые строки набора данных по датам (для компоновки аналитики).
type DatasetData struct {
	Dataset   DatasetInfo
	Snapshots []DatasetSnapshot
}

// Table2D — двумерная таблица «объекты × даты» для просмотра.
// Значение ячейки: nil (нет данных), float64 (число) или string
// (нечисловое значение, например дата первой/последней записи).
type Table2D struct {
	Dataset DatasetInfo    `json:"dataset_info"`
	Dates   []string       `json:"dates"`
	Objects []string       `json:"objects"`
	Values  [][]any        `json:"values"`
	Rule    *rules.Display `json:"rule,omitempty"`
}

// Open открывает базу данных и создаёт схему.
func Open(path string) (*Store, error) {
	dir := filepath.Dir(path)
	if dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}

	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}

	for _, pragma := range []string{
		`PRAGMA journal_mode = WAL`,
		`PRAGMA busy_timeout = 5000`,
		`PRAGMA foreign_keys = ON`,
	} {
		if _, err := db.Exec(pragma); err != nil {
			db.Close()
			return nil, fmt.Errorf("%s: %w", pragma, err)
		}
	}

	s := &Store{db: db, path: path}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close закрывает базу данных.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) migrate() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS datasets (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    table_id     TEXT NOT NULL,
    sheet_name   TEXT NOT NULL,
    title        TEXT NOT NULL,
    dimension    INTEGER NOT NULL,
    columns_json TEXT NOT NULL,
    display_json TEXT NOT NULL,
    created_at   TEXT NOT NULL,
    UNIQUE(table_id, sheet_name)
);

CREATE TABLE IF NOT EXISTS batches (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    dataset_id  INTEGER NOT NULL REFERENCES datasets(id) ON DELETE CASCADE,
    data_date   TEXT NOT NULL,
    file_name   TEXT NOT NULL,
    imported_at TEXT NOT NULL,
    UNIQUE(dataset_id, data_date)
);

CREATE TABLE IF NOT EXISTS result_rows (
    batch_id    INTEGER NOT NULL REFERENCES batches(id) ON DELETE CASCADE,
    row_no      INTEGER NOT NULL,
    values_json TEXT NOT NULL,
    PRIMARY KEY (batch_id, row_no)
);

CREATE INDEX IF NOT EXISTS idx_batches_dataset_date
    ON batches(dataset_id, data_date);

CREATE INDEX IF NOT EXISTS idx_result_rows_batch
    ON result_rows(batch_id);
`)
	return err
}

// SaveImport атомарно сохраняет результаты обработки одного исходного файла.
// Для каждого листа предыдущие данные за ту же дату заменяются.
func (s *Store) SaveImport(tableID, dataDate, fileName string, sheets []SheetInput) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	now := time.Now().Format(time.RFC3339)
	totalRows := 0

	// Повторный импорт таблицы за ту же дату полностью заменяет снимок:
	// в том числе очищаются листы, которые в этот раз не дали строк.
	if _, err := tx.Exec(`
DELETE FROM result_rows
WHERE batch_id IN (
    SELECT b.id FROM batches b
    JOIN datasets d ON d.id = b.dataset_id
    WHERE d.table_id = ? AND b.data_date = ?
)
`, tableID, dataDate); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`
DELETE FROM batches
WHERE data_date = ? AND dataset_id IN (SELECT id FROM datasets WHERE table_id = ?)
`, dataDate, tableID); err != nil {
		return 0, err
	}

	for _, sheet := range sheets {
		columnsJSON, err := json.Marshal(sheet.Columns)
		if err != nil {
			return 0, err
		}

		displayJSON, err := json.Marshal(sheet.Display)
		if err != nil {
			return 0, err
		}
		if sheet.Display == nil {
			displayJSON = []byte("null")
		}

		title := strings.TrimSpace(sheet.SheetName)
		if sheet.Display != nil && strings.TrimSpace(sheet.Display.Label) != "" {
			title = strings.TrimSpace(sheet.Display.Label)
		}
		dimension := sheet.Dimension
		if dimension <= 0 {
			dimension = len(sheet.Columns)
		}

		if _, err := tx.Exec(`
INSERT INTO datasets(table_id, sheet_name, title, dimension, columns_json, display_json, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(table_id, sheet_name) DO UPDATE SET
    title = excluded.title,
    dimension = excluded.dimension,
    columns_json = excluded.columns_json,
    display_json = excluded.display_json
`, tableID, sheet.SheetName, title, dimension, string(columnsJSON), string(displayJSON), now); err != nil {
			return 0, err
		}

		var datasetID int64
		if err := tx.QueryRow(`
SELECT id FROM datasets WHERE table_id = ? AND sheet_name = ?
`, tableID, sheet.SheetName).Scan(&datasetID); err != nil {
			return 0, err
		}

		res, err := tx.Exec(`
INSERT INTO batches(dataset_id, data_date, file_name, imported_at)
VALUES (?, ?, ?, ?)
`, datasetID, dataDate, fileName, now)
		if err != nil {
			return 0, err
		}
		batchID, err := res.LastInsertId()
		if err != nil {
			return 0, err
		}

		for i, row := range sheet.Rows {
			valuesJSON, err := json.Marshal(row)
			if err != nil {
				return 0, err
			}
			if _, err := tx.Exec(`
INSERT INTO result_rows(batch_id, row_no, values_json)
VALUES (?, ?, ?)
`, batchID, i+1, string(valuesJSON)); err != nil {
				return 0, err
			}
		}
		totalRows += len(sheet.Rows)
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return totalRows, nil
}

// Stats возвращает сведения о диапазоне дат, количестве строк и размере БД.
func (s *Store) Stats() (StorageStats, error) {
	var stats StorageStats

	if err := s.db.QueryRow(`
SELECT COALESCE(MIN(data_date), ''), COALESCE(MAX(data_date), ''), COUNT(*)
FROM batches
`).Scan(&stats.EarliestDate, &stats.LatestDate, &stats.Batches); err != nil {
		return StorageStats{}, err
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM result_rows`).Scan(&stats.Rows); err != nil {
		return StorageStats{}, err
	}

	for _, file := range []string{s.path, s.path + "-wal"} {
		if info, err := os.Stat(file); err == nil {
			stats.DatabaseBytes += info.Size()
		}
	}
	return stats, nil
}

// DeleteBefore удаляет снимки с датой строго раньше указанной (YYYY-MM-DD)
// и сжимает файл БД.
func (s *Store) DeleteBefore(date string) (CleanupResult, error) {
	result := CleanupResult{BeforeDate: date}

	tx, err := s.db.Begin()
	if err != nil {
		return result, err
	}
	defer tx.Rollback()

	if err := tx.QueryRow(`SELECT COUNT(*) FROM batches WHERE data_date < ?`, date).Scan(&result.DeletedBatches); err != nil {
		return result, err
	}
	if err := tx.QueryRow(`
SELECT COUNT(*) FROM result_rows
WHERE batch_id IN (SELECT id FROM batches WHERE data_date < ?)
`, date).Scan(&result.DeletedRows); err != nil {
		return result, err
	}

	if result.DeletedBatches > 0 {
		if _, err := tx.Exec(`
DELETE FROM result_rows
WHERE batch_id IN (SELECT id FROM batches WHERE data_date < ?)
`, date); err != nil {
			return result, err
		}
		if _, err := tx.Exec(`DELETE FROM batches WHERE data_date < ?`, date); err != nil {
			return result, err
		}
	}

	if err := tx.Commit(); err != nil {
		return result, err
	}

	if result.DeletedBatches > 0 {
		// Освобождаем место на диске: WAL-checkpoint и VACUUM.
		// Ошибки сжатия не отменяют уже выполненную очистку.
		_, _ = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
		_, _ = s.db.Exec(`VACUUM`)
	}

	stats, err := s.Stats()
	if err != nil {
		return result, err
	}
	result.Stats = stats
	return result, nil
}

// ListDatasets возвращает все наборы, по которым есть хотя бы один импорт.
func (s *Store) ListDatasets() ([]DatasetInfo, error) {
	rows, err := s.db.Query(`
SELECT d.id, d.table_id, d.sheet_name, d.title, d.dimension,
       d.columns_json, d.display_json, d.created_at,
       (SELECT COUNT(DISTINCT b.data_date) FROM batches b WHERE b.dataset_id = d.id)
FROM datasets d
WHERE EXISTS (SELECT 1 FROM batches b WHERE b.dataset_id = d.id)
ORDER BY d.table_id, d.sheet_name
`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make([]DatasetInfo, 0)
	for rows.Next() {
		info, err := scanDataset(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, info)
	}
	return result, rows.Err()
}

func scanDataset(scanner interface{ Scan(dest ...any) error }) (DatasetInfo, error) {
	var info DatasetInfo
	var columnsJSON, displayJSON string
	if err := scanner.Scan(
		&info.ID, &info.TableID, &info.SheetName, &info.Title, &info.Dimension,
		&columnsJSON, &displayJSON, &info.CreatedAt, &info.DatesCount,
	); err != nil {
		return DatasetInfo{}, err
	}

	if err := json.Unmarshal([]byte(columnsJSON), &info.Columns); err != nil {
		return DatasetInfo{}, err
	}
	if err := json.Unmarshal([]byte(displayJSON), &info.Rule); err != nil {
		return DatasetInfo{}, err
	}
	return info, nil
}

// Dataset возвращает описание набора данных по идентификатору.
func (s *Store) Dataset(id int64) (DatasetInfo, error) {
	return s.datasetByID(id)
}

// DatasetDates возвращает все даты снимков набора данных в возрастающем порядке.
func (s *Store) DatasetDates(datasetID int64) ([]string, error) {
	rows, err := s.db.Query(`
SELECT DISTINCT data_date FROM batches
WHERE dataset_id = ?
ORDER BY data_date
`, datasetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	dates := make([]string, 0)
	for rows.Next() {
		var date string
		if err := rows.Scan(&date); err != nil {
			return nil, err
		}
		dates = append(dates, date)
	}
	return dates, rows.Err()
}

func (s *Store) datasetByID(id int64) (DatasetInfo, error) {
	row := s.db.QueryRow(`
SELECT d.id, d.table_id, d.sheet_name, d.title, d.dimension,
       d.columns_json, d.display_json, d.created_at,
       (SELECT COUNT(DISTINCT b.data_date) FROM batches b WHERE b.dataset_id = d.id)
FROM datasets d
WHERE d.id = ?
`, id)
	info, err := scanDataset(row)
	if errors.Is(err, sql.ErrNoRows) {
		return DatasetInfo{}, ErrNotFound
	}
	return info, err
}

// LoadDataset возвращает сохранённые строки набора данных по всем датам.
func (s *Store) LoadDataset(datasetID int64) (DatasetData, error) {
	return s.loadDataset(datasetID, nil)
}

// LoadDatasetWindow возвращает сохранённые строки набора данных только за
// указанные даты (в порядке дат). Пустой список дат означает отсутствие снимков.
func (s *Store) LoadDatasetWindow(datasetID int64, dates []string) (DatasetData, error) {
	filter := make(map[string]struct{}, len(dates))
	for _, date := range dates {
		filter[date] = struct{}{}
	}
	return s.loadDataset(datasetID, filter)
}

func (s *Store) loadDataset(datasetID int64, dateFilter map[string]struct{}) (DatasetData, error) {
	info, err := s.datasetByID(datasetID)
	if err != nil {
		return DatasetData{}, err
	}

	batchRows, err := s.db.Query(`
SELECT id, data_date FROM batches
WHERE dataset_id = ?
ORDER BY data_date
`, datasetID)
	if err != nil {
		return DatasetData{}, err
	}

	type batch struct {
		id   int64
		date string
	}
	var batches []batch
	for batchRows.Next() {
		var b batch
		if err := batchRows.Scan(&b.id, &b.date); err != nil {
			batchRows.Close()
			return DatasetData{}, err
		}
		if dateFilter != nil {
			if _, ok := dateFilter[b.date]; !ok {
				continue
			}
		}
		batches = append(batches, b)
	}
	if err := batchRows.Err(); err != nil {
		batchRows.Close()
		return DatasetData{}, err
	}
	batchRows.Close()

	data := DatasetData{
		Dataset:   info,
		Snapshots: make([]DatasetSnapshot, 0, len(batches)),
	}
	for _, b := range batches {
		rows, err := s.batchRows(b.id)
		if err != nil {
			return DatasetData{}, err
		}
		data.Snapshots = append(data.Snapshots, DatasetSnapshot{Date: b.date, Rows: rows})
	}
	return data, nil
}

func (s *Store) batchRows(batchID int64) ([][]string, error) {
	rows, err := s.db.Query(`
SELECT values_json FROM result_rows
WHERE batch_id = ?
ORDER BY row_no
`, batchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make([][]string, 0)
	for rows.Next() {
		var valuesJSON string
		if err := rows.Scan(&valuesJSON); err != nil {
			return nil, err
		}
		var cells []string
		if err := json.Unmarshal([]byte(valuesJSON), &cells); err != nil {
			return nil, fmt.Errorf("строка %d: %w", batchID, err)
		}
		result = append(result, cells)
	}
	return result, rows.Err()
}

// Table2D строит двумерную таблицу «объекты × даты» по сохранённым строкам.
// Для таблиц размерности, отличной от 2, возвращает ErrUnsupportedDimension.
func (s *Store) Table2D(datasetID int64) (Table2D, error) {
	info, err := s.datasetByID(datasetID)
	if err != nil {
		return Table2D{}, err
	}
	if info.Dimension != 2 {
		return Table2D{Dataset: info}, fmt.Errorf("%w: размерность %d", ErrUnsupportedDimension, info.Dimension)
	}

	batchRows, err := s.db.Query(`
SELECT id, data_date FROM batches
WHERE dataset_id = ?
ORDER BY data_date
`, datasetID)
	if err != nil {
		return Table2D{}, err
	}

	type batch struct {
		id   int64
		date string
	}
	var batches []batch
	for batchRows.Next() {
		var b batch
		if err := batchRows.Scan(&b.id, &b.date); err != nil {
			batchRows.Close()
			return Table2D{}, err
		}
		batches = append(batches, b)
	}
	if err := batchRows.Err(); err != nil {
		batchRows.Close()
		return Table2D{}, err
	}
	batchRows.Close()

	type key struct {
		date   string
		object string
	}
	type cellValue struct {
		number    float64
		hasNumber bool
		text      string
	}
	values := make(map[key]cellValue)
	dateSet := make(map[string]struct{})
	objectSet := make(map[string]struct{})

	for _, b := range batches {
		dateSet[b.date] = struct{}{}

		rows, err := s.db.Query(`
SELECT values_json FROM result_rows
WHERE batch_id = ?
ORDER BY row_no
`, b.id)
		if err != nil {
			return Table2D{}, err
		}

		for rows.Next() {
			var valuesJSON string
			if err := rows.Scan(&valuesJSON); err != nil {
				rows.Close()
				return Table2D{}, err
			}

			var cells []string
			if err := json.Unmarshal([]byte(valuesJSON), &cells); err != nil {
				rows.Close()
				return Table2D{}, fmt.Errorf("строка %d: %w", b.id, err)
			}
			if len(cells) < 2 {
				continue
			}

			object := strings.TrimSpace(cells[0])
			if object == "" {
				continue
			}
			cellKey := key{date: b.date, object: object}
			current := values[cellKey]
			if number, ok := xlsx.ToFloat(cells[1]); ok {
				current.number += number
				current.hasNumber = true
			} else if text := strings.TrimSpace(cells[1]); text != "" && current.text == "" {
				// Нечисловое значение (например, дата периода): сохраняем как текст.
				current.text = text
			}
			values[cellKey] = current
			objectSet[object] = struct{}{}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return Table2D{}, err
		}
		rows.Close()
	}

	dates := sortedKeys(dateSet)
	objects := sortedKeys(objectSet)

	matrix := make([][]any, len(objects))
	for objectIndex, object := range objects {
		matrix[objectIndex] = make([]any, len(dates))
		for dateIndex, date := range dates {
			value, ok := values[key{date: date, object: object}]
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

	return Table2D{
		Dataset: info,
		Dates:   dates,
		Objects: objects,
		Values:  matrix,
		Rule:    info.Rule,
	}, nil
}

func sortedKeys(set map[string]struct{}) []string {
	result := make([]string, 0, len(set))
	for value := range set {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}
