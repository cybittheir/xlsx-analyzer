// Команда xlsx-analyzer — единый веб-сервер: импорт исходных XLSX по правилам
// rules.json, сохранение результатов в SQLite и просмотр аналитики.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"xlsx-analyzer/internal/bootstrap"
	"xlsx-analyzer/internal/config"
	"xlsx-analyzer/internal/importer"
	"xlsx-analyzer/internal/messages"
	"xlsx-analyzer/internal/rules"
	"xlsx-analyzer/internal/settings"
	"xlsx-analyzer/internal/store"
	"xlsx-analyzer/internal/version"
	"xlsx-analyzer/internal/web"
)

const programCopyright = "Copyright © 2026"

func main() {
	showVersion := flag.Bool("version", false, "показать информацию о программе")
	flag.Usage = printUsage
	flag.Parse()

	if *showVersion {
		fmt.Printf("%s\n%s\n", version.String(), programCopyright)
		return
	}

	if flag.NArg() > 0 {
		fmt.Fprintln(os.Stderr, "Импорт через параметры командной строки не поддерживается.")
		printUsage()
		os.Exit(2)
	}

	if err := run(); err != nil {
		log.Printf("Ошибка: %v", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Fprintln(os.Stderr, `Использование:
  xlsx-analyzer [--version]

Сервер запускается без аргументов командной строки.
Страница импорта: http://<адрес>:<порт>/import (только с разрешённых IP).
Аналитика:        http://<адрес>:<порт>/

Файлы конфигурации:
  config.json    — поля и колонки исходных таблиц
  rules.json     — таблицы импорта и правила аналитики (компоновки 2D)
  web.json       — адрес сервера, БД, архив, список IP для импорта
  messages.json  — тексты сообщений

Настройки веб-сервера можно менять на странице /import (раздел «Настройки веб-сервера»).`)
}

func run() error {
	if err := bootstrap.EnsureDefaultFiles(); err != nil {
		return err
	}

	msgs := messages.Load(messages.FileName)

	cfg, err := config.Load(config.FileName)
	if err != nil {
		return fmt.Errorf("%s: %w", config.FileName, err)
	}

	rulesFile, err := rules.Load(rules.FileName)
	if err != nil {
		return fmt.Errorf("%s: %w", rules.FileName, err)
	}

	appSettings, err := settings.Load(settings.FileName)
	if err != nil {
		return err
	}
	// Мигрируем настройки из устаревшего analyze.json в web.json.
	if _, statErr := os.Stat(settings.FileName); os.IsNotExist(statErr) {
		if _, legacyErr := os.Stat(settings.LegacyFileName); legacyErr == nil {
			if saveErr := settings.Save(settings.FileName, appSettings); saveErr != nil {
				log.Printf("не удалось перенести настройки в %s: %v", settings.FileName, saveErr)
			} else {
				log.Printf("Настройки перенесены из %s в %s", settings.LegacyFileName, settings.FileName)
			}
		}
	}

	// Проверяем согласованность правил и конфигурации заранее, чтобы ошибки
	// в отдельной таблице были видны при запуске.
	for name := range rulesFile.Tables {
		effective := cfg.ForTable(name)
		if _, err := rulesFile.Select(effective, name); err != nil {
			log.Printf("ПРЕДУПРЕЖДЕНИЕ: таблица правил %q: %v", name, err)
		}
	}
	for name, table := range rulesFile.Analytics {
		effective := cfg.ForTable(table.SourceTable)
		if _, err := rulesFile.SelectAnalytics(effective, name); err != nil {
			log.Printf("ПРЕДУПРЕЖДЕНИЕ: правила аналитики %q: %v", name, err)
		}
	}

	st, err := store.Open(appSettings.Database)
	if err != nil {
		return fmt.Errorf("SQLite: %w", err)
	}
	defer st.Close()

	imp := importer.New(st, cfg, rulesFile, msgs, appSettings.ArchiveDir)

	server, err := web.New(st, appSettings, cfg, rulesFile, imp)
	if err != nil {
		return err
	}

	httpServer := &http.Server{
		Addr:              appSettings.Listen,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       5 * time.Minute,
		WriteTimeout:      5 * time.Minute,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		log.Printf("XLSX Analyzer %s", version.Short())
		log.Printf("Сервер запущен: http://%s", appSettings.Listen)
		log.Printf("Аналитика: /, импорт: /import (разрешённые IP: %v)", appSettings.ImportAllowedIPs)
		log.Printf("База данных: %s", appSettings.Database)
		errCh <- httpServer.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		log.Println("Остановка сервера...")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			return err
		}
		return nil
	}
}
