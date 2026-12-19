package settings

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestAllowsImport(t *testing.T) {
	s := Default()
	s.ImportAllowedIPs = []string{"127.0.0.1", "::1", "192.168.10.0/24", "10.0.0.5"}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		ip   string
		want bool
	}{
		{"127.0.0.1", true},
		{"::1", true},
		{"::ffff:127.0.0.1", true},
		{"192.168.10.42", true},
		{"192.168.11.42", false},
		{"10.0.0.5", true},
		{"8.8.8.8", false},
	}
	for _, tc := range cases {
		if got := s.AllowsImport(net.ParseIP(tc.ip)); got != tc.want {
			t.Errorf("AllowsImport(%s) = %v, ожидалось %v", tc.ip, got, tc.want)
		}
	}
}

func TestInvalidAllowedIP(t *testing.T) {
	s := Default()
	s.ImportAllowedIPs = []string{"not-an-ip"}
	if err := s.Validate(); err == nil {
		t.Fatal("ожидалась ошибка валидации")
	}
}

func TestSaveAndLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "web.json")
	want := Default()
	want.ImportAllowedIPs = []string{"127.0.0.1", " 192.168.1.0/24 ", ""}
	want.MaxUploadMB = 128

	if err := Save(path, want); err != nil {
		t.Fatal(err)
	}

	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.ImportAllowedIPs) != 2 || got.ImportAllowedIPs[1] != "192.168.1.0/24" {
		t.Fatalf("некорректный список IP: %+v", got.ImportAllowedIPs)
	}
	if got.MaxUploadMB != 128 || got.Listen != "0.0.0.0:8080" {
		t.Fatalf("настройки не сохранились: %+v", got)
	}
}

func TestLoadLegacyAnalyzeJSON(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	legacy := `{"listen":"127.0.0.1:9090","database":"old.db","archive_dir":"","import_allowed_ips":["10.0.0.1"],"max_upload_mb":10}`
	if err := os.WriteFile(LegacyFileName, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := Load(FileName)
	if err != nil {
		t.Fatal(err)
	}
	if got.Listen != "127.0.0.1:9090" || got.Database != "old.db" || len(got.ImportAllowedIPs) != 1 {
		t.Fatalf("не прочитан устаревший analyze.json: %+v", got)
	}
}
