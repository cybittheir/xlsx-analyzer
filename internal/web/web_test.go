package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"xlsx-analyzer/internal/config"
	"xlsx-analyzer/internal/importer"
	"xlsx-analyzer/internal/rules"
	"xlsx-analyzer/internal/settings"
	"xlsx-analyzer/internal/store"
)

func TestImportRestrictedByIPAnalyticsOpen(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	s := settings.Settings{
		Listen:           "127.0.0.1:0",
		Database:         "unused",
		ImportAllowedIPs: []string{"127.0.0.1"},
		MaxUploadMB:      8,
	}
	rulesFile := rules.Rules{Tables: map[string]rules.Table{}}
	imp := importer.New(st, config.Default(), rulesFile, nil, "")

	srv, err := New(st, s, config.Default(), rulesFile, imp)
	if err != nil {
		t.Fatal(err)
	}
	handler := srv.Handler()

	request := func(method, path, remoteAddr string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.RemoteAddr = remoteAddr
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	if rec := request(http.MethodGet, "/import", "10.1.2.3:4000"); rec.Code != http.StatusForbidden {
		t.Fatalf("импорт с чужого IP должен быть запрещён, получен код %d", rec.Code)
	}
	if rec := request(http.MethodPost, "/api/import", "10.1.2.3:4000"); rec.Code != http.StatusForbidden {
		t.Fatalf("API импорта с чужого IP должен быть запрещён, получен код %d", rec.Code)
	}
	if rec := request(http.MethodGet, "/import", "127.0.0.1:4000"); rec.Code != http.StatusOK {
		t.Fatalf("импорт с разрешённого IP должен быть доступен, получен код %d", rec.Code)
	}
	if rec := request(http.MethodGet, "/api/datasets", "10.1.2.3:4000"); rec.Code != http.StatusOK {
		t.Fatalf("аналитика должна быть доступна с любого IP, получен код %d", rec.Code)
	}
	if rec := request(http.MethodGet, "/", "10.1.2.3:4000"); rec.Code != http.StatusOK {
		t.Fatalf("главная страница должна быть доступна с любого IP, получен код %d", rec.Code)
	}
}

func TestStorageCleanupAndSettingsEndpoints(t *testing.T) {
	t.Chdir(t.TempDir())

	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	sheet := store.SheetInput{SheetName: "A", Columns: []string{"k", "v"}, Rows: [][]string{{"x", "1"}}}
	for _, date := range []string{"2026-01-01", "2026-01-02", "2026-01-03"} {
		if _, err := st.SaveImport("t", date, "f.xlsx", []store.SheetInput{sheet}); err != nil {
			t.Fatal(err)
		}
	}

	s := settings.Default()
	s.ImportAllowedIPs = []string{"127.0.0.1"}
	s.Database = "unused"
	rulesFile := rules.Rules{Tables: map[string]rules.Table{}}
	imp := importer.New(st, config.Default(), rulesFile, nil, "")
	srv, err := New(st, s, config.Default(), rulesFile, imp)
	if err != nil {
		t.Fatal(err)
	}
	handler := srv.Handler()

	do := func(method, path, remoteAddr, contentType, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = remoteAddr
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	info := do(http.MethodGet, "/api/info", "10.0.0.1:1234", "", "")
	if info.Code != http.StatusOK || !strings.Contains(info.Body.String(), `"version"`) {
		t.Fatalf("в /api/info нет сведений о версии: %d %s", info.Code, info.Body.String())
	}

	if rec := do(http.MethodGet, "/api/settings", "10.0.0.1:1234", "", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("настройки должны быть закрыты для чужого IP, код %d", rec.Code)
	}
	if rec := do(http.MethodGet, "/api/storage", "10.0.0.1:1234", "", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("хранилище должно быть закрыто для чужого IP, код %d", rec.Code)
	}

	storage := do(http.MethodGet, "/api/storage", "127.0.0.1:1234", "", "")
	var stats store.StorageStats
	if err := json.Unmarshal(storage.Body.Bytes(), &stats); err != nil {
		t.Fatal(err)
	}
	if stats.EarliestDate != "2026-01-01" || stats.LatestDate != "2026-01-03" || stats.Batches != 3 {
		t.Fatalf("некорректная статистика хранилища: %+v", stats)
	}

	cleanup := do(http.MethodPost, "/api/cleanup", "127.0.0.1:1234", "application/json", `{"date":"2026-01-03"}`)
	if cleanup.Code != http.StatusOK {
		t.Fatalf("ошибка очистки: %d %s", cleanup.Code, cleanup.Body.String())
	}
	var result store.CleanupResult
	if err := json.Unmarshal(cleanup.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.DeletedBatches != 2 || result.Stats.EarliestDate != "2026-01-03" {
		t.Fatalf("некорректный результат очистки: %+v", result)
	}

	payload := `{"listen":"127.0.0.1:9999","database":"new.db","archive_dir":"","import_allowed_ips":["10.0.0.5"],"max_upload_mb":16}`
	update := do(http.MethodPut, "/api/settings", "127.0.0.1:1234", "application/json", payload)
	if update.Code != http.StatusOK {
		t.Fatalf("ошибка сохранения настроек: %d %s", update.Code, update.Body.String())
	}
	var updateResp struct {
		Settings        settings.Settings `json:"settings"`
		RestartRequired []string          `json:"restart_required"`
	}
	if err := json.Unmarshal(update.Body.Bytes(), &updateResp); err != nil {
		t.Fatal(err)
	}
	if updateResp.Settings.MaxUploadMB != 16 || len(updateResp.RestartRequired) != 2 {
		t.Fatalf("некорректный ответ сохранения настроек: %+v", updateResp)
	}
	if _, err := os.Stat(settings.FileName); err != nil {
		t.Fatalf("web.json не создан: %v", err)
	}

	// Новый список IP применяется сразу: старый адрес больше не имеет доступа.
	if rec := do(http.MethodGet, "/api/settings", "127.0.0.1:1234", "", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("старый IP должен быть заблокирован после изменения настроек, код %d", rec.Code)
	}
	if rec := do(http.MethodGet, "/api/settings", "10.0.0.5:1234", "", ""); rec.Code != http.StatusOK {
		t.Fatalf("новый IP должен получить доступ к настройкам, код %d", rec.Code)
	}
}

func TestAnalyticsComposeEndpoints(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if _, err := st.SaveImport("cameras", "2026-01-01", "detail.xlsx", []store.SheetInput{{
		SheetName: "Камеры",
		Columns:   []string{"rec", "cam", "periods"},
		Rows: [][]string{
			{"r1", "c1", "1"},
			{"r1", "c2", "2"},
		},
		Dimension: 3,
		Display:   &rules.Display{Label: "Камеры — база 3D", Better: "none"},
	}}); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.Fields = map[string]string{
		"recorder": "rec",
		"camera":   "cam",
		"periods":  "periods",
	}
	rulesFile := rules.Rules{
		Tables: map[string]rules.Table{
			"cameras": {Rules: []rules.Rule{{
				Sheet:     "Камеры",
				Columns:   []string{"recorder", "camera", "periods"},
				Condition: rules.Condition{Type: rules.Always},
				Dimension: 3,
			}}},
		},
		Analytics: map[string]rules.AnalyticsTable{
			"archives": {
				Title:       "Архивы камер",
				SourceTable: "cameras",
				Rules: []rules.Rule{
					{
						Sheet:   "AllRecCameras",
						Columns: []string{"recorder", "camera"},
						Condition: rules.Condition{
							Type:       rules.ObjectCount,
							GroupField: "recorder",
							CountField: "camera",
						},
						Display: &rules.Display{Label: "Все регистраторы", Better: "none"},
					},
					{
						Sheet:   "OverPeriods",
						Columns: []string{"recorder", "camera", "periods"},
						Condition: rules.Condition{
							Logic: "all",
							Conditions: []rules.Condition{
								{Type: rules.ValueGT, Field: "periods", Value: 1},
								{Type: rules.ObjectCount, GroupField: "recorder", CountField: "camera"},
							},
						},
						Display: &rules.Display{Label: "Периоды больше 1", Better: "lower"},
					},
				},
			},
		},
	}

	s := settings.Default()
	s.Database = "unused"
	s.ImportAllowedIPs = []string{"127.0.0.1"}
	imp := importer.New(st, cfg, rulesFile, nil, "")
	srv, err := New(st, s, cfg, rulesFile, imp)
	if err != nil {
		t.Fatal(err)
	}
	handler := srv.Handler()

	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.RemoteAddr = "10.0.0.1:1234"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	storage, err := st.ListDatasets()
	if err != nil || len(storage) != 1 {
		t.Fatalf("ожидалась одна 3D-база: %+v, %v", storage, err)
	}
	cubeID := storage[0].ID

	analyticsResp := get("/api/analytics")
	if analyticsResp.Code != http.StatusOK || !strings.Contains(analyticsResp.Body.String(), `"id":"archives"`) || !strings.Contains(analyticsResp.Body.String(), `"rules":2`) {
		t.Fatalf("некорректный ответ /api/analytics: %d %s", analyticsResp.Code, analyticsResp.Body.String())
	}

	// Без правил аналитики виден сам 3D-набор (с подсказкой выбрать правила).
	plainResp := get("/api/datasets")
	if plainResp.Code != http.StatusOK {
		t.Fatalf("ошибка /api/datasets: %d %s", plainResp.Code, plainResp.Body.String())
	}
	var plain []datasetView
	if err := json.Unmarshal(plainResp.Body.Bytes(), &plain); err != nil {
		t.Fatal(err)
	}
	if len(plain) != 1 || plain[0].Dimension != 3 || plain[0].AnalyticsRules != "" {
		t.Fatalf("без правил аналитики ожидалась 3D-база: %+v", plain)
	}

	// С правилами аналитики 3D-база заменяется скомпонованными 2D-таблицами.
	composedResp := get("/api/datasets?rules=archives")
	if composedResp.Code != http.StatusOK {
		t.Fatalf("ошибка /api/datasets?rules=archives: %d %s", composedResp.Code, composedResp.Body.String())
	}
	var composed []datasetView
	if err := json.Unmarshal(composedResp.Body.Bytes(), &composed); err != nil {
		t.Fatal(err)
	}
	if len(composed) != 2 {
		t.Fatalf("ожидалось 2 скомпонованные таблицы: %+v", composed)
	}
	for _, view := range composed {
		if view.Dimension != 2 || view.AnalyticsRules != "archives" || view.ID != cubeID || view.DatesCount != 1 {
			t.Fatalf("некорректное описание скомпонованной таблицы: %+v", view)
		}
	}
	if composed[0].Sheet != "AllRecCameras" || composed[0].Title != "Все регистраторы" {
		t.Fatalf("некорректная первая таблица: %+v", composed[0])
	}

	// Просмотр 3D-набора без правил по-прежнему возвращает 501 с подсказкой.
	raw := get("/api/data?dataset=" + strconv.FormatInt(cubeID, 10))
	if raw.Code != http.StatusNotImplemented || !strings.Contains(raw.Body.String(), "правила аналитики") {
		t.Fatalf("ожидался 501 с подсказкой: %d %s", raw.Code, raw.Body.String())
	}

	// Просмотр скомпонованной таблицы.
	dataResp := get("/api/data?dataset=" + strconv.FormatInt(cubeID, 10) + "&rules=archives&sheet=AllRecCameras")
	if dataResp.Code != http.StatusOK {
		t.Fatalf("ошибка /api/data скомпонованной таблицы: %d %s", dataResp.Code, dataResp.Body.String())
	}
	var data dataResponse
	if err := json.Unmarshal(dataResp.Body.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	if data.Dimension != 2 || len(data.Objects) != 1 || data.Objects[0] != "r1" || len(data.Dates) != 1 || data.Dates[0] != "2026-01-01" {
		t.Fatalf("некорректные данные скомпонованной таблицы: %+v", data)
	}
	if len(data.Values) != 1 || len(data.Values[0]) != 1 {
		t.Fatalf("некорректная матрица значений: %+v", data.Values)
	}
	if number, ok := data.Values[0][0].(float64); !ok || number != 2 {
		t.Fatalf("ожидалось значение 2 для r1, получено %#v", data.Values[0][0])
	}
	if data.AnalyticsRules != "archives" || data.Rule == nil || data.Rule.Label != "Все регистраторы" {
		t.Fatalf("не переданы метаданные правил аналитики: %+v", data)
	}

	overResp := get("/api/data?dataset=" + strconv.FormatInt(cubeID, 10) + "&rules=archives&sheet=OverPeriods")
	if overResp.Code != http.StatusOK {
		t.Fatalf("ошибка /api/data OverPeriods: %d %s", overResp.Code, overResp.Body.String())
	}
	var over dataResponse
	if err := json.Unmarshal(overResp.Body.Bytes(), &over); err != nil {
		t.Fatal(err)
	}
	if len(over.Values) != 1 || len(over.Values[0]) != 1 {
		t.Fatalf("некорректная матрица OverPeriods: %+v", over.Values)
	}
	if number, ok := over.Values[0][0].(float64); !ok || number != 1 {
		t.Fatalf("ожидалось значение 1 для OverPeriods, получено %#v", over.Values[0][0])
	}

	// Потоковый режим отдаёт этапы обработки и итоговые данные строками NDJSON.
	streamResp := get("/api/data?dataset=" + strconv.FormatInt(cubeID, 10) + "&rules=archives&sheet=AllRecCameras&stream=1")
	if streamResp.Code != http.StatusOK {
		t.Fatalf("ошибка потокового /api/data: %d %s", streamResp.Code, streamResp.Body.String())
	}
	if ct := streamResp.Header().Get("Content-Type"); !strings.Contains(ct, "application/x-ndjson") {
		t.Fatalf("некорректный Content-Type потока: %q", ct)
	}
	body := streamResp.Body.String()
	for _, needle := range []string{
		`"stage":"Загрузка данных из базы"`,
		`"stage":"Применение правил аналитики"`,
		`"stage":"Построение таблицы"`,
		`"all_dates":["2026-01-01"]`,
		`"data":{`,
	} {
		if !strings.Contains(body, needle) {
			t.Fatalf("в NDJSON-потоке нет %s:\n%s", needle, body)
		}
	}

	if rec := get("/api/data?dataset=" + strconv.FormatInt(cubeID, 10) + "&rules=archives&sheet=AllRecCameras&from=01.02.2026"); rec.Code != http.StatusBadRequest {
		t.Fatalf("для некорректной даты начала обзора ожидался 400, получен %d", rec.Code)
	}
	if rec := get("/api/data?dataset=" + strconv.FormatInt(cubeID, 10) + "&rules=archives&sheet=AllRecCameras&days=0"); rec.Code != http.StatusBadRequest {
		t.Fatalf("для days=0 ожидался 400, получен %d", rec.Code)
	}
	if rec := get("/api/data?dataset=" + strconv.FormatInt(cubeID, 10) + "&rules=archives&sheet=Missing"); rec.Code != http.StatusNotFound {
		t.Fatalf("для отсутствующего листа ожидался 404, получен %d", rec.Code)
	}
	if rec := get("/api/data?dataset=" + strconv.FormatInt(cubeID, 10) + "&rules=archives"); rec.Code != http.StatusBadRequest {
		t.Fatalf("без sheet ожидался 400, получен %d", rec.Code)
	}
	if rec := get("/api/datasets?rules=unknown"); rec.Code != http.StatusBadRequest {
		t.Fatalf("для неизвестных правил аналитики ожидался 400, получен %d", rec.Code)
	}
	if rec := get("/api/data?dataset=" + strconv.FormatInt(cubeID, 10) + "&rules=unknown&sheet=X"); rec.Code != http.StatusBadRequest {
		t.Fatalf("для неизвестных правил аналитики в /api/data ожидался 400, получен %d", rec.Code)
	}
}

func TestStoredDataWindow(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	sheet := store.SheetInput{
		SheetName: "A",
		Columns:   []string{"k", "v"},
		Rows:      [][]string{{"x", "1"}},
		Display:   &rules.Display{Label: "Показатель", Better: "none"},
	}
	for day := 1; day <= 9; day++ {
		sheet.Rows = [][]string{{"x", strconv.Itoa(day)}}
		if _, err := st.SaveImport("t", "2026-01-"+strconv.Itoa(10+day), "f.xlsx", []store.SheetInput{sheet}); err != nil {
			t.Fatal(err)
		}
	}
	datasets, err := st.ListDatasets()
	if err != nil || len(datasets) != 1 {
		t.Fatalf("ожидался один набор: %+v, %v", datasets, err)
	}

	s := settings.Default()
	s.Database = "unused"
	imp := importer.New(st, config.Default(), rules.Rules{Tables: map[string]rules.Table{}}, nil, "")
	srv, err := New(st, s, config.Default(), rules.Rules{Tables: map[string]rules.Table{}}, imp)
	if err != nil {
		t.Fatal(err)
	}
	handler := srv.Handler()
	get := func(path string) (*httptest.ResponseRecorder, dataResponse) {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.RemoteAddr = "10.0.0.1:1234"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var data dataResponse
		if rec.Code == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &data); err != nil {
				t.Fatal(err)
			}
		}
		return rec, data
	}
	base := "/api/data?dataset=" + strconv.FormatInt(datasets[0].ID, 10)

	rec, data := get(base)
	if rec.Code != http.StatusOK {
		t.Fatalf("ошибка /api/data: %d %s", rec.Code, rec.Body.String())
	}
	if len(data.AllDates) != 9 || len(data.Dates) != 7 || data.Dates[0] != "2026-01-13" || data.Dates[6] != "2026-01-19" {
		t.Fatalf("некорректное окно по умолчанию: dates=%v all=%v", data.Dates, data.AllDates)
	}
	for i, want := range []float64{3, 4, 5, 6, 7, 8, 9} {
		number, ok := data.Values[0][i].(float64)
		if !ok || number != want {
			t.Fatalf("значение %d: ожидалось %v, получено %#v", i, want, data.Values[0][i])
		}
	}
	if len(data.PreviousValues) != 1 {
		t.Fatalf("ожидалось значение предыдущей даты: %+v", data.PreviousValues)
	}
	if number, ok := data.PreviousValues[0].(float64); !ok || number != 2 {
		t.Fatalf("предыдущее значение: ожидалось 2, получено %#v", data.PreviousValues[0])
	}

	_, data = get(base + "&from=2026-01-12")
	if len(data.Dates) != 7 || data.Dates[0] != "2026-01-12" || data.Dates[6] != "2026-01-18" {
		t.Fatalf("некорректное окно от даты: %v", data.Dates)
	}
	if number, ok := data.PreviousValues[0].(float64); !ok || number != 1 {
		t.Fatalf("предыдущее значение от 2026-01-12: ожидалось 1, получено %#v", data.PreviousValues[0])
	}

	_, data = get(base + "&from=2026-01-11")
	if len(data.Dates) != 7 || data.Dates[0] != "2026-01-11" || data.PreviousValues != nil {
		t.Fatalf("окно с первой даты не должно иметь предыдущих значений: dates=%v prev=%v", data.Dates, data.PreviousValues)
	}

	_, data = get(base + "&from=2030-01-01")
	if len(data.Dates) != 1 || data.Dates[0] != "2026-01-19" {
		t.Fatalf("дата позже последней должна открывать последнюю дату: %v", data.Dates)
	}
	if number, ok := data.PreviousValues[0].(float64); !ok || number != 8 {
		t.Fatalf("предыдущее значение для последней даты: ожидалось 8, получено %#v", data.PreviousValues[0])
	}

	_, data = get(base + "&days=3")
	if len(data.Dates) != 3 || data.Dates[0] != "2026-01-17" {
		t.Fatalf("некорректное окно из 3 дат: %v", data.Dates)
	}

	if rec, _ := get(base + "&from=01.02.2026"); rec.Code != http.StatusBadRequest {
		t.Fatalf("для некорректной даты начала обзора ожидался 400, получен %d", rec.Code)
	}
	if rec, _ := get(base + "&days=abc"); rec.Code != http.StatusBadRequest {
		t.Fatalf("для некорректного days ожидался 400, получен %d", rec.Code)
	}
}

func TestIndexShowsVersion(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := New(st, settings.Default(), config.Default(), rules.Rules{Tables: map[string]rules.Table{}}, nil)
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if !bytes.Contains(rec.Body.Bytes(), []byte(`class="version"`)) {
		t.Fatalf("на главной странице не отображается версия")
	}
}
