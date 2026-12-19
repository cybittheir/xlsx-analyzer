// Package web реализует HTTP-сервер: аналитику (доступна всем), импорт
// исходных XLSX и управление настройками (доступны только с разрешённых IP).
package web

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/xuri/excelize/v2"

	"xlsx-analyzer/internal/analytics"
	"xlsx-analyzer/internal/config"
	"xlsx-analyzer/internal/importer"
	"xlsx-analyzer/internal/rules"
	"xlsx-analyzer/internal/settings"
	"xlsx-analyzer/internal/store"
	"xlsx-analyzer/internal/version"
)

//go:embed assets/*.html
var assetsFS embed.FS

// Server — HTTP-сервер приложения.
type Server struct {
	store        *store.Store
	mu           sync.RWMutex
	settings     settings.Settings
	settingsPath string
	config       config.Config
	rules        rules.Rules
	importer     *importer.Importer
	indexHTML    string
	importHTML   string
}

// New создаёт сервер.
func New(
	st *store.Store,
	s settings.Settings,
	cfg config.Config,
	rulesFile rules.Rules,
	imp *importer.Importer,
) (*Server, error) {
	indexHTML, err := assetsFS.ReadFile("assets/index.html")
	if err != nil {
		return nil, err
	}
	importHTML, err := assetsFS.ReadFile("assets/import.html")
	if err != nil {
		return nil, err
	}

	return &Server{
		store:        st,
		settings:     settings.Normalize(s),
		settingsPath: settings.FileName,
		config:       cfg,
		rules:        rulesFile,
		importer:     imp,
		indexHTML:    string(indexHTML),
		importHTML:   string(importHTML),
	}, nil
}

// Handler возвращает маршрутизатор со всеми маршрутами.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Аналитика — доступна с любого IP.
	mux.HandleFunc("GET /", s.handleIndex)
	mux.HandleFunc("GET /api/info", s.handleInfo)
	mux.HandleFunc("GET /api/analytics", s.handleAnalytics)
	mux.HandleFunc("GET /api/datasets", s.handleDatasets)
	mux.HandleFunc("GET /api/data", s.handleData)

	// Импорт и настройки — только с разрешённых IP.
	mux.Handle("GET /import", s.requireImportIP(http.HandlerFunc(s.handleImportPage)))
	mux.Handle("GET /api/tables", s.requireImportIP(http.HandlerFunc(s.handleTables)))
	mux.Handle("POST /api/preview", s.requireImportIP(http.HandlerFunc(s.handlePreview)))
	mux.Handle("POST /api/import", s.requireImportIP(http.HandlerFunc(s.handleImport)))
	mux.Handle("GET /api/storage", s.requireImportIP(http.HandlerFunc(s.handleStorage)))
	mux.Handle("POST /api/cleanup", s.requireImportIP(http.HandlerFunc(s.handleCleanup)))
	mux.Handle("GET /api/settings", s.requireImportIP(http.HandlerFunc(s.handleGetSettings)))
	mux.Handle("PUT /api/settings", s.requireImportIP(http.HandlerFunc(s.handleUpdateSettings)))

	return securityHeaders(mux)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) currentSettings() settings.Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.settings
}

func (s *Server) maxUploadBytes() int64 {
	maxUpload := s.currentSettings().MaxUploadMB * 1024 * 1024
	if maxUpload <= 0 {
		return 64 * 1024 * 1024
	}
	return maxUpload
}

func clientIP(r *http.Request) net.IP {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err != nil {
		host = strings.TrimSpace(r.RemoteAddr)
	}
	return net.ParseIP(host)
}

func (s *Server) canImport(r *http.Request) bool {
	return s.currentSettings().AllowsImport(clientIP(r))
}

func (s *Server) requireImportIP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.canImport(r) {
			http.Error(w, "Доступ к импорту с вашего IP-адреса запрещён.", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}

	link := ""
	if s.canImport(r) {
		link = `<a class="import-link" href="/import">Импорт</a>`
	}
	page := strings.Replace(s.indexHTML, "<!--IMPORT_LINK-->", link, 1)
	page = strings.ReplaceAll(page, "<!--VERSION-->", version.Current().Full)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, page)
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{
		"can_import": s.canImport(r),
		"version":    version.Current(),
	})
}

