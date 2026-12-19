package xlsx

import (
	"testing"
	"time"

	"xlsx-analyzer/internal/config"
)

func testConfig() config.Config {
	cfg := config.Default()
	cfg.Fields = map[string]string{
		"begin_Time": "begin",
		"intervals":  "intervals",
	}
	cfg.Columns = map[string]string{
		"begin_Time": "B",
		"intervals":  "C",
	}
	cfg.TimeFields = config.TimeFields{Begin: "begin_Time", Intervals: "intervals"}
	return cfg
}

func testPeriod(start, end string) Period {
	layout := "2006-01-02 15:04:05"
	s, err := time.Parse(layout, start)
	if err != nil {
		panic(err)
	}
	e, err := time.Parse(layout, end)
	if err != nil {
		panic(err)
	}
	return Period{Start: s, End: e}
}

func TestCellValueFirstIntervalDay(t *testing.T) {
	cfg := testConfig()
	period := testPeriod("2026-11-11 00:00:00", "2026-12-10 23:59:59")

	cases := []struct {
		name      string
		intervals string
		want      string
	}{
		{
			name:      "период начинается в день начала выборки",
			intervals: "2026-11-11 00:00:00-2026-11-11 02:00:00",
			want:      "0",
		},
		{
			name:      "период начинается позже в тот же день",
			intervals: "2026-11-11 05:14:19-2026-11-12 03:59:09",
			want:      "0",
		},
		{
			name:      "первый период через несколько дней",
			intervals: "2026-11-14 09:00:00-2026-11-15 09:00:00, 2026-12-09 01:16:58-2026-12-10 23:59:59",
			want:      "3",
		},
		{
			name:      "период до начала выборки обрезается по началу",
			intervals: "2026-11-10 23:00:00-2026-11-11 01:00:00",
			want:      "0",
		},
		{
			name:      "периоды вне выборки отсутствуют",
			intervals: "2026-10-01 00:00:00-2026-10-02 00:00:00",
			want:      "",
		},
		{
			name:      "нет периодов",
			intervals: "",
			want:      "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row := Row{Index: 2, Data: []string{"cam", "2026-11-11 00:00:00", tc.intervals}}
			if got := CellValue(row, cfg, FieldFirstIntervalDay, period); got != tc.want {
				t.Fatalf("first_interval_day = %q, ожидалось %q", got, tc.want)
			}
			if got := CellValue(row, cfg, "first_period_day", period); got != tc.want {
				t.Fatalf("first_period_day = %q, ожидалось %q", got, tc.want)
			}
		})
	}
}

func TestCellValueLastIntervalDay(t *testing.T) {
	cfg := testConfig()
	period := testPeriod("2026-11-11 00:00:00", "2026-12-10 23:59:59")

	cases := []struct {
		name      string
		intervals string
		want      string
	}{
		{
			name:      "архив до последнего дня выборки",
			intervals: "2026-12-08 10:00:00-2026-12-10 23:59:59",
			want:      "0",
		},
		{
			name:      "последний период в тот же последний день",
			intervals: "2026-12-10 01:00:00-2026-12-10 10:00:00",
			want:      "0",
		},
		{
			name:      "архив закончился за несколько дней до конца выборки",
			intervals: "2026-11-20 10:00:00-2026-11-28 11:34:15, 2026-12-05 06:00:00-2026-12-07 11:34:15",
			want:      "3",
		},
		{
			name:      "период за концом выборки обрезается по концу",
			intervals: "2026-12-09 10:00:00-2026-12-11 05:00:00",
			want:      "0",
		},
		{
			name:      "периоды вне выборки отсутствуют",
			intervals: "2026-12-11 01:00:00-2026-12-12 00:00:00",
			want:      "",
		},
		{
			name:      "нет периодов",
			intervals: "",
			want:      "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row := Row{Index: 2, Data: []string{"cam", "2026-11-11 00:00:00", tc.intervals}}
			if got := CellValue(row, cfg, FieldLastIntervalDay, period); got != tc.want {
				t.Fatalf("last_interval_day = %q, ожидалось %q", got, tc.want)
			}
			if got := CellValue(row, cfg, "last_period_day", period); got != tc.want {
				t.Fatalf("last_period_day = %q, ожидалось %q", got, tc.want)
			}
		})
	}
}

func TestCellValueIntervalDayWithoutPeriod(t *testing.T) {
	cfg := testConfig()
	row := Row{Index: 2, Data: []string{"cam", "2026-11-11 00:00:00", "2026-11-14 09:00:00-2026-11-15 09:00:00"}}
	for _, field := range []string{FieldFirstIntervalDay, FieldLastIntervalDay} {
		if got := CellValue(row, cfg, field, Period{}); got != "" {
			t.Fatalf("без периода для %s ожидалась пустая строка, получено %q", field, got)
		}
	}
}

func TestDerivedFieldTitles(t *testing.T) {
	for _, field := range []string{"first_interval_day", "first_period_day", "last_interval_day", "last_period_day"} {
		if !IsDerivedField(field) {
			t.Fatalf("%s должен считаться вычисляемым полем", field)
		}
		if got := DerivedTitle(field); got == "" || got == field {
			t.Fatalf("некорректный заголовок вычисляемого поля %s: %q", field, got)
		}
	}
}
