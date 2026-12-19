// Package config загружает и проверяет конфигурацию обработки XLSX (config.json).
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

const (
	FileName        = "config.json"
	ExampleFileName = "config.jsonc"
	SourceSheet     = "Sheet1"
	ListSeparator   = ","
)

// TimeFields связывает внутренние роли периода с именами полей.
type TimeFields struct {
	Begin     string `json:"begin"`
	Intervals string `json:"intervals"`
}

// TableConfig позволяет переопределить настройки для конкретной таблицы правил
// (например, если один и тот же логический набор полей в разных отчётах
// называется по-разному).
type TableConfig struct {
	SourceSheet string            `json:"source_sheet,omitempty"`
	Fields      map[string]string `json:"fields,omitempty"`
}

// Config — основная конфигурация обработки.
type Config struct {
	OutputSuffix    string `json:"output_suffix,omitempty"`
	ProcessedSuffix string `json:"processed_suffix,omitempty"`
	AddDate         *bool  `json:"add_date,omitempty"`

	OutboxDir    string `json:"outbox_dir,omitempty"`
	ProcessedDir string `json:"processed_dir,omitempty"`

	SourceSheet string            `json:"source_sheet"`
	Fields      map[string]string `json:"fields"`
	Columns     map[string]string `json:"-"`

	TimeFields    TimeFields             `json:"time_fields"`
	DateLayouts   []string               `json:"date_layouts"`
	ListSeparator string                 `json:"list_separator"`
	Tables        map[string]TableConfig `json:"tables,omitempty"`

	// PauseBeforeExit оставлен для обратной совместимости со старыми config.json,
	// в серверном режиме не используется.
	PauseBeforeExit bool `json:"pause_before_exit,omitempty"`
}

// Default возвращает конфигурацию по умолчанию.
func Default() Config {
	return Config{
		OutboxDir:    "outbox",
		ProcessedDir: "processed",
		SourceSheet:  SourceSheet,
		Fields:       map[string]string{},
		DateLayouts: []string{
			"2006-01-02 15:04:05",
			"02.01.2006 15:04:05",
			"2006-01-02",
			"02.01.2006",
		},
		ListSeparator: ListSeparator,
		Tables:        map[string]TableConfig{},
	}
}

// Load читает config.json.
func Load(path string) (Config, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("не удалось прочитать файл: %w", err)
	}

	var cfg Config
	if err := json.Unmarshal(content, &cfg); err != nil {
		return Config{}, fmt.Errorf("не удалось разобрать JSON: %w", err)
	}

	applyDefaults(&cfg)

	if err := Validate(cfg); err != nil {
		return Config{}, err
	}

	return cfg, nil
}

func applyDefaults(cfg *Config) {
	if cfg.OutboxDir == "" {
		cfg.OutboxDir = "outbox"
	}
	if cfg.ProcessedDir == "" {
		cfg.ProcessedDir = "processed"
	}
	if cfg.AddDate == nil {
		addDate := true
		cfg.AddDate = &addDate
	}
	if cfg.SourceSheet == "" {
		cfg.SourceSheet = SourceSheet
	}
	if cfg.ListSeparator == "" {
		cfg.ListSeparator = ListSeparator
	}
	if len(cfg.DateLayouts) == 0 {
		cfg.DateLayouts = Default().DateLayouts
	}
	if cfg.Fields == nil {
		cfg.Fields = make(map[string]string)
	}
	if cfg.Tables == nil {
		cfg.Tables = make(map[string]TableConfig)
	}
}

// AddDateEnabled сообщает, нужно ли добавлять дату к именам файлов.
func (cfg Config) AddDateEnabled() bool {
	if cfg.AddDate == nil {
		return true
	}
	return *cfg.AddDate
}

// ForTable возвращает копию конфигурации с учётом переопределений для таблицы правил.
func (cfg Config) ForTable(tableName string) Config {
	override, ok := cfg.Tables[tableName]
	if !ok {
		return cfg
	}

	result := cfg
	result.Fields = make(map[string]string, len(cfg.Fields)+len(override.Fields))
	for k, v := range cfg.Fields {
		result.Fields[k] = v
	}
	for k, v := range override.Fields {
		result.Fields[k] = v
	}
	if strings.TrimSpace(override.SourceSheet) != "" {
		result.SourceSheet = override.SourceSheet
	}
	result.Columns = nil
	return result
}

// Validate проверяет конфигурацию.
func Validate(cfg Config) error {
	if len(cfg.Fields) == 0 {
		return fmt.Errorf("в config.json не задано ни одного поля в секции fields")
	}

	if err := validateFields(cfg.Fields); err != nil {
		return err
	}

	for tableName := range cfg.Tables {
		override := cfg.Tables[tableName]
		if err := validateFields(cfg.ForTable(tableName).Fields); err != nil {
			return fmt.Errorf("tables.%s: %w", tableName, err)
		}
		for field, header := range override.Fields {
			if strings.TrimSpace(field) == "" {
				return fmt.Errorf("tables.%s: задано пустое имя поля", tableName)
			}
			if strings.TrimSpace(header) == "" {
				return fmt.Errorf("tables.%s: поле %q не связано с заголовком колонки", tableName, field)
			}
		}
	}

	if err := validateTimeField(cfg, cfg.TimeFields.Begin, "time_fields.begin"); err != nil {
		return err
	}
	if err := validateTimeField(cfg, cfg.TimeFields.Intervals, "time_fields.intervals"); err != nil {
		return err
	}

	return nil
}

func validateFields(fields map[string]string) error {
	usedHeaders := make(map[string]string)

	for field, header := range fields {
		if strings.TrimSpace(field) == "" {
			return fmt.Errorf("в fields задано пустое имя поля")
		}

		header = strings.TrimSpace(header)
		if header == "" {
			return fmt.Errorf("поле %q не связано с заголовком колонки", field)
		}

		if previousField, ok := usedHeaders[header]; ok {
			return fmt.Errorf(
				"заголовок %q указан для полей %q и %q",
				header, previousField, field,
			)
		}

		usedHeaders[header] = field
	}

	return nil
}

func validateTimeField(cfg Config, fieldName, roleName string) error {
	if fieldName == "" {
		return nil
	}

	column, ok := cfg.Fields[fieldName]
	if !ok || column == "" {
		return fmt.Errorf("%s указывает на неизвестное поле %q", roleName, fieldName)
	}

	return nil
}

// HasTimeFields определяет, настроены ли поля периода.
func HasTimeFields(cfg Config) bool {
	if cfg.TimeFields.Begin == "" || cfg.TimeFields.Intervals == "" {
		return false
	}

	beginColumn, beginOk := cfg.Fields[cfg.TimeFields.Begin]
	intervalsColumn, intervalsOk := cfg.Fields[cfg.TimeFields.Intervals]

	return beginOk && beginColumn != "" && intervalsOk && intervalsColumn != ""
}
