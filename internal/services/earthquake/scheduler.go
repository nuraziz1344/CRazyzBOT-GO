package earthquake

import (
	"context"
	"time"

	"crazyzbot-go/internal/helper"
	"crazyzbot-go/internal/logutil"
	"crazyzbot-go/internal/storage"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

type alertSender func(ctx context.Context, jid types.JID, text string, shakemap []byte) error

func StartScheduler(ctx context.Context, client *whatsmeow.Client, service *Service, store storage.Store) {
	ticker := time.NewTicker(service.GetInterval())
	send := func(sendCtx context.Context, jid types.JID, text string, shakemap []byte) error {
		if len(shakemap) > 0 {
			if err := helper.SendImageMessageWithCaption(sendCtx, client, jid, &shakemap, text, nil); err != nil {
				logutil.Warn(sendCtx, "Failed to send earthquake shakemap, falling back to text alert", "error", err, "jid", jid.String())
				helper.SendTextMessage(sendCtx, client, jid, text, nil)
			}
			return nil
		}
		helper.SendTextMessage(sendCtx, client, jid, text, nil)
		return nil
	}

	go func() {
		defer ticker.Stop()

		checkAndNotify(ctx, service, store, send)

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				checkAndNotify(ctx, service, store, send)
			}
		}
	}()
}

func checkAndNotify(ctx context.Context, service *Service, store storage.Store, send alertSender) {
	tickCtx := ctx
	if logutil.GetLogID(tickCtx) == "" {
		tickCtx = logutil.WithLogID(tickCtx)
	}

	event, err := service.GetLatest(tickCtx)
	if err != nil {
		logutil.Error(tickCtx, "BMKG fetch error", "error", err)
		return
	}
	if event == nil || event.ID() == "" {
		return
	}

	eventTime, ok := event.EventTime()
	if !ok {
		logutil.Warn(tickCtx, "Error parsing earthquake time", "datetime", event.DateTime)
		eventTime = time.Now()
	}

	meetsThreshold := service.MeetsThreshold(event.Magnitude)
	storedEvent := event.ToStorageEvent(eventTime, meetsThreshold)

	isNew, err := store.SaveEarthquakeEvent(tickCtx, storedEvent)
	if err != nil {
		logutil.Error(tickCtx, "Error saving earthquake event", "error", err, "id", storedEvent.ID)
		return
	}
	if !isNew {
		// Already seen (and, if applicable, already notified) on a previous tick or before a restart.
		return
	}
	if !meetsThreshold {
		return
	}
	if age := time.Since(eventTime); age > service.GetMaxEventAge() {
		logutil.Info(tickCtx, "Skipping stale earthquake event", "id", storedEvent.ID, "eventTime", eventTime, "age", age.Round(time.Second).String())
		return
	}

	subscribers, err := store.ListEarthquakeSubscriptions(tickCtx)
	if err != nil {
		logutil.Error(tickCtx, "Error getting earthquake subscribers", "error", err)
		return
	}
	if len(subscribers) == 0 {
		return
	}

	var shakemap []byte
	if storedEvent.ShakeMap != "" {
		img, err := service.GetShakeMap(tickCtx, storedEvent.ShakeMap)
		if err != nil {
			logutil.Warn(tickCtx, "Failed to fetch earthquake shakemap, sending text alert", "shakemap", storedEvent.ShakeMap, "error", err)
		} else if len(img) > 0 {
			shakemap = img
		}
	}

	text := FormatEvent(*storedEvent)
	notifiedAny := false
	for _, jidStr := range subscribers {
		jid, err := types.ParseJID(jidStr)
		if err != nil {
			logutil.Warn(tickCtx, "Invalid earthquake subscriber JID", "jid", jidStr, "error", err)
			continue
		}

		if err := send(tickCtx, jid, text, shakemap); err != nil {
			logutil.Error(tickCtx, "Error sending earthquake alert", "error", err, "jid", jidStr)
			continue
		}
		notifiedAny = true
	}

	if notifiedAny {
		logutil.Info(tickCtx, "Earthquake alert dispatched", "id", storedEvent.ID, "magnitude", storedEvent.Magnitude, "subscribers", len(subscribers))
		if err := store.MarkEarthquakeNotified(tickCtx, storedEvent.ID); err != nil {
			logutil.Error(tickCtx, "Error marking earthquake event notified", "error", err, "id", storedEvent.ID)
		}
	}
}
