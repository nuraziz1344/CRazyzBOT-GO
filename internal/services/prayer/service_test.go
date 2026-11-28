package prayer

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGetCityByID(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/sholat/kota/1301" {
				t.Fatalf("unexpected path: %s", r.URL.Path)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":true,"data":{"id":"1301","lokasi":"KOTA JAKARTA"}}`))
		}))
		defer srv.Close()

		svc := &Service{baseURL: srv.URL, httpClient: srv.Client()}
		city, err := svc.GetCityByID(context.Background(), "1301")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if city.ID != "1301" || city.Lokasi != "KOTA JAKARTA" {
			t.Fatalf("unexpected city: %+v", city)
		}
	})

	t.Run("not found status false", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":false,"data":{}}`))
		}))
		defer srv.Close()

		svc := &Service{baseURL: srv.URL, httpClient: srv.Client()}
		if _, err := svc.GetCityByID(context.Background(), "9999"); err == nil {
			t.Fatal("expected error for status=false, got nil")
		}
	})

	t.Run("http error status", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()

		svc := &Service{baseURL: srv.URL, httpClient: srv.Client()}
		if _, err := svc.GetCityByID(context.Background(), "1301"); err == nil {
			t.Fatal("expected error for HTTP 500, got nil")
		}
	})
}

func TestLocationForRegion(t *testing.T) {
	ref := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		daerah     string
		wantOffset int
	}{
		{"DKI JAKARTA", 7 * 3600},
		{"  dki jakarta  ", 7 * 3600},
		{"KALIMANTAN BARAT", 7 * 3600},
		{"KALIMANTAN TENGAH", 7 * 3600},
		{"", 7 * 3600},
		{"BALI", 8 * 3600},
		{"SULAWESI SELATAN", 8 * 3600},
		{"  sulawesi tengah ", 8 * 3600},
		{"GORONTALO", 8 * 3600},
		{"KALIMANTAN TIMUR", 8 * 3600},
		{"KALIMANTAN SELATAN", 8 * 3600},
		{"KALIMANTAN UTARA", 8 * 3600},
		{"NUSA TENGGARA BARAT", 8 * 3600},
		{"NUSA TENGGARA TIMUR", 8 * 3600},
		{"PAPUA", 9 * 3600},
		{"PAPUA BARAT", 9 * 3600},
		{"MALUKU UTARA", 9 * 3600},
		{"MALUKU", 9 * 3600},
	}

	for _, tc := range tests {
		loc := LocationForRegion(tc.daerah)
		_, gotOffset := ref.In(loc).Zone()
		if gotOffset != tc.wantOffset {
			t.Errorf("LocationForRegion(%q) offset = %d, want %d", tc.daerah, gotOffset, tc.wantOffset)
		}
	}
}

func TestGetScheduleTimezoneDateSelection(t *testing.T) {
	t.Run("early morning WIB uses WIB date instead of UTC date", func(t *testing.T) {
		var requestedPaths []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requestedPaths = append(requestedPaths, r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"status": true,
				"data": {
					"lokasi": "KOTA JAKARTA",
					"daerah": "DKI JAKARTA",
					"jadwal": {
						"tanggal": "Minggu, 29/11/2026",
						"imsak": "03:54",
						"subuh": "04:04",
						"dzuhur": "11:41",
						"ashar": "15:05",
						"maghrib": "17:54",
						"isya": "19:08"
					}
				}
			}`))
		}))
		defer srv.Close()

		// 2026-11-28 18:30 UTC == 2026-11-29 01:30 WIB
		svc := &Service{
			baseURL:    srv.URL,
			httpClient: srv.Client(),
			now: func() time.Time {
				return time.Date(2026, 11, 28, 18, 30, 0, 0, time.UTC)
			},
		}

		sched, err := svc.GetSchedule(context.Background(), "1301")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(requestedPaths) != 1 || requestedPaths[0] != "/sholat/jadwal/1301/2026/11/29" {
			t.Fatalf("unexpected requested paths: %v", requestedPaths)
		}
		if sched.Lokasi != "KOTA JAKARTA" || sched.Daerah != "DKI JAKARTA" {
			t.Fatalf("unexpected lokasi/daerah: %+v", sched)
		}
	})

	t.Run("WITA midnight boundary re-fetches city local date", func(t *testing.T) {
		var requestedPaths []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requestedPaths = append(requestedPaths, r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"status": true,
				"data": {
					"lokasi": "KOTA DENPASAR",
					"daerah": "BALI",
					"jadwal": {
						"tanggal": "Minggu, 29/11/2026",
						"subuh": "04:30",
						"dzuhur": "12:05",
						"ashar": "15:25",
						"maghrib": "18:15",
						"isya": "19:28"
					}
				}
			}`))
		}))
		defer srv.Close()

		// 2026-11-28 16:30 UTC == 2026-11-28 23:30 WIB == 2026-11-29 00:30 WITA
		svc := &Service{
			baseURL:    srv.URL,
			httpClient: srv.Client(),
			now: func() time.Time {
				return time.Date(2026, 11, 28, 16, 30, 0, 0, time.UTC)
			},
		}

		if _, err := svc.GetSchedule(context.Background(), "1709"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(requestedPaths) != 2 ||
			requestedPaths[0] != "/sholat/jadwal/1709/2026/11/28" ||
			requestedPaths[1] != "/sholat/jadwal/1709/2026/11/29" {
			t.Fatalf("unexpected requested paths: %v", requestedPaths)
		}
	})
}

func TestCitySearchURLEscaping(t *testing.T) {
	var rawURIs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawURIs = append(rawURIs, r.RequestURI)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":true,"data":[{"id":"1301","lokasi":"KOTA JAKARTA SELATAN"}]}`))
	}))
	defer srv.Close()

	svc := &Service{baseURL: srv.URL, httpClient: srv.Client()}

	id, err := svc.GetCityID(context.Background(), "jakarta selatan")
	if err != nil {
		t.Fatalf("GetCityID unexpected error: %v", err)
	}
	if id != "1301" {
		t.Fatalf("got id %q, want 1301", id)
	}

	cities, err := svc.SearchCity(context.Background(), "jakarta selatan")
	if err != nil {
		t.Fatalf("SearchCity unexpected error: %v", err)
	}
	if len(cities) != 1 || cities[0].ID != "1301" {
		t.Fatalf("unexpected cities: %+v", cities)
	}

	if len(rawURIs) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(rawURIs))
	}
	for _, uri := range rawURIs {
		if !strings.HasSuffix(uri, "/sholat/kota/cari/jakarta%20selatan") {
			t.Fatalf("expected escaped path suffix, got %q", uri)
		}
	}
}
