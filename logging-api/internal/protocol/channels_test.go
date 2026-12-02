package protocol

import (
	"encoding/json"
	"testing"
)

// Payloads of the channels that replace the Database API's Misc events, as the client sends them.
func TestFormerMiscChannels(t *testing.T) {
	valid := map[string]string{
		"audio.deviceVolume":  `{"action":"changed","volume":10,"max":15,"baseline":9}`,
		"conversation.voices": `{"action":"voicesMuted"}`,
		"tutorial.step":       `{"action":"finished","step":7,"stepName":""}`,
		"misc.event":          `{"key":"restriction.visionLoss","data":"{\"action\":\"on\",\"profile\":\"VisionLossPraktikum03\",\"maxCPD\":0.5}"}`,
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

	invalid := map[string]struct{ channel, data string }{
		"null instead of empty":  {"tutorial.step", `{"action":"left","step":3,"stepName":null}`},
		"context fields as sent": {"tutorial.step", `{"action":"left","step":3,"stepName":"","role":"Person 1"}`},
		"misc data not a string": {"misc.event", `{"key":"x","data":{"a":1}}`},
		"misc data not JSON":     {"misc.event", `{"key":"x","data":"not json"}`},
		"misc data not object":   {"misc.event", `{"key":"x","data":"[1,2]"}`},
		"misc without key":       {"misc.event", `{"data":"{}"}`},
	}
	for name, c := range invalid {
		schema, ok := Channels[c.channel][1]
		if !ok {
			t.Fatalf("%s v1 is not in the catalogue", c.channel)
		}
		if err := schema.Validate(json.RawMessage(c.data)); err == nil {
			t.Errorf("%s: accepted, want rejected", name)
		}
	}
}
