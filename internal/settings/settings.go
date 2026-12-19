// Package settings загружает и сохраняет настройки веб-сервера (web.json).
package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
)

const (
	// FileName — основной файл настроек сервера.
	FileName = "web.json"
	// LegacyFileName — прежнее имя файла настроек (поддерживается при чтении).
	LegacyFileName = "analyze.json"
)

// Settings — настройки веб-сервера, БД и ограничений импорта.
type Settings struct {
	// Listen — адрес прослушивания. Для доступа к аналитике с любого
	// интерфейса используйте "0.0.0.0:8080" или ":8080".
	Listen string `json:"listen"`

	// Database — путь к файлу SQLite.
	Database string `json:"database"`

	// ArchiveDir — папка для сохранения копий импортированных исходных файлов.
	// Пустое значение отключает архивирование.
	ArchiveDir string `json:"archive_dir"`

	// ImportAllowedIPs — IP-адреса и/или CIDR-подсети, с которых доступны
	// страница импорта, API импорта и изменение настроек.
	ImportAllowedIPs []string `json:"import_allowed_ips"`

	// MaxUploadMB — максимальный размер загружаемого XLSX в мегабайтах.
	MaxUploadMB int64 `json:"max_upload_mb"`
}

// Default возвращает настройки по умолчанию.
func Default() Settings {
	return Settings{
		Listen:           "0.0.0.0:8080",
		Database:         "data/analyzer.db",
		ArchiveDir:       "archive",
		ImportAllowedIPs: []string{"127.0.0.1", "::1"},
		MaxUploadMB:      64,
	}
}

// Load читает web.json. Если файла нет, пробует устаревший analyze.json,
// а затем возвращает настройки по умолчанию.
func Load(path string) (Settings, error) {
	if path == "" {
		path = FileName
	}

	content, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) && path == FileName {
		if legacy, legacyErr := os.ReadFile(LegacyFileName); legacyErr == nil {
			content = legacy
			err = nil
		}
	}
	if errors.Is(err, os.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return Settings{}, fmt.Errorf("не удалось прочитать %s: %w", path, err)
	}

	var loaded Settings
	if err := json.Unmarshal(content, &loaded); err != nil {
		return Settings{}, fmt.Errorf("не удалось разобрать %s: %w", path, err)
	}

	normalized := Normalize(loaded)
	if err := normalized.Validate(); err != nil {
		return Settings{}, fmt.Errorf("%s: %w", path, err)
	}

	return normalized, nil
}

// Normalize подставляет значения по умолчанию для незаполненных полей.
func Normalize(loaded Settings) Settings {
	defaults := Default()

	if strings.TrimSpace(loaded.Listen) == "" {
		loaded.Listen = defaults.Listen
	}
	if strings.TrimSpace(loaded.Database) == "" {
		loaded.Database = defaults.Database
	}
	if loaded.ImportAllowedIPs == nil {
		loaded.ImportAllowedIPs = defaults.ImportAllowedIPs
	}
	if loaded.MaxUploadMB <= 0 {
		loaded.MaxUploadMB = defaults.MaxUploadMB
	}
	return loaded
}

// Save проверяет и атомарно сохраняет настройки в файл.
func Save(path string, s Settings) error {
	if path == "" {
		path = FileName
	}

	s = Normalize(s)
	s.ImportAllowedIPs = normalizeIPList(s.ImportAllowedIPs)
	if err := s.Validate(); err != nil {
		return err
	}

	payload, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	payload = append(payload, '\n')

	dir := filepath.Dir(path)
	if dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("не удалось создать папку %s: %w", dir, err)
		}
	}

	temp := path + ".tmp"
	if err := os.WriteFile(temp, payload, 0o644); err != nil {
		return fmt.Errorf("не удалось записать %s: %w", temp, err)
	}
	if err := os.Rename(temp, path); err != nil {
		_ = os.Remove(temp)
		return fmt.Errorf("не удалось сохранить %s: %w", path, err)
	}
	return nil
}

func normalizeIPList(entries []string) []string {
	result := make([]string, 0, len(entries))
	for _, entry := range entries {
		if trimmed := strings.TrimSpace(entry); trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}

// Validate проверяет корректность настроек.
func (s Settings) Validate() error {
	if strings.TrimSpace(s.Listen) == "" {
		return fmt.Errorf("listen: пустой адрес прослушивания")
	}
	if _, _, err := net.SplitHostPort(s.Listen); err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	if strings.TrimSpace(s.Database) == "" {
		return fmt.Errorf("database: пустой путь к базе данных")
	}
	if s.MaxUploadMB <= 0 {
		return fmt.Errorf("max_upload_mb: должно быть положительным числом")
	}
	for _, entry := range s.ImportAllowedIPs {
		if _, err := parseAllowedEntry(entry); err != nil {
			return fmt.Errorf("import_allowed_ips: %w", err)
		}
	}
	return nil
}

// AllowsImport сообщает, разрешён ли импорт с указанного IP-адреса.
func (s Settings) AllowsImport(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}

	for _, entry := range s.ImportAllowedIPs {
		allowed, err := parseAllowedEntry(entry)
		if err != nil {
			continue
		}
		if allowed.Contains(ip) {
			return true
		}
	}

	return false
}

func parseAllowedEntry(entry string) (*net.IPNet, error) {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return nil, fmt.Errorf("пустая запись")
	}

	if strings.Contains(entry, "/") {
		_, network, err := net.ParseCIDR(entry)
		if err != nil {
			return nil, fmt.Errorf("некорректная подсеть %q", entry)
		}
		return network, nil
	}

	ip := net.ParseIP(entry)
	if ip == nil {
		return nil, fmt.Errorf("некорректный IP-адрес %q", entry)
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}

	if v4 := ip.To4(); v4 != nil {
		return &net.IPNet{IP: v4, Mask: net.CIDRMask(32, 32)}, nil
	}
	return &net.IPNet{IP: ip, Mask: net.CIDRMask(128, 128)}, nil
}
