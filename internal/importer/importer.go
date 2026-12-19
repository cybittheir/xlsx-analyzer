// Package importer связывает первичную обработку XLSX и сохранение
// результирующих таблиц в БД.
package importer

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/xuri/excelize/v2"

	"xlsx-analyzer/internal/config"
	"xlsx-analyzer/internal/messages"
	"xlsx-analyzer/internal/processor"
	"xlsx-analyzer/internal/rules"
	"xlsx-analyzer/internal/store"
)

// Summary — итог импорта для ответа веб-интерфейсу.
type Summary struct {
	Table      string   `json:"table"`
	Sheet      string   `json:"source_sheet"`
	SourceRows int      `json:"source_rows"`
	Sheets     []string `json:"sheets"`
	Rows       int      `json:"rows"`
	Skipped    []string `json:"skipped,omitempty"`
}

// Importer выполняет обработку и сохранение результатов.
type Importer struct {
	store      *store.Store
	config     config.Config
	rules      rules.Rules
	messages   messages.Messages
	mu         sync.RWMutex
	archiveDir string
}

func New(st *store.Store, cfg config.Config, rulesFile rules.Rules, msgs messages.Messages, archiveDir string) *Importer {
	return &Importer{
		store:      st,
		config:     cfg,
		rules:      rulesFile,
		messages:   msgs,
		archiveDir: strings.TrimSpace(archiveDir),
	}
}

// SetArchiveDir изменяет папку архива исходников на лету (из настроек web.json).
func (im *Importer) SetArchiveDir(dir string) {
	im.mu.Lock()
	im.archiveDir = strings.TrimSpace(dir)
	im.mu.Unlock()
}

func (im *Importer) archiveDirectory() string {
	im.mu.RLock()
	defer im.mu.RUnlock()
	return im.archiveDir
}

// Import обрабатывает загруженный исходный XLSX по таблице правил tableName
// и сохраняет результат в БД за дату dataDate (формат YYYY-MM-DD).
func (im *Importer) Import(fileName string, data []byte, tableName, dataDate string) (Summary, error) {
	effectiveCfg := im.config.ForTable(tableName)
	table, err := im.rules.Select(effectiveCfg, tableName)
	if err != nil {
		return Summary{}, err
	}

	file, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		return Summary{}, fmt.Errorf("не удалось открыть XLSX: %w", err)
	}
	defer file.Close()

	result, err := processor.Process(file, effectiveCfg, tableName, table, im.messages)
	if err != nil {
		return Summary{}, err
	}

	summary := Summary{
		Table:      tableName,
		Sheet:      effectiveCfg.SourceSheet,
		SourceRows: result.SourceRows,
		Skipped:    result.Skipped,
		Sheets:     make([]string, 0, len(result.Sheets)),
	}

	inputs := make([]store.SheetInput, 0, len(result.Sheets))
	for _, sheet := range result.Sheets {
		summary.Sheets = append(summary.Sheets, sheet.Name)
		inputs = append(inputs, store.SheetInput{
			SheetName: sheet.Name,
			Columns:   sheet.Columns,
			Rows:      sheet.Rows,
			Display:   sheet.Display,
			Dimension: sheet.Dimension,
		})
	}

	if len(inputs) > 0 {
		rows, err := im.store.SaveImport(tableName, dataDate, filepath.Base(fileName), inputs)
		if err != nil {
			return Summary{}, fmt.Errorf("не удалось сохранить результат в БД: %w", err)
		}
		summary.Rows = rows
	}

	if err := im.archive(tableName, dataDate, fileName, data); err != nil {
		log.Printf("не удалось сохранить копию исходного файла: %v", err)
	}

	return summary, nil
}

var unsafeNameChars = regexp.MustCompile(`[^0-9A-Za-zА-Яа-яЁё._-]+`)

func (im *Importer) archive(tableName, dataDate, fileName string, data []byte) error {
	archiveDir := im.archiveDirectory()
	if archiveDir == "" {
		return nil
	}

	safeTable := strings.Trim(unsafeNameChars.ReplaceAllString(tableName, "_"), "_")
	if safeTable == "" {
		safeTable = "table"
	}

	base := filepath.Base(strings.ReplaceAll(fileName, "\\", "/"))
	if base == "." || base == "/" || base == "" {
		base = "source.xlsx"
	}

	dir := filepath.Join(archiveDir, safeTable)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	target := filepath.Join(dir, dataDate+"_"+base)
	return os.WriteFile(target, data, 0o644)
}
