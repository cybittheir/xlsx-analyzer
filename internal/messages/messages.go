package messages

import (
	"encoding/json"
	"os"
	"strings"
)

type Messages map[string]string

const FileName = "messages.json"

var defaultMessages = Messages{
	"program_info": "{name}\nВерсия: {version}\nСборка: {build}\n{copyright}",

	"usage": `Использование:

  xlsx-analyzer [--version]

Сервер запускается без аргументов командной строки.
Импорт исходных XLSX выполняется через веб-страницу /import.

Конфигурация:
  config.json      Соответствие полей и колонок исходной таблицы
  rules.json       Правила создания листов и условия отбора
  web.json         Настройки сервера, БД, архива и доступа к импорту
  messages.json    Тексты сообщений`,

	"invalid_arguments":   "Неверное количество аргументов.",
	"config_error":        "Ошибка файла конфигурации {file}: {error}",
	"config_invalid":      "Некорректная конфигурация: {error}",
	"rules_error":         "Ошибка файла правил {file}: {error}",
	"input_unavailable":   "Исходный файл недоступен: {error}",
	"input_open_failed":   "Не удалось открыть исходный файл {file}.",
	"sheet_read_failed":   "Не удалось прочитать лист {sheet}.",
	"no_data_rows":        "В исходной таблице нет строк с данными.",
	"period_failed":       "Не удалось определить исследуемый период.",
	"sheet_create_failed": "Не удалось создать лист {sheet}: {error}",
	"sheet_rename_failed": "Не удалось переименовать лист {sheet}: {error}",
	"save_failed":         "Не удалось сохранить результат {file}: {error}",
	"no_rules":            "В rules.json не задано ни одного правила.",
	"file_create_failed":  "Не удалось создать файл {file}: {error}",
	"file_backup_failed":  "Не удалось переименовать файл {file} в {backup}: {error}",
	"file_backed_up":      "Существующий файл {file} переименован в {backup}",

	"config_created":           "Создан файл конфигурации: {file}",
	"rules_created":            "Создан файл правил: {file}",
	"messages_created":         "Создан файл сообщений: {file}",
	"config_loaded":            "Конфигурация: {file}",
	"input_file":               "Исходный файл: {file}",
	"source_sheet":             "Лист: {sheet}",
	"rows_read":                "Прочитано строк с данных: {count}",
	"period_found":             "Исследуемый период: {start} — {end}",
	"intervals_found":          "Найдено временных отрезков: {count}",
	"column_stats":             "Колонка {column}: значений {total}, распознано {parsed}",
	"expected_date_formats":    "Ожидаемые форматы дат: {formats}",
	"expected_interval":        "Ожидаемый формат одного отрезка: {format}.",
	"interval_separator_label": "разделитель",
	"unparsed_values":          "Примеры нераспознанных значений {column}: {values}",
	"sheet_written":            "Лист {sheet}: записано строк: {count}",
	"sheet_skipped":            "Лист \"{sheet}\": строк не выбрано, лист не создан.",
	"no_sheets_created":        "Ни для одного правила не выбрано ни одной строки. Итоговый файл не будет содержать листов результата.",
	"saving_output":            "Сохранение результата: {file}",
	"processing_completed":     "Обработка успешно завершена",

	"unused_column":                 "ПРЕДУПРЕЖДЕНИЕ: колонка \"{column}\" ({cell}) объявлена в config.json, но не используется ни в одной таблице rules.json.",
	"unknown_field":                 "ОШИБКА: поле \"{field}\" используется в rules.json, но не задано в config.json.",
	"unknown_condition_type":        "ОШИБКА: неизвестный тип условия \"{type}\" в правиле \"{rule}\".",
	"invalid_logic":                 "ОШИБКА: неверная логика \"{logic}\" в правиле \"{rule}\". Допустимые значения: all, any.",
	"time_rule_without_time_fields": "ОШИБКА: правило \"{rule}\" использует условие \"{condition}\", но колонки времени не заданы в config.json.",
	"pause_before_exit":             "Нажмите Enter для выхода...",

	"period_no_dates":         "Не найдено корректных дат: begin_time={begin}, intervals={intervals}.",
	"period_no_start":         "Не найдено корректных дат начала в колонке {column}.",
	"period_no_end":           "Не найдено корректных дат окончания в колонке {column}.",
	"period_end_before_start": "Дата конца периода раньше даты начала периода.",
	"unexpected_error":        "Неожиданная ошибка: {error}.",
	"period_not_determined":   "ПРЕДУПРЕЖДЕНИЕ: период не определён: в полях \"{begin}\" и \"{intervals}\" не найдено корректных дат. Правила периода будут пропущены.",

	"time_rule_skipped_no_period": "Лист \"{sheet}\": правило требует период, но период не определён. Лист не создан.",
}

func Default() Messages {
	result := make(Messages, len(defaultMessages))
	for key, value := range defaultMessages {
		result[key] = value
	}
	return result
}

func Load(path string) Messages {
	result := Default()
	if _, err := os.Stat(path); err != nil {
		return result
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return result
	}
	var custom Messages
	if err := json.Unmarshal(content, &custom); err != nil {
		return result
	}
	for key, value := range custom {
		result[key] = value
	}
	return result
}

func Get(messages Messages, key string, params map[string]string) string {
	text, ok := messages[key]
	if !ok {
		text = defaultMessages[key]
	}
	for param, value := range params {
		text = strings.ReplaceAll(text, "{"+param+"}", value)
	}
	return text
}
