package commands

import (
	"context"
	"errors"
	"strings"
	"testing"

	"crazyzbot-go/internal/dto"
	"crazyzbot-go/internal/storage"

	"go.mau.fi/whatsmeow/types"
)

type fakeSubsStore struct {
	storage.Store
	prayerSubs     map[string]string
	prayerErr      error
	earthquakeSubs []string
	earthquakeErr  error
}

func (f *fakeSubsStore) ListPrayerSubscriptions(ctx context.Context) (map[string]string, error) {
	if f.prayerErr != nil {
		return nil, f.prayerErr
	}
	return f.prayerSubs, nil
}

func (f *fakeSubsStore) ListEarthquakeSubscriptions(ctx context.Context) ([]string, error) {
	if f.earthquakeErr != nil {
		return nil, f.earthquakeErr
	}
	return f.earthquakeSubs, nil
}

func TestIsOwner(t *testing.T) {
	tests := []struct {
		name        string
		ownerEnv    string
		msg         *dto.ParsedMsg
		wantIsOwner bool
	}{
		{
			name:        "nil message",
			ownerEnv:    "6281234567890",
			msg:         nil,
			wantIsOwner: false,
		},
		{
			name:     "empty OWNER_NUMBER",
			ownerEnv: "",
			msg: &dto.ParsedMsg{
				Phone:  "6281234567890",
				Sender: types.NewJID("6281234567890", types.DefaultUserServer),
			},
			wantIsOwner: false,
		},
		{
			name:     "matches msg.Phone when Sender.User is LID",
			ownerEnv: "6281234567890",
			msg: &dto.ParsedMsg{
				Phone:  "6281234567890",
				Sender: types.NewJID("123456789012345", types.HiddenUserServer),
			},
			wantIsOwner: true,
		},
		{
			name:     "matches msg.Sender.User",
			ownerEnv: "6281234567890",
			msg: &dto.ParsedMsg{
				Phone:  "",
				Sender: types.NewJID("6281234567890", types.DefaultUserServer),
			},
			wantIsOwner: true,
		},
		{
			name:     "OWNER_NUMBER with leading plus",
			ownerEnv: "+6281234567890",
			msg: &dto.ParsedMsg{
				Phone:  "6281234567890",
				Sender: types.NewJID("999999", types.HiddenUserServer),
			},
			wantIsOwner: true,
		},
		{
			name:     "OWNER_NUMBER with JID suffix",
			ownerEnv: "6281234567890@s.whatsapp.net",
			msg: &dto.ParsedMsg{
				Phone:  "+6281234567890@s.whatsapp.net",
				Sender: types.NewJID("999999", types.HiddenUserServer),
			},
			wantIsOwner: true,
		},
		{
			name:     "non-matching sender",
			ownerEnv: "6281234567890",
			msg: &dto.ParsedMsg{
				Phone:  "6289999999999",
				Sender: types.NewJID("6289999999999", types.DefaultUserServer),
			},
			wantIsOwner: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("OWNER_NUMBER", tc.ownerEnv)
			got := isOwner(tc.msg)
			if got != tc.wantIsOwner {
				t.Fatalf("isOwner() = %v, want %v", got, tc.wantIsOwner)
			}
		})
	}
}

func TestBuildSubsCountMessage(t *testing.T) {
	ctx := context.Background()

	t.Run("zero subscribers", func(t *testing.T) {
		store := &fakeSubsStore{
			prayerSubs:     map[string]string{},
			earthquakeSubs: []string{},
		}

		got, err := buildSubsCountMessage(ctx, store)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !strings.Contains(got, "Prayer Reminders: 0") {
			t.Fatalf("expected prayer count 0 in %q", got)
		}
		if !strings.Contains(got, "Earthquake Alerts: 0") {
			t.Fatalf("expected earthquake count 0 in %q", got)
		}
	})

	t.Run("multiple subscribers", func(t *testing.T) {
		store := &fakeSubsStore{
			prayerSubs: map[string]string{
				"120363001@g.us":           "1301",
				"628111111@s.whatsapp.net": "1301",
				"628222222@s.whatsapp.net": "1201",
			},
			earthquakeSubs: []string{
				"120363001@g.us",
				"628111111@s.whatsapp.net",
			},
		}

		got, err := buildSubsCountMessage(ctx, store)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !strings.Contains(got, "Prayer Reminders: 3") {
			t.Fatalf("expected prayer count 3 in %q", got)
		}
		if !strings.Contains(got, "Earthquake Alerts: 2") {
			t.Fatalf("expected earthquake count 2 in %q", got)
		}
	})

	t.Run("prayer store error", func(t *testing.T) {
		wantErr := errors.New("db down")
		store := &fakeSubsStore{
			prayerErr: wantErr,
		}

		_, err := buildSubsCountMessage(ctx, store)
		if !errors.Is(err, wantErr) {
			t.Fatalf("expected error %v, got %v", wantErr, err)
		}
	})

	t.Run("earthquake store error", func(t *testing.T) {
		wantErr := errors.New("earthquake query failed")
		store := &fakeSubsStore{
			prayerSubs:    map[string]string{"120363001@g.us": "1301"},
			earthquakeErr: wantErr,
		}

		_, err := buildSubsCountMessage(ctx, store)
		if !errors.Is(err, wantErr) {
			t.Fatalf("expected error %v, got %v", wantErr, err)
		}
	})
}
