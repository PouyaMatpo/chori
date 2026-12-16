package geodata

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/choriconnect/chori-core/pkg/model"
)

func TestNewManagerSeedsEmbeddedIranGeoFiles(t *testing.T) {
	dir := t.TempDir()
	mgr := NewManager(dir, nil)
	st := mgr.Status()

	if !st.HasGeoIP || !st.HasGeoSite {
		t.Fatalf("expected seeded geoip.dat and geosite.dat, got %+v", st)
	}
	if !st.IsSeededLite {
		t.Fatalf("expected IsSeededLite=true on fresh seed, got false")
	}
	if !mgr.HasGeoIPCode("IR") || !mgr.HasGeoIPCode("private") {
		t.Fatalf("expected geoip seed to contain IR and PRIVATE, got %v", st.GeoIPCodes)
	}
	if !mgr.HasGeoSiteCode("IR") || !mgr.HasGeoSiteCode("ads") {
		t.Fatalf("expected geosite seed to contain IR and ADS, got %v", st.GeoSiteCodes)
	}
	if st.ProviderID != DefaultProviderID || st.AutoUpdateHours != DefaultAutoUpdateHours {
		t.Fatalf("unexpected default provider/interval: %+v", st)
	}
	if !mgr.ShouldAutoUpdate(time.Now()) {
		t.Fatal("expected ShouldAutoUpdate=true when seeded lite and never updated")
	}
}

func TestUpdateNowDownloadsAndValidatesAtomically(t *testing.T) {
	dir := t.TempDir()
	mgr := NewManager(dir, nil)

	geoipBytes, err := os.ReadFile(filepath.Join(dir, "geoip.dat"))
	if err != nil {
		t.Fatalf("read seeded geoip: %v", err)
	}
	geositeBytes, err := os.ReadFile(filepath.Join(dir, "geosite.dat"))
	if err != nil {
		t.Fatalf("read seeded geosite: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/geoip.dat":
			_, _ = w.Write(geoipBytes)
		case "/geosite.dat":
			_, _ = w.Write(geositeBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	mgr.SetConfig(model.GeoDataConfig{
		ProviderID:      "custom",
		CustomURL:       srv.URL + "/{0}.dat",
		AutoUpdateHours: 24,
	})

	st, err := mgr.UpdateNow(context.Background(), DownloadHints{})
	if err != nil {
		t.Fatalf("UpdateNow failed: %v", err)
	}
	if st.IsSeededLite {
		t.Fatal("expected IsSeededLite=false after successful update")
	}
	if st.LastUpdatedAt == 0 || st.Updating {
		t.Fatalf("unexpected status after update: %+v", st)
	}
	if mgr.ShouldAutoUpdate(time.Now()) {
		t.Fatal("expected ShouldAutoUpdate=false immediately after update")
	}
	if !mgr.ShouldAutoUpdate(time.Now().Add(25 * time.Hour)) {
		t.Fatal("expected ShouldAutoUpdate=true after 25 hours")
	}
}

func TestUpdateNowRejectsCorruptFileWithoutClobberingSeed(t *testing.T) {
	dir := t.TempDir()
	mgr := NewManager(dir, nil)
	origGeoip, _ := os.ReadFile(filepath.Join(dir, "geoip.dat"))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("not-a-valid-protobuf-dat-file-at-all-even-if-over-64-bytes-long-padded-here"))
	}))
	defer srv.Close()

	mgr.SetConfig(model.GeoDataConfig{
		ProviderID:      "custom",
		CustomURL:       srv.URL + "/{0}.dat",
		AutoUpdateHours: 24,
	})

	st, err := mgr.UpdateNow(context.Background(), DownloadHints{})
	if err == nil {
		t.Fatal("expected UpdateNow to reject corrupt protobuf")
	}
	if st.LastError == "" {
		t.Fatal("expected LastError populated on corrupt update")
	}
	afterGeoip, _ := os.ReadFile(filepath.Join(dir, "geoip.dat"))
	if len(afterGeoip) != len(origGeoip) {
		t.Fatalf("expected original geoip.dat untouched on failed update")
	}
}
