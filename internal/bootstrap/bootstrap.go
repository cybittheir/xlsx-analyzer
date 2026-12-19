// Package bootstrap создаёт отсутствующие файлы конфигурации по умолчанию.
package bootstrap

import (
	_ "embed"
	"fmt"
	"os"

	"xlsx-analyzer/internal/config"
	"xlsx-analyzer/internal/messages"
	"xlsx-analyzer/internal/rules"
	"xlsx-analyzer/internal/settings"
)

type defaultFile struct {
	path    string
	content string
}

var defaultFiles = []defaultFile{
	{config.FileName, defaultConfig},
	{config.ExampleFileName, defaultConfigExample},
	{rules.FileName, defaultRules},
	{messages.FileName, defaultMessagesJSON},
	{settings.FileName, defaultSettings},
}

// EnsureDefaultFiles создаёт отсутствующие файлы конфигурации.
// Существующие файлы не изменяются.
func EnsureDefaultFiles() error {
	for _, file := range defaultFiles {
		if _, err := os.Stat(file.path); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("%s: %w", file.path, err)
		}

		// Если web.json ещё нет, но есть устаревший analyze.json, не создаём
		// web.json по умолчанию — настройки будут прочитаны из analyze.json
		// и перенесены в web.json при запуске.
		if file.path == settings.FileName {
			if _, legacyErr := os.Stat(settings.LegacyFileName); legacyErr == nil {
				continue
			}
		}

		if err := os.WriteFile(file.path, []byte(file.content), 0o644); err != nil {
			return fmt.Errorf("не удалось создать %s: %w", file.path, err)
		}
		fmt.Println("Создан файл конфигурации:", file.path)
	}
	return nil
}

const defaultConfig = `{
  "source_sheet": "Данные",
  "fields": {
    "recorder": "IP-адрес рекордера",
    "camera": "Название камеры",
    "archiveLength": "Глубина архива(в часах)",
    "operator": "Состояние трансляции",
    "condition": "Состояние записи архива",
    "begin_Time": "Дата начала архива",
    "intervals": "Доступные периоды записи",
    "periods": "Количество периодов записи",
    "duration": "Продолжительность записи(в минутах)",
    "available": "Доступность архива в %"
  },
  "time_fields": {
    "begin": "begin_Time",
    "intervals": "intervals"
  },
  "date_layouts": [
    "2006-01-02 15:04:05",
    "02.01.2006 15:04:05",
    "2006-01-02",
    "02.01.2006"
  ],
  "list_separator": ",",
  "tables": {
    "vservers": {
      "source_sheet": "Данные",
      "fields": {
        "vServer": "videoServer",
        "cameras": "name"
      }
    }
  }
}
`

const defaultConfigExample = `{
  // Имя листа исходной книги (можно переопределить в tables.<имя>.source_sheet).
  "source_sheet": "Данные",

  // Соответствие логических полей (используются в rules.json)
  // и реальных заголовков колонок исходного XLSX.
  "fields": {
    "recorder": "IP-адрес рекордера",
    "camera": "Название камеры"
  },

  // Поля периода необязательны. Здесь указываются имена полей из fields.
  "time_fields": {
    "begin": "",
    "intervals": ""
  },

  // Поддерживаемые форматы дат.
  "date_layouts": [
    "2006-01-02 15:04:05",
    "02.01.2006 15:04:05",
    "2006-01-02",
    "02.01.2006"
  ],

  // Разделитель нескольких временных отрезков.
  "list_separator": ",",

  // Переопределения полей и листа для конкретных таблиц импорта.
  "tables": {
    "vservers": {
      "source_sheet": "Данные",
      "fields": {
        "vServer": "videoServer",
        "cameras": "name"
      }
    }
  }
}
`

//go:embed default_rules.json
var defaultRules string

const defaultMessagesJSON = `{
  "usage": "Использование:\n  xlsx-analyzer [--version]\n\nСервер запускается без аргументов командной строки.\nНастройки: config.json, rules.json, web.json, messages.json",
  "program_info": "{name}\nВерсия: {version}\nСборка: {build}\n{copyright}"
}
`

const defaultSettings = `{
  "listen": "0.0.0.0:8080",
  "database": "data/analyzer.db",
  "archive_dir": "archive",
  "import_allowed_ips": ["127.0.0.1", "::1"],
  "max_upload_mb": 64
}
`