func (s *Server) handleImportPage(w http.ResponseWriter, r *http.Request) {
	page := strings.ReplaceAll(s.importHTML, "<!--VERSION-->", version.Current().Full)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, page)
}

type tableOption struct {
	ID          string `json:"id"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	SourceSheet string `json:"source_sheet"`
	Rules       int    `json:"rules"`
}

func (s *Server) handleTables(w http.ResponseWriter, r *http.Request) {
	ids := make([]string, 0, len(s.rules.Tables))
	for id := range s.rules.Tables {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	result := make([]tableOption, 0, len(ids))
	for _, id := range ids {
		table := s.rules.Tables[id]
		result = append(result, tableOption{
			ID:          id,
			Title:       table.Title,
			Description: table.Description,
			SourceSheet: s.config.ForTable(id).SourceSheet,
			Rules:       len(table.Rules),
		})
	}
	writeJSON(w, result)
}

func (s *Server) handleAnalytics(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, analytics.List(s.rules))
}

// datasetView — элемент списка «Наборы данных» в аналитике.
// Для обычных сохранённых 2D-наборов AnalyticsRules пусто, а ID — id набора.
// Для скомпонованных таблиц ID — id исходной 3D-базы, AnalyticsRules — id
// правил аналитики, Sheet — имя листа, скомпонованного из правил.
type datasetView struct {
	Key            string         `json:"key"`
	ID             int64          `json:"id"`
	Table          string         `json:"table"`
	Sheet          string         `json:"sheet"`
	Title          string         `json:"title"`
	Dimension      int            `json:"dimension"`
	Columns        []string       `json:"columns"`
	Rule           *rules.Display `json:"rule,omitempty"`
	DatesCount     int            `json:"dates_count"`
	AnalyticsRules string         `json:"analytics_rules,omitempty"`
}

func (s *Server) selectAnalytics(id string) (rules.AnalyticsTable, config.Config, error) {
	raw, ok := s.rules.Analytics[id]
	if !ok {
		return rules.AnalyticsTable{}, config.Config{}, fmt.Errorf("набор правил аналитики %q не найден", id)
	}
	cfg := s.config.ForTable(strings.TrimSpace(raw.SourceTable))
	table, err := s.rules.SelectAnalytics(cfg, id)
	if err != nil {
		return rules.AnalyticsTable{}, config.Config{}, err
	}
	return table, cfg, nil
}

func (s *Server) isCubeBase(ds store.DatasetInfo) bool {
	if ds.Dimension != 3 {
		return false
	}
	for _, table := range s.rules.Analytics {
		if strings.TrimSpace(table.SourceTable) == ds.TableID {
			return true
		}
	}
	return false
}

func storedDatasetView(ds store.DatasetInfo) datasetView {
	return datasetView{
		Key:        fmt.Sprintf("stored:%d", ds.ID),
		ID:         ds.ID,
		Table:      ds.TableID,
		Sheet:      ds.SheetName,
		Title:      ds.Title,
		Dimension:  ds.Dimension,
		Columns:    ds.Columns,
		Rule:       ds.Rule,
		DatesCount: ds.DatesCount,
	}
}

func (s *Server) handleDatasets(w http.ResponseWriter, r *http.Request) {
	datasets, err := s.store.ListDatasets()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	rulesID := strings.TrimSpace(r.URL.Query().Get("rules"))
	views := make([]datasetView, 0, len(datasets))

	if rulesID == "" {
		for _, ds := range datasets {
			views = append(views, storedDatasetView(ds))
		}
		writeJSON(w, views)
		return
	}

	ruleSet, _, err := s.selectAnalytics(rulesID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Скомпонованные таблицы описываются по метаданным правил и наборов,
	// без чтения строк и вычислений: список доступен сразу, а содержимое
	// выбранного листа компонуется отдельным запросом /api/data.
	source := s.rules.Tables[ruleSet.SourceTable]
	for _, meta := range analytics.Describe(ruleSet, source, datasets) {
		views = append(views, datasetView{
			Key:            fmt.Sprintf("analytics:%d:%s:%s", meta.SourceDatasetID, rulesID, meta.Sheet),
			ID:             meta.SourceDatasetID,
			Table:          ruleSet.SourceTable,
			Sheet:          meta.Sheet,
			Title:          meta.Title,
			Dimension:      2,
			Columns:        meta.Columns,
			Rule:           meta.Rule,
			DatesCount:     meta.DatesCount,
			AnalyticsRules: rulesID,
		})
	}
	for _, ds := range datasets {
		// 3D-база, для которой есть правила аналитики, показывается только
		// в виде скомпонованных 2D-таблиц.
		if s.isCubeBase(ds) {
			continue
		}
		views = append(views, storedDatasetView(ds))
	}

	writeJSON(w, views)
}

type dataResponse struct {
	Dataset        string         `json:"dataset"`
	Title          string         `json:"title"`
	Table          string         `json:"table"`
	Sheet          string         `json:"sheet"`
	Dimension      int            `json:"dimension"`
	Columns        []string       `json:"columns"`
	Rule           *rules.Display `json:"rule,omitempty"`
	Dates          []string       `json:"dates"`
	Objects        []string       `json:"objects"`
	Values         [][]any        `json:"values"`
	AnalyticsRules string         `json:"analytics_rules,omitempty"`
	// AllDates — все доступные даты набора данных (для перехода по окну).
	AllDates []string `json:"all_dates,omitempty"`
	// PreviousValues — значения за дату перед окном просмотра.
	PreviousValues []any `json:"previous_values,omitempty"`
}

func (s *Server) handleData(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("dataset")), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "некорректный идентификатор набора данных", http.StatusBadRequest)
		return
	}

	rulesID := strings.TrimSpace(r.URL.Query().Get("rules"))
	if rulesID != "" {
		s.handleComposedData(w, r, id, rulesID)
		return
	}

	table, err := s.store.Table2D(id)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			http.Error(w, "набор данных не найден", http.StatusNotFound)
		case errors.Is(err, store.ErrUnsupportedDimension):
			dim := table.Dataset.Dimension
			if dim == 3 {
				http.Error(w, "Просмотр 3D-набора возможен через правила аналитики.", http.StatusNotImplemented)
			} else {
				http.Error(w, fmt.Sprintf("Просмотр таблиц размерности %d пока не реализован.", dim), http.StatusNotImplemented)
			}
		default:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}

	from, days, ok := viewParams(w, r)
	if !ok {
		return
	}
	window, start, _, err := analytics.SelectWindow(table.Dates, from, days)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	values := make([][]any, len(table.Values))
	var previousValues []any
	if start > 0 {
		previousValues = make([]any, len(table.Values))
		for i, row := range table.Values {
			if start-1 < len(row) {
				previousValues[i] = row[start-1]
			}
			end := start + len(window)
			if end > len(row) {
				end = len(row)
			}
			if start <= len(row) {
				values[i] = append([]any(nil), row[start:end]...)
			}
		}
	} else {
		for i, row := range table.Values {
			end := len(window)
			if end > len(row) {
				end = len(row)
			}
			values[i] = append([]any(nil), row[:end]...)
		}
	}

	writeJSON(w, dataResponse{
		Dataset:        table.Dataset.Title,
		Title:          table.Dataset.Title,
		Table:          table.Dataset.TableID,
		Sheet:          table.Dataset.SheetName,
		Dimension:      table.Dataset.Dimension,
		Columns:        table.Dataset.Columns,
		Rule:           table.Rule,
		Dates:          window,
		Objects:        table.Objects,
		Values:         values,
		AllDates:       table.Dates,
		PreviousValues: previousValues,
	})
}

// viewParams разбирает параметры окна просмотра from и days из запроса.
// При ошибке записывает ответ 400 и возвращает ok=false.
func viewParams(w http.ResponseWriter, r *http.Request) (from string, days int, ok bool) {
	from = strings.TrimSpace(r.URL.Query().Get("from"))
	if from != "" {
		if _, err := time.Parse("2006-01-02", from); err != nil {
			http.Error(w, "дата начала обзора должна быть в формате ГГГГ-ММ-ДД", http.StatusBadRequest)
			return "", 0, false
		}
	}
	days = analytics.MaxViewDays
	if raw := strings.TrimSpace(r.URL.Query().Get("days")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			http.Error(w, "days должно быть положительным числом", http.StatusBadRequest)
			return "", 0, false
		}
		if n < days {
			days = n
		}
	}
	return from, days, true
}

func (s *Server) handleComposedData(w http.ResponseWriter, r *http.Request, datasetID int64, rulesID string) {
	ruleSet, cfg, err := s.selectAnalytics(rulesID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	sheetName := strings.TrimSpace(r.URL.Query().Get("sheet"))
	if sheetName == "" {
		http.Error(w, "не указан лист правил аналитики (sheet)", http.StatusBadRequest)
		return
	}
	knownSheet := false
	for _, rule := range ruleSet.Rules {
		if strings.TrimSpace(rule.Sheet) == sheetName {
			knownSheet = true
			break
		}
	}
	if !knownSheet {
		http.Error(w, fmt.Sprintf("таблица %q не сформирована правилами аналитики %q (нет подходящих строк)", sheetName, rulesID), http.StatusNotFound)
		return
	}

	from, days, ok := viewParams(w, r)
	if !ok {
		return
	}
	source := s.rules.Tables[ruleSet.SourceTable]

	if r.URL.Query().Get("stream") == "1" {
		p := newNDJSONProgress(w)
		view, err := analytics.ComposeSheet(
			s.store, cfg, rulesID, ruleSet, source, datasetID, sheetName, from, days, p.stage,
		)
		if err != nil {
			p.fail(composedErrorStatus(err), err.Error())
			return
		}
		p.result(composedResponse(view, rulesID, ruleSet.SourceTable))
		return
	}

	view, err := analytics.ComposeSheet(
		s.store, cfg, rulesID, ruleSet, source, datasetID, sheetName, from, days, nil,
	)
	if err != nil {
		http.Error(w, err.Error(), composedErrorStatus(err))
		return
	}
	writeJSON(w, composedResponse(view, rulesID, ruleSet.SourceTable))
}

func composedResponse(view analytics.SheetView, rulesID, sourceTable string) dataResponse {
	return dataResponse{
		Dataset:        view.Title,
		Title:          view.Title,
		Table:          sourceTable,
		Sheet:          view.Sheet,
		Dimension:      2,
		Columns:        view.Columns,
		Rule:           view.Rule,
		Dates:          view.Dates,
		Objects:        view.Objects,
		Values:         view.Values,
		AnalyticsRules: rulesID,
		AllDates:       view.AvailableDates,
		PreviousValues: view.PreviousValues,
	}
}

func composedErrorStatus(err error) int {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, analytics.ErrSheetNotFound):
		return http.StatusNotFound
	case errors.Is(err, analytics.ErrInvalidFrom):
		return http.StatusBadRequest
	default:
		return http.StatusBadRequest
	}
}

// ndjsonProgress отправляет этапы обработки и итог в виде NDJSON-потока:
// строки {"stage":"...","elapsed_ms":...}, затем {"data":{...}} или {"error":"..."}.
type ndjsonProgress struct {
	w       http.ResponseWriter
	flusher http.Flusher
	start   time.Time
	mu      sync.Mutex
}

func newNDJSONProgress(w http.ResponseWriter) *ndjsonProgress {
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	flusher, _ := w.(http.Flusher)
	return &ndjsonProgress{w: w, flusher: flusher, start: time.Now()}
}

func (p *ndjsonProgress) writeLine(payload any) {
	line, err := json.Marshal(payload)
	if err != nil {
		return
	}
	line = append(line, '\n')
	p.mu.Lock()
	defer p.mu.Unlock()
	_, _ = p.w.Write(line)
	if p.flusher != nil {
		p.flusher.Flush()
	}
}

func (p *ndjsonProgress) stage(name string) {
	p.writeLine(map[string]any{
		"stage":      name,
		"elapsed_ms": time.Since(p.start).Milliseconds(),
	})
}

func (p *ndjsonProgress) result(value any) {
	p.writeLine(map[string]any{
		"data":       value,
		"elapsed_ms": time.Since(p.start).Milliseconds(),
	})
}

func (p *ndjsonProgress) fail(status int, message string) {
	p.writeLine(map[string]any{
		"error":      message,
		"status":     status,
		"elapsed_ms": time.Since(p.start).Milliseconds(),
	})
}

type sheetPreview struct {
	Name string     `json:"name"`
	Rows [][]string `json:"rows"`
}

func (s *Server) handlePreview(w http.ResponseWriter, r *http.Request) {
	file, _, cleanup, err := s.readUploadedFile(w, r)
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		return
	}

	f, err := excelize.OpenReader(file)
	if err != nil {
		http.Error(w, "не удалось открыть XLSX: "+err.Error(), http.StatusBadRequest)
		return
	}
	defer f.Close()

	result := make([]sheetPreview, 0)
	for _, sheet := range f.GetSheetList() {
		rows, err := previewSheet(f, sheet, 3)
		if err != nil {
			http.Error(w, "не удалось прочитать лист "+sheet+": "+err.Error(), http.StatusBadRequest)
			return
		}
		result = append(result, sheetPreview{Name: sheet, Rows: rows})
	}

	writeJSON(w, result)
}

func previewSheet(f *excelize.File, sheet string, limit int) ([][]string, error) {
	rowsIt, err := f.Rows(sheet)
	if err != nil {
		return nil, err
	}
	defer rowsIt.Close()

	rows := make([][]string, 0, limit)
	for len(rows) < limit && rowsIt.Next() {
		cols, err := rowsIt.Columns()
		if err != nil {
			return nil, err
		}
		rows = append(rows, trimEmptyCells(cols))
	}
	return rows, rowsIt.Error()
}

func trimEmptyCells(cells []string) []string {
	end := len(cells)
	for end > 0 && strings.TrimSpace(cells[end-1]) == "" {
		end--
	}
	return cells[:end]
}

// readUploadedFile читает поле file из multipart-формы с ограничением размера.
// Возвращает io.Reader, имя файла и функцию очистки временных файлов формы.
func (s *Server) readUploadedFile(w http.ResponseWriter, r *http.Request) (io.Reader, string, func(), error) {
	limit := s.maxUploadBytes()
	r.Body = http.MaxBytesReader(w, r.Body, limit+1024*1024)

	if err := r.ParseMultipartForm(16 * 1024 * 1024); err != nil {
		s.writeUploadError(w, err)
		return nil, "", nil, err
	}
	cleanup := func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "требуется файл XLSX в поле file", http.StatusBadRequest)
		return nil, "", cleanup, err
	}
	cleanupWithClose := func() {
		_ = file.Close()
		cleanup()
	}

	if !strings.EqualFold(filepathExt(header.Filename), ".xlsx") {
		http.Error(w, "поддерживаются только файлы .xlsx", http.StatusBadRequest)
		return nil, "", cleanupWithClose, errors.New("invalid extension")
	}
	if header.Size > limit {
		http.Error(w, fmt.Sprintf("файл слишком большой (лимит %d МБ)", limit/(1024*1024)), http.StatusRequestEntityTooLarge)
		return nil, "", cleanupWithClose, errors.New("file too large")
	}

	return file, header.Filename, cleanupWithClose, nil
}

func filepathExt(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	idx := strings.LastIndex(name, ".")
	if idx < 0 {
		return ""
	}
	return name[idx:]
}

func (s *Server) writeUploadError(w http.ResponseWriter, err error) {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		limit := s.maxUploadBytes()
		http.Error(w, fmt.Sprintf("файл слишком большой (лимит %d МБ)", limit/(1024*1024)), http.StatusRequestEntityTooLarge)
		return
	}
	http.Error(w, "не удалось разобрать форму: "+err.Error(), http.StatusBadRequest)
}

func (s *Server) handleImport(w http.ResponseWriter, r *http.Request) {
	file, fileName, cleanup, err := s.readUploadedFile(w, r)
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		return
	}

	tableName := strings.TrimSpace(r.FormValue("table"))
	if tableName == "" {
		http.Error(w, "не выбрана таблица правил", http.StatusBadRequest)
		return
	}
	if _, ok := s.rules.Tables[tableName]; !ok {
		http.Error(w, "неизвестная таблица правил: "+tableName, http.StatusBadRequest)
		return
	}

	dataDate := strings.TrimSpace(r.FormValue("date"))
	if _, err := time.Parse("2006-01-02", dataDate); err != nil {
		http.Error(w, "дата должна быть в формате ГГГГ-ММ-ДД", http.StatusBadRequest)
		return
	}

	limit := s.maxUploadBytes()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		http.Error(w, "не удалось прочитать файл: "+err.Error(), http.StatusBadRequest)
		return
	}
	if int64(len(data)) > limit {
		http.Error(w, fmt.Sprintf("файл слишком большой (лимит %d МБ)", limit/(1024*1024)), http.StatusRequestEntityTooLarge)
		return
	}

	summary, err := s.importer.Import(fileName, data, tableName, dataDate)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	writeJSON(w, summary)
}

func (s *Server) handleStorage(w http.ResponseWriter, r *http.Request) {
	stats, err := s.store.Stats()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, stats)
}

func (s *Server) handleCleanup(w http.ResponseWriter, r *http.Request) {
	var date string

	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		var payload struct {
			Date string `json:"date"`
		}
		body := http.MaxBytesReader(w, r.Body, 64*1024)
		if err := json.NewDecoder(body).Decode(&payload); err != nil {
			http.Error(w, "не удалось разобрать запрос: "+err.Error(), http.StatusBadRequest)
			return
		}
		date = strings.TrimSpace(payload.Date)
	} else {
		date = strings.TrimSpace(r.FormValue("date"))
	}

	if _, err := time.Parse("2006-01-02", date); err != nil {
		http.Error(w, "дата должна быть в формате ГГГГ-ММ-ДД", http.StatusBadRequest)
		return
	}

	result, err := s.store.DeleteBefore(date)
	if err != nil {
		http.Error(w, "не удалось выполнить очистку: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, result)
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.currentSettings())
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var updated settings.Settings
	body := http.MaxBytesReader(w, r.Body, 256*1024)
	if err := json.NewDecoder(body).Decode(&updated); err != nil {
		http.Error(w, "не удалось разобрать JSON настроек: "+err.Error(), http.StatusBadRequest)
		return
	}

	updated = settings.Normalize(updated)
	if err := settings.Save(s.settingsPath, updated); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// Save нормализует список IP, читаем сохранённое значение обратно.
	saved, err := settings.Load(s.settingsPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	previous := s.currentSettings()
	s.mu.Lock()
	s.settings = saved
	s.mu.Unlock()
	if s.importer != nil {
		s.importer.SetArchiveDir(saved.ArchiveDir)
	}

	restartRequired := make([]string, 0)
	if previous.Listen != saved.Listen {
		restartRequired = append(restartRequired, "listen")
	}
	if previous.Database != saved.Database {
		restartRequired = append(restartRequired, "database")
	}

	writeJSON(w, map[string]any{
		"settings":         saved,
		"restart_required": restartRequired,
		"message":          "Настройки сохранены в " + s.settingsPath + ".",
	})
}

func writeJSON(w http.ResponseWriter, value any) {
	payload, err := json.Marshal(value)
	if err != nil {
		log.Printf("не удалось сериализовать JSON: %v", err)
		http.Error(w, "внутренняя ошибка сериализации", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(payload)
}
