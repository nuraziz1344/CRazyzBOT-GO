package dto

import (
	"testing"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

func TestAsQuotedUsesTriggerInsteadOfOlderQuote(t *testing.T) {
	triggerText := "/ocr"
	olderText := "older media"
	stanzaID := types.MessageID("trigger-id")
	participant := "trigger-participant"
	olderStanzaID := types.MessageID("older-id")
	olderParticipant := "older-participant"

	trigger := &waE2E.Message{Conversation: &triggerText}
	older := &waE2E.Message{Conversation: &olderText}
	msg := &ParsedMsg{
		StanzaID:          stanzaID,
		Message:           trigger,
		Participant:       participant,
		QuotedMessage:     older,
		QuotedStanzaID:    &olderStanzaID,
		QuotedParticipant: &olderParticipant,
	}

	quoted := msg.AsQuoted()
	if quoted == nil {
		t.Fatal("AsQuoted() returned nil for a message with a trigger")
	}
	if quoted.QuotedMessage != trigger {
		t.Errorf("quoted message = %p, want trigger %p", quoted.QuotedMessage, trigger)
	}
	if quoted.StanzaID != &msg.StanzaID {
		t.Errorf("stanza ID = %p, want &msg.StanzaID", quoted.StanzaID)
	}
	if quoted.Participant != &msg.Participant {
		t.Errorf("participant = %p, want &msg.Participant", quoted.Participant)
	}
}

func TestAsQuotedMissingSource(t *testing.T) {
	var nilMsg *ParsedMsg
	if got := nilMsg.AsQuoted(); got != nil {
		t.Errorf("nil ParsedMsg: got %+v, want nil", got)
	}

	msg := &ParsedMsg{
		StanzaID:    types.MessageID("trigger-id"),
		Participant: "trigger-participant",
	}
	if got := msg.AsQuoted(); got != nil {
		t.Errorf("nil Message: got %+v, want nil", got)
	}
}
