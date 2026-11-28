package commands

import (
	"context"
	"errors"
	"strings"
	"testing"

	"crazyzbot-go/internal/services"
	"crazyzbot-go/internal/storage"
)

type fakeSubscriptionStore struct {
	storage.Store
	prayerCityID string
	prayerErr    error
	eqSubscribed bool
	eqErr        error
}

func (f *fakeSubscriptionStore) GetPrayerSubscription(ctx context.Context, jid string) (string, error) {
	return f.prayerCityID, f.prayerErr
}

func (f *fakeSubscriptionStore) IsEarthquakeSubscribed(ctx context.Context, jid string) (bool, error) {
	return f.eqSubscribed, f.eqErr
}

type fakePrayerProvider struct {
	city *services.City
	err  error
}

func (f *fakePrayerProvider) GetCityID(ctx context.Context, city string) (string, error) {
	return "", nil
}

func (f *fakePrayerProvider) GetCityByID(ctx context.Context, cityID string) (*services.City, error) {
	return f.city, f.err
}

func (f *fakePrayerProvider) SearchCity(ctx context.Context, keyword string) ([]services.City, error) {
	return nil, nil
}

func (f *fakePrayerProvider) GetSchedule(ctx context.Context, cityID string) (*services.PrayerSchedule, error) {
	return nil, nil
}

func TestBuildPrayerUsageMessage(t *testing.T) {
	ctx := context.Background()
	jid := "123@s.whatsapp.net"

	t.Run("unsubscribed", func(t *testing.T) {
		h := NewReligionHandler(&fakePrayerProvider{})
		msg := h.buildPrayerUsageMessage(ctx, jid, &fakeSubscriptionStore{prayerCityID: ""})
		if !strings.Contains(msg, "Usage:\n/sholat <city name>") {
			t.Fatalf("missing usage header: %q", msg)
		}
		if !strings.Contains(msg, "\n\nSubscription Status: ❌ Not subscribed") {
			t.Fatalf("missing not subscribed status: %q", msg)
		}
	})

	t.Run("subscribed with resolved city name", func(t *testing.T) {
		h := NewReligionHandler(&fakePrayerProvider{
			city: &services.City{ID: "1301", Lokasi: "KOTA JAKARTA"},
		})
		msg := h.buildPrayerUsageMessage(ctx, jid, &fakeSubscriptionStore{prayerCityID: "1301"})
		if !strings.Contains(msg, "\n\nSubscription Status: ✅ Subscribed (KOTA JAKARTA)") {
			t.Fatalf("unexpected subscribed status: %q", msg)
		}
	})

	t.Run("subscribed with city lookup error falls back to ID", func(t *testing.T) {
		h := NewReligionHandler(&fakePrayerProvider{
			err: errors.New("api unavailable"),
		})
		msg := h.buildPrayerUsageMessage(ctx, jid, &fakeSubscriptionStore{prayerCityID: "1301"})
		if !strings.Contains(msg, "\n\nSubscription Status: ✅ Subscribed (1301)") {
			t.Fatalf("expected fallback to cityID, got: %q", msg)
		}
	})

	t.Run("store error returns usage only", func(t *testing.T) {
		h := NewReligionHandler(&fakePrayerProvider{})
		msg := h.buildPrayerUsageMessage(ctx, jid, &fakeSubscriptionStore{prayerErr: errors.New("db error")})
		if strings.Contains(msg, "Subscription Status:") {
			t.Fatalf("expected no subscription status on store error, got: %q", msg)
		}
		if !strings.Contains(msg, "Usage:\n/sholat <city name>") {
			t.Fatalf("missing usage header: %q", msg)
		}
	})
}

func TestBuildEarthquakeMessage(t *testing.T) {
	ctx := context.Background()
	jid := "123@s.whatsapp.net"
	events := []storage.EarthquakeEvent{
		{
			Tanggal:   "01 Jan 2026",
			Jam:       "12:00:00 WIB",
			Magnitude: 5.2,
			Kedalaman: "10 km",
			Wilayah:   "Laut Banda",
			Potensi:   "Tidak berpotensi tsunami",
		},
		{
			Tanggal:   "02 Jan 2026",
			Jam:       "13:00:00 WIB",
			Magnitude: 4.8,
			Kedalaman: "15 km",
			Wilayah:   "Selat Sunda",
			Potensi:   "Tidak berpotensi tsunami",
		},
	}

	t.Run("zero events unsubscribed", func(t *testing.T) {
		msg := buildEarthquakeMessage(ctx, jid, nil, &fakeSubscriptionStore{eqSubscribed: false})
		wantPrefix := "No earthquake data recorded yet. Try again after the next poll.\n\n"
		wantFooter := "Subscription Status: ❌ Not subscribed\nUse /gempa subscribe to get notified automatically."
		if msg != wantPrefix+wantFooter {
			t.Fatalf("unexpected message:\ngot:  %q\nwant: %q", msg, wantPrefix+wantFooter)
		}
	})

	t.Run("zero events subscribed", func(t *testing.T) {
		msg := buildEarthquakeMessage(ctx, jid, nil, &fakeSubscriptionStore{eqSubscribed: true})
		wantPrefix := "No earthquake data recorded yet. Try again after the next poll.\n\n"
		wantFooter := "Subscription Status: ✅ Subscribed\nUse /gempa unsub to unsubscribe."
		if msg != wantPrefix+wantFooter {
			t.Fatalf("unexpected message:\ngot:  %q\nwant: %q", msg, wantPrefix+wantFooter)
		}
	})

	t.Run("multiple events unsubscribed", func(t *testing.T) {
		msg := buildEarthquakeMessage(ctx, jid, events, &fakeSubscriptionStore{eqSubscribed: false})
		if !strings.Contains(msg, "Laut Banda") || !strings.Contains(msg, "Selat Sunda") {
			t.Fatalf("expected both events in message: %q", msg)
		}
		if !strings.HasSuffix(msg, "\n\nSubscription Status: ❌ Not subscribed\nUse /gempa subscribe to get notified automatically.") {
			t.Fatalf("unexpected footer: %q", msg)
		}
	})

	t.Run("multiple events subscribed", func(t *testing.T) {
		msg := buildEarthquakeMessage(ctx, jid, events, &fakeSubscriptionStore{eqSubscribed: true})
		if !strings.Contains(msg, "Laut Banda") || !strings.Contains(msg, "Selat Sunda") {
			t.Fatalf("expected both events in message: %q", msg)
		}
		if !strings.HasSuffix(msg, "\n\nSubscription Status: ✅ Subscribed\nUse /gempa unsub to unsubscribe.") {
			t.Fatalf("unexpected footer: %q", msg)
		}
	})
}
