package prayer

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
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
