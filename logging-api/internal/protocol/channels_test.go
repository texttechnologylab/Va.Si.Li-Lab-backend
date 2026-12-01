package protocol

import (
	"encoding/json"
	"testing"
)

// Payloads of the channels that replace the Database API's Misc events, as the client sends them.
func TestFormerMiscChannels(t *testing.T) {
	valid := map[string]string{
		"audio.deviceVolume":      `{"action":"changed","volume":10,"max":15,"baseline":9}`,
		"restriction.hearingLoss": `{"action":"drawn","restrictionRun":true,"restricted":true,"profile":"HearingLossPraktikum03","frequencies":[250,500,1000],"lossDb":[35,35,40],"smearing":"Moderate","candidates":["HearingLossPraktikum03"]}`,
		"restriction.visionLoss":  `{"action":"on","restrictionRun":true,"restricted":true,"profile":"VisionLossPraktikum03","maxCPD":0.5,"candidates":["VisionLossPraktikum03"]}`,
		"conversation.voices":     `{"action":"voicesMuted"}`,
		"tutorial.step":           `{"action":"finished","step":7,"stepName":""}`,
	}
	for channel, data := range valid {
		schema, ok := Channels[channel][1]
		if !ok {
			t.Fatalf("%s v1 is not in the catalogue", channel)
		}
		if err := schema.Validate(json.RawMessage(data)); err != nil {
			t.Errorf("%s: %v", channel, err)
		}
	}

	invalid := map[string]string{
		"null instead of empty":  `{"action":"run","restrictionRun":true,"restricted":false,"profile":null,"maxCPD":null,"candidates":null}`,
		"context fields as sent": `{"action":"run","restrictionRun":true,"restricted":false,"profile":"","maxCPD":0,"candidates":[],"role":"Person 1"}`,
	}
	for name, data := range invalid {
		if err := Channels["restriction.visionLoss"][1].Validate(json.RawMessage(data)); err == nil {
			t.Errorf("%s: accepted, want rejected", name)
		}
	}
}
