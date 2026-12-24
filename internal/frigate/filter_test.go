package frigate

import (
	"testing"
	"time"

	"github.com/oldtyt/frigate-telegram/internal/config"
)

func TestEventFilter(t *testing.T) {
	event := func(camera, label string, zones ...any) EventStruct {
		return EventStruct{ID: "1", Camera: camera, Label: label, Zones: zones}
	}
	tests := []struct {
		name  string
		env   map[string]string
		event EventStruct
		want  bool
	}{
		{"no filters", nil, event("front_door", "person"), true},
		{"camera included", map[string]string{"FRIGATE_INCLUDE_CAMERA": "front_door,yard"}, event("yard", "person"), true},
		{"camera not included", map[string]string{"FRIGATE_INCLUDE_CAMERA": "front_door"}, event("yard", "person"), false},
		{"camera excluded", map[string]string{"FRIGATE_EXCLUDE_CAMERA": "yard"}, event("yard", "person"), false},
		{"label not included", map[string]string{"FRIGATE_INCLUDE_LABEL": "person"}, event("yard", "car"), false},
		{"label excluded", map[string]string{"FRIGATE_EXCLUDE_LABEL": "car"}, event("yard", "car"), false},
		{"exclude wins", map[string]string{"FRIGATE_INCLUDE_LABEL": "car", "FRIGATE_EXCLUDE_LABEL": "car"}, event("yard", "car"), false},
		{"zone with underscore included", map[string]string{"FRIGATE_INCLUDE_ZONE": "front_porch"}, event("yard", "person", "front_porch"), true},
		{"zone written without underscore", map[string]string{"FRIGATE_INCLUDE_ZONE": "frontporch"}, event("yard", "person", "front_porch"), true},
		{"zone with underscore excluded", map[string]string{"FRIGATE_EXCLUDE_ZONE": "front_porch"}, event("yard", "person", "lawn", "front_porch"), false},
		{"one zone not included", map[string]string{"FRIGATE_INCLUDE_ZONE": "front_porch"}, event("yard", "person", "front_porch", "street"), false},
		{"no zone", map[string]string{"FRIGATE_INCLUDE_ZONE": "front_porch"}, event("yard", "person"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for name, value := range tt.env {
				t.Setenv(name, value)
			}
			if got := newEventFilter(config.New()).allows(tt.event); got != tt.want {
				t.Errorf("allows() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestEndedBeforeLookback(t *testing.T) {
	t.Setenv("STARTUP_LOOKBACK_SECONDS", "600")
	conf := config.New()
	oldStart := processStart
	t.Cleanup(func() { processStart = oldStart })
	// The bot has been running for a day.
	processStart = time.Now().Add(-24 * time.Hour)
	ended := func(sinceStart time.Duration) EventStruct {
		return EventStruct{EndTime: float64(processStart.Add(sinceStart).Unix())}
	}

	tests := []struct {
		name  string
		event EventStruct
		want  bool
	}{
		{"long before the start", ended(-time.Hour), true},
		{"shortly before the start", ended(-5 * time.Minute), false},
		{"during a long outage", ended(time.Hour), false},
		{"in progress", EventStruct{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := endedBeforeLookback(tt.event, conf); got != tt.want {
				t.Errorf("endedBeforeLookback() = %v, want %v", got, tt.want)
			}
		})
	}
}
